package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type bootTest struct {
	root, hash, tag string
	docker          *fakeDocker
	runner          *fakeRunner
	// run is what up calls, the runner itself unless a test wraps it.
	run         cmdRunner
	out, errOut bytes.Buffer
}

// newBootTest has a matching seeded image and no base image.
func newBootTest(t *testing.T) *bootTest {
	t.Helper()
	root := writeTree(t, seededImageTree())
	hash, err := seededImageHash(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	b := &bootTest{root: root, hash: hash, tag: seededImageRepo + ":" + hash}
	b.docker = &fakeDocker{images: map[string]string{b.tag: ""}, fixtures: map[string]string{b.tag: hash}}
	b.runner = &fakeRunner{handler: b.docker.run}
	b.run = b.runner
	return b
}

func (b *bootTest) up(ctx context.Context, change ...func(*upOptions)) (combinedProvenance, error) {
	b.runner.calls = nil
	b.out.Reset()
	b.errOut.Reset()
	opts := upOptions{
		id: "boot", port: 18090, timeout: time.Minute, pollInterval: time.Second,
		repoRoot: b.root, seedBinary: "seed", stdout: &b.out, stderr: &b.errOut,
	}
	for _, f := range change {
		f(&opts)
	}
	return runUpOrVerify(ctx, b.run, opts)
}

// commands lists, in order, the calls that change Docker or seed Jenkins.
func (b *bootTest) commands() []string {
	var got []string
	for _, call := range b.runner.calls {
		last := ""
		if len(call.args) > 0 {
			last = call.args[len(call.args)-1]
		}
		switch {
		case call.name == "seed" && slices.Contains(call.args, "-verify-only"):
			got = append(got, "check")
		case call.name == "seed":
			got = append(got, "seed")
		case call.name != "docker":
		case slices.Contains(call.args, "cat"):
			got = append(got, "plugin sync")
		case call.args[0] == "run":
			got = append(got, "run "+last)
		case call.args[0] == "rm":
			got = append(got, "rm")
		case call.args[0] == "volume" && (call.args[1] == "rm" || call.args[1] == "create"):
			got = append(got, "volume "+call.args[1])
		}
	}
	return got
}

func (b *bootTest) assertStartup(t *testing.T, prov combinedProvenance, image, mode, hash, fallback string) {
	t.Helper()
	if prov.Image.Ref != image || prov.StartupMode != mode || prov.FixtureImageHash != hash {
		t.Fatalf("image, mode, hash = %q, %q, %q, want %q, %q, %q",
			prov.Image.Ref, prov.StartupMode, prov.FixtureImageHash, image, mode, hash)
	}
	if (fallback == "") != (prov.FallbackReason == "") || !strings.Contains(prov.FallbackReason, fallback) {
		t.Fatalf("fallback reason = %q, want %q", prov.FallbackReason, fallback)
	}
}

func TestUpBootsFromMatchingSeededImage(t *testing.T) {
	b := newBootTest(t)
	prov, err := b.up(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"volume create", "run sha256:of-" + b.tag, "check"}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, b.tag, startupPreSeeded, b.hash, "")

	prov, err = b.up(context.Background(), func(o *upOptions) { o.verifyOnly = true })
	if err != nil {
		t.Fatalf("verify without the base image: %v", err)
	}
	b.assertStartup(t, prov, b.tag, startupPreSeeded, b.hash, "")

	prov, err = b.up(context.Background())
	if err != nil {
		t.Fatalf("reuse: %v", err)
	}
	if got := b.commands(); !slices.Equal(got, []string{"seed"}) {
		t.Fatalf("reuse commands = %q, want only the seed", got)
	}
	b.assertStartup(t, prov, b.tag, startupPreSeeded, b.hash, "")
}

func TestUpSeedsColdWithoutUsableImage(t *testing.T) {
	tests := []struct {
		name   string
		change func(t *testing.T, b *bootTest)
		reason string
	}{
		{"missing image", func(_ *testing.T, b *bootTest) { delete(b.docker.images, b.tag) }, "there is no image"},
		{"different label", func(_ *testing.T, b *bootTest) { b.docker.fixtures[b.tag] = "0123" }, "does not have fixture label"},
		{"no label", func(_ *testing.T, b *bootTest) { delete(b.docker.fixtures, b.tag) }, "does not have fixture label"},
		{"wrong platform", func(_ *testing.T, b *bootTest) { b.docker.imagePlatform = "linux/arm64" }, "built for linux/arm64"},
		{"no hash", func(t *testing.T, b *bootTest) {
			if err := os.Remove(filepath.Join(b.root, "dev/docker/Dockerfile")); err != nil {
				t.Fatal(err)
			}
			b.hash = ""
		}, "hash cannot be computed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBootTest(t)
			b.docker.images[defaultSmokeImage] = ""
			tt.change(t, b)

			prov, err := b.up(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"volume create", "plugin sync", "run " + defaultSmokeImage, "seed"}
			if got := b.commands(); !slices.Equal(got, want) {
				t.Fatalf("commands = %q, want %q", got, want)
			}
			b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, tt.reason)
			if n := strings.Count(b.out.String(), "Not using a seeded image: "); n != 1 {
				t.Fatalf("reason logged %d times:\n%s", n, b.out.String())
			}
		})
	}
}

func TestUpWithImageOverrideSeedsCold(t *testing.T) {
	for _, override := range []string{defaultSmokeImage, "seeded"} {
		t.Run(override, func(t *testing.T) {
			b := newBootTest(t)
			b.docker.images[defaultSmokeImage] = ""
			image := override
			if override == "seeded" {
				image = b.tag
			}

			prov, err := b.up(context.Background(), func(o *upOptions) { o.image = image })
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"volume create", "plugin sync", "run " + image, "seed"}
			if got := b.commands(); !slices.Equal(got, want) {
				t.Fatalf("commands = %q, want %q", got, want)
			}
			b.assertStartup(t, prov, image, startupColdSeeded, "", "")
		})
	}
}

func TestImageOverrideComesFromFlagOrEnvironment(t *testing.T) {
	tests := []struct {
		name, env string
		args      []string
		wantMatch bool
	}{
		{name: "neither", wantMatch: true},
		{name: "environment", env: defaultSmokeImage},
		{name: "flag", args: []string{"-image", defaultSmokeImage}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("JENKTUI_SMOKE_IMAGE", tt.env)
			docker := &fakeDocker{images: map[string]string{defaultSmokeImage: ""}}
			var out bytes.Buffer
			args := append([]string{"up", "-id", "flags", "-port", "18091"}, tt.args...)

			if code := runCLI(context.Background(), args, &fakeRunner{handler: docker.run}, &out, io.Discard); code != 0 {
				t.Fatalf("exit %d:\n%s", code, out.String())
			}
			if got := strings.Contains(out.String(), "Not using a seeded image"); got != tt.wantMatch {
				t.Fatalf("looked for a seeded image = %t, want %t:\n%s", got, tt.wantMatch, out.String())
			}
		})
	}
}

func TestStartupFactsIgnoreInheritedImageLabel(t *testing.T) {
	// A container made before seeded boots, from a seeded image.
	mode, hash, fallback := startupFacts(map[string]string{labelFixtureKey: "0123"})
	if mode != startupColdSeeded || hash != "" || fallback != "" {
		t.Fatalf("facts = %q, %q, %q, want cold-seeded only", mode, hash, fallback)
	}
}

// failVerify fails the baseline check of the seeded image, after before().
func (b *bootTest) failVerify(before func()) {
	b.docker.onSeed = func(args []string) error {
		if !slices.Contains(args, "-verify-only") {
			return nil
		}
		before()
		return errors.New("baseline is incomplete")
	}
}

func TestUpFallsBackWhenSeededImageFailsVerification(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	b.failVerify(func() {})

	prov, err := b.up(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"volume create", "run sha256:of-" + b.tag, "check",
		"rm", "volume rm",
		"volume create", "plugin sync", "run " + defaultSmokeImage, "seed",
	}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, "failed to start or to pass its check")

	b.docker.onSeed = nil
	prov, err = b.up(context.Background(), func(o *upOptions) { o.verifyOnly = true })
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, "failed to start or to pass its check")
}

func TestUpFallbackWithoutBaseImageLeavesNothing(t *testing.T) {
	b := newBootTest(t)
	b.failVerify(func() {})

	_, err := b.up(context.Background())
	if err == nil || !strings.Contains(err.Error(), "baseline is incomplete") || !strings.Contains(err.Error(), defaultSmokeImage) {
		t.Fatalf("error = %v, want the failed check and the missing base image", err)
	}
	if len(b.docker.containers) != 0 || len(b.docker.volumes) != 0 {
		t.Fatalf("left containers %v, volumes %v", b.docker.containers, b.docker.volumes)
	}
}

func TestUpDoesNotFallBackWhenCancelled(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.failVerify(cancel)

	if _, err := b.up(ctx); err == nil {
		t.Fatal("want the cancelled check to fail")
	}
	want := []string{"volume create", "run sha256:of-" + b.tag, "check"}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	if !strings.Contains(b.errOut.String(), "down -id boot") {
		t.Fatalf("no down hint: %s", b.errOut.String())
	}
}

func TestUpRunsTheImageItChecked(t *testing.T) {
	tests := []struct {
		name  string
		after func(b *bootTest)
	}{
		{"tag moved", func(b *bootTest) {
			b.docker.ids = map[string]string{b.tag: "sha256:newer", "untagged": "sha256:of-" + b.tag}
		}},
		{"tag removed", func(b *bootTest) {
			b.docker.ids = map[string]string{"untagged": "sha256:of-" + b.tag}
			delete(b.docker.images, b.tag)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBootTest(t)
			b.docker.images["untagged"] = ""
			b.docker.fixtures["untagged"] = b.hash
			// The platform lookup is the last step of the check.
			b.runner.handler = func(call recordedCall) (string, string, error) {
				stdout, stderr, err := b.docker.run(call)
				if call.args[0] == "version" {
					tt.after(b)
				}
				return stdout, stderr, err
			}

			prov, err := b.up(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"volume create", "run sha256:of-" + b.tag, "check"}
			if got := b.commands(); !slices.Equal(got, want) {
				t.Fatalf("commands = %q, want %q", got, want)
			}
			for _, call := range b.runner.calls {
				if call.name == "docker" && call.args[0] == "run" && !slices.Contains(call.args, "--pull=never") {
					t.Fatalf("run can pull: %q", call.args)
				}
			}
			b.assertStartup(t, prov, b.tag, startupPreSeeded, b.hash, "")
			if prov.Image.ID != "sha256:of-"+b.tag {
				t.Fatalf("image ID = %q", prov.Image.ID)
			}
		})
	}
}

func TestUpFallsBackWhenContainerRunsAnotherImage(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	b.docker.onRun = func(name string) {
		if run := b.docker.runs[name]; run.image == "sha256:of-"+b.tag {
			run.imageID = "sha256:other"
			b.docker.runs[name] = run
		}
	}

	prov, err := b.up(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"volume create", "run sha256:of-" + b.tag,
		"rm", "volume rm",
		"volume create", "plugin sync", "run " + defaultSmokeImage, "seed",
	}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, "failed to start or to pass its check")
}

func TestUpReusesHomeWithoutContainerUnlessFresh(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	home := smokePrefix + "boot-home"
	// Made before volumes had an attempt label.
	b.docker.containers = map[string]string{}
	b.docker.volumes = map[string]string{home: ""}

	prov, err := b.up(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"plugin sync", "run " + defaultSmokeImage, "seed"}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, "up -fresh")

	prov, err = b.up(context.Background(), func(o *upOptions) { o.fresh = true })
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"rm", "volume rm", "volume create", "run sha256:of-" + b.tag, "check"}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("fresh commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, b.tag, startupPreSeeded, b.hash, "")
}

func TestUpCleansUpAPartlyFailedRun(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	b.runner.handler = func(call recordedCall) (string, string, error) {
		stdout, stderr, err := b.docker.run(call)
		if slices.Contains(call.args, "--pull=never") {
			return "", "port is already allocated", errors.New("exit 125")
		}
		return stdout, stderr, err
	}

	prov, err := b.up(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"volume create", "run sha256:of-" + b.tag,
		"rm", "volume rm",
		"volume create", "plugin sync", "run " + defaultSmokeImage, "seed",
	}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, "failed to start or to pass its check")
}

func TestUpLeavesWhatAnotherUpCreated(t *testing.T) {
	name, home := smokePrefix+"boot", smokePrefix+"boot-home"
	otherContainer := func(b *bootTest) {
		b.docker.containers[name] = ""
		b.docker.runs[name] = fakeRun{image: b.tag, publish: "127.0.0.1:18090:8080", labels: map[string]string{labelAttemptKey: "other"}}
	}
	// before runs ahead of a Docker call of this up and can answer it.
	tests := []struct {
		name   string
		before func(t *testing.T, b *bootTest, call recordedCall) error
		want   []string
	}{
		{
			name: "a second up creates the volume first",
			before: func(t *testing.T, b *bootTest, call recordedCall) error {
				if call.args[0] != "volume" || call.args[1] != "create" || len(b.docker.containers) != 0 {
					return nil
				}
				second := *b
				second.runner = &fakeRunner{handler: b.docker.run}
				second.run = second.runner
				if _, err := second.up(context.Background()); err != nil {
					t.Error(err)
				}
				return nil
			},
			want: []string{"volume create"},
		},
		{
			name: "container appears after the check",
			before: func(_ *testing.T, b *bootTest, call recordedCall) error {
				if call.args[0] == "version" {
					otherContainer(b)
					b.docker.volumes[home] = ""
				}
				return nil
			},
		},
		{
			name: "name conflict",
			before: func(_ *testing.T, b *bootTest, call recordedCall) error {
				if call.args[0] != "run" {
					return nil
				}
				otherContainer(b)
				return errors.New("name is already in use")
			},
			want: []string{"volume create", "run sha256:of-"},
		},
		{
			name: "container replaced before cleanup",
			before: func(_ *testing.T, b *bootTest, _ recordedCall) error {
				b.failVerify(func() { otherContainer(b) })
				return nil
			},
			want: []string{"volume create", "run sha256:of-", "check"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBootTest(t)
			b.docker.images[defaultSmokeImage] = ""
			b.docker.containers, b.docker.volumes = map[string]string{}, map[string]string{}
			b.docker.runs = map[string]fakeRun{}
			b.runner.handler = func(call recordedCall) (string, string, error) {
				if call.name == "docker" {
					if err := tt.before(t, b, call); err != nil {
						return "", err.Error(), err
					}
				}
				return b.docker.run(call)
			}

			if _, err := b.up(context.Background()); err == nil {
				t.Fatal("want the conflict to fail up")
			}
			for i := range tt.want {
				if tt.want[i] == "run sha256:of-" {
					tt.want[i] += b.tag
				}
			}
			if got := b.commands(); !slices.Equal(got, tt.want) {
				t.Fatalf("commands = %q, want %q", got, tt.want)
			}
			if _, ok := b.docker.containers[name]; !ok && tt.name != "a second up creates the volume first" {
				t.Fatal("the other container is gone")
			}
			if _, ok := b.docker.volumes[home]; !ok {
				t.Fatal("the other volume is gone")
			}
		})
	}
}

// hangingCheck never finishes the baseline check of a seeded image.
type hangingCheck struct {
	cmdRunner
	started func(context.Context)
}

func (h hangingCheck) Run(ctx context.Context, dir, name string, args ...string) (string, string, error) {
	stdout, stderr, err := h.cmdRunner.Run(ctx, dir, name, args...)
	if slices.Contains(args, "-verify-only") {
		h.started(ctx)
		<-ctx.Done()
		return "", "", ctx.Err()
	}
	return stdout, stderr, err
}

func TestUpFallsBackWhenSeededStartHangs(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	b.run = hangingCheck{ctxRunner{b.runner}, func(context.Context) {}}

	prov, err := b.up(context.Background(), func(o *upOptions) { o.timeout = 100 * time.Millisecond })
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"volume create", "run sha256:of-" + b.tag, "check", "rm", "volume rm",
		"volume create", "plugin sync", "run " + defaultSmokeImage, "seed",
	}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
	b.assertStartup(t, prov, defaultSmokeImage, startupColdSeeded, b.hash, "did not start and pass its check in time")
}

func TestUpBoundsSeededStartAndStopsWhenCallerDoes(t *testing.T) {
	b := newBootTest(t)
	b.docker.images[defaultSmokeImage] = ""
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b.run = hangingCheck{ctxRunner{b.runner}, func(attempt context.Context) {
		if deadline, ok := attempt.Deadline(); !ok || time.Until(deadline) > seededStartLimit {
			t.Errorf("seeded start deadline = %v, %t, want within %s", deadline, ok, seededStartLimit)
		}
		cancel()
	}}

	_, err := b.up(ctx, func(o *upOptions) { o.timeout = 5 * time.Minute })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want cancelled", err)
	}
	want := []string{"volume create", "run sha256:of-" + b.tag, "check"}
	if got := b.commands(); !slices.Equal(got, want) {
		t.Fatalf("commands = %q, want %q", got, want)
	}
}

func TestUpCompilesSeedForSeededStart(t *testing.T) {
	b := newBootTest(t)
	if _, err := b.up(context.Background(), func(o *upOptions) { o.seedBinary = "" }); err != nil {
		t.Fatal(err)
	}
	var built string
	for _, call := range b.runner.calls {
		switch {
		case call.name == "go" && slices.Contains(call.args, "build"):
			built = call.args[slices.Index(call.args, "-o")+1]
		case slices.Contains(call.args, "-verify-only"):
			if call.name != built {
				t.Fatalf("checked with %q, want the compiled %q", call.name, built)
			}
			return
		}
	}
	t.Fatal("no baseline check ran")
}

func TestExecRunnerStopsWaitingForAnOrphan(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	// The kill reaches the shell only, and the sleep keeps its output open.
	if _, _, err := (execRunner{}).Run(ctx, "", "sh", "-c", "sleep 8 & wait"); err == nil {
		t.Fatal("want an error from the killed shell")
	}
	if took := time.Since(start); took > 6*time.Second {
		t.Fatalf("returned after %s", took)
	}
}

// What Docker prints stays on the console. The reason is kept in the container
// label and provenance, and stdout is the suite log.
func TestUpKeepsToolOutputOutOfTheFallbackReason(t *testing.T) {
	const sentinel = "made-up-sentinel-4711"
	for _, failing := range []string{"image inspect", "version", "run"} {
		t.Run(failing, func(t *testing.T) {
			b := newBootTest(t)
			b.docker.images[defaultSmokeImage] = ""
			failed := false
			b.runner.handler = func(c recordedCall) (string, string, error) {
				if !failed && c.name == "docker" && strings.HasPrefix(strings.Join(c.args, " "), failing) {
					failed = true
					return "", sentinel, errors.New("exit " + sentinel)
				}
				return b.docker.run(c)
			}

			prov, err := b.up(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if !failed || prov.FallbackReason == "" {
				t.Fatalf("failed = %t, fallback reason = %q", failed, prov.FallbackReason)
			}
			// The reason reaches the container label through the run arguments.
			for where, text := range map[string]string{
				"provenance": fmt.Sprintf("%+v", prov), "stdout": b.out.String(), "docker arguments": fmt.Sprint(b.runner.calls),
			} {
				if strings.Contains(text, sentinel) {
					t.Errorf("%s holds tool output:\n%s", where, text)
				}
			}
			if !strings.Contains(b.errOut.String(), sentinel) {
				t.Errorf("console lost the detail:\n%s", b.errOut.String())
			}
		})
	}
}
