package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultSmokeID    = "default"
	defaultSmokePort  = 18080
	defaultSmokeImage = "docker-jenkins-lts:latest"

	smokePrefix     = "jenktui-smoke-"
	labelManagedKey = "jenktui.managed"
	labelManagedVal = "true"
	labelPurposeKey = "jenktui.purpose"
	labelPurposeVal = "smoke"
	labelSmokeIDKey = "jenktui.smoke.id"
	labelProjectKey = "jenktui.smoke.project"
	// labelFixtureKey holds the hash a seeded image was built from.
	labelFixtureKey  = "jenktui.smoke.fixture"
	noopSeedRelPath  = "dev/docker/smoke-noop-seed.groovy"
	pluginsRelPath   = "dev/docker/plugins.txt"
	refPluginsPath   = "/usr/share/jenkins/ref/plugins.txt"
	refSeedMountPath = "/usr/share/jenkins/ref/init.groovy.d/seed.groovy"

	// seededStartLimit bounds the start of a seeded image, so that a Jenkins
	// that hangs leaves time for the cold start.
	seededStartLimit = 2 * time.Minute
)

var (
	validIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

	// Developer-owned resources and ports that smoke tooling must never touch.
	protectedResources = map[string]bool{
		"jenkins-lts":       true,
		"jenkins-2479":      true,
		"jenkins-tls":       true,
		"jenkins_lts_home":  true,
		"jenkins_2479_home": true,
	}
	protectedPorts = map[int]bool{
		8080: true,
		8081: true,
		8443: true,
	}
)

type cmdRunner interface {
	Run(ctx context.Context, dir string, name string, args ...string) (stdout, stderr string, err error)
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, dir string, name string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	// A killed command can leave a child that holds the output open.
	cmd.WaitDelay = 3 * time.Second
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

type smokeResources struct {
	ID        string
	Project   string
	Container string
	Volume    string
	Port      int
	URL       string
	Attempt   string // random per up, labels what it creates
}

func resolveResources(id string, port int) (smokeResources, error) {
	if !validIDPattern.MatchString(id) {
		return smokeResources{}, fmt.Errorf("invalid -id %q: must match %s", id, validIDPattern.String())
	}
	if port < 1024 || port > 65535 {
		return smokeResources{}, fmt.Errorf("invalid -port %d: must be between 1024 and 65535", port)
	}
	if protectedPorts[port] {
		return smokeResources{}, fmt.Errorf("refusing protected developer port %d (use a disposable port such as %d)", port, defaultSmokePort)
	}

	project := smokePrefix + id
	container := project
	volume := project + "-home"
	if err := assertOwnedName(container); err != nil {
		return smokeResources{}, err
	}
	if err := assertOwnedName(volume); err != nil {
		return smokeResources{}, err
	}

	return smokeResources{
		ID:        id,
		Project:   project,
		Container: container,
		Volume:    volume,
		Port:      port,
		URL:       fmt.Sprintf("http://127.0.0.1:%d", port),
	}, nil
}

func assertOwnedName(name string) error {
	if protectedResources[name] {
		return fmt.Errorf("refusing to touch protected developer resource %q", name)
	}
	if !strings.HasPrefix(name, smokePrefix) {
		return fmt.Errorf("refusing non-smoke resource %q (must start with %q)", name, smokePrefix)
	}
	return nil
}

type dockerImageIdentity struct {
	Ref         string   `json:"ref"`
	ID          string   `json:"id"`
	RepoTags    []string `json:"repo_tags,omitempty"`
	RepoDigests []string `json:"repo_digests,omitempty"`
	Created     string   `json:"created,omitempty"`
}

type seedProvenance struct {
	PreparedAt      string               `json:"prepared_at"`
	JenkinsURL      string               `json:"jenkins_url"`
	JenkinsVersion  string               `json:"jenkins_version"`
	Plugins         []seedPluginInfo     `json:"plugins"`
	FixtureRevision seedFixtureRevision  `json:"fixture_revision"`
	Folders         []string             `json:"folders"`
	MobileApp       seedMobileAppState   `json:"mobile_app"`
	SmokeTests      seedSmokeTestsStatus `json:"smoke_tests"`
}

type seedPluginInfo struct {
	ShortName string `json:"short_name"`
	Version   string `json:"version"`
	Active    bool   `json:"active"`
	Enabled   bool   `json:"enabled"`
}

type seedFixtureRevision struct {
	Digest    string `json:"digest"`
	GitCommit string `json:"git_commit,omitempty"`
	GitDirty  bool   `json:"git_dirty,omitempty"`
}

type seedMobileAppState struct {
	Path           string   `json:"path"`
	BuildNumber    int64    `json:"build_number"`
	Result         string   `json:"result"`
	Stages         []string `json:"stages"`
	TriggeredByRun bool     `json:"triggered_by_run"`
}

type seedSmokeTestsStatus struct {
	Path       string `json:"path"`
	Buildable  bool   `json:"buildable"`
	BuildCount int    `json:"build_count"`
}

type combinedProvenance struct {
	PreparedAt      string               `json:"prepared_at"`
	InstanceID      string               `json:"instance_id"`
	Project         string               `json:"project"`
	ContainerName   string               `json:"container_name"`
	VolumeName      string               `json:"volume_name"`
	ReusedContainer bool                 `json:"reused_container"`
	JenkinsURL      string               `json:"jenkins_url"`
	JenkinsVersion  string               `json:"jenkins_version"`
	Image           dockerImageIdentity  `json:"image"`
	Plugins         []seedPluginInfo     `json:"plugins"`
	FixtureRevision seedFixtureRevision  `json:"fixture_revision"`
	Folders         []string             `json:"folders"`
	MobileApp       seedMobileAppState   `json:"mobile_app"`
	SmokeTests      seedSmokeTestsStatus `json:"smoke_tests"`
	// How the container was started. A later up or verify reports the same.
	StartupMode      string `json:"startup_mode"`
	FixtureImageHash string `json:"fixture_image_hash,omitempty"`
	FallbackReason   string `json:"fallback_reason,omitempty"`
}

type upOptions struct {
	id            string
	port          int
	image         string
	timeout       time.Duration
	pollInterval  time.Duration
	fresh         bool
	verifyOnly    bool
	disposable    bool // the caller removes the resources, so print no hint
	provenanceOut string
	jsonOut       bool
	repoRoot      string
	seedBinary    string // compiled dev/seed, empty to go run it
	stdout        io.Writer
	stderr        io.Writer
}

func main() {
	os.Exit(runCLI(context.Background(), os.Args[1:], execRunner{}, os.Stdout, os.Stderr))
}

func runCLI(ctx context.Context, args []string, runner cmdRunner, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stdout)
		return 0
	}

	sub := args[0]
	subArgs := args[1:]

	switch sub {
	case "tag":
		if len(subArgs) > 0 {
			fmt.Fprintf(stderr, "unexpected arguments: %v\n", subArgs)
			return 2
		}
		repoRoot, err := findRepoRoot()
		if err != nil {
			fmt.Fprintf(stderr, "Failed to locate repository root: %v\n", err)
			return 1
		}
		tag, err := seededImageTag(ctx, repoRoot)
		if err != nil {
			fmt.Fprintf(stderr, "smoke tag failed: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, tag)
		return 0

	case "build-image":
		fs := flag.NewFlagSet(sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		portFlag := fs.Int("port", 0, "Loopback host port for the build container (0 picks a free one)")
		forceFlag := fs.Bool("force", false, "Rebuild even if the seeded image tag already exists")
		timeoutFlag := fs.Duration("timeout", 10*time.Minute, "Bounded timeout for Jenkins readiness and seeding")
		pollFlag := fs.Duration("poll-interval", 2*time.Second, "Poll interval for readiness and build completion")
		if err := fs.Parse(subArgs); err != nil {
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "unexpected arguments: %v\n", fs.Args())
			return 2
		}
		repoRoot, err := findRepoRoot()
		if err != nil {
			fmt.Fprintf(stderr, "Failed to locate repository root: %v\n", err)
			return 1
		}
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := buildSeededImage(ctx, runner, buildOptions{
			port:         *portFlag,
			force:        *forceFlag,
			dockerHost:   os.Getenv("DOCKER_HOST"),
			timeout:      *timeoutFlag,
			pollInterval: *pollFlag,
			repoRoot:     repoRoot,
			stdout:       stdout,
			stderr:       stderr,
		}); err != nil {
			fmt.Fprintf(stderr, "smoke build-image failed: %v\n", err)
			return 1
		}
		return 0

	case "up", "verify":
		fs := flag.NewFlagSet(sub, flag.ContinueOnError)
		fs.SetOutput(stderr)
		idFlag := fs.String("id", envOr("JENKTUI_SMOKE_ID", defaultSmokeID), "Disposable smoke instance ID (creates jenktui-smoke-<id>)")
		portFlag := fs.Int("port", envOrInt("JENKTUI_SMOKE_PORT", defaultSmokePort), "Loopback host port to bind 127.0.0.1:<port>:8080")
		imageFlag := fs.String("image", envOr("JENKTUI_SMOKE_IMAGE", ""), "Local Jenkins LTS image to start and seed (default: the matching seeded image, else "+defaultSmokeImage+")")
		timeoutFlag := fs.Duration("timeout", 5*time.Minute, "Bounded timeout for authenticated readiness and fixture verification")
		pollFlag := fs.Duration("poll-interval", 2*time.Second, "Poll interval for readiness and build verification")
		freshFlag := fs.Bool("fresh", false, "Remove owned disposable smoke container and volume first (up only)")
		provOutFlag := fs.String("provenance-out", "", "Optional path to write combined provenance JSON")
		jsonFlag := fs.Bool("json", false, "Print combined provenance JSON to stdout")
		if err := fs.Parse(subArgs); err != nil {
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "unexpected arguments: %v\n", fs.Args())
			return 2
		}
		if sub == "verify" && *freshFlag {
			fmt.Fprintln(stderr, "-fresh cannot be used with verify")
			return 2
		}

		repoRoot, err := findRepoRoot()
		if err != nil {
			fmt.Fprintf(stderr, "Failed to locate repository root: %v\n", err)
			return 1
		}

		prov, err := runUpOrVerify(ctx, runner, upOptions{
			id:            *idFlag,
			port:          *portFlag,
			image:         *imageFlag,
			timeout:       *timeoutFlag,
			pollInterval:  *pollFlag,
			fresh:         *freshFlag,
			verifyOnly:    sub == "verify",
			provenanceOut: *provOutFlag,
			jsonOut:       *jsonFlag,
			repoRoot:      repoRoot,
			stdout:        stdout,
			stderr:        stderr,
		})
		if err != nil {
			fmt.Fprintf(stderr, "smoke %s failed: %v\n", sub, err)
			return 1
		}

		if *jsonFlag {
			data, _ := json.MarshalIndent(prov, "", "  ")
			fmt.Fprintln(stdout, string(data))
		} else {
			printProvenanceSummary(stdout, prov)
		}
		return 0

	case "down":
		fs := flag.NewFlagSet("down", flag.ContinueOnError)
		fs.SetOutput(stderr)
		idFlag := fs.String("id", envOr("JENKTUI_SMOKE_ID", defaultSmokeID), "Disposable smoke instance ID to tear down")
		if err := fs.Parse(subArgs); err != nil {
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "unexpected arguments: %v\n", fs.Args())
			return 2
		}
		res, err := resolveResources(*idFlag, defaultSmokePort)
		if err != nil {
			fmt.Fprintf(stderr, "smoke down failed: %v\n", err)
			return 2
		}
		if err := teardownOwnedResources(ctx, runner, res, stdout); err != nil {
			fmt.Fprintf(stderr, "smoke down failed: %v\n", err)
			return 1
		}
		return 0

	case "status":
		fs := flag.NewFlagSet("status", flag.ContinueOnError)
		fs.SetOutput(stderr)
		idFlag := fs.String("id", envOr("JENKTUI_SMOKE_ID", defaultSmokeID), "Disposable smoke instance ID to inspect")
		if err := fs.Parse(subArgs); err != nil {
			return 2
		}
		if fs.NArg() > 0 {
			fmt.Fprintf(stderr, "unexpected arguments: %v\n", fs.Args())
			return 2
		}
		res, err := resolveResources(*idFlag, defaultSmokePort)
		if err != nil {
			fmt.Fprintf(stderr, "smoke status failed: %v\n", err)
			return 2
		}
		if err := printStatus(ctx, runner, res, stdout); err != nil {
			fmt.Fprintf(stderr, "smoke status failed: %v\n", err)
			return 1
		}
		return 0

	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", sub)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: go run ./dev/smoke <command> [flags]

Manage a disposable local Jenkins LTS instance for smoke testing using the
existing docker-jenkins-lts image and dev/seed smoke fixtures.

Protected developer resources (jenkins-lts, jenkins-2479, jenkins-tls,
jenkins_lts_home, jenkins_2479_home, ports 8080/8081/8443) are never touched.

Commands:
  up      Start (or reuse) an owned disposable Jenkins LTS instance and prepare smoke fixtures
  verify  Verify readiness and fixture state on an existing owned smoke instance
  down    Stop and remove only the owned disposable smoke container and volume
  status  Show status of the owned disposable smoke container and volume
  tag     Print the seeded image tag for the current sources (needs no Docker)
  build-image
          Build the local seeded image with that tag
`)
}

func runUpOrVerify(ctx context.Context, runner cmdRunner, opts upOptions) (combinedProvenance, error) {
	if opts.timeout <= 0 {
		return combinedProvenance{}, errors.New("-timeout must be positive")
	}
	if opts.pollInterval <= 0 {
		return combinedProvenance{}, errors.New("-poll-interval must be positive")
	}

	res, err := resolveResources(opts.id, opts.port)
	if err != nil {
		return combinedProvenance{}, err
	}

	logOut := opts.stdout
	if opts.jsonOut {
		logOut = opts.stderr
	}

	if opts.image != "" {
		if _, err := inspectLocalImage(ctx, runner, opts.image); err != nil {
			return combinedProvenance{}, err
		}
	}

	plan := startPlan{image: opts.image}
	if !opts.verifyOnly {
		if opts.fresh {
			if err := teardownOwnedResources(ctx, runner, res, logOut); err != nil {
				return combinedProvenance{}, err
			}
		}
		_, exists, err := inspectContainer(ctx, runner, res.Container)
		if err != nil {
			return combinedProvenance{}, err
		}
		// Set after -fresh, which also removes what earlier runs created.
		res.Attempt = rand.Text()
		if opts.image == "" && !exists {
			plan, err = planNewContainer(ctx, runner, res, opts.repoRoot, logOut, opts.stderr)
			if err != nil {
				return combinedProvenance{}, err
			}
		}
	}

	attemptCtx, cancel := ctx, context.CancelFunc(func() {})
	if plan.preSeeded {
		if opts.seedBinary == "" {
			// go run does not pass a kill on to the seed, so the deadline needs
			// the seed compiled.
			dir, err := os.MkdirTemp("", "jenktui-smoke-seed-*")
			if err != nil {
				return combinedProvenance{}, err
			}
			defer os.RemoveAll(dir)
			opts.seedBinary = filepath.Join(dir, "seed")
			if _, stderr, err := runner.Run(ctx, opts.repoRoot,
				"go", "build", "-mod=readonly", "-o", opts.seedBinary, "./dev/seed"); err != nil {
				fmt.Fprint(opts.stderr, stderr)
				return combinedProvenance{}, fmt.Errorf("compiling dev/seed: %w", err)
			}
		}
		attemptCtx, cancel = context.WithTimeout(ctx, min(seededStartLimit, opts.timeout))
	}
	combined, createdOrStarted, err := startAndCheck(attemptCtx, runner, opts, res, plan, logOut)
	timedOut := errors.Is(attemptCtx.Err(), context.DeadlineExceeded)
	cancel()
	// A matching image that does not work gets one cold start on new resources.
	// A start that timed out may have created something without reporting it.
	if err != nil && plan.preSeeded && (createdOrStarted || timedOut) && ctx.Err() == nil {
		fmt.Fprintln(opts.stderr, err)
		failed := "failed to start or to pass its check"
		if timedOut {
			failed = "did not start and pass its check in time"
		}
		plan = coldStart(plan.hash, "image %s %s", plan.image, failed)
		plan.announceCold(logOut)
		if removeErr := teardownOwnedResources(ctx, runner, res, logOut); removeErr != nil {
			err = errors.Join(err, removeErr)
		} else if _, baseErr := inspectLocalImage(ctx, runner, plan.image); baseErr != nil {
			return combinedProvenance{}, errors.Join(err, baseErr)
		} else {
			combined, createdOrStarted, err = startAndCheck(ctx, runner, opts, res, plan, logOut)
		}
	}
	if err == nil && opts.provenanceOut != "" {
		if err = writeJSONFile(opts.provenanceOut, combined); err != nil {
			err = fmt.Errorf("writing provenance to %s: %w", opts.provenanceOut, err)
		}
	}
	if err != nil {
		if createdOrStarted && !opts.disposable {
			printFailedUpHint(opts.stderr, res.ID)
		}
		return combinedProvenance{}, err
	}
	return combined, nil
}

// startAndCheck brings the container up (or, for verify, finds it), runs the
// seed or its baseline check and describes the result. It also reports whether
// it created or started anything.
func startAndCheck(
	ctx context.Context,
	runner cmdRunner,
	opts upOptions,
	res smokeResources,
	plan startPlan,
	logOut io.Writer,
) (combinedProvenance, bool, error) {
	reused := false
	createdOrStarted := false
	fail := func(err error) (combinedProvenance, bool, error) {
		return combinedProvenance{}, createdOrStarted, err
	}
	if !opts.verifyOnly {
		var err error
		reused, createdOrStarted, err = ensureOwnedContainer(ctx, runner, res, plan, opts.repoRoot, logOut)
		if err != nil {
			return fail(err)
		}
	}
	info, exists, err := inspectContainer(ctx, runner, res.Container)
	if err != nil {
		return fail(err)
	}
	if !exists {
		return fail(fmt.Errorf("owned smoke container %q does not exist", res.Container))
	}
	if opts.verifyOnly {
		if err := verifyOwnershipLabels("container", res.Container, res.ID, info.Config.Labels); err != nil {
			return fail(err)
		}
		if err := verifyBoundPort(res, info); err != nil {
			return fail(err)
		}
		if !info.State.Running {
			return fail(fmt.Errorf("owned smoke container %q is not running (status=%s)", res.Container, info.State.Status))
		}
		reused = true
	}
	// The image the container really runs, which may not be the one asked for.
	imageInfo, err := inspectLocalImage(ctx, runner, info.Image)
	if err != nil {
		return fail(err)
	}
	imageInfo.Ref = containerImageRef(info)
	if plan.imageID != "" && info.Image != plan.imageID {
		return fail(fmt.Errorf("container %q runs image %s, not the checked %s", res.Container, info.Image, plan.imageID))
	}

	seedProvPath, cleanupProv, err := tempProvenancePath()
	if err != nil {
		return fail(err)
	}
	defer cleanupProv()

	seedName, seedArgs := "go", []string{"run", "./dev/seed"}
	if opts.seedBinary != "" {
		seedName, seedArgs = opts.seedBinary, nil
	}
	seedArgs = append(seedArgs,
		"-url", res.URL,
		"-user", "admin",
		"-pass", "admin",
		"-timeout", opts.timeout.String(),
		"-poll-interval", opts.pollInterval.String(),
		"-provenance-out", seedProvPath,
	)
	if opts.verifyOnly || plan.preSeeded {
		seedArgs = append(seedArgs, "-verify-only")
	}
	if opts.disposable {
		// The image must not depend on the developer's JENKINS_CA_CERT.
		seedArgs = append(seedArgs, "-ca", "")
	}
	seedArgs = append(seedArgs, "smoke")

	fmt.Fprintf(logOut, "Running dev/seed smoke against %s...\n", res.URL)
	seedStdout, seedStderr, err := runner.Run(ctx, opts.repoRoot, seedName, seedArgs...)
	if seedStdout != "" {
		fmt.Fprint(logOut, seedStdout)
	}
	if seedStderr != "" {
		fmt.Fprint(opts.stderr, seedStderr)
	}
	if err != nil {
		return fail(fmt.Errorf("dev/seed smoke failed: %w", err))
	}

	rawSeedProv, err := os.ReadFile(seedProvPath)
	if err != nil {
		return fail(fmt.Errorf("reading dev/seed provenance: %w", err))
	}
	var seedProv seedProvenance
	if err := json.Unmarshal(rawSeedProv, &seedProv); err != nil {
		return fail(fmt.Errorf("parsing dev/seed provenance: %w", err))
	}

	combined := combinedProvenance{
		PreparedAt:      seedProv.PreparedAt,
		InstanceID:      res.ID,
		Project:         res.Project,
		ContainerName:   res.Container,
		VolumeName:      res.Volume,
		ReusedContainer: reused,
		JenkinsURL:      res.URL,
		JenkinsVersion:  seedProv.JenkinsVersion,
		Image:           imageInfo,
		Plugins:         seedProv.Plugins,
		FixtureRevision: seedProv.FixtureRevision,
		Folders:         seedProv.Folders,
		MobileApp:       seedProv.MobileApp,
		SmokeTests:      seedProv.SmokeTests,
	}
	combined.StartupMode, combined.FixtureImageHash, combined.FallbackReason = startupFacts(info.Config.Labels)

	return combined, createdOrStarted, nil
}

func printFailedUpHint(w io.Writer, id string) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, "Disposable smoke resources for id %q were kept for inspection; tear them down with:\n  go run ./dev/smoke down -id %s\n", id, id)
}

func inspectLocalImage(ctx context.Context, runner cmdRunner, imageRef string) (dockerImageIdentity, error) {
	stdout, stderr, err := runner.Run(ctx, "", "docker", "image", "inspect", imageRef)
	if err != nil {
		return dockerImageIdentity{}, fmt.Errorf(
			"local Jenkins LTS image %q not found (%s); build the existing local image first with: docker build -t %s -f dev/docker/Dockerfile dev/docker",
			imageRef,
			strings.TrimSpace(stderr),
			imageRef,
		)
	}

	var inspected []struct {
		ID          string   `json:"Id"`
		RepoTags    []string `json:"RepoTags"`
		RepoDigests []string `json:"RepoDigests"`
		Created     string   `json:"Created"`
	}
	if err := json.Unmarshal([]byte(stdout), &inspected); err != nil || len(inspected) == 0 {
		return dockerImageIdentity{}, fmt.Errorf("parsing docker image inspect for %q: %w", imageRef, err)
	}
	return dockerImageIdentity{
		Ref:         imageRef,
		ID:          inspected[0].ID,
		RepoTags:    inspected[0].RepoTags,
		RepoDigests: inspected[0].RepoDigests,
		Created:     inspected[0].Created,
	}, nil
}

type portBinding struct {
	HostIP   string `json:"HostIp"`
	HostPort string `json:"HostPort"`
}

type containerInspect struct {
	Name   string `json:"Name"`
	Image  string `json:"Image"` // the image ID
	Config struct {
		Image  string            `json:"Image"`
		Labels map[string]string `json:"Labels"`
	} `json:"Config"`
	HostConfig struct {
		PortBindings map[string][]portBinding `json:"PortBindings"`
	} `json:"HostConfig"`
	State struct {
		Running   bool   `json:"Running"`
		Status    string `json:"Status"`
		ExitCode  int    `json:"ExitCode"`
		OOMKilled bool   `json:"OOMKilled"`
	} `json:"State"`
	NetworkSettings struct {
		Ports map[string][]portBinding `json:"Ports"`
	} `json:"NetworkSettings"`
}

func inspectContainer(ctx context.Context, runner cmdRunner, name string) (containerInspect, bool, error) {
	if err := assertOwnedName(name); err != nil {
		return containerInspect{}, false, err
	}
	stdout, stderr, err := runner.Run(ctx, "", "docker", "inspect", "--type", "container", name)
	if err != nil {
		if isDockerNotFound(stderr) {
			return containerInspect{}, false, nil
		}
		return containerInspect{}, false, fmt.Errorf("inspecting container %q: %w (%s)", name, err, strings.TrimSpace(stderr))
	}
	var items []containerInspect
	if err := json.Unmarshal([]byte(stdout), &items); err != nil || len(items) == 0 {
		return containerInspect{}, false, fmt.Errorf("parsing container inspect for %q: %w", name, err)
	}
	return items[0], true, nil
}

type volumeInspect struct {
	Name   string            `json:"Name"`
	Labels map[string]string `json:"Labels"`
}

func inspectVolume(ctx context.Context, runner cmdRunner, name string) (volumeInspect, bool, error) {
	if err := assertOwnedName(name); err != nil {
		return volumeInspect{}, false, err
	}
	stdout, stderr, err := runner.Run(ctx, "", "docker", "volume", "inspect", name)
	if err != nil {
		if isDockerNotFound(stderr) {
			return volumeInspect{}, false, nil
		}
		return volumeInspect{}, false, fmt.Errorf("inspecting volume %q: %w (%s)", name, err, strings.TrimSpace(stderr))
	}
	var items []volumeInspect
	if err := json.Unmarshal([]byte(stdout), &items); err != nil || len(items) == 0 {
		return volumeInspect{}, false, fmt.Errorf("parsing volume inspect for %q: %w", name, err)
	}
	return items[0], true, nil
}

func verifyOwnershipLabels(kind, name, id string, labels map[string]string) error {
	if labels[labelManagedKey] != labelManagedVal || labels[labelPurposeKey] != labelPurposeVal {
		return fmt.Errorf("refusing to modify %s %q: missing required smoke ownership labels (%s=%s, %s=%s)",
			kind, name, labelManagedKey, labelManagedVal, labelPurposeKey, labelPurposeVal)
	}
	if labels[labelSmokeIDKey] != id {
		return fmt.Errorf("refusing to modify %s %q: label %s=%q does not match expected id %q",
			kind, name, labelSmokeIDKey, labels[labelSmokeIDKey], id)
	}
	return nil
}

// ensureOwnedContainer ensures the owned disposable container is running.
// It returns (reused, createdOrStarted, err), where createdOrStarted is true
// whenever this invocation created a volume/container or started a stopped
// container, so callers can print a teardown hint if a later step fails.
func ensureOwnedContainer(
	ctx context.Context,
	runner cmdRunner,
	res smokeResources,
	plan startPlan,
	repoRoot string,
	out io.Writer,
) (bool, bool, error) {
	info, exists, err := inspectContainer(ctx, runner, res.Container)
	if err != nil {
		return false, false, err
	}
	if exists {
		// planStart and coldStart are only used when there was no container.
		if plan.preSeeded || plan.fallback != "" {
			return false, false, createdByAnotherUp("container", res.Container)
		}
		if err := verifyOwnershipLabels("container", res.Container, res.ID, info.Config.Labels); err != nil {
			return false, false, err
		}
		if err := verifyBoundPort(res, info); err != nil {
			return false, false, err
		}
		if !info.State.Running {
			fmt.Fprintf(out, "Starting existing owned smoke container %s...\n", res.Container)
			if _, stderr, err := runner.Run(ctx, "", "docker", "start", res.Container); err != nil {
				return false, false, fmt.Errorf("starting container %q: %w (%s)", res.Container, err, strings.TrimSpace(stderr))
			}
			return true, true, nil
		}
		fmt.Fprintf(out, "Reusing running owned smoke container %s (%s).\n", res.Container, res.URL)
		return true, false, nil
	}

	// Ensure owned disposable volume exists and has ownership labels.
	createdOrStarted := false
	volInfo, volExists, err := inspectVolume(ctx, runner, res.Volume)
	if err != nil {
		return false, false, err
	}
	if volExists {
		if err := verifyOwnershipLabels("volume", res.Volume, res.ID, volInfo.Labels); err != nil {
			return false, false, err
		}
		if plan.preSeeded {
			return false, false, createdByAnotherUp("volume", res.Volume)
		}
	} else {
		fmt.Fprintf(out, "Creating disposable smoke volume %s...\n", res.Volume)
		if err := createVolume(ctx, runner, res); err != nil {
			return false, false, err
		}
		// Creating a volume that exists succeeds, so read back whose it is.
		if plan.preSeeded {
			made, _, err := inspectVolume(ctx, runner, res.Volume)
			if err != nil {
				return false, false, err
			}
			if made.Labels[labelAttemptKey] != res.Attempt {
				return false, false, createdByAnotherUp("volume", res.Volume)
			}
		}
		createdOrStarted = true
	}

	noopSeedPath := filepath.Join(repoRoot, noopSeedRelPath)
	if _, err := os.Stat(noopSeedPath); err != nil {
		return false, createdOrStarted, fmt.Errorf("missing smoke no-op seed override %s: %w", noopSeedPath, err)
	}

	if !plan.preSeeded {
		if err := syncPluginsIfNeeded(ctx, runner, res, plan.image, repoRoot, out); err != nil {
			return false, createdOrStarted, err
		}
	}

	fmt.Fprintf(out, "Starting disposable smoke Jenkins container %s on %s using %s...\n", res.Container, res.URL, plan.image)
	args := []string{
		"run", "-d",
		"--name", res.Container,
		"--label", fmt.Sprintf("%s=%s", labelManagedKey, labelManagedVal),
		"--label", fmt.Sprintf("%s=%s", labelPurposeKey, labelPurposeVal),
		"--label", fmt.Sprintf("%s=%s", labelSmokeIDKey, res.ID),
		"--label", fmt.Sprintf("%s=%s", labelProjectKey, res.Project),
		// Set explicitly so none are inherited from the image.
		"--label", labelStartupKey + "=" + plan.mode(),
		"--label", labelFixtureKey + "=" + plan.hash,
		"--label", labelFallbackKey + "=" + plan.fallback,
		"--label", labelImageKey + "=" + plan.image,
		"--label", labelAttemptKey + "=" + res.Attempt,
		"-p", fmt.Sprintf("127.0.0.1:%d:8080", res.Port),
		"-v", fmt.Sprintf("%s:/var/jenkins_home", res.Volume),
		"-v", fmt.Sprintf("%s:%s:ro", noopSeedPath, refSeedMountPath),
		"-e", "JAVA_OPTS=-Djenkins.install.runSetupWizard=false",
		"-e", "JENKINS_ADMIN_ID=admin",
		"-e", "JENKINS_ADMIN_PASSWORD=admin",
	}
	// The tag of a checked image can move or vanish, so run what was checked.
	if plan.preSeeded {
		args = append(args, "--pull=never", plan.imageID)
	} else {
		args = append(args, plan.image)
	}
	_, stderr, err := runner.Run(ctx, "", "docker", args...)
	if err != nil {
		other, exists, inspectErr := inspectContainer(ctx, runner, res.Container)
		if inspectErr == nil && exists && other.Config.Labels[labelAttemptKey] != res.Attempt {
			return false, false, errors.Join(createdByAnotherUp("container", res.Container), err)
		}
		return false, createdOrStarted, fmt.Errorf("starting disposable Jenkins container %q: %w (%s)", res.Container, err, strings.TrimSpace(stderr))
	}
	return false, true, nil
}

func createdByAnotherUp(kind, name string) error {
	return fmt.Errorf("%s %q was created by another up with the same id; leaving it", kind, name)
}

func createVolume(ctx context.Context, runner cmdRunner, res smokeResources, extraArgs ...string) error {
	args := []string{
		"volume", "create",
		"--label", fmt.Sprintf("%s=%s", labelManagedKey, labelManagedVal),
		"--label", fmt.Sprintf("%s=%s", labelPurposeKey, labelPurposeVal),
		"--label", fmt.Sprintf("%s=%s", labelSmokeIDKey, res.ID),
		"--label", fmt.Sprintf("%s=%s", labelProjectKey, res.Project),
		"--label", labelAttemptKey + "=" + res.Attempt,
	}
	args = append(append(args, extraArgs...), res.Volume)
	if _, stderr, err := runner.Run(ctx, "", "docker", args...); err != nil {
		return fmt.Errorf("creating volume %q: %w (%s)", res.Volume, err, strings.TrimSpace(stderr))
	}
	return nil
}

func syncPluginsIfNeeded(
	ctx context.Context,
	runner cmdRunner,
	res smokeResources,
	imageRef string,
	repoRoot string,
	out io.Writer,
) error {
	pluginsPath := filepath.Join(repoRoot, pluginsRelPath)
	rawWant, err := os.ReadFile(pluginsPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", pluginsPath, err)
	}
	wantPlugins := parsePluginNames(string(rawWant))
	if len(wantPlugins) == 0 {
		return nil
	}

	bakedOut, _, bakedErr := runner.Run(ctx, "", "docker", "run", "--rm",
		"--entrypoint", "cat",
		imageRef,
		refPluginsPath,
	)
	var missing []string
	if bakedErr != nil {
		missing = wantPlugins
	} else {
		bakedSet := make(map[string]bool)
		for _, p := range parsePluginNames(bakedOut) {
			bakedSet[p] = true
		}
		for _, p := range wantPlugins {
			if !bakedSet[p] {
				missing = append(missing, p)
			}
		}
	}
	if len(missing) == 0 {
		return nil
	}

	fmt.Fprintf(out, "Image %s is missing plugins from %s (%s); syncing plugins into disposable volume %s...\n",
		imageRef, pluginsRelPath, strings.Join(missing, ", "), res.Volume)
	_, stderr, err := runner.Run(ctx, "", "docker", "run", "--rm",
		"--label", fmt.Sprintf("%s=%s", labelManagedKey, labelManagedVal),
		"--label", fmt.Sprintf("%s=%s", labelPurposeKey, labelPurposeVal),
		"--label", fmt.Sprintf("%s=%s", labelSmokeIDKey, res.ID),
		"--label", fmt.Sprintf("%s=%s", labelProjectKey, res.Project),
		"-v", fmt.Sprintf("%s:/var/jenkins_home", res.Volume),
		"-v", fmt.Sprintf("%s:/tmp/smoke-plugins.txt:ro", pluginsPath),
		"--entrypoint", "jenkins-plugin-cli",
		imageRef,
		"--latest", "false",
		"--plugin-file", "/tmp/smoke-plugins.txt",
		"--plugin-download-directory", "/var/jenkins_home/plugins",
	)
	if err != nil {
		return fmt.Errorf("syncing plugins from %s into disposable volume %q: %w (%s)", pluginsRelPath, res.Volume, err, strings.TrimSpace(stderr))
	}
	return nil
}

func parsePluginNames(content string) []string {
	var names []string
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, _, _ := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func verifyBoundPort(res smokeResources, info containerInspect) error {
	want := portBinding{HostIP: "127.0.0.1", HostPort: strconv.Itoa(res.Port)}
	downCmd := fmt.Sprintf("go run ./dev/smoke down -id %s", res.ID)

	configured := info.HostConfig.PortBindings["8080/tcp"]
	if len(configured) == 0 {
		return fmt.Errorf("container %q has no configured 8080/tcp port binding (expected 127.0.0.1:%d); tear it down with: %s",
			res.Container, res.Port, downCmd)
	}

	if !slices.Contains(configured, want) {
		for _, b := range configured {
			if b.HostIP == want.HostIP && b.HostPort != "" {
				return fmt.Errorf("container %q is configured for 127.0.0.1:%s, expected 127.0.0.1:%d; re-run with -port %s or tear it down with: %s",
					res.Container, b.HostPort, res.Port, b.HostPort, downCmd)
			}
		}
		return fmt.Errorf("container %q port binding %+v does not match required 127.0.0.1:%d (explicit loopback HostIP 127.0.0.1 is required); tear it down with: %s",
			res.Container, configured, res.Port, downCmd)
	}

	if info.State.Running {
		live := info.NetworkSettings.Ports["8080/tcp"]
		if len(live) == 0 {
			return fmt.Errorf("running container %q has no published 8080/tcp port (expected 127.0.0.1:%d); tear it down with: %s",
				res.Container, res.Port, downCmd)
		}
		if !slices.Contains(live, want) {
			return fmt.Errorf("running container %q published binding %+v does not match required 127.0.0.1:%d; tear it down with: %s",
				res.Container, live, res.Port, downCmd)
		}
	}

	return nil
}

func teardownOwnedResources(ctx context.Context, runner cmdRunner, res smokeResources, out io.Writer) error {
	if err := assertOwnedName(res.Container); err != nil {
		return err
	}
	if err := assertOwnedName(res.Volume); err != nil {
		return err
	}

	// A fallback has res.Attempt set, and then only removes what carries it.
	verify := func(kind, name string, labels map[string]string) error {
		if res.Attempt != "" && labels[labelAttemptKey] != res.Attempt {
			return createdByAnotherUp(kind, name)
		}
		return verifyOwnershipLabels(kind, name, res.ID, labels)
	}

	cInfo, cExists, err := inspectContainer(ctx, runner, res.Container)
	if err != nil {
		return err
	}
	if cExists {
		if err := verify("container", res.Container, cInfo.Config.Labels); err != nil {
			return err
		}
		fmt.Fprintf(out, "Removing owned smoke container %s...\n", res.Container)
		if _, stderr, err := runner.Run(ctx, "", "docker", "rm", "-f", res.Container); err != nil {
			return fmt.Errorf("removing container %q: %w (%s)", res.Container, err, strings.TrimSpace(stderr))
		}
	} else {
		fmt.Fprintf(out, "Owned smoke container %s is already absent.\n", res.Container)
	}

	vInfo, vExists, err := inspectVolume(ctx, runner, res.Volume)
	if err != nil {
		return err
	}
	if vExists {
		if err := verify("volume", res.Volume, vInfo.Labels); err != nil {
			return err
		}
		fmt.Fprintf(out, "Removing owned smoke volume %s...\n", res.Volume)
		if _, stderr, err := runner.Run(ctx, "", "docker", "volume", "rm", res.Volume); err != nil {
			return fmt.Errorf("removing volume %q: %w (%s)", res.Volume, err, strings.TrimSpace(stderr))
		}
	} else {
		fmt.Fprintf(out, "Owned smoke volume %s is already absent.\n", res.Volume)
	}
	return nil
}

func printStatus(ctx context.Context, runner cmdRunner, res smokeResources, out io.Writer) error {
	cInfo, cExists, err := inspectContainer(ctx, runner, res.Container)
	if err != nil {
		return err
	}
	vInfo, vExists, err := inspectVolume(ctx, runner, res.Volume)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "Instance ID: %s (project %s)\n", res.ID, res.Project)
	if cExists {
		fmt.Fprintf(out, "Container:   %s (status=%s, running=%t, image=%s)\n",
			res.Container, cInfo.State.Status, cInfo.State.Running, containerImageRef(cInfo))
	} else {
		fmt.Fprintf(out, "Container:   %s (absent)\n", res.Container)
	}
	if vExists {
		fmt.Fprintf(out, "Volume:      %s (present, project=%s)\n", res.Volume, vInfo.Labels[labelProjectKey])
	} else {
		fmt.Fprintf(out, "Volume:      %s (absent)\n", res.Volume)
	}
	return nil
}

func printProvenanceSummary(w io.Writer, prov combinedProvenance) {
	fmt.Fprintln(w, "\n=== Smoke Fixture Provenance ===")
	fmt.Fprintf(w, "Instance:        %s (container=%s, volume=%s, reused=%t)\n",
		prov.InstanceID, prov.ContainerName, prov.VolumeName, prov.ReusedContainer)
	fmt.Fprintf(w, "Jenkins URL:     %s\n", prov.JenkinsURL)
	fmt.Fprintf(w, "Jenkins Version: %s\n", prov.JenkinsVersion)
	fmt.Fprintf(w, "Image:           %s (%s)\n", prov.Image.Ref, prov.Image.ID)
	fmt.Fprintf(w, "Startup:         %s\n", prov.StartupMode)
	fmt.Fprintf(w, "Fixture Digest:  %s\n", prov.FixtureRevision.Digest)
	if prov.FixtureRevision.GitCommit != "" {
		fmt.Fprintf(w, "Git Revision:    %s (dirty=%t)\n", prov.FixtureRevision.GitCommit, prov.FixtureRevision.GitDirty)
	}
	fmt.Fprintf(w, "Folders:         %s\n", strings.Join(prov.Folders, ", "))
	fmt.Fprintf(w, "mobile-app:      %s #%d (%s, triggered=%t, stages=%d)\n",
		prov.MobileApp.Path, prov.MobileApp.BuildNumber, prov.MobileApp.Result, prov.MobileApp.TriggeredByRun, len(prov.MobileApp.Stages))
	fmt.Fprintf(w, "smoke-tests:     %s (buildable=%t, builds=%d)\n",
		prov.SmokeTests.Path, prov.SmokeTests.Buildable, prov.SmokeTests.BuildCount)

	keyPlugins := []string{
		"cloudbees-folder",
		"workflow-aggregator",
		"scm-api",
		"pipeline-rest-api",
		"ansicolor",
		"timestamper",
		"uno-choice",
	}
	byName := make(map[string]string, len(prov.Plugins))
	for _, p := range prov.Plugins {
		byName[p.ShortName] = p.Version
	}
	var keySummary []string
	for _, k := range keyPlugins {
		if v, ok := byName[k]; ok {
			keySummary = append(keySummary, fmt.Sprintf("%s@%s", k, v))
		}
	}
	slices.Sort(keySummary)
	fmt.Fprintf(w, "Plugins (%d):    %s\n", len(prov.Plugins), strings.Join(keySummary, ", "))
}

func isDockerNotFound(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "no such object") ||
		strings.Contains(lower, "no such image") ||
		strings.Contains(lower, "no such container") ||
		strings.Contains(lower, "no such volume") ||
		strings.Contains(lower, "not found")
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, noopSeedRelPath)); err == nil {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find go.mod and %s above working directory", noopSeedRelPath)
		}
		dir = parent
	}
}

func tempProvenancePath() (string, func(), error) {
	dir, err := os.MkdirTemp("", "jenktui-smoke-prov-*")
	if err != nil {
		return "", nil, err
	}
	return filepath.Join(dir, "seed-provenance.json"), func() {
		_ = os.RemoveAll(dir)
	}, nil
}

func writeJSONFile(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envOrInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}
