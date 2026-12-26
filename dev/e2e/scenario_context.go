package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

// DriverSession abstracts the subset of *driver.Session used by E2E scenarios
// so per-scenario isolation, restart, health checks, and evidence capture can
// be verified offline without Docker or tmux.
type DriverSession interface {
	Up(ctx context.Context) (driver.UpResult, error)
	Restart(ctx context.Context) (driver.UpResult, error)
	Down(ctx context.Context) (driver.DownResult, error)
	Doctor(ctx context.Context) (driver.DoctorReport, error)
	Screen(ctx context.Context) (string, error)
	ScreenANSI(ctx context.Context) (string, error)
	Snap(ctx context.Context, name string) (driver.SnapResult, error)
	Wait(ctx context.Context, pattern *regexp.Regexp, timeout time.Duration) (string, error)
	WaitCrumb(ctx context.Context, pattern *regexp.Regexp, timeout time.Duration) (string, error)
	AssertNow(ctx context.Context, spec driver.CheckSpec) (driver.CheckResult, error)
	WaitAssert(ctx context.Context, spec driver.CheckSpec, timeout time.Duration) (driver.CheckResult, error)
	WaitRegionGone(ctx context.Context, region driver.RegionSpec, timeout time.Duration) error
	SendKeys(ctx context.Context, keys ...string) error
	Type(ctx context.Context, text string) error
	QueryDB(ctx context.Context, query string) (string, error)
	Jenkins(ctx context.Context, path string) ([]byte, error)
	LogTail(n int) (string, error)
	Note(text string) error
	PanePID(ctx context.Context) (int, error)
	RunID() string
	StateDir() string
	HomeDir() string
	EvidenceDir() string
	DBPath() string
	SocketName() string
}

var _ DriverSession = (*driver.Session)(nil)

// SessionFactory constructs an isolated DriverSession for one scenario.
type SessionFactory func(cfg driver.Config, runID string) (DriverSession, error)

func defaultSessionFactory(cfg driver.Config, runID string) (DriverSession, error) {
	return driver.NewSession(cfg, runID)
}

// StartOption customizes a single scenario's driver.Config without affecting
// any other scenario in the suite.
type StartOption func(*driver.Config)

// WithConfigJSON overrides the scenario's isolated config.json contents.
func WithConfigJSON(raw string) StartOption {
	return func(cfg *driver.Config) {
		cfg.ConfigJSON = raw
	}
}

// WithSecondServer adds a second server entry in the scenario's isolated server.json.
func WithSecondServer(enabled bool) StartOption {
	return func(cfg *driver.Config) {
		cfg.SecondServer = enabled
	}
}

// WithTerminalSize overrides the scenario's private tmux pane dimensions.
func WithTerminalSize(cols, rows int) StartOption {
	return func(cfg *driver.Config) {
		cfg.Cols = cols
		cfg.Rows = rows
	}
}

// WithEditor sets EDITOR inside the scenario's private tmux pane.
func WithEditor(editor string) StartOption {
	return func(cfg *driver.Config) {
		cfg.Editor = editor
	}
}

// ScenarioContext owns one scenario's isolated process, private tmux server,
// HOME, configuration, SQLite database, evidence folder, health checks, and
// cleanup callbacks.
type ScenarioContext struct {
	SuiteRunID string
	Index      int
	Scenario   Scenario
	Env        EnvInfo
	BinaryPath string
	RepoRoot   string

	runID          string
	stateRoot      string
	evidRoot       string
	evidDir        string
	envOpts        EnvStartOptions
	envBackend     EnvironmentBackend
	sessionFactory SessionFactory
	stdout         io.Writer
	stderr         io.Writer

	session      DriverSession
	started      bool
	restartCount int
	cleanups     []func(context.Context) error
}

// RunID returns the scenario's unique isolated RUN identifier (used for the
// private tmux socket jtv-<RunID> and isolated state directory).
func (sc *ScenarioContext) RunID() string { return sc.runID }

// EvidenceDir returns the scenario's dedicated evidence directory.
func (sc *ScenarioContext) EvidenceDir() string {
	if sc.session != nil {
		return sc.session.EvidenceDir()
	}
	return sc.evidDir
}

// Session returns the active DriverSession, or nil before Start is called.
func (sc *ScenarioContext) Session() DriverSession { return sc.session }

// OwnedJobName returns a deterministic job name scoped exclusively to this
// suite and scenario so mutating scenarios can isolate Jenkins mutations.
func (sc *ScenarioContext) OwnedJobName(suffix string) string {
	clean := sanitizeSlug(suffix)
	if clean == "" {
		clean = "job"
	}
	return fmt.Sprintf("%s-%s", sc.runID, clean)
}

// DeferCleanup registers a scenario-scoped cleanup callback (for example,
// deleting an owned Jenkins job). Callbacks run in LIFO order before session
// teardown even on assertion failure, panic, or cancellation.
func (sc *ScenarioContext) DeferCleanup(fn func(context.Context) error) {
	if fn != nil {
		sc.cleanups = append(sc.cleanups, fn)
	}
}

// VerifyBaseline runs dev/smoke verification against the suite's owned Jenkins
// instance to confirm readiness and clean fixture state without mutating builds.
func (sc *ScenarioContext) VerifyBaseline(ctx context.Context) error {
	if sc.envBackend == nil {
		return errors.New("environment backend is not configured")
	}
	return sc.envBackend.Verify(ctx, sc.envOpts)
}

// Start launches a fresh isolated JenkTui process in a private terminal, runs
// the mandatory pre-drive health check (Doctor), and captures "before" screen
// evidence. To restart while retaining this scenario's state, call Restart.
func (sc *ScenarioContext) Start(ctx context.Context, opts ...StartOption) (driver.UpResult, error) {
	if sc.started {
		return driver.UpResult{}, errors.New("scenario session already started; use Restart to relaunch retaining state")
	}
	factory := sc.sessionFactory
	if factory == nil {
		factory = defaultSessionFactory
	}

	cfg := driver.Config{
		Repo:         sc.RepoRoot,
		BinaryPath:   sc.BinaryPath,
		JenkinsURL:   sc.Env.JenkinsURL,
		User:         sc.Env.User,
		Token:        sc.Env.Token,
		StateRoot:    sc.stateRoot,
		EvidenceRoot: sc.evidRoot,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	sess, err := factory(cfg, sc.runID)
	if err != nil {
		return driver.UpResult{}, fmt.Errorf("creating isolated session: %w", err)
	}
	sc.session = sess
	sc.started = true
	sc.evidDir = sess.EvidenceDir()

	res, err := sess.Up(ctx)
	if err != nil {
		return driver.UpResult{}, fmt.Errorf("starting isolated session: %w", err)
	}

	if _, err := sc.VerifyHealth(ctx, "before"); err != nil {
		return driver.UpResult{}, fmt.Errorf("pre-drive health check failed: %w", err)
	}
	if _, err := sess.Snap(ctx, "before"); err != nil {
		return driver.UpResult{}, fmt.Errorf("capturing before evidence: %w", err)
	}
	return res, nil
}

// Restart stops the current process in this scenario's private terminal and
// launches a fresh JenkTui process against the SAME isolated HOME (retaining
// this scenario's config.json, server.json, runs.db, and logs without leaking
// anything to other scenarios). It verifies health and captures evidence after
// restart.
func (sc *ScenarioContext) Restart(ctx context.Context) (driver.UpResult, error) {
	if sc.session == nil {
		return driver.UpResult{}, errors.New("cannot restart before Start")
	}
	sc.restartCount++
	beforeName := fmt.Sprintf("before-restart-%d", sc.restartCount)
	afterName := fmt.Sprintf("after-restart-%d", sc.restartCount)
	phase := fmt.Sprintf("restart-%d", sc.restartCount)

	_, _ = sc.session.Snap(ctx, beforeName)

	res, err := sc.session.Restart(ctx)
	if err != nil {
		return driver.UpResult{}, fmt.Errorf("restarting isolated session: %w", err)
	}
	if _, err := sc.VerifyHealth(ctx, phase); err != nil {
		return driver.UpResult{}, fmt.Errorf("post-restart health check failed: %w", err)
	}
	if _, err := sc.session.Snap(ctx, afterName); err != nil {
		return driver.UpResult{}, fmt.Errorf("capturing post-restart evidence: %w", err)
	}
	return res, nil
}

// VerifyHealth runs Session.Doctor, writes the report into the scenario's
// evidence directory (doctor-<phase>.txt), and fails if any check failed
// (including process crashes, panics, or router invariant violations).
func (sc *ScenarioContext) VerifyHealth(ctx context.Context, phase string) (driver.DoctorReport, error) {
	if sc.session == nil {
		return driver.DoctorReport{}, errors.New("cannot verify health before Start")
	}
	report, err := sc.session.Doctor(ctx)

	var buf bytes.Buffer
	report.Format(&buf)
	if evidDir := sc.EvidenceDir(); evidDir != "" {
		if mkErr := os.MkdirAll(evidDir, 0o700); mkErr == nil {
			name := fmt.Sprintf("doctor-%s.txt", sanitizeSlug(phase))
			_ = os.WriteFile(filepath.Join(evidDir, name), buf.Bytes(), 0o644)
		}
	}

	if err != nil {
		return report, fmt.Errorf("health check (%s): %w\n%s", phase, err, strings.TrimSpace(buf.String()))
	}
	if report.Failed() {
		return report, fmt.Errorf("health check (%s) failed:\n%s", phase, strings.TrimSpace(buf.String()))
	}
	return report, nil
}

// WaitUntilAbsent polls the live screen until pattern no longer matches.
// Useful for confirming a dialog closed before issuing the next keypress.
func (sc *ScenarioContext) WaitUntilAbsent(ctx context.Context, pattern *regexp.Regexp, timeout time.Duration) (string, error) {
	if sc.session == nil {
		return "", errors.New("cannot wait before Start")
	}
	if pattern == nil {
		return "", errors.New("pattern must not be nil")
	}
	if timeout <= 0 {
		timeout = driver.DefaultWaitTimeout
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		screen, err := sc.session.Screen(ctx)
		if err != nil {
			return "", err
		}
		if !pattern.MatchString(screen) {
			_ = sc.session.Note(fmt.Sprintf("absent ok: /%s/", pattern.String()))
			return screen, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("timed out after %s waiting for /%s/ to disappear", timeout, pattern.String())
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}

func newIsolatedScenarioExecutor(factory SessionFactory) ScenarioExecutor {
	if factory == nil {
		factory = defaultSessionFactory
	}
	return func(ctx context.Context, req ScenarioExecRequest) ScenarioResult {
		start := time.Now()
		runID := makeScenarioRunID(req.SuiteRunID, req.Index, req.Scenario.ID)
		stateRoot := filepath.Join(req.SuiteStateDir, "scenarios")
		evidRoot := filepath.Join(req.SuiteEvidDir, "scenarios")

		sc := &ScenarioContext{
			SuiteRunID:     req.SuiteRunID,
			Index:          req.Index,
			Scenario:       req.Scenario,
			Env:            req.Env,
			BinaryPath:     req.BinaryPath,
			RepoRoot:       req.RepoRoot,
			runID:          runID,
			stateRoot:      stateRoot,
			evidRoot:       evidRoot,
			evidDir:        filepath.Join(evidRoot, runID),
			envOpts:        req.EnvStartOptions,
			envBackend:     req.EnvBackend,
			sessionFactory: factory,
			stdout:         req.Stdout,
			stderr:         req.Stderr,
		}

		runErr := executeScenarioWithLifecycle(ctx, sc)
		res := ScenarioResult{
			ID:          req.Scenario.ID,
			Suite:       req.Scenario.Suite,
			Passed:      runErr == nil,
			DurationMS:  time.Since(start).Milliseconds(),
			EvidenceDir: sc.EvidenceDir(),
		}
		if runErr != nil {
			res.Error = runErr.Error()
		}
		return res
	}
}

func executeScenarioWithLifecycle(ctx context.Context, sc *ScenarioContext) (retErr error) {
	defer func() {
		if r := recover(); r != nil {
			retErr = errors.Join(retErr, fmt.Errorf("scenario panicked: %v", r))
		}

		teardownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		// Capture post-drive screen and health BEFORE running scenario cleanups
		// that may mutate the screen or Jenkins state, even when the scenario
		// body failed, appending any diagnostics after retErr so the original
		// failure is never replaced.
		if sc.session != nil && ctx.Err() == nil {
			if _, snapErr := sc.session.Snap(teardownCtx, "after"); snapErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("capturing after evidence: %w", snapErr))
			}
			if _, healthErr := sc.VerifyHealth(teardownCtx, "after"); healthErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("post-drive health check failed: %w", healthErr))
			}
		}

		// Run scenario-registered cleanup hooks in LIFO order (e.g., owned Jenkins jobs).
		for _, fn := range slices.Backward(sc.cleanups) {
			if err := fn(teardownCtx); err != nil {
				retErr = errors.Join(retErr, fmt.Errorf("scenario cleanup: %w", err))
			}
		}

		if sc.session != nil {
			if _, downErr := sc.session.Down(ctx); downErr != nil {
				retErr = errors.Join(retErr, fmt.Errorf("session teardown: %w", downErr))
			}

			if leakErr := verifyNoSensitiveEvidence(sc.EvidenceDir(), sc.Env.Token); leakErr != nil {
				retErr = errors.Join(retErr, leakErr)
			}
		}
	}()

	return sc.Scenario.Run(ctx, sc)
}

// verifyNoSensitiveEvidence guards that scenario or suite evidence directories
// never retain server.json, serialized api_token fields, or the actual per-run
// Jenkins token value in any regular file (regardless of extension). The token
// value is never included in any error message.
func verifyNoSensitiveEvidence(evidDir, token string) error {
	if evidDir == "" {
		return nil
	}
	if _, err := os.Stat(evidDir); os.IsNotExist(err) {
		return nil
	}

	var tokenBytes []byte
	if token != "" {
		tokenBytes = []byte(token)
	}

	var errs []error
	walkErr := filepath.WalkDir(evidDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.EqualFold(d.Name(), "server.json") {
			errs = append(errs, fmt.Errorf("sensitive file %s found in evidence directory", path))
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		if bytes.Contains(data, []byte(`"api_token"`)) {
			errs = append(errs, fmt.Errorf("sensitive field api_token found in evidence file %s", path))
		}
		if len(tokenBytes) > 0 && bytes.Contains(data, tokenBytes) {
			errs = append(errs, fmt.Errorf("sensitive Jenkins token value found in evidence file %s", path))
		}
		return nil
	})
	if walkErr != nil {
		errs = append(errs, fmt.Errorf("scanning evidence dir %s: %w", evidDir, walkErr))
	}
	return errors.Join(errs...)
}

// makeScenarioRunID produces a valid driver RUN ID ([A-Za-z0-9_-]+) short enough
// to keep private tmux socket paths (jtv-<runID>) well below Unix sun_path limits.
func makeScenarioRunID(suiteRunID string, index int, scenarioID string) string {
	suitePart := sanitizeSlug(suiteRunID)
	if len(suitePart) > 12 {
		suitePart = suitePart[len(suitePart)-12:]
	}
	if suitePart == "" {
		suitePart = "e2e"
	}
	scenPart := sanitizeSlug(scenarioID)
	if len(scenPart) > 14 {
		scenPart = scenPart[:14]
	}
	if scenPart == "" {
		scenPart = "case"
	}
	return fmt.Sprintf("%s-%02d-%s", suitePart, index, scenPart)
}

var nonSlugChars = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func sanitizeSlug(raw string) string {
	s := nonSlugChars.ReplaceAllString(strings.ToLower(strings.TrimSpace(raw)), "-")
	return strings.Trim(s, "-_")
}
