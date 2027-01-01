package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultJenkinsUser  = "admin"
	defaultJenkinsToken = "admin"
)

// protectedDevPorts mirrors dev/smoke's protected developer ports so the E2E
// runner never binds a developer Jenkins port.
var protectedDevPorts = map[int]bool{
	8080: true,
	8081: true,
	8443: true,
}

// EnvStartOptions configures one owned disposable Jenkins environment.
type EnvStartOptions struct {
	InstanceID    string
	Port          int
	Image         string
	SeedProfile   SeedProfile
	Timeout       time.Duration
	PollInterval  time.Duration
	Fresh         bool
	ProvenanceOut string
	RepoRoot      string
	StateDir      string
	Stdout        io.Writer
	Stderr        io.Writer
}

// StartupFacts says how dev/smoke started Jenkins. The names match its
// provenance file. All fields are empty in reports written before they existed.
type StartupFacts struct {
	StartupMode      string `json:"startup_mode,omitempty"`
	FixtureImageHash string `json:"fixture_image_hash,omitempty"`
	FallbackReason   string `json:"fallback_reason,omitempty"`
}

// logSuffix is empty when the startup mode is unknown.
func (f StartupFacts) logSuffix() string {
	if f.StartupMode == "" {
		return ""
	}
	out := ", mode=" + f.StartupMode
	if f.FixtureImageHash != "" {
		out += ", fixture image hash=" + f.FixtureImageHash
	}
	if f.FallbackReason != "" {
		out += ", fallback reason: " + f.FallbackReason
	}
	return out
}

// sanitized redacts the fallback reason and collapses it to one line.
func (f StartupFacts) sanitized(san *Sanitizer) StartupFacts {
	reason, _ := san.SanitizeText(f.FallbackReason)
	f.FallbackReason = strings.Join(strings.Fields(reason), " ")
	return f
}

// EnvInfo describes a started, seeded, and verified Jenkins environment.
// Token is intentionally excluded from JSON serialization so provenance and
// summary files never persist credentials.
type EnvInfo struct {
	StartupFacts
	InstanceID     string      `json:"instance_id"`
	ContainerName  string      `json:"container_name"`
	VolumeName     string      `json:"volume_name"`
	Image          string      `json:"image,omitempty"`
	JenkinsURL     string      `json:"jenkins_url"`
	JenkinsVersion string      `json:"jenkins_version"`
	FixtureVersion string      `json:"fixture_version,omitempty"`
	User           string      `json:"user"`
	Token          string      `json:"-"`
	SeedProfile    SeedProfile `json:"seed_profile"`
	ProvenancePath string      `json:"provenance_path,omitempty"`
}

// EnvironmentBackend owns starting, verifying, and tearing down the disposable
// Jenkins environment for one suite run.
type EnvironmentBackend interface {
	Start(ctx context.Context, opts EnvStartOptions) (EnvInfo, error)
	Verify(ctx context.Context, opts EnvStartOptions) error
	Down(ctx context.Context, instanceID string, repoRoot string, stdout, stderr io.Writer) error
}

// smokeProvenanceFile matches the subset of dev/smoke's combinedProvenance JSON
// needed by the E2E suite.
type smokeProvenanceFile struct {
	StartupFacts
	InstanceID     string `json:"instance_id"`
	ContainerName  string `json:"container_name"`
	VolumeName     string `json:"volume_name"`
	JenkinsURL     string `json:"jenkins_url"`
	JenkinsVersion string `json:"jenkins_version"`
	Image          struct {
		Ref string `json:"ref"`
		ID  string `json:"id"`
	} `json:"image"`
	FixtureRevision struct {
		Digest    string `json:"digest"`
		GitCommit string `json:"git_commit"`
		GitDirty  bool   `json:"git_dirty"`
	} `json:"fixture_revision"`
}

// SmokeCLIBackend delegates disposable container ownership and fixture seeding
// directly to dev/smoke (and through it, dev/seed) without duplicating Docker
// or seeding logic.
type SmokeCLIBackend struct {
	smokeBin string
}

// NewSmokeCLIBackend creates a backend backed by dev/smoke.
func NewSmokeCLIBackend() *SmokeCLIBackend {
	return &SmokeCLIBackend{}
}

func (b *SmokeCLIBackend) ensureSmokeBinary(ctx context.Context, repoRoot, stateDir string) (string, error) {
	if b.smokeBin != "" {
		if _, err := os.Stat(b.smokeBin); err == nil {
			return b.smokeBin, nil
		}
		b.smokeBin = ""
	}
	binPath := filepath.Join(stateDir, "smoke-cli")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, "go", "build", "-o", binPath, "./dev/smoke")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("building dev/smoke helper: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	b.smokeBin = binPath
	return binPath, nil
}

// Start invokes `dev/smoke up` to start one owned Jenkins LTS container, prepare
// the smoke seed profile, and wait for authenticated readiness.
func (b *SmokeCLIBackend) Start(ctx context.Context, opts EnvStartOptions) (EnvInfo, error) {
	if err := opts.SeedProfile.validate(); err != nil {
		return EnvInfo{}, err
	}
	if protectedDevPorts[opts.Port] {
		return EnvInfo{}, fmt.Errorf("refusing protected developer port %d", opts.Port)
	}

	binPath, err := b.ensureSmokeBinary(ctx, opts.RepoRoot, opts.StateDir)
	if err != nil {
		return EnvInfo{}, err
	}

	provPath := opts.ProvenanceOut
	if err := os.MkdirAll(filepath.Dir(provPath), 0o700); err != nil {
		return EnvInfo{}, fmt.Errorf("creating provenance directory: %w", err)
	}

	args := []string{
		"up",
		"-id", opts.InstanceID,
		"-port", strconv.Itoa(opts.Port),
		"-provenance-out", provPath,
	}
	if opts.Fresh {
		args = append(args, "-fresh")
	}
	if opts.Image != "" {
		args = append(args, "-image", opts.Image)
	}
	if opts.Timeout > 0 {
		args = append(args, "-timeout", opts.Timeout.String())
	}
	if opts.PollInterval > 0 {
		args = append(args, "-poll-interval", opts.PollInterval.String())
	}

	if err := runProcessGroupCmd(ctx, opts.RepoRoot, binPath, args, opts.Stdout, opts.Stderr); err != nil {
		return EnvInfo{}, fmt.Errorf("dev/smoke up failed: %w", err)
	}

	raw, err := os.ReadFile(provPath)
	if err != nil {
		return EnvInfo{}, fmt.Errorf("reading smoke provenance %s: %w", provPath, err)
	}
	var prov smokeProvenanceFile
	if err := json.Unmarshal(raw, &prov); err != nil {
		return EnvInfo{}, fmt.Errorf("parsing smoke provenance %s: %w", provPath, err)
	}
	if prov.JenkinsURL == "" || prov.JenkinsVersion == "" {
		return EnvInfo{}, fmt.Errorf("incomplete smoke provenance in %s: url=%q version=%q", provPath, prov.JenkinsURL, prov.JenkinsVersion)
	}

	apiToken, err := generateDisposableAPIToken(ctx, prov.JenkinsURL, defaultJenkinsUser, defaultJenkinsToken, "jenktui-e2e-"+opts.InstanceID)
	if err != nil {
		return EnvInfo{}, fmt.Errorf("generating per-run Jenkins API token: %w", err)
	}

	return EnvInfo{
		InstanceID:     prov.InstanceID,
		ContainerName:  prov.ContainerName,
		VolumeName:     prov.VolumeName,
		Image:          formatProvenanceImage(prov.Image.Ref, prov.Image.ID),
		JenkinsURL:     prov.JenkinsURL,
		JenkinsVersion: prov.JenkinsVersion,
		FixtureVersion: formatFixtureVersion(prov.FixtureRevision.Digest, prov.FixtureRevision.GitCommit, prov.FixtureRevision.GitDirty),
		User:           defaultJenkinsUser,
		Token:          apiToken,
		SeedProfile:    opts.SeedProfile,
		ProvenancePath: provPath,
		StartupFacts:   prov.StartupFacts,
	}, nil
}

func formatProvenanceImage(ref, id string) string {
	switch {
	case ref != "" && id != "":
		return ref + " (" + id + ")"
	case ref != "":
		return ref
	default:
		return id
	}
}

func formatFixtureVersion(digest, commit string, dirty bool) string {
	parts := make([]string, 0, 2)
	if commit != "" {
		c := commit
		if dirty {
			c += "-dirty"
		}
		parts = append(parts, c)
	}
	if digest != "" {
		parts = append(parts, digest)
	}
	return strings.Join(parts, " ")
}

// generateDisposableAPIToken issues a fresh per-run Jenkins API token on the
// owned disposable Jenkins instance so JenkTui authenticates with a unique
// secret held only in memory (and never matching the visible username "admin").
func generateDisposableAPIToken(ctx context.Context, jenkinsURL, user, password, tokenName string) (string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	jar, err := cookiejar.New(nil)
	if err != nil {
		return "", fmt.Errorf("creating cookie jar: %w", err)
	}
	client := &http.Client{Jar: jar}
	base := strings.TrimRight(jenkinsURL, "/")

	var crumbField, crumbValue string
	crumbReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"/crumbIssuer/api/json", nil)
	if err != nil {
		return "", fmt.Errorf("creating crumb request: %w", err)
	}
	crumbReq.SetBasicAuth(user, password)
	crumbResp, err := client.Do(crumbReq)
	if err != nil {
		return "", fmt.Errorf("fetching Jenkins CSRF crumb: %w", err)
	}
	crumbBody, readErr := io.ReadAll(crumbResp.Body)
	_ = crumbResp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("reading crumb response: %w", readErr)
	}
	if crumbResp.StatusCode == http.StatusOK {
		var crumb struct {
			Field string `json:"crumbRequestField"`
			Crumb string `json:"crumb"`
		}
		if err := json.Unmarshal(crumbBody, &crumb); err != nil {
			return "", fmt.Errorf("parsing crumb response: %w", err)
		}
		crumbField = crumb.Field
		crumbValue = crumb.Crumb
	} else if crumbResp.StatusCode != http.StatusNotFound {
		return "", fmt.Errorf("crumbIssuer returned HTTP %d", crumbResp.StatusCode)
	}

	form := url.Values{"newTokenName": {tokenName}}
	tokReq, err := http.NewRequestWithContext(
		reqCtx,
		http.MethodPost,
		base+"/me/descriptorByName/jenkins.security.ApiTokenProperty/generateNewToken",
		strings.NewReader(form.Encode()),
	)
	if err != nil {
		return "", fmt.Errorf("creating token request: %w", err)
	}
	tokReq.SetBasicAuth(user, password)
	tokReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if crumbField != "" && crumbValue != "" {
		tokReq.Header.Set(crumbField, crumbValue)
	}

	tokResp, err := client.Do(tokReq)
	if err != nil {
		return "", fmt.Errorf("requesting disposable API token: %w", err)
	}
	tokBody, readErr := io.ReadAll(tokResp.Body)
	_ = tokResp.Body.Close()
	if readErr != nil {
		return "", fmt.Errorf("reading token response: %w", readErr)
	}
	if tokResp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("generateNewToken returned HTTP %d", tokResp.StatusCode)
	}

	var parsed struct {
		Status string `json:"status"`
		Data   struct {
			TokenValue string `json:"tokenValue"`
		} `json:"data"`
	}
	if err := json.Unmarshal(tokBody, &parsed); err != nil {
		return "", fmt.Errorf("parsing token response: %w", err)
	}
	token := strings.TrimSpace(parsed.Data.TokenValue)
	if parsed.Status != "ok" || token == "" {
		return "", fmt.Errorf("generateNewToken returned unexpected status %q", parsed.Status)
	}
	return token, nil
}

// Verify invokes `dev/smoke verify` to confirm readiness and clean fixture baseline
// without mutating Jenkins builds.
func (b *SmokeCLIBackend) Verify(ctx context.Context, opts EnvStartOptions) error {
	if err := opts.SeedProfile.validate(); err != nil {
		return err
	}
	binPath, err := b.ensureSmokeBinary(ctx, opts.RepoRoot, opts.StateDir)
	if err != nil {
		return err
	}

	args := []string{
		"verify",
		"-id", opts.InstanceID,
		"-port", strconv.Itoa(opts.Port),
	}
	if opts.Image != "" {
		args = append(args, "-image", opts.Image)
	}
	if opts.Timeout > 0 {
		args = append(args, "-timeout", opts.Timeout.String())
	}
	if opts.PollInterval > 0 {
		args = append(args, "-poll-interval", opts.PollInterval.String())
	}
	if err := runProcessGroupCmd(ctx, opts.RepoRoot, binPath, args, opts.Stdout, opts.Stderr); err != nil {
		return fmt.Errorf("dev/smoke verify failed: %w", err)
	}
	return nil
}

// Down invokes `dev/smoke down` for the suite's owned disposable instance ID.
func (b *SmokeCLIBackend) Down(ctx context.Context, instanceID string, repoRoot string, stdout, stderr io.Writer) error {
	if instanceID == "" {
		return nil
	}
	binPath := "go"
	args := []string{"run", "./dev/smoke", "down", "-id", instanceID}
	if b.smokeBin != "" {
		if _, err := os.Stat(b.smokeBin); err == nil {
			binPath = b.smokeBin
			args = []string{"down", "-id", instanceID}
		}
	}
	if err := runProcessGroupCmd(ctx, repoRoot, binPath, args, stdout, stderr); err != nil {
		return fmt.Errorf("dev/smoke down failed: %w", err)
	}
	return nil
}

// runProcessGroupCmd runs name in its own process group so cancelling ctx
// terminates any nested child processes (such as dev/seed or docker) cleanly
// before teardown runs.
func runProcessGroupCmd(ctx context.Context, dir, name string, args []string, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 3 * time.Second

	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// This error reaches the summary and failure bundles, so it carries none
		// of the output.
		return fmt.Errorf("%w (details are in the console output)", err)
	}
	return nil
}

// allocateLoopbackPort picks an available ephemeral loopback port that is not
// one of the protected developer Jenkins ports.
func allocateLoopbackPort(ctx context.Context) (int, error) {
	var lc net.ListenConfig
	for range 16 {
		ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			return 0, fmt.Errorf("allocating loopback port: %w", err)
		}
		addr, ok := ln.Addr().(*net.TCPAddr)
		_ = ln.Close()
		if !ok {
			continue
		}
		if addr.Port >= 1024 && !protectedDevPorts[addr.Port] {
			return addr.Port, nil
		}
	}
	return 0, errors.New("could not allocate an unprotected loopback port")
}
