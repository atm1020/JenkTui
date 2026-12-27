package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	staleReproStateAge    = 24 * time.Hour
	reproInProgressMarker = ".repro-in-progress"
	reproCompleteMarker   = ".repro-complete"
	reproStateMarker      = ".jt-repro-state"
)

// TrustRequiredError is returned when building or running PR code without explicit approval.
type TrustRequiredError struct {
	Repo     string
	Revision string
}

func (e *TrustRequiredError) Error() string {
	return fmt.Sprintf("trust approval required before building or running code from %s@%s; inspect with --dry-run first, then re-run with --trust-pr-code", e.Repo, e.Revision)
}

// RequireTrustApproval enforces explicit user approval before executing untrusted PR code.
func RequireTrustApproval(trusted bool, ref ReproRef) error {
	if !trusted {
		return &TrustRequiredError{Repo: ref.Repo, Revision: ref.Revision}
	}
	return nil
}

// LocalIdentity captures the local environment characteristics compared against
// the recorded CI failure manifest before claiming exact reproduction.
type LocalIdentity struct {
	Revision      string `json:"revision,omitempty"`
	Image         string `json:"image,omitempty"`
	JenkinsVer    string `json:"jenkins_version,omitempty"`
	Plugins       string `json:"plugins,omitempty"`
	FixtureDigest string `json:"fixture_digest,omitempty"`
	Cols          int    `json:"cols,omitempty"`
	Rows          int    `json:"rows,omitempty"`
	Term          string `json:"term,omitempty"`
	ColorTerm     string `json:"colorterm,omitempty"`
	SecondServer  bool   `json:"second_server,omitempty"`
	HasEditor     bool   `json:"has_editor,omitempty"`
}

// IdentityMismatch describes one difference or unverified dimension between CI and local state.
type IdentityMismatch struct {
	Field    string `json:"field"`
	Recorded string `json:"recorded"`
	Local    string `json:"local"`
	Severity string `json:"severity"` // "mismatch", "unrecorded", or "unverified"
	Reason   string `json:"reason"`
}

// IdentityReport summarizes whether local execution matches the recorded CI identity.
type IdentityReport struct {
	Exact      bool               `json:"exact"`
	Mismatches []IdentityMismatch `json:"mismatches,omitempty"`
	Notes      []string           `json:"notes,omitempty"`
}

// CheckIdentity compares recorded revision, image, Jenkins/plugins, fixture digest,
// and terminal identity against local values. Any mismatch, unrecorded manifest
// field, or unverified local value sets Exact to false.
func CheckIdentity(m ReproManifest, ref ReproRef, local LocalIdentity) IdentityReport {
	report := IdentityReport{Exact: true}
	add := func(field, recorded, loc, severity, reason string) {
		report.Exact = false
		report.Mismatches = append(report.Mismatches, IdentityMismatch{
			Field:    field,
			Recorded: recorded,
			Local:    loc,
			Severity: severity,
			Reason:   reason,
		})
	}

	// Revision
	recRev := m.Revision.GitCommit
	if recRev == "" {
		add("revision", "", local.Revision, "unrecorded", "manifest does not record git_commit")
	} else if local.Revision == "" {
		add("revision", recRev, "", "unverified", "local checkout commit not verified")
	} else if !revisionMatches(recRev, local.Revision) {
		add("revision", recRev, local.Revision, "mismatch", "local checkout commit differs from recorded CI commit")
	} else if ref.Revision != "" && !revisionMatches(recRev, ref.Revision) {
		add("revision", recRev, ref.Revision, "mismatch", "manifest commit differs from requested revision")
	}

	// Image
	if m.Environment.Image == "" {
		add("image", "", local.Image, "unrecorded", "manifest does not record Jenkins Docker image")
	} else if local.Image == "" {
		add("image", m.Environment.Image, "", "unverified", "local Jenkins Docker image not verified")
	} else if m.Environment.Image != local.Image {
		add("image", m.Environment.Image, local.Image, "mismatch", "local Jenkins image differs from recorded CI image")
	}

	// Jenkins version / plugins
	if m.Environment.JenkinsVersion == "" {
		add("jenkins_version", "", local.JenkinsVer, "unrecorded", "manifest does not record Jenkins version")
	} else if local.JenkinsVer == "" {
		add("jenkins_version", m.Environment.JenkinsVersion, "", "unverified", "local Jenkins version not verified")
	} else if m.Environment.JenkinsVersion != local.JenkinsVer {
		add("jenkins_version", m.Environment.JenkinsVersion, local.JenkinsVer, "mismatch", "local Jenkins version differs from recorded CI version")
	}
	// v1 failure bundle manifests do not carry a full plugin lockfile; exact plugin parity cannot be verified.
	add("plugins", "", local.Plugins, "unverified", "v1 failure bundle manifests do not record installed plugin digests; exact plugin parity cannot be verified")
	report.Notes = append(report.Notes, "v1 failure bundle manifests do not record installed plugin digests; exact plugin parity cannot be verified offline")

	// Fixture digest
	recFix := extractFixtureDigest(m.Environment.FixtureVersion)
	if recFix == "" {
		add("fixture", m.Environment.FixtureVersion, local.FixtureDigest, "unrecorded", "manifest does not record fixture sha256 digest")
	} else if local.FixtureDigest == "" {
		add("fixture", recFix, "", "unverified", "local fixture digest not verified")
	} else if recFix != local.FixtureDigest {
		add("fixture", recFix, local.FixtureDigest, "mismatch", "local fixture digest differs from recorded CI fixture digest")
	}

	// Terminal geometry and capabilities
	if m.Terminal.Cols > 0 {
		if local.Cols <= 0 {
			add("terminal.cols", strconv.Itoa(m.Terminal.Cols), "", "unverified", "local terminal column count not verified")
		} else if m.Terminal.Cols != local.Cols {
			add("terminal.cols", strconv.Itoa(m.Terminal.Cols), strconv.Itoa(local.Cols), "mismatch", "terminal column count differs")
		}
	}
	if m.Terminal.Rows > 0 {
		if local.Rows <= 0 {
			add("terminal.rows", strconv.Itoa(m.Terminal.Rows), "", "unverified", "local terminal row count not verified")
		} else if m.Terminal.Rows != local.Rows {
			add("terminal.rows", strconv.Itoa(m.Terminal.Rows), strconv.Itoa(local.Rows), "mismatch", "terminal row count differs")
		}
	}
	if m.Terminal.Term != "" {
		if local.Term == "" {
			add("terminal.term", m.Terminal.Term, "", "unverified", "local TERM value not verified")
		} else if m.Terminal.Term != local.Term {
			add("terminal.term", m.Terminal.Term, local.Term, "mismatch", "TERM value differs")
		}
	}
	if m.Terminal.ColorTerm != "" {
		if local.ColorTerm == "" {
			add("terminal.colorterm", m.Terminal.ColorTerm, "", "unverified", "local COLORTERM value not verified")
		} else if m.Terminal.ColorTerm != local.ColorTerm {
			add("terminal.colorterm", m.Terminal.ColorTerm, local.ColorTerm, "mismatch", "COLORTERM value differs")
		}
	}
	if local.Cols > 0 && m.Terminal.SecondServer != local.SecondServer {
		add("terminal.second_server", strconv.FormatBool(m.Terminal.SecondServer), strconv.FormatBool(local.SecondServer), "mismatch", "second_server setting differs")
	}
	if local.Cols > 0 && m.Terminal.HasEditor != local.HasEditor {
		add("terminal.has_editor", strconv.FormatBool(m.Terminal.HasEditor), strconv.FormatBool(local.HasEditor), "mismatch", "editor configuration differs")
	}

	return report
}

func extractFixtureDigest(version string) string {
	fields := strings.Fields(version)
	if len(fields) == 0 {
		return ""
	}
	digest, ok := strings.CutPrefix(fields[len(fields)-1], "sha256:")
	if ok && len(digest) == 64 {
		return digest
	}
	return ""
}

// IsolatedWorkspace manages a detached git worktree, disposable local state,
// and separate preserved evidence directories for one CI reproduction run.
type IsolatedWorkspace struct {
	RepoRoot    string
	CheckoutDir string
	StateDir    string
	EvidenceDir string
	CIBundleDir string
	ReplayDir   string

	mu      sync.Mutex
	cleaned bool
	hasWT   bool
}

// CreateIsolatedWorkspace creates disposable state and evidence directories.
// When createWorktree is true, it checks out sha into a detached git worktree
// without altering the user's current branch or working tree.
//
// An existing non-empty evidenceDir is refused when it contains a completed
// run marker or unrelated files. Partial output left by an earlier --dry-run,
// identity-mismatch stop, archive-validation failure, or interrupted replay
// (marked with reproInProgressMarker and no reproCompleteMarker) is cleared
// and reused so retries with the same default output directory succeed.
func CreateIsolatedWorkspace(ctx context.Context, repoRoot, evidenceDir, stateParent, sha string, createWorktree bool) (*IsolatedWorkspace, error) {
	if err := prepareEvidenceDir(evidenceDir); err != nil {
		return nil, err
	}
	stateDir, err := os.MkdirTemp(stateParent, "ci-repro-state-*")
	if err != nil {
		return nil, fmt.Errorf("create disposable state directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, reproStateMarker), []byte("jt-repro\n"), 0o600); err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, fmt.Errorf("write state ownership marker: %w", err)
	}
	ws := &IsolatedWorkspace{
		RepoRoot:    repoRoot,
		StateDir:    stateDir,
		EvidenceDir: evidenceDir,
		CIBundleDir: filepath.Join(evidenceDir, "ci-bundle"),
		ReplayDir:   filepath.Join(evidenceDir, "replay-evidence"),
	}
	for _, sub := range []string{"home", "config", "data", "cache", "state", "jt-state"} {
		if err := os.MkdirAll(filepath.Join(stateDir, sub), 0o700); err != nil {
			_ = os.RemoveAll(stateDir)
			return nil, fmt.Errorf("create disposable %s dir: %w", sub, err)
		}
	}
	if err := os.MkdirAll(ws.ReplayDir, 0o700); err != nil {
		_ = os.RemoveAll(stateDir)
		return nil, fmt.Errorf("create replay evidence dir: %w", err)
	}
	if createWorktree {
		if !reproSHAPattern.MatchString(sha) {
			_ = os.RemoveAll(stateDir)
			return nil, fmt.Errorf("invalid commit SHA %q for isolated checkout", sha)
		}
		checkoutDir := filepath.Join(stateDir, "checkout")
		cmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "worktree", "add", "--detach", checkoutDir, sha)
		if out, err := cmd.CombinedOutput(); err != nil {
			_ = os.RemoveAll(stateDir)
			return nil, fmt.Errorf("create isolated git worktree at %s: %w (%s)", sha, err, strings.TrimSpace(string(out)))
		}
		ws.CheckoutDir = checkoutDir
		ws.hasWT = true
	}
	return ws, nil
}

func isKnownReproArtifact(name string) bool {
	switch name {
	case "ci-bundle", "replay-evidence", "repro-report.json", reproInProgressMarker, reproCompleteMarker:
		return true
	default:
		return false
	}
}

func prepareEvidenceDir(evidenceDir string) error {
	entries, err := os.ReadDir(evidenceDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect output directory %q: %w", evidenceDir, err)
	}
	if len(entries) > 0 {
		completePath := filepath.Join(evidenceDir, reproCompleteMarker)
		if _, statErr := os.Stat(completePath); statErr == nil {
			return fmt.Errorf("output directory %q contains a completed repro run; choose a fresh --output directory to avoid stale evidence", evidenceDir)
		}
		inProgressPath := filepath.Join(evidenceDir, reproInProgressMarker)
		if _, statErr := os.Stat(inProgressPath); statErr != nil {
			return fmt.Errorf("output directory %q is not empty; choose a fresh --output directory to avoid stale evidence", evidenceDir)
		}
		for _, entry := range entries {
			if !isKnownReproArtifact(entry.Name()) {
				return fmt.Errorf("output directory %q contains unexpected entry %q alongside %s; choose a fresh --output directory to avoid deleting user files", evidenceDir, entry.Name(), reproInProgressMarker)
			}
		}
		for _, entry := range entries {
			if entry.Name() == reproInProgressMarker {
				continue // keep marker until all other artifacts are cleared so retries remain safe
			}
			if err := os.RemoveAll(filepath.Join(evidenceDir, entry.Name())); err != nil {
				return fmt.Errorf("clear partial output artifact %q in %q: %w", entry.Name(), evidenceDir, err)
			}
		}
	}
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		return fmt.Errorf("create evidence directory: %w", err)
	}
	if err := os.WriteFile(filepath.Join(evidenceDir, reproInProgressMarker), []byte("in-progress\n"), 0o600); err != nil {
		return fmt.Errorf("write output in-progress marker: %w", err)
	}
	return nil
}

func markReproComplete(evidenceDir string) error {
	if err := os.WriteFile(filepath.Join(evidenceDir, reproCompleteMarker), []byte("complete\n"), 0o600); err != nil {
		return fmt.Errorf("write output complete marker: %w", err)
	}
	// Safe to ignore: once .repro-complete exists, retries are refused regardless.
	_ = os.Remove(filepath.Join(evidenceDir, reproInProgressMarker))
	return nil
}

// allowedReplayEnvVars are the only parent environment variables forwarded to
// PR code execution. Secrets such as GH_TOKEN, JENKINS_*, SSH_AUTH_SOCK,
// DOCKER_CONFIG (which may contain registry credentials), and cloud credentials
// are intentionally excluded. Note that env filtering is not an OS sandbox; PR
// code still runs as the invoking user.
var allowedReplayEnvVars = map[string]bool{
	"PATH":              true,
	"LANG":              true,
	"LC_ALL":            true,
	"LC_CTYPE":          true,
	"TERM":              true,
	"COLORTERM":         true,
	"TZ":                true,
	"CGO_ENABLED":       true,
	"GOCACHE":           true,
	"GOMODCACHE":        true,
	"GOPATH":            true,
	"GOENV":             true,
	"GOFLAGS":           true,
	"GOTOOLCHAIN":       true,
	"GOPROXY":           true,
	"GONOPROXY":         true,
	"GOSUMDB":           true,
	"GONOSUMDB":         true,
	"HTTP_PROXY":        true,
	"HTTPS_PROXY":       true,
	"NO_PROXY":          true,
	"http_proxy":        true,
	"https_proxy":       true,
	"no_proxy":          true,
	"DOCKER_HOST":       true,
	"DOCKER_CONTEXT":    true,
	"DOCKER_CERT_PATH":  true,
	"DOCKER_TLS_VERIFY": true,
	"TMPDIR":            true,
	"USER":              true,
	"LOGNAME":           true,
}

// DisposableEnv returns an allowlisted environment slice that preserves only
// toolchain/locale/docker/go-cache variables needed to build and run replay,
// while isolating HOME, XDG dirs, and JT_STATE_ROOT under StateDir.
func (w *IsolatedWorkspace) DisposableEnv(base []string) []string {
	overrides := map[string]string{
		"HOME":            filepath.Join(w.StateDir, "home"),
		"XDG_CONFIG_HOME": filepath.Join(w.StateDir, "config"),
		"XDG_DATA_HOME":   filepath.Join(w.StateDir, "data"),
		"XDG_CACHE_HOME":  filepath.Join(w.StateDir, "cache"),
		"XDG_STATE_HOME":  filepath.Join(w.StateDir, "state"),
		"JT_STATE_ROOT":   filepath.Join(w.StateDir, "jt-state"),
	}
	if tmuxDir := ownedTmuxDir(w.StateDir); tmuxDir != "" {
		if err := os.MkdirAll(tmuxDir, 0o700); err == nil {
			overrides["TMUX_TMPDIR"] = tmuxDir
		}
	}
	out := make([]string, 0, len(allowedReplayEnvVars)+len(overrides))
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, skip := overrides[k]; skip {
			continue
		}
		if !allowedReplayEnvVars[k] {
			continue
		}
		out = append(out, kv)
	}
	for k, v := range overrides {
		out = append(out, k+"="+v)
	}
	return out
}

// maxOwnedTmuxDirLen leaves headroom for "/tmux-<uid>/jtv-<runID>" under Unix sun_path limits.
const maxOwnedTmuxDirLen = 70

func ownedTmuxDir(stateDir string) string {
	if stateDir == "" {
		return ""
	}
	tmuxDir := filepath.Join(stateDir, "tmux")
	if len(tmuxDir) > maxOwnedTmuxDirLen {
		return ""
	}
	return tmuxDir
}

func killOwnedTmuxServers(ctx context.Context, stateDir string) {
	tmuxDir := ownedTmuxDir(stateDir)
	if tmuxDir == "" {
		return
	}
	matches, err := filepath.Glob(filepath.Join(tmuxDir, "tmux-*", "jtv-*"))
	if err != nil {
		return
	}
	for _, sock := range matches {
		_ = exec.CommandContext(ctx, "tmux", "-S", sock, "kill-server").Run()
	}
}

// sweepStaleState removes abandoned jt-owned ci-repro-state-* directories
// (marked with reproStateMarker) older than staleReproStateAge. Any git
// worktree inside a swept directory is removed via `git worktree remove --force`
// so unrelated user worktrees are never pruned.
func sweepStaleState(ctx context.Context, repoRoot, stateParent string, removeWorktrees bool) {
	if stateParent == "" {
		return
	}
	entries, err := os.ReadDir(stateParent)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-staleReproStateAge)
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "ci-repro-state-") {
			continue
		}
		dir := filepath.Join(stateParent, entry.Name())
		if _, err := os.Stat(filepath.Join(dir, reproStateMarker)); err != nil {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		killOwnedTmuxServers(ctx, dir)
		if removeWorktrees && repoRoot != "" {
			checkoutDir := filepath.Join(dir, "checkout")
			if _, err := os.Stat(checkoutDir); err == nil {
				_ = exec.CommandContext(ctx, "git", "-C", repoRoot, "worktree", "remove", "--force", checkoutDir).Run()
			}
		}
		_ = os.RemoveAll(dir)
	}
}

// Cleanup removes owned tmux servers, the owned git worktree, and the
// disposable state directory while leaving EvidenceDir (ci-bundle and
// replay-evidence) intact. It is idempotent.
func (w *IsolatedWorkspace) Cleanup(ctx context.Context) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.cleaned {
		return nil
	}
	w.cleaned = true
	var errs []error
	killOwnedTmuxServers(ctx, w.StateDir)
	if w.hasWT && w.CheckoutDir != "" {
		cmd := exec.CommandContext(ctx, "git", "-C", w.RepoRoot, "worktree", "remove", "--force", w.CheckoutDir)
		if out, err := cmd.CombinedOutput(); err != nil {
			errs = append(errs, fmt.Errorf("remove worktree %s: %w (%s)", w.CheckoutDir, err, strings.TrimSpace(string(out))))
		}
	}
	if w.StateDir != "" {
		if err := os.RemoveAll(w.StateDir); err != nil {
			errs = append(errs, fmt.Errorf("remove disposable state %s: %w", w.StateDir, err))
		}
	}
	return errors.Join(errs...)
}
