package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// labelBuildKey carries the token of one build on its volume and base
	// image, and so on the containers run from that image. The seeded image
	// inherits it, so it is separate from the ownership labels.
	labelBuildKey = "jenktui.smoke.build"
	imageHomePath = "/var/jenkins_home"

	stopTimeoutSeconds = "120"

	seededDockerfile = `FROM %s
ENV JAVA_OPTS=-Djenkins.install.runSetupWizard=false
RUN rm -rf ` + imageHomePath + `/.cache
COPY seed.groovy ` + refSeedMountPath + `
COPY --chown=jenkins:jenkins jenkins_home/ ` + imageHomePath + `/
`
)

// homeLeftovers are rebuilt on boot or only describe the build run. The location
// configuration would pin the build container's address.
var homeLeftovers = []string{
	"war", "logs", "caches", ".cache", "copy_reference_file.log",
	"jenkins.model.JenkinsLocationConfiguration.xml",
}

type buildOptions struct {
	port         int // 0 picks a free loopback port
	force        bool
	dockerHost   string // DOCKER_HOST, empty for the active context
	timeout      time.Duration
	pollInterval time.Duration
	repoRoot     string
	stdout       io.Writer
	stderr       io.Writer
}

// buildSeededImage boots a disposable Jenkins from the repository Dockerfile,
// seeds it with the smoke baseline and saves its home into an image tagged by
// seededImageTag. The tag appears only when every step has succeeded.
func buildSeededImage(ctx context.Context, runner cmdRunner, opts buildOptions) (err error) {
	tag, err := seededImageTag(ctx, opts.repoRoot)
	if err != nil {
		return err
	}
	if !opts.force {
		_, stderr, err := runner.Run(ctx, "", "docker", "image", "inspect", tag)
		if err == nil {
			fmt.Fprintf(opts.stdout, "Seeded image %s already exists. Use -force to rebuild it.\n", tag)
			return nil
		}
		if !isDockerNotFound(stderr) {
			return fmt.Errorf("inspecting image %q: %w (%s)", tag, err, strings.TrimSpace(stderr))
		}
	}

	if err := requireLocalDaemon(ctx, runner, opts.dockerHost); err != nil {
		return err
	}

	// Long enough that nothing else carries it, and the id still fits its limit.
	suffix := make([]byte, 13)
	if _, err := rand.Read(suffix); err != nil {
		return err
	}
	id := "build-" + hex.EncodeToString(suffix)
	port := opts.port
	if port == 0 {
		if port, err = freeLoopbackPort(ctx); err != nil {
			return err
		}
	}
	res, err := resolveResources(id, port)
	if err != nil {
		return err
	}
	baseRef := seededImageRepo + "-base:" + id
	tmpRef := seededImageRepo + ":" + id
	if err := refuseExisting(ctx, runner,
		[]string{"inspect", res.Container},
		[]string{"volume", "inspect", res.Volume},
		[]string{"image", "inspect", baseRef},
		[]string{"image", "inspect", tmpRef},
	); err != nil {
		return err
	}

	buildDir, err := os.MkdirTemp("", "jenktui-smoke-build-*")
	if err != nil {
		return err
	}
	defer func() {
		// Cleanup must still run after Ctrl+C has cancelled ctx.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		err = errors.Join(err,
			removeBuildResources(cleanupCtx, runner, id, opts.stdout, tmpRef, baseRef),
			os.RemoveAll(buildDir),
		)
	}()

	// Compiled here, next to the first hash, and run as it is.
	seedBinary := filepath.Join(buildDir, "seed")
	if _, stderr, err := runner.Run(ctx, opts.repoRoot, "go", "build", "-mod=readonly", "-o", seedBinary, "./dev/seed"); err != nil {
		return fmt.Errorf("compiling dev/seed: %w\n%s", err, strings.TrimSpace(stderr))
	}
	checkSources := func() error {
		current, err := seededImageTag(ctx, opts.repoRoot)
		if err == nil && current != tag {
			err = fmt.Errorf("image sources changed during the build (%s is now %s); run the build again", tag, current)
		}
		return err
	}

	fmt.Fprintf(opts.stdout, "Building base image %s from dev/docker (this can take a few minutes)...\n", baseRef)
	if _, stderr, err := runner.Run(ctx, opts.repoRoot, "docker", "build",
		"--label", labelBuildKey+"="+id, "-t", baseRef, "dev/docker"); err != nil {
		return fmt.Errorf("building base image: %w\n%s", err, strings.TrimSpace(stderr))
	}

	if err := checkSources(); err != nil {
		return err
	}

	// Created here so it carries the token. up then reuses it.
	if err := createVolume(ctx, runner, res, "--label", labelBuildKey+"="+id); err != nil {
		return err
	}
	if _, err := runUpOrVerify(ctx, runner, upOptions{
		id:           id,
		port:         port,
		image:        baseRef,
		timeout:      opts.timeout,
		pollInterval: opts.pollInterval,
		disposable:   true,
		repoRoot:     opts.repoRoot,
		seedBinary:   seedBinary,
		stdout:       opts.stdout,
		stderr:       opts.stderr,
	}); err != nil {
		return err
	}

	if err := stopCleanly(ctx, runner, res, opts.stdout); err != nil {
		return err
	}

	home := filepath.Join(buildDir, "jenkins_home")
	fmt.Fprintf(opts.stdout, "Copying the Jenkins home out of %s...\n", res.Container)
	if _, stderr, err := runner.Run(ctx, "", "docker", "cp", res.Container+":"+imageHomePath, home); err != nil {
		return fmt.Errorf("copying the Jenkins home: %w (%s)", err, strings.TrimSpace(stderr))
	}
	if err := prepareSeededHome(home, port); err != nil {
		return err
	}

	noop, err := os.ReadFile(filepath.Join(opts.repoRoot, noopSeedRelPath))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(buildDir, "seed.groovy"), noop, 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(buildDir, "Dockerfile"), fmt.Appendf(nil, seededDockerfile, baseRef), 0o644); err != nil {
		return err
	}

	// The public tag moves last, so it only ever names a finished image.
	fmt.Fprintf(opts.stdout, "Saving seeded image %s...\n", tag)
	if _, stderr, err := runner.Run(ctx, "", "docker", "build",
		"--label", labelFixtureKey+"="+strings.TrimPrefix(tag, seededImageRepo+":"), "-t", tmpRef, buildDir); err != nil {
		return fmt.Errorf("saving seeded image: %w\n%s", err, strings.TrimSpace(stderr))
	}
	if err := checkSources(); err != nil {
		return err
	}
	if _, stderr, err := runner.Run(ctx, "", "docker", "tag", tmpRef, tag); err != nil {
		return fmt.Errorf("tagging seeded image: %w (%s)", err, strings.TrimSpace(stderr))
	}
	fmt.Fprintf(opts.stdout, "Built %s.\n", tag)
	return nil
}

// stopCleanly stops the container and fails unless Jenkins shut itself down, so
// its on-disk state is known to be flushed.
func stopCleanly(ctx context.Context, runner cmdRunner, res smokeResources, out io.Writer) error {
	fmt.Fprintf(out, "Stopping %s...\n", res.Container)
	if _, stderr, err := runner.Run(ctx, "", "docker", "stop", "-t", stopTimeoutSeconds, res.Container); err != nil {
		return fmt.Errorf("stopping container %q: %w (%s)", res.Container, err, strings.TrimSpace(stderr))
	}
	info, _, err := inspectContainer(ctx, runner, res.Container)
	if err != nil {
		return err
	}
	// 143 is the JVM exiting on SIGTERM. docker stop kills with 137 on timeout.
	state := info.State
	if state.Running || state.OOMKilled || (state.ExitCode != 0 && state.ExitCode != 143) {
		return fmt.Errorf("jenkins did not shut down cleanly (running=%t, oomKilled=%t, exit code %d)",
			state.Running, state.OOMKilled, state.ExitCode)
	}
	stdout, stderr, err := runner.Run(ctx, "", "docker", "logs", res.Container)
	if err != nil {
		return fmt.Errorf("reading logs of %q: %w", res.Container, err)
	}
	if !strings.Contains(stdout+stderr, "Jenkins stopped") {
		return errors.New("jenkins did not report a completed shutdown in its log")
	}
	return nil
}

// prepareSeededHome drops leftovers from a copied Jenkins home and refuses one
// that still mentions the build container's published address.
func prepareSeededHome(home string, port int) error {
	for _, name := range homeLeftovers {
		if err := os.RemoveAll(filepath.Join(home, name)); err != nil {
			return err
		}
	}
	addresses := [][]byte{
		fmt.Appendf(nil, "127.0.0.1:%d", port),
		fmt.Appendf(nil, "localhost:%d", port),
	}
	return filepath.WalkDir(home, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, address := range addresses {
			if bytes.Contains(content, address) {
				rel, _ := filepath.Rel(home, path)
				return fmt.Errorf("jenkins home file %s contains the build address %s", rel, address)
			}
		}
		return nil
	})
}

// requireLocalDaemon fails unless Docker is reached through a local socket, as
// the build sends repository files to the daemon and reaches Jenkins on loopback.
func requireLocalDaemon(ctx context.Context, runner cmdRunner, host string) error {
	if host == "" {
		stdout, stderr, err := runner.Run(ctx, "", "docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
		if err != nil {
			return fmt.Errorf("finding the Docker daemon in use: %w (%s)", err, strings.TrimSpace(stderr))
		}
		host = strings.TrimSpace(stdout)
	}
	if strings.HasPrefix(host, "unix://") || strings.HasPrefix(host, "npipe://") {
		return nil
	}
	return fmt.Errorf("build-image needs a local Docker daemon, not %q; unset DOCKER_HOST or run: docker context use default", host)
}

// refuseExisting fails if any of the docker inspect commands finds its object.
func refuseExisting(ctx context.Context, runner cmdRunner, inspects ...[]string) error {
	for _, args := range inspects {
		name := args[len(args)-1]
		_, stderr, err := runner.Run(ctx, "", "docker", args...)
		if err == nil {
			return fmt.Errorf("%q already exists, so this build will not touch it", name)
		}
		if !isDockerNotFound(stderr) {
			return fmt.Errorf("inspecting %q: %w (%s)", name, err, strings.TrimSpace(stderr))
		}
	}
	return nil
}

// removeBuildResources removes the containers and volumes that carry token,
// and those of the images that do.
func removeBuildResources(ctx context.Context, runner cmdRunner, token string, out io.Writer, images ...string) error {
	filter := "label=" + labelBuildKey + "=" + token
	remove := func(list, rm []string) error {
		stdout, stderr, err := runner.Run(ctx, "", "docker", append(list, "--filter", filter)...)
		if err != nil {
			return fmt.Errorf("listing build resources: %w (%s)", err, strings.TrimSpace(stderr))
		}
		names := strings.Fields(stdout)
		if len(names) == 0 {
			return nil
		}
		fmt.Fprintf(out, "Removing %s...\n", strings.Join(names, " "))
		if _, stderr, err := runner.Run(ctx, "", "docker", append(rm, names...)...); err != nil {
			return fmt.Errorf("removing %s: %w (%s)", strings.Join(names, " "), err, strings.TrimSpace(stderr))
		}
		return nil
	}
	// Containers go first, as they hold the volume. -v takes the anonymous
	// volume of an interrupted helper with it.
	errs := []error{
		remove([]string{"ps", "-a", "--format", "{{.Names}}"}, []string{"rm", "-f", "-v"}),
		remove([]string{"volume", "ls", "-q"}, []string{"volume", "rm"}),
	}
	for _, image := range images {
		errs = append(errs, removeBuildImage(ctx, runner, image, token))
	}
	return errors.Join(errs...)
}

func removeBuildImage(ctx context.Context, runner cmdRunner, ref, token string) error {
	stdout, stderr, err := runner.Run(ctx, "", "docker", "image", "inspect",
		"--format", `{{index .Config.Labels "`+labelBuildKey+`"}}`, ref)
	if err != nil {
		if isDockerNotFound(stderr) {
			return nil
		}
		return fmt.Errorf("inspecting image %q: %w (%s)", ref, err, strings.TrimSpace(stderr))
	}
	if strings.TrimSpace(stdout) != token {
		return fmt.Errorf("refusing to remove image %q: it was not built by this run", ref)
	}
	if _, stderr, err := runner.Run(ctx, "", "docker", "rmi", ref); err != nil {
		return fmt.Errorf("removing image %q: %w (%s)", ref, err, strings.TrimSpace(stderr))
	}
	return nil
}

func freeLoopbackPort(ctx context.Context) (int, error) {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("finding a free loopback port: %w", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}
