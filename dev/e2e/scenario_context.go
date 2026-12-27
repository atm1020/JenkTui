package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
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
	ObserveKeyTransition(ctx context.Context, key string, interim, finished driver.CheckSpec) (driver.TransitionResult, error)
	SendKeys(ctx context.Context, keys ...string) error
	Type(ctx context.Context, text string) error
	TypeRedacted(ctx context.Context, text string) error
	Resize(ctx context.Context, cols, rows int) error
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

// scenarioSession narrows the exploratory driver's observation capabilities.
type scenarioSession struct{ *driver.Session }

func (s scenarioSession) QueryDB(ctx context.Context, query string) (string, error) {
	return s.ObserveDB(ctx, query)
}

func (s scenarioSession) Jenkins(ctx context.Context, path string) ([]byte, error) {
	return s.ObserveJenkins(ctx, path)
}

func defaultSessionFactory(cfg driver.Config, runID string) (DriverSession, error) {
	sess, err := driver.NewSession(cfg, runID)
	if err != nil {
		return nil, err
	}
	return scenarioSession{sess}, nil
}

func diagnosticContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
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

// WithJenkinsURL overrides the loopback Jenkins endpoint for this scenario
// (for example, to route traffic through a scenario-owned FaultProxy).
func WithJenkinsURL(jenkinsURL string) StartOption {
	return func(cfg *driver.Config) {
		cfg.JenkinsURL = jenkinsURL
	}
}

// WithIsolatedNotifications strips DISPLAY/WAYLAND_DISPLAY and points
// DBUS_SESSION_BUS_ADDRESS at a nonexistent per-scenario socket so host
// notification services are never contacted.
func WithIsolatedNotifications() StartOption {
	return func(cfg *driver.Config) {
		cfg.IsolateNotifications = true
	}
}

// FaultProxyRequest captures non-sensitive request metadata observed by
// FaultProxy without recording tokens, header values, or request/response bodies.
type FaultProxyRequest struct {
	Method         string
	Path           string
	Status         int
	HasAuthHeader  bool
	HasCrumbHeader bool
}

type statusRecordingWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusRecordingWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// FaultProxy is a loopback reverse proxy forwarding to the suite Jenkins
// controller that lets a scenario inject controlled HTTP errors on specific
// paths and clear them to prove error recovery without touching shared Jenkins.
type FaultProxy struct {
	mu          sync.Mutex
	pathSubstr  string
	statusCode  int
	contentType string
	body        string
	requests    []FaultProxyRequest
	server      *httptest.Server
}

// URL returns the loopback base URL of the proxy.
func (p *FaultProxy) URL() string {
	return p.server.URL
}

// SetPathStatus causes requests whose URL path contains substr to return status.
func (p *FaultProxy) SetPathStatus(substr string, status int) {
	p.SetPathResponse(substr, status, "text/plain; charset=utf-8", fmt.Sprintf("controlled E2E fault HTTP %d", status))
}

// SetPathResponse causes requests whose URL path contains substr to return the
// given HTTP status, Content-Type, and synthetic response body.
func (p *FaultProxy) SetPathResponse(substr string, status int, contentType, body string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pathSubstr = substr
	p.statusCode = status
	p.contentType = contentType
	p.body = body
}

// Clear removes any active fault rule so all requests pass through to Jenkins.
func (p *FaultProxy) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pathSubstr = ""
	p.statusCode = 0
	p.contentType = ""
	p.body = ""
}

// ResetRequests clears recorded request metadata.
func (p *FaultProxy) ResetRequests() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.requests = nil
}

// Requests returns a snapshot of recorded non-sensitive request metadata.
func (p *FaultProxy) Requests() []FaultProxyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.requests)
}

// StartFaultProxy launches a scenario-owned loopback proxy targeting
// sc.Env.JenkinsURL and registers cleanup on scenario teardown.
func (sc *ScenarioContext) StartFaultProxy() (*FaultProxy, error) {
	target, err := url.Parse(sc.Env.JenkinsURL)
	if err != nil {
		return nil, fmt.Errorf("parsing suite Jenkins URL %q: %w", sc.Env.JenkinsURL, err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	fp := &FaultProxy{}
	fp.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fp.mu.Lock()
		substr := fp.pathSubstr
		status := fp.statusCode
		contentType := fp.contentType
		body := fp.body
		fp.mu.Unlock()

		rec := &statusRecordingWriter{ResponseWriter: w, status: http.StatusOK}
		if substr != "" && status != 0 && strings.Contains(r.URL.Path, substr) {
			if contentType != "" {
				rec.Header().Set("Content-Type", contentType)
			}
			rec.WriteHeader(status)
			_, _ = io.WriteString(rec, body)
		} else {
			rp.ServeHTTP(rec, r)
		}

		fp.mu.Lock()
		fp.requests = append(fp.requests, FaultProxyRequest{
			Method:         r.Method,
			Path:           r.URL.Path,
			Status:         rec.status,
			HasAuthHeader:  r.Header.Get("Authorization") != "",
			HasCrumbHeader: r.Header.Get("Jenkins-Crumb") != "",
		})
		fp.mu.Unlock()
	}))
	sc.DeferCleanup(func(context.Context) error {
		fp.server.Close()
		return nil
	})
	return fp, nil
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
	commandArgs    []string
	failFast       bool
	stdout         io.Writer
	stderr         io.Writer

	session       DriverSession
	recorder      *driver.MemoryRecorder
	started       bool
	restartCount  int
	cleanups      []func(context.Context) error
	skippedChecks []SkippedCheck
	lastCfg       driver.Config
	startedAt     time.Time
}

// SkipCheck records and returns true when checkID is declared in the
// scenario's SkippedChecks, allowing the scenario to skip that single assertion
// while continuing to execute all remaining mandatory checks.
func (sc *ScenarioContext) SkipCheck(checkID string) bool {
	for _, skip := range sc.Scenario.SkippedChecks {
		if skip.Check != checkID {
			continue
		}
		if !slices.ContainsFunc(sc.skippedChecks, func(s SkippedCheck) bool { return s.Check == checkID }) {
			sc.skippedChecks = append(sc.skippedChecks, skip)
			if sc.stdout != nil {
				fmt.Fprintf(sc.stdout, "e2e: skipped check %s (%s): %s\n", skip.Check, skip.Issue, skip.Reason)
			}
		}
		return true
	}
	return false
}

func (sc *ScenarioContext) unusedSkippedChecksError() error {
	var unused []string
	for _, declared := range sc.Scenario.SkippedChecks {
		if !slices.ContainsFunc(sc.skippedChecks, func(used SkippedCheck) bool { return used.Check == declared.Check }) {
			unused = append(unused, fmt.Sprintf("%s (%s)", declared.Check, declared.Issue))
		}
	}
	if len(unused) == 0 {
		return nil
	}
	return fmt.Errorf("scenario %q passed without consuming declared skipped check(s): %s; fix a typo in SkippedChecks or remove the stale skip", sc.Scenario.ID, strings.Join(unused, ", "))
}

type recorderSetter interface {
	SetRecorder(r driver.EventRecorder)
}

func (sc *ScenarioContext) ensureRecorder() *driver.MemoryRecorder {
	if sc.recorder == nil {
		sc.recorder = driver.NewMemoryRecorder(DefaultBundleSizeLimits().MaxEvents)
	}
	return sc.recorder
}

// Recorder returns the scenario's bounded in-memory event recorder.
func (sc *ScenarioContext) Recorder() *driver.MemoryRecorder {
	return sc.ensureRecorder()
}

// RecordPrecondition records a declarative precondition check with optional expected/actual values.
func (sc *ScenarioContext) RecordPrecondition(name, expected, actual string, err error) {
	ev := driver.RecordedEvent{
		Kind:     driver.EventPrecondition,
		Name:     name,
		Expected: expected,
		Actual:   actual,
		Outcome:  driver.OutcomeOK,
	}
	if err != nil {
		ev.Outcome = driver.OutcomeFailed
		ev.Error = err.Error()
	}
	sc.ensureRecorder().Record(ev)
}

// RecordAssertion records a declarative assertion check with expected/actual values.
func (sc *ScenarioContext) RecordAssertion(name, expected, actual string, err error) {
	ev := driver.RecordedEvent{
		Kind:     driver.EventAssert,
		Name:     name,
		Expected: expected,
		Actual:   actual,
		Outcome:  driver.OutcomeOK,
	}
	if err != nil {
		ev.Outcome = driver.OutcomeFailed
		ev.Error = err.Error()
	}
	sc.ensureRecorder().Record(ev)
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

// TypeDisposableToken types the suite-owned disposable Jenkins token into the
// focused masked input without logging the plaintext value to transcripts or
// failure bundles.
func (sc *ScenarioContext) TypeDisposableToken(ctx context.Context) error {
	if sc.session == nil {
		return errors.New("cannot type disposable token before Start")
	}
	if sc.Env.Token == "" {
		return errors.New("missing disposable Jenkins token in environment info")
	}
	return sc.session.TypeRedacted(ctx, sc.Env.Token)
}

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

// PrepareEditorScript writes a disposable executable script under the scenario's
// isolated state directory and registers its removal on teardown.
func (sc *ScenarioContext) PrepareEditorScript(script string) (string, error) {
	if sc.stateRoot == "" {
		return "", errors.New("scenario stateRoot is not configured")
	}
	if err := os.MkdirAll(sc.stateRoot, 0o700); err != nil {
		return "", fmt.Errorf("creating editor temp parent: %w", err)
	}
	dir, err := os.MkdirTemp(sc.stateRoot, "editor-*")
	if err != nil {
		return "", fmt.Errorf("creating disposable editor dir: %w", err)
	}
	path := filepath.Join(dir, "edit.sh")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("writing disposable editor script: %w", err)
	}
	sc.DeferCleanup(func(context.Context) error {
		return os.RemoveAll(dir)
	})
	return path, nil
}

// RegisterBuildCleanup registers a teardown hook that stops buildNumber on the
// suite-owned Jenkins controller if it is still running when the scenario ends.
func (sc *ScenarioContext) RegisterBuildCleanup(jobURLPath string, buildNumber int64) {
	if buildNumber <= 0 || sc.Env.JenkinsURL == "" || !strings.HasPrefix(jobURLPath, "/job/") {
		return
	}
	baseURL := strings.TrimRight(sc.Env.JenkinsURL, "/")
	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}
	token := sc.Env.Token
	sc.DeferCleanup(func(ctx context.Context) error {
		return stopSuiteBuildIfRunning(ctx, baseURL, user, token, jobURLPath, buildNumber)
	})
}

func stopSuiteBuildIfRunning(ctx context.Context, baseURL, user, token, jobURLPath string, buildNumber int64) error {
	jar, _ := cookiejar.New(nil)
	client := &http.Client{Jar: jar, Timeout: 10 * time.Second}
	jobPath := strings.TrimRight(jobURLPath, "/")
	apiURL := fmt.Sprintf("%s%s/%d/api/json?tree=building,result", baseURL, jobPath, buildNumber)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.SetBasicAuth(user, token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("checking build #%d before cleanup: %w", buildNumber, err)
	}
	body, readErr := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if readErr != nil || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("checking build #%d before cleanup returned HTTP %d", buildNumber, resp.StatusCode)
	}
	var state struct {
		Building bool   `json:"building"`
		Result   string `json:"result"`
	}
	if err := json.Unmarshal(body, &state); err != nil {
		return fmt.Errorf("decoding build #%d state before cleanup: %w", buildNumber, err)
	}
	if !state.Building && state.Result != "" {
		return nil
	}

	crumbField, crumbVal := fetchSuiteCrumb(ctx, client, baseURL, user, token)
	stopURL := fmt.Sprintf("%s%s/%d/stop", baseURL, jobPath, buildNumber)
	stopReq, err := http.NewRequestWithContext(ctx, http.MethodPost, stopURL, nil)
	if err != nil {
		return err
	}
	if token != "" {
		stopReq.SetBasicAuth(user, token)
	}
	if crumbField != "" && crumbVal != "" {
		stopReq.Header.Set(crumbField, crumbVal)
	}
	stopResp, err := client.Do(stopReq)
	if err != nil {
		return fmt.Errorf("stopping build #%d during cleanup: %w", buildNumber, err)
	}
	_ = stopResp.Body.Close()
	if stopResp.StatusCode >= 400 && stopResp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("stopping build #%d during cleanup returned HTTP %d", buildNumber, stopResp.StatusCode)
	}
	return nil
}

func fetchSuiteCrumb(ctx context.Context, client *http.Client, baseURL, user, token string) (string, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/crumbIssuer/api/json", nil)
	if err != nil {
		return "", ""
	}
	if token != "" {
		req.SetBasicAuth(user, token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}
	var crumb struct {
		CrumbRequestField string `json:"crumbRequestField"`
		Crumb             string `json:"crumb"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&crumb); err != nil {
		return "", ""
	}
	return crumb.CrumbRequestField, crumb.Crumb
}

// VerifyBaseline runs dev/smoke verification against the suite's owned Jenkins
// instance to confirm readiness and clean fixture state without mutating builds.
func (sc *ScenarioContext) VerifyBaseline(ctx context.Context) error {
	start := time.Now()
	if sc.envBackend == nil {
		err := errors.New("environment backend is not configured")
		sc.ensureRecorder().Record(driver.RecordedEvent{
			Kind:       driver.EventPrecondition,
			Name:       "verify_baseline",
			Expected:   "clean smoke fixture baseline",
			Outcome:    driver.OutcomeFailed,
			Error:      err.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return err
	}
	err := sc.envBackend.Verify(ctx, sc.envOpts)
	ev := driver.RecordedEvent{
		Kind:       driver.EventPrecondition,
		Name:       "verify_baseline",
		Target:     string(sc.Scenario.SeedProfile),
		Expected:   "clean smoke fixture baseline",
		Outcome:    driver.OutcomeOK,
		DurationMS: time.Since(start).Milliseconds(),
	}
	if err != nil {
		ev.Outcome = driver.OutcomeFailed
		ev.Error = err.Error()
	}
	sc.ensureRecorder().Record(ev)
	return err
}

// Start launches a fresh isolated JenkTui process in a private terminal, runs
// the mandatory pre-drive health check (Doctor), and captures "before" screen
// evidence. To restart while retaining this scenario's state, call Restart.
func (sc *ScenarioContext) Start(ctx context.Context, opts ...StartOption) (driver.UpResult, error) {
	start := time.Now()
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
	sc.lastCfg = cfg

	sess, err := factory(cfg, sc.runID)
	if err != nil {
		sc.ensureRecorder().Record(driver.RecordedEvent{
			Kind:       driver.EventLifecycle,
			Name:       "up",
			Outcome:    driver.OutcomeFailed,
			Error:      err.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return driver.UpResult{}, fmt.Errorf("creating isolated session: %w", err)
	}
	sc.session = sess
	sc.started = true
	sc.evidDir = sess.EvidenceDir()
	if setter, ok := sess.(recorderSetter); ok {
		setter.SetRecorder(sc.ensureRecorder())
	}

	res, err := sess.Up(ctx)
	if err != nil {
		sc.ensureRecorder().Record(driver.RecordedEvent{
			Kind:       driver.EventLifecycle,
			Name:       "up",
			Outcome:    driver.OutcomeForError(err),
			Error:      err.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return driver.UpResult{}, fmt.Errorf("starting isolated session: %w", err)
	}
	sc.ensureRecorder().Record(driver.RecordedEvent{
		Kind:       driver.EventLifecycle,
		Name:       "up",
		Actual:     res.State,
		Outcome:    driver.OutcomeOK,
		DurationMS: time.Since(start).Milliseconds(),
	})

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
	start := time.Now()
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

	ev := driver.RecordedEvent{
		Kind:       driver.EventPrecondition,
		Name:       "doctor",
		Target:     phase,
		Expected:   "all doctor health checks passing",
		Outcome:    driver.OutcomeOK,
		DurationMS: time.Since(start).Milliseconds(),
	}
	if err != nil {
		ev.Outcome = driver.OutcomeFailed
		ev.Error = err.Error()
		sc.ensureRecorder().Record(ev)
		return report, fmt.Errorf("health check (%s): %w\n%s", phase, err, strings.TrimSpace(buf.String()))
	}
	if report.Failed() {
		ev.Outcome = driver.OutcomeFailed
		ev.Error = "doctor found failures"
		sc.ensureRecorder().Record(ev)
		return report, fmt.Errorf("health check (%s) failed:\n%s", phase, strings.TrimSpace(buf.String()))
	}
	sc.ensureRecorder().Record(ev)
	return report, nil
}

// WaitUntilAbsent polls the live screen until pattern no longer matches.
// Useful for confirming a dialog closed before issuing the next keypress.
func (sc *ScenarioContext) WaitUntilAbsent(ctx context.Context, pattern *regexp.Regexp, timeout time.Duration) (string, error) {
	start := time.Now()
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
			sc.ensureRecorder().Record(driver.RecordedEvent{
				Kind:       driver.EventWait,
				Name:       "wait_absent",
				Expected:   "absent /" + pattern.String() + "/",
				Outcome:    driver.OutcomeCanceled,
				Error:      err.Error(),
				DurationMS: time.Since(start).Milliseconds(),
			})
			return "", err
		}
		screen, err := sc.session.Screen(ctx)
		if err != nil {
			sc.ensureRecorder().Record(driver.RecordedEvent{
				Kind:       driver.EventWait,
				Name:       "wait_absent",
				Expected:   "absent /" + pattern.String() + "/",
				Outcome:    driver.OutcomeForError(err),
				Error:      err.Error(),
				DurationMS: time.Since(start).Milliseconds(),
			})
			return "", err
		}
		if !pattern.MatchString(screen) {
			_ = sc.session.Note(fmt.Sprintf("absent ok: /%s/", pattern.String()))
			sc.ensureRecorder().Record(driver.RecordedEvent{
				Kind:       driver.EventWait,
				Name:       "wait_absent",
				Expected:   "absent /" + pattern.String() + "/",
				Outcome:    driver.OutcomeOK,
				DurationMS: time.Since(start).Milliseconds(),
			})
			return screen, nil
		}
		if time.Now().After(deadline) {
			err := fmt.Errorf("timed out after %s waiting for /%s/ to disappear", timeout, pattern.String())
			sc.ensureRecorder().Record(driver.RecordedEvent{
				Kind:       driver.EventWait,
				Name:       "wait_absent",
				Expected:   "absent /" + pattern.String() + "/",
				Actual:     "pattern still visible",
				Outcome:    driver.OutcomeTimeout,
				Error:      err.Error(),
				DurationMS: time.Since(start).Milliseconds(),
			})
			return "", err
		}
		select {
		case <-ctx.Done():
			err := ctx.Err()
			sc.ensureRecorder().Record(driver.RecordedEvent{
				Kind:       driver.EventWait,
				Name:       "wait_absent",
				Expected:   "absent /" + pattern.String() + "/",
				Outcome:    driver.OutcomeCanceled,
				Error:      err.Error(),
				DurationMS: time.Since(start).Milliseconds(),
			})
			return "", err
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
			commandArgs:    slices.Clone(req.CommandArgs),
			failFast:       req.FailFast,
			stdout:         req.Stdout,
			stderr:         req.Stderr,
		}

		runErr, expected := executeScenarioWithLifecycle(ctx, sc)
		res := ScenarioResult{
			ID:              req.Scenario.ID,
			Suite:           req.Scenario.Suite,
			Passed:          runErr == nil,
			ExpectedFailure: expected,
			SkippedChecks:   slices.Clone(sc.skippedChecks),
			DurationMS:      time.Since(start).Milliseconds(),
			EvidenceDir:     sc.EvidenceDir(),
		}
		if runErr != nil {
			res.Error = runErr.Error()
		}
		return res
	}
}

func executeScenarioWithLifecycle(ctx context.Context, sc *ScenarioContext) (retErr error, expected bool) {
	sc.startedAt = time.Now().UTC()
	defer func() {
		if r := recover(); r != nil {
			retErr = errors.Join(retErr, fmt.Errorf("scenario panicked: %v", r))
		}

		teardownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()

		// Record the event sequence cutoff right when the scenario itself
		// fails (or panics) so post-failure "after" snap/doctor events do not
		// pollute last_passing_step or failed_step.
		var failureCutoffSeq int
		var frameHistory driver.FrameHistory
		markFailure := func() {
			if failureCutoffSeq != 0 {
				return // Already captured the boundary at the first failure.
			}
			if source, ok := sc.session.(interface{ RecentFrames() driver.FrameHistory }); ok {
				frameHistory = source.RecentFrames()
			}
			if sc.recorder != nil {
				failureCutoffSeq = sc.recorder.LastSeq()
			}
			if failureCutoffSeq == 0 {
				failureCutoffSeq = -1 // No events preceded the failure.
			}
		}
		if retErr != nil {
			markFailure()
		}

		// Capture post-drive screen and health BEFORE running scenario cleanups
		// that may mutate the screen or Jenkins state, even when the scenario
		// body failed, appending any diagnostics after retErr so the original
		// failure is never replaced.
		var (
			afterDoc    *driver.DoctorReport
			afterDocErr error
		)
		if sc.session != nil && ctx.Err() == nil {
			if _, snapErr := sc.session.Snap(teardownCtx, "after"); snapErr != nil {
				markFailure()
				retErr = errors.Join(retErr, fmt.Errorf("capturing after evidence: %w", snapErr))
			}
			docRep, healthErr := sc.VerifyHealth(teardownCtx, "after")
			afterDoc = &docRep
			afterDocErr = healthErr
			if healthErr != nil {
				markFailure()
				retErr = errors.Join(retErr, fmt.Errorf("post-drive health check failed: %w", healthErr))
			}
		}

		// On any failure, collect an agent-ready, sanitized failure bundle
		// BEFORE cleanup hooks or teardown mutate/remove state. Collection
		// errors never mask or replace the original failure.
		if retErr != nil {
			if evidDir := sc.EvidenceDir(); evidDir != "" {
				realHome, _ := os.UserHomeDir()
				bundleDir := filepath.Join(evidDir, BundleDirName)
				var extraSecrets []string
				if sc.lastCfg.Token != "" && sc.lastCfg.Token != sc.Env.Token {
					extraSecrets = append(extraSecrets, sc.lastCfg.Token)
				}
				if _, colErr := CollectFailureBundle(teardownCtx, BundleCollectRequest{
					BundleDir:     bundleDir,
					Scenario:      sc.Scenario,
					SuiteRunID:    sc.SuiteRunID,
					ScenarioRunID: sc.runID,
					Index:         sc.Index,
					Env:           sc.Env,
					EnvImage:      sc.Env.Image,
					BinaryPath:    sc.BinaryPath,
					RepoRoot:      sc.RepoRoot,
					RealHome:      realHome,
					Terminal: BundleTerminalInfo{
						Cols:         sc.lastCfg.Cols,
						Rows:         sc.lastCfg.Rows,
						Term:         "xterm-256color",
						ColorTerm:    "truecolor",
						SecondServer: sc.lastCfg.SecondServer,
						HasEditor:    sc.lastCfg.Editor != "",
					},
					CommandArgs:      sc.commandArgs,
					FailFast:         sc.failFast,
					Timeout:          sc.envOpts.Timeout,
					PollInterval:     sc.envOpts.PollInterval,
					StartedAt:        sc.startedAt,
					FailedAt:         time.Now().UTC(),
					OriginalError:    retErr,
					Session:          sc.session,
					Recorder:         sc.recorder,
					FrameHistory:     frameHistory,
					FailureCutoffSeq: failureCutoffSeq,
					DoctorReport:     afterDoc,
					DoctorErr:        afterDocErr,
					ExtraSecrets:     extraSecrets,
				}); colErr != nil {
					retErr = errors.Join(retErr, fmt.Errorf("collecting failure bundle: %w", colErr))
				}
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
		// Diagnostics, cancellation and cleanup errors must never be waived.
		if expected {
			expected = ctx.Err() == nil && sc.Scenario.Exception.Failure.matches(retErr)
		}
	}()

	const scenarioRunLimit = 5 * time.Minute
	runCtx, cancel := context.WithTimeout(ctx, scenarioRunLimit)
	defer cancel()
	retErr = errors.Join(sc.Scenario.Run(runCtx, sc), runCtx.Err())
	if retErr == nil {
		retErr = sc.unusedSkippedChecksError()
	}
	x := sc.Scenario.Exception
	return retErr, x != nil && x.Failure != nil && x.Failure.matches(retErr)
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
