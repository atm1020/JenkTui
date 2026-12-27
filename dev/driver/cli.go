package driver

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// CLIResult is the captured outcome of one jenktui-cli invocation. A non-zero
// ExitCode is a normal result, not an error: callers propagate it.
type CLIResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// CLIBinaryPath returns where RunCLI builds jenktui-cli for this RUN.
func (s *Session) CLIBinaryPath() string { return s.cliBin }

// PrepareIsolatedConfig creates the RUN's private HOME config directory with
// server.json and config.json. With keepExisting, files already present are
// left untouched so a live TUI and the CLI share one configuration.
func (s *Session) PrepareIsolatedConfig(keepExisting bool) (string, error) {
	cfgDir := filepath.Join(s.home, ".config", "JenkTui")
	for _, dir := range []string{cfgDir, s.evid} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	for _, dir := range []string{s.state, s.home} {
		if err := os.Chmod(dir, 0o700); err != nil {
			return "", err
		}
	}
	servers, err := s.serverJSON()
	if err != nil {
		return "", err
	}
	files := map[string][]byte{
		filepath.Join(cfgDir, "server.json"): servers,
		filepath.Join(cfgDir, "config.json"): []byte(s.cfg.ConfigJSON + "\n"),
	}
	for path, content := range files {
		if keepExisting && fileExists(path) {
			continue
		}
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return "", err
		}
	}
	return cfgDir, nil
}

// RecordBuild writes the repo's `git describe` into the evidence directory.
func (s *Session) RecordBuild(ctx context.Context) {
	if s.cfg.Repo == "" {
		return
	}
	if describe, err := exec.CommandContext(ctx, "git", "-C", s.cfg.Repo, "describe", "--always", "--dirty").Output(); err == nil {
		_ = os.WriteFile(filepath.Join(s.evid, "build.txt"), describe, 0o644)
	}
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

// EnsureCLIBinary builds ./cmd/jenktui-cli into the RUN's state directory
// unless a binary is already there.
func (s *Session) EnsureCLIBinary(ctx context.Context) error {
	if fileExists(s.cliBin) {
		return nil
	}
	if s.cfg.Repo == "" {
		return fmt.Errorf("%w: repo path is required to build jenktui-cli", ErrInvalidConfig)
	}
	version := gitOutput(ctx, s.cfg.Repo, "describe", "--tags", "--always")
	if version == "" {
		version = "dev"
	}
	commit := gitOutput(ctx, s.cfg.Repo, "rev-parse", "--short", "HEAD")
	date := time.Now().UTC().Format(time.RFC3339)
	ldflags := fmt.Sprintf(
		"-s -w -X github.com/atm1020/jenktui/src/version.Version=%s -X github.com/atm1020/jenktui/src/version.Commit=%s -X github.com/atm1020/jenktui/src/version.Date=%s",
		version, commit, date,
	)
	build := exec.CommandContext(ctx, "go", "build", "-ldflags", ldflags, "-o", s.cliBin, "./cmd/jenktui-cli")
	build.Dir = s.cfg.Repo
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		return fmt.Errorf("go build jenktui-cli failed: %w\n%s", err, out)
	}
	return nil
}

func gitOutput(ctx context.Context, repo string, args ...string) string {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// CLIEnv is the minimal environment for jenktui-cli: the RUN's HOME plus PATH
// and TMPDIR, so no host XDG_*, JENKINS_*, or credential variables leak in.
func (s *Session) CLIEnv() []string {
	env := []string{"HOME=" + s.home}
	if path := os.Getenv("PATH"); path != "" {
		env = append(env, "PATH="+path)
	}
	if tmp := os.TempDir(); tmp != "" {
		env = append(env, "TMPDIR="+tmp)
	}
	return env
}

// RunCLI builds jenktui-cli if needed, ensures the isolated server.json and
// config.json exist (without requiring a live TUI), runs the binary with args,
// logs the invocation and exit code to the evidence transcript, and returns
// the captured output. It returns an error only when the process could not be
// run at all; a non-zero exit is reported through CLIResult.ExitCode.
func (s *Session) RunCLI(ctx context.Context, args []string) (CLIResult, error) {
	if _, err := s.PrepareIsolatedConfig(true); err != nil {
		return CLIResult{}, err
	}
	if err := s.EnsureCLIBinary(ctx); err != nil {
		return CLIResult{}, err
	}
	if !fileExists(filepath.Join(s.evid, "build.txt")) {
		s.RecordBuild(ctx)
	}

	cmd := exec.CommandContext(ctx, s.cliBin, args...)
	cmd.Dir = s.cfg.Repo
	cmd.Env = s.CLIEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	res := CLIResult{}
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return CLIResult{}, fmt.Errorf("run jenktui-cli: %w", err)
		}
		res.ExitCode = exitErr.ExitCode()
	}
	res.Stdout, res.Stderr = stdout.Bytes(), stderr.Bytes()

	_ = s.transcriptf("cli exit=%d: %s", res.ExitCode, strings.Join(args, " "))
	if out := strings.TrimSpace(stdout.String()); out != "" {
		_ = s.appendTranscript("    stdout: " + out + "\n")
	}
	if errOut := strings.TrimSpace(stderr.String()); errOut != "" {
		_ = s.appendTranscript("    stderr: " + errOut + "\n")
	}
	return res, nil
}
