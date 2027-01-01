package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeDocker models just enough of Docker for one seeded image build.
type fakeDocker struct {
	images map[string]string // ref -> build label
	// fixtures maps a ref to its fixture hash label.
	fixtures map[string]string
	// ids overrides the image ID of a ref.
	ids map[string]string
	// Containers and volumes by name, holding their build token.
	containers map[string]string
	volumes    map[string]string
	// volumeLabels holds what each volume was first created with.
	volumeLabels map[string]map[string]string
	// runs holds what each container was created with.
	runs map[string]fakeRun
	// imagePlatform and serverPlatform are linux/amd64 if empty.
	imagePlatform, serverPlatform string
	// onSeed runs before a seed writes its provenance, and can fail it.
	onSeed func(args []string) error
	// onRun runs after a container is created, named "helper" without -d.
	onRun func(name string)
	// contextHost is the active context's endpoint, a local socket if empty.
	contextHost string
	// onBuild runs after an image is built from the context dir.
	onBuild   func(dir string)
	stopped   bool
	exitCode  int
	homeFiles map[string]string
	onCopy    func()
}

type fakeRun struct {
	image, imageID string
	publish        string
	labels         map[string]string
}

func (d *fakeDocker) imageID(ref string) string {
	return cmp.Or(d.ids[ref], "sha256:of-"+ref)
}

// ref finds the image a run argument names, by ref or by ID.
func (d *fakeDocker) ref(arg string) (string, bool) {
	if _, ok := d.images[arg]; ok {
		return arg, true
	}
	for ref := range d.images {
		if d.imageID(ref) == arg {
			return ref, true
		}
	}
	return "", false
}

func (d *fakeDocker) run(call recordedCall) (string, string, error) {
	missing := func(what string) (string, string, error) {
		return "", "Error: No such " + what, errors.New("exit 1")
	}
	args := call.args
	last := args[len(args)-1]
	if d.containers == nil {
		d.containers, d.volumes = map[string]string{}, map[string]string{}
	}
	if d.runs == nil {
		d.runs = map[string]fakeRun{}
	}
	if d.fixtures == nil {
		d.fixtures = map[string]string{}
	}
	labelled := func(resources map[string]string) (string, string, error) {
		token := last[strings.LastIndex(last, "=")+1:]
		var names []string
		for name, label := range resources {
			if label == token {
				names = append(names, name)
			}
		}
		return strings.Join(names, "\n"), "", nil
	}
	seeding := filepath.Base(call.name) == "seed" || call.name == "go" && slices.Contains(args, "./dev/seed") && slices.Contains(args, "-provenance-out")
	if seeding {
		if d.onSeed != nil {
			if err := d.onSeed(args); err != nil {
				return "", "", err
			}
		}
		out := args[slices.Index(args, "-provenance-out")+1]
		data, _ := json.Marshal(seedProvenance{})
		return "", "", os.WriteFile(out, data, 0o644)
	}
	if call.name == "go" {
		return "", "", nil
	}
	switch {
	case args[0] == "version":
		return cmp.Or(d.serverPlatform, "linux/amd64") + "\n", "", nil
	case args[0] == "image":
		if strings.HasPrefix(last, "sha256:") {
			return fmt.Sprintf(`[{"Id":%q}]`, last), "", nil
		}
		label, ok := d.images[last]
		if !ok {
			return missing("image")
		}
		if slices.Contains(args, "--format") {
			return label + "\n", "", nil
		}
		imageOS, arch, _ := strings.Cut(cmp.Or(d.imagePlatform, "linux/amd64"), "/")
		return fmt.Sprintf(`[{"Id":%q,"Os":%q,"Architecture":%q,"Config":{"Labels":{%q:%q}}}]`,
			d.imageID(last), imageOS, arch, labelFixtureKey, d.fixtures[last]), "", nil
	case args[0] == "build":
		// An image inherits the label of the one it is built from.
		label := ""
		if data, err := os.ReadFile(filepath.Join(last, "Dockerfile")); err == nil {
			from, _, _ := strings.Cut(strings.TrimPrefix(string(data), "FROM "), "\n")
			label = d.images[from]
		}
		ref := args[slices.Index(args, "-t")+1]
		if i := slices.Index(args, "--label"); i >= 0 {
			switch key, value, _ := strings.Cut(args[i+1], "="); key {
			case labelBuildKey:
				label = value
			case labelFixtureKey:
				d.fixtures[ref] = value
			}
		}
		d.images[ref] = label
		if d.onBuild != nil {
			d.onBuild(last)
		}
	case args[0] == "tag":
		d.images[args[2]] = d.images[args[1]]
		d.fixtures[args[2]] = d.fixtures[args[1]]
	case args[0] == "rmi":
		delete(d.images, last)
	case args[0] == "context":
		return cmp.Or(d.contextHost, "unix:///var/run/docker.sock") + "\n", "", nil
	case args[0] == "inspect":
		if _, ok := d.containers[last]; !ok {
			return missing("container")
		}
		id := strings.TrimPrefix(last, smokePrefix)
		run := d.runs[last]
		labels := map[string]string{"jenktui.managed": "true", "jenktui.purpose": "smoke", "jenktui.smoke.id": id}
		maps.Copy(labels, run.labels)
		var info containerInspect
		info.Image, info.Config.Image, info.Config.Labels = cmp.Or(run.imageID, d.imageID(run.image)), run.image, labels
		info.State.Running, info.State.ExitCode = !d.stopped, d.exitCode
		if host, ok := strings.CutSuffix(run.publish, ":8080"); ok {
			ip, port, _ := strings.Cut(host, ":")
			ports := map[string][]portBinding{"8080/tcp": {{HostIP: ip, HostPort: port}}}
			info.HostConfig.PortBindings, info.NetworkSettings.Ports = ports, ports
		}
		data, _ := json.Marshal([]containerInspect{info})
		return string(data), "", nil
	case args[0] == "volume" && args[1] == "inspect":
		if _, ok := d.volumes[last]; !ok {
			return missing("volume")
		}
		id := strings.TrimSuffix(strings.TrimPrefix(last, smokePrefix), "-home")
		labels := map[string]string{"jenktui.managed": "true", "jenktui.purpose": "smoke", "jenktui.smoke.id": id}
		maps.Copy(labels, d.volumeLabels[last])
		data, _ := json.Marshal([]volumeInspect{{Labels: labels}})
		return string(data), "", nil
	case args[0] == "volume" && args[1] == "create":
		// Like Docker, keep a volume that is already there as it is.
		if _, ok := d.volumes[last]; ok {
			break
		}
		labels := map[string]string{}
		for i, arg := range args {
			if arg == "--label" {
				key, value, _ := strings.Cut(args[i+1], "=")
				labels[key] = value
			}
		}
		if d.volumeLabels == nil {
			d.volumeLabels = map[string]map[string]string{}
		}
		d.volumes[last], d.volumeLabels[last] = labels[labelBuildKey], labels
	case args[0] == "volume" && args[1] == "ls":
		return labelled(d.volumes)
	case args[0] == "volume" && args[1] == "rm":
		for _, name := range args[2:] {
			delete(d.volumes, name)
			delete(d.volumeLabels, name)
		}
	case args[0] == "ps":
		return labelled(d.containers)
	case args[0] == "run":
		name := "helper"
		if i := slices.Index(args, "--name"); i >= 0 {
			name = args[i+1]
		}
		// A container inherits the labels of its image.
		run := fakeRun{labels: map[string]string{}}
		for i, arg := range args {
			if ref, ok := d.ref(arg); ok {
				d.containers[name], run.image, run.imageID = d.images[ref], arg, d.imageID(ref)
				// --label wins over the label the image passes on.
				if _, set := run.labels[labelFixtureKey]; !set {
					run.labels[labelFixtureKey] = d.fixtures[ref]
				}
			}
			switch arg {
			case "--label":
				key, value, _ := strings.Cut(args[i+1], "=")
				run.labels[key] = value
			case "-p":
				run.publish = args[i+1]
			}
		}
		d.runs[name] = run
		if d.onRun != nil {
			d.onRun(name)
		}
		if slices.Contains(args, "cat") {
			// --rm, unless the run was interrupted.
			if d.onRun == nil {
				delete(d.containers, name)
			}
			return "git\n", "", nil
		}
	case args[0] == "stop":
		d.stopped = true
	case args[0] == "logs":
		return "", "Jenkins stopped\n", nil
	case args[0] == "cp":
		if err := os.MkdirAll(last, 0o755); err != nil {
			return "", "", err
		}
		for name, content := range d.homeFiles {
			path := filepath.Join(last, name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return "", "", err
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				return "", "", err
			}
		}
		if d.onCopy != nil {
			d.onCopy()
		}
	case args[0] == "rm":
		for _, name := range args[1:] {
			delete(d.containers, name)
		}
	default:
		return "", "unexpected call", fmt.Errorf("unexpected call: %+v", call)
	}
	return "", "", nil
}

func TestBuildSeededImage(t *testing.T) {
	const port = 18099
	tests := []struct {
		name    string
		setup   func(t *testing.T, root string, docker *fakeDocker, cancel context.CancelFunc)
		wantErr string
	}{
		{name: "success", setup: func(_ *testing.T, _ string, d *fakeDocker, _ context.CancelFunc) {
			// Removed with the other leftovers, so its address does not matter.
			d.homeFiles = map[string]string{"logs/jenkins.log": "http://127.0.0.1:18099/"}
		}},
		{name: "killed on stop", wantErr: "did not shut down cleanly", setup: func(_ *testing.T, _ string, d *fakeDocker, _ context.CancelFunc) {
			d.exitCode = 137
		}},
		{name: "baked address", wantErr: "build address", setup: func(_ *testing.T, _ string, d *fakeDocker, _ context.CancelFunc) {
			d.homeFiles = map[string]string{"jobs/a/config.xml": "http://127.0.0.1:18099/"}
		}},
		{name: "sources changed", wantErr: "sources changed", setup: func(t *testing.T, root string, d *fakeDocker, _ context.CancelFunc) {
			d.onCopy = func() {
				if err := os.WriteFile(filepath.Join(root, pluginsRelPath), []byte("git\nmore\n"), 0o644); err != nil {
					t.Error(err)
				}
			}
		}},
		{name: "interrupted creating a helper", wantErr: "context canceled", setup: func(_ *testing.T, _ string, d *fakeDocker, cancel context.CancelFunc) {
			d.onRun = func(string) { cancel() }
		}},
		{name: "interrupted", wantErr: "context canceled", setup: func(_ *testing.T, _ string, d *fakeDocker, cancel context.CancelFunc) {
			d.onCopy = cancel
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := writeTree(t, seededImageTree())
			tag, err := seededImageTag(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			docker := &fakeDocker{images: map[string]string{}}
			tt.setup(t, root, docker, cancel)
			// Like exec.CommandContext, fail every command once ctx is cancelled.
			calls := &fakeRunner{handler: docker.run}
			runner := ctxRunner{calls}

			err = buildSeededImage(ctx, runner, buildOptions{
				port: port, timeout: time.Minute, pollInterval: time.Second,
				repoRoot: root, stdout: io.Discard, stderr: io.Discard,
			})

			if tt.wantErr == "" && err != nil {
				t.Fatalf("build failed: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			wantImages := map[string]string{}
			if tt.wantErr == "" {
				wantImages[tag] = docker.images[tag] // the build token, inherited
			}
			if fmt.Sprint(docker.images) != fmt.Sprint(wantImages) || len(docker.containers)+len(docker.volumes) > 0 {
				t.Fatalf("left images=%v containers=%v volumes=%v, want images=%v only",
					docker.images, docker.containers, docker.volumes, wantImages)
			}
			if tt.wantErr == "" && seededImageRepo+":"+docker.fixtures[tag] != tag {
				t.Errorf("fixture label = %q, want the hash of %s", docker.fixtures[tag], tag)
			}
			for _, call := range calls.calls {
				if filepath.Base(call.name) == "seed" && !strings.Contains(strings.Join(call.args, "|"), "|-ca||") {
					t.Errorf("seed may use JENKINS_CA_CERT: %q", call.args)
				}
			}
		})
	}
}

type ctxRunner struct{ cmdRunner }

func (r ctxRunner) Run(ctx context.Context, dir, name string, args ...string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	stdout, stderr, err := r.cmdRunner.Run(ctx, dir, name, args...)
	return stdout, stderr, errors.Join(err, ctx.Err())
}

func TestBuildSeededImageKeepsExistingTag(t *testing.T) {
	root := writeTree(t, seededImageTree())
	tag, err := seededImageTag(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	docker := &fakeDocker{images: map[string]string{tag: ""}}
	runner := &fakeRunner{handler: docker.run}

	if err := buildSeededImage(context.Background(), runner, buildOptions{repoRoot: root, stdout: io.Discard}); err != nil {
		t.Fatal(err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("calls = %+v, want only the tag lookup", runner.calls)
	}
}

func TestBuildSeededImageRefusesLeftovers(t *testing.T) {
	// The fake reports the object as existing under whatever name is asked for.
	for _, kind := range []string{"inspect", "volume inspect", "image inspect"} {
		t.Run(kind, func(t *testing.T) {
			root := writeTree(t, seededImageTree())
			docker := &fakeDocker{images: map[string]string{}}
			runner := &fakeRunner{handler: func(call recordedCall) (string, string, error) {
				if strings.HasPrefix(strings.Join(call.args, " "), kind+" ") &&
					strings.Contains(call.args[len(call.args)-1], "build-") {
					return "[{}]", "", nil
				}
				return docker.run(call)
			}}

			err := buildSeededImage(context.Background(), runner, buildOptions{
				port: 18099, timeout: time.Minute, pollInterval: time.Millisecond, repoRoot: root, stdout: io.Discard, stderr: io.Discard,
			})

			if err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Fatalf("error = %v, want the leftover refused", err)
			}
			for _, call := range runner.calls {
				if slices.ContainsFunc([]string{"rm", "rmi", "build", "create", "run"}, func(verb string) bool {
					return slices.Contains(call.args, verb)
				}) {
					t.Errorf("ran %q after finding a leftover", call.args)
				}
			}
		})
	}
}

func TestBuildSeededImageRefusesRemoteDaemon(t *testing.T) {
	for name, opts := range map[string]struct{ dockerHost, contextHost string }{
		"DOCKER_HOST":    {dockerHost: "tcp://build.example.com:2375"},
		"active context": {contextHost: "ssh://build.example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			root := writeTree(t, seededImageTree())
			docker := &fakeDocker{images: map[string]string{}, contextHost: opts.contextHost}
			runner := &fakeRunner{handler: docker.run}

			err := buildSeededImage(context.Background(), runner, buildOptions{
				dockerHost: opts.dockerHost, port: 18099, timeout: time.Minute,
				pollInterval: time.Millisecond, repoRoot: root, stdout: io.Discard, stderr: io.Discard,
			})

			if err == nil || !strings.Contains(err.Error(), "local Docker daemon") {
				t.Fatalf("error = %v, want the remote daemon refused", err)
			}
			for _, call := range runner.calls {
				if !slices.Contains(call.args, "inspect") {
					t.Errorf("ran %q against a remote daemon", call.args)
				}
			}
		})
	}
}

func TestBuildSeededImagePublishesLast(t *testing.T) {
	changeSources := func(t *testing.T, root string) {
		if err := os.WriteFile(filepath.Join(root, "dev/docker/plugins.txt"), []byte("git\nmore\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, final := range map[string]bool{"changed while building the base": false, "changed while saving the image": true} {
		t.Run(name, func(t *testing.T) {
			root := writeTree(t, seededImageTree())
			tag, err := seededImageTag(context.Background(), root)
			if err != nil {
				t.Fatal(err)
			}
			docker := &fakeDocker{images: map[string]string{tag: "old"}}
			docker.onBuild = func(dir string) {
				if (dir != "dev/docker") == final {
					changeSources(t, root)
				}
			}
			runner := &fakeRunner{handler: docker.run}

			err = buildSeededImage(context.Background(), runner, buildOptions{
				force: true, port: 18099, timeout: time.Minute, pollInterval: time.Millisecond,
				repoRoot: root, stdout: io.Discard, stderr: io.Discard,
			})

			if err == nil || !strings.Contains(err.Error(), "sources changed") {
				t.Fatalf("error = %v, want the changed sources reported", err)
			}
			if !maps.Equal(docker.images, map[string]string{tag: "old"}) {
				t.Errorf("images = %v, want only the old %s", docker.images, tag)
			}
			createdVolume := slices.ContainsFunc(runner.calls, func(call recordedCall) bool {
				return slices.Contains(call.args, "create")
			})
			if createdVolume != final {
				t.Errorf("created a volume = %t, want %t", createdVolume, final)
			}
		})
	}
}

// compilingRunner runs everything but docker for real.
type compilingRunner struct{ docker *fakeDocker }

func (r compilingRunner) Run(ctx context.Context, dir, name string, args ...string) (string, string, error) {
	if name == "docker" {
		return r.docker.run(recordedCall{dir: dir, name: name, args: args})
	}
	return execRunner{}.Run(ctx, dir, name, args...)
}

func TestBuildSeededImageCancelDuringSeedIsPrompt(t *testing.T) {
	tree := seededImageTree()
	tree["dev/seed/smoke.go"] = `package main

import (
	"os"
	"time"

	_ "example.com/m/src/jenkinshttp"
)

func main() {
	os.WriteFile("seeding", nil, 0o644)
	time.Sleep(time.Minute)
}
`
	root := writeTree(t, tree)
	docker := &fakeDocker{images: map[string]string{}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- buildSeededImage(ctx, compilingRunner{docker}, buildOptions{
			port: 18099, timeout: time.Minute, pollInterval: time.Millisecond,
			repoRoot: root, stdout: io.Discard, stderr: io.Discard,
		})
	}()
	for {
		if _, err := os.Stat(filepath.Join(root, "seeding")); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("build ended before seeding: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}

	cancel()

	select {
	case err := <-done:
		if err == nil {
			t.Error("cancelled build reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("cancelling did not stop the seed")
	}
	if len(docker.containers)+len(docker.volumes)+len(docker.images) > 0 {
		t.Errorf("left images=%v containers=%v volumes=%v", docker.images, docker.containers, docker.volumes)
	}
}
