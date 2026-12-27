package driver

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atm1020/jenktui/src/jenkinshttp"
	_ "modernc.org/sqlite"
)

const (
	tmuxConfig  = "set -g remain-on-exit on\nset -g history-limit 10000\nset -g default-terminal tmux-256color\nset -g set-clipboard on\n"
	evidDirMode = 0o700
)

// readyPattern: the home splash shows the Jenkins version only after an
// authenticated round-trip; with several servers and no last_server_id the
// app opens the startup server picker instead. Terminals smaller than the
// minimum supported size render the resize guard immediately (it may wrap
// across lines on very narrow terminals such as 20x20).
var (
	readyPattern    = regexp.MustCompile(`Jenkins +[0-9]+\.[0-9]+|Select Jenkins server|Terminal\s+too\s+small`)
	tooSmallPattern = regexp.MustCompile(`Terminal\s+too\s+small`)
)

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// Session is one RUN: an isolated HOME, a binary, a private tmux server, and
// an evidence folder that outlives it. Multiple processes (e.g. a Go test and
// the jt CLI) can construct a Session for the same StateRoot, EvidenceRoot, and
// RunID to operate the same live terminal instance.
type Session struct {
	cfg      Config
	run      string
	state    string
	home     string
	bin      string
	evid     string
	data     string
	sock     string
	recorder atomic.Pointer[eventRecorderBox]
	history  frameHistory
}

// UpResult describes a newly launched and ready JenkTui session.
type UpResult struct {
	RunID       string
	State       string
	EvidenceDir string
	BinaryPath  string
}

// DoctorCheck is one pass/fail check produced by Session.Doctor.
type DoctorCheck struct {
	OK          bool
	Description string
}

// DoctorReport holds the structured result of Session.Doctor.
type DoctorReport struct {
	Checks []DoctorCheck
	Info   []string
}

// Failed reports whether any check in the report failed.
func (r DoctorReport) Failed() bool {
	for _, c := range r.Checks {
		if !c.OK {
			return true
		}
	}
	return false
}

// Format writes the report in the traditional ok/FAIL/info line format.
func (r DoctorReport) Format(w io.Writer) {
	for _, c := range r.Checks {
		if c.OK {
			fmt.Fprintf(w, "ok   %s\n", c.Description)
		} else {
			fmt.Fprintf(w, "FAIL %s\n", c.Description)
		}
	}
	for _, line := range r.Info {
		fmt.Fprintf(w, "info %s\n", line)
	}
}

// DownResult summarizes teardown artifacts and any non-fatal warnings.
type DownResult struct {
	RunID       string
	EvidenceDir string
	Warnings    []string
}

// NewSession validates runID and cfg and returns a handle to that RUN.
// It does not start or modify any process or directory until lifecycle methods are called.
func NewSession(cfg Config, runID string) (*Session, error) {
	if err := ValidateRunID(runID); err != nil {
		return nil, err
	}
	norm, err := NormalizeConfig(cfg)
	if err != nil {
		return nil, err
	}
	state := filepath.Join(norm.StateRoot, runID)
	home := filepath.Join(state, "home")
	bin := filepath.Join(state, "jenktui")
	if norm.BinaryPath != "" {
		bin = norm.BinaryPath
	}
	return &Session{
		cfg:   norm,
		run:   runID,
		state: state,
		home:  home,
		bin:   bin,
		evid:  filepath.Join(norm.EvidenceRoot, runID),
		data:  filepath.Join(home, ".local", "share", "JenkTui"),
		sock:  "jtv-" + runID,
	}, nil
}

// RunID returns the RUN identifier for this session.
func (s *Session) RunID() string { return s.run }

// Config returns a copy of the normalized session configuration.
func (s *Session) Config() Config { return s.cfg }

// StateDir returns the isolated per-RUN state directory deleted by Down.
func (s *Session) StateDir() string { return s.state }

// HomeDir returns the isolated $HOME directory used by JenkTui.
func (s *Session) HomeDir() string { return s.home }

// BinaryPath returns the JenkTui binary path configured for this session.
func (s *Session) BinaryPath() string { return s.bin }

// EvidenceDir returns the evidence directory preserved across Down.
func (s *Session) EvidenceDir() string { return s.evid }

// DataDir returns the isolated JenkTui XDG data directory.
func (s *Session) DataDir() string { return s.data }

// SocketName returns the private tmux socket name (jtv-<RunID>).
func (s *Session) SocketName() string { return s.sock }

// LogPath returns the isolated jenktui.log path.
func (s *Session) LogPath() string { return filepath.Join(s.data, "logs", "jenktui.log") }

// DBPath returns the isolated runs.db path.
func (s *Session) DBPath() string { return filepath.Join(s.data, "runs.db") }

func (s *Session) tmux(ctx context.Context, args ...string) (string, error) {
	return s.runTmux(ctx, false, args...)
}

func (s *Session) runTmux(ctx context.Context, sensitive bool, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "tmux", append([]string{"-L", s.sock}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// tmux may echo invalid key arguments in its diagnostics.
		if sensitive {
			return "", fmt.Errorf("tmux %s: %w", args[0], err)
		}
		return "", fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// Alive reports whether this RUN's private tmux server currently has the jt session.
func (s *Session) Alive(ctx context.Context) bool {
	_, err := s.tmux(ctx, "has-session", "-t", "jt")
	return err == nil
}

func (s *Session) needAlive(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.Alive(ctx) {
		return fmt.Errorf("%w: no instance for RUN=%s", ErrNotRunning, s.run)
	}
	return nil
}

func (s *Session) needRunning(ctx context.Context) error {
	if err := s.needAlive(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.PaneDead(ctx) {
		return fmt.Errorf("%w: pane for RUN=%s is dead", ErrPaneDead, s.run)
	}
	return nil
}

func (s *Session) paneValue(ctx context.Context, format string) string {
	out, err := s.tmux(ctx, "display", "-p", "-t", "jt", format)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// PaneDead reports whether the tmux pane's process has exited (or is unreachable).
func (s *Session) PaneDead(ctx context.Context) bool {
	return s.paneValue(ctx, "#{pane_dead}") != "0"
}

func (s *Session) plainScreen(ctx context.Context) (string, error) {
	return s.captureScreen(ctx, false)
}

func (s *Session) captureScreen(ctx context.Context, styled bool) (string, error) {
	args := []string{"capture-pane", "-p", "-t", "jt"}
	if styled {
		args = append(args, "-e")
	}
	raw, err := s.tmux(ctx, args...)
	if err == nil {
		raw = expandMarginTabs(raw, s.cfg.Cols)
		s.history.add(HistoryKindFrame, raw)
	}
	return raw, err
}

// RecentFrames returns the bounded in-memory history. It contains raw screens.
func (s *Session) RecentFrames() FrameHistory { return s.history.snapshot() }

// PasteBuffer returns the current paste buffer from this session's private tmux
// server, allowing tests to inspect OSC 52 clipboard writes without touching
// the host clipboard.
func (s *Session) PasteBuffer(ctx context.Context) (string, error) {
	return s.tmux(ctx, "show-buffer")
}

// appendTranscript ensures the evidence directory exists (mode 0700) and appends
// raw content to transcript.log, surfacing any filesystem error to the caller.
func (s *Session) appendTranscript(content string) error {
	if err := os.MkdirAll(s.evid, evidDirMode); err != nil {
		return fmt.Errorf("create evidence dir: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(s.evid, "transcript.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open transcript: %w", err)
	}
	_, writeErr := f.WriteString(content)
	closeErr := f.Close()
	return errors.Join(writeErr, closeErr)
}

// transcriptf timestamps an action line into the evidence transcript.
func (s *Session) transcriptf(format string, args ...any) error {
	return s.appendTranscript(fmt.Sprintf("%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...)))
}

// JenkinsGet performs an authenticated GET against the configured local Jenkins.
func (s *Session) JenkinsGet(ctx context.Context, path string) (int, []byte, error) {
	return s.jenkinsGet(ctx, path, nil)
}

func (s *Session) jenkinsGet(ctx context.Context, path string, redirect func(*http.Request, []*http.Request) error) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.JenkinsURL+path, nil)
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(s.cfg.User, s.cfg.Token)
	client, err := s.jenkinsClient()
	if err != nil {
		return 0, nil, err
	}
	client.CheckRedirect = redirect
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return resp.StatusCode, body, err
}

func (s *Session) jenkinsStatus(ctx context.Context, path string) int {
	code, _, _ := s.JenkinsGet(ctx, path)
	return code
}

type serverEntry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	JenkinsURL string `json:"jenkins_url"`
	Username   string `json:"username"`
	APIToken   string `json:"api_token"`
	CACertPath string `json:"ca_cert_path,omitempty"`
}

func (s *Session) serverEntry(id, name string) serverEntry {
	return serverEntry{id, name, s.cfg.JenkinsURL, s.cfg.User, s.cfg.Token, s.cfg.CACertPath}
}

func (s *Session) serverJSON() ([]byte, error) {
	servers := []serverEntry{s.serverEntry("local", "Local")}
	if s.cfg.SecondServer {
		servers = append(servers, s.serverEntry("local-b", "Local B"))
	}
	return json.Marshal(map[string]any{"servers": servers})
}

// jenkinsClient builds the probe client the same way the app does, so the
// driver cannot reach an instance the app under test would reject.
func (s *Session) jenkinsClient() (*http.Client, error) {
	return jenkinshttp.New(jenkinshttp.Options{CACertPath: s.cfg.CACertPath})
}

// Up prepares the JenkTui binary (building into isolated state by default, or
// using Config.BinaryPath when supplied), writes isolated config, starts the
// private tmux server, and waits for the home or server-picker screen.
//
// Cleanup contract on error:
//   - If ctx is cancelled after tmux starts (or window-size/initial transcript
//     setup fails), Up kills the private tmux server immediately so no orphan
//     process remains, while leaving state/logs intact for post-mortem inspection.
//   - If startup fails because the app exits early (ErrPaneDead) or times out
//     waiting for readiness (ErrTimeout), the private tmux server (remain-on-exit)
//     and isolated state remain alive so callers can inspect Screen, LogTail, or
//     Doctor.
//   - If Up fails during build or file setup, partial state directories may exist.
//
// In all failure paths (except ErrAlreadyRunning), callers should still call Down
// to archive evidence, stop any remaining tmux server, and remove isolated state.
func (s *Session) Up(ctx context.Context) (UpResult, error) {
	if err := ctx.Err(); err != nil {
		return UpResult{}, err
	}
	if s.Alive(ctx) {
		return UpResult{}, fmt.Errorf("%w: RUN=%s already running", ErrAlreadyRunning, s.run)
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		return UpResult{}, errors.New("tmux not installed")
	}
	if code, _, err := s.JenkinsGet(ctx, "/api/json"); code != http.StatusOK {
		if err != nil {
			return UpResult{}, fmt.Errorf("cannot reach jenkins at %s: %w (start it: task jenkins:lts, or task jenkins:tls for https; seed: task seed)", s.cfg.JenkinsURL, err)
		}
		return UpResult{}, fmt.Errorf("jenkins at %s answered HTTP %d (start it: task jenkins:lts; seed: task seed)", s.cfg.JenkinsURL, code)
	}

	cfgDir := filepath.Join(s.home, ".config", "JenkTui")
	for _, dir := range []string{cfgDir, s.evid} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return UpResult{}, err
		}
	}
	for _, dir := range []string{s.state, s.home} {
		if err := os.Chmod(dir, 0o700); err != nil {
			return UpResult{}, err
		}
	}

	if s.cfg.BinaryPath == "" {
		if _, err := BuildBinary(ctx, s.cfg.Repo, s.bin); err != nil {
			return UpResult{}, err
		}
	}

	servers, err := s.serverJSON()
	if err != nil {
		return UpResult{}, err
	}
	tmuxConf := filepath.Join(s.state, "tmux.conf")
	files := map[string][]byte{
		filepath.Join(cfgDir, "server.json"):  servers,
		filepath.Join(cfgDir, "config.json"):  []byte(s.cfg.ConfigJSON + "\n"),
		tmuxConf:                              []byte(tmuxConfig),
		filepath.Join(s.state, "binary-path"): []byte(resolvePath(s.bin) + "\n"),
	}
	for path, content := range files {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			return UpResult{}, err
		}
	}

	// tmux runs the argv directly (no shell), so paths need no quoting.
	appCmd := s.appCommand()
	args := []string{
		"-f", tmuxConf, "new-session", "-d", "-s", "jt",
		"-x", fmt.Sprint(s.cfg.Cols), "-y", fmt.Sprint(s.cfg.Rows),
	}
	if _, err := s.tmux(ctx, append(args, appCmd...)...); err != nil {
		return UpResult{}, err
	}
	// Pin the pane at Cols x Rows so a human attaching to watch cannot
	// resize the app the agent is reading. (tmux 3.4 crashes when this is set
	// in the config file, so set it on the live server.)
	if _, err := s.tmux(ctx, "set", "-g", "window-size", "manual"); err != nil {
		s.killServer()
		return UpResult{}, err
	}
	if s.cfg.Repo != "" {
		if describe, err := exec.CommandContext(ctx, "git", "-C", s.cfg.Repo, "describe", "--always", "--dirty").Output(); err == nil {
			_ = os.WriteFile(filepath.Join(s.evid, "build.txt"), describe, 0o644)
		}
	}
	if err := s.transcriptf("up: %s (HOME=%s, %dx%d, jenkins=%s, ca=%s)", s.bin, s.home, s.cfg.Cols, s.cfg.Rows, s.cfg.JenkinsURL, orNone(s.cfg.CACertPath)); err != nil {
		s.killServer()
		return UpResult{}, err
	}

	screen, err := s.waitFor(ctx, readyPattern, s.cfg.ReadyTimeout, false)
	if err != nil {
		if ctx.Err() != nil {
			// Caller cancelled launch; stop the private tmux server so we don't
			// leave an orphan process behind. Logs/state stay intact for Down.
			s.killServer()
			return UpResult{}, err
		}
		return UpResult{}, fmt.Errorf("app did not reach the home view (%w)", err)
	}
	state := "home"
	switch {
	case strings.Contains(screen, "Select Jenkins server"):
		state = "server-picker"
	case tooSmallPattern.MatchString(screen):
		state = "terminal-too-small"
	}
	if err := s.transcriptf("ready: %s", state); err != nil {
		return UpResult{}, err
	}
	return UpResult{
		RunID:       s.run,
		State:       state,
		EvidenceDir: s.evid,
		BinaryPath:  s.bin,
	}, nil
}

// Doctor performs a read-only health check of the session, its log, and Jenkins.
// If ctx is cancelled before or during the check, Doctor returns ctx.Err().
// Otherwise, when any check fails, it returns the populated report alongside
// ErrDoctorFailed.
func (s *Session) Doctor(ctx context.Context) (DoctorReport, error) {
	if err := ctx.Err(); err != nil {
		return DoctorReport{}, err
	}
	var report DoctorReport
	check := func(ok bool, desc string) {
		report.Checks = append(report.Checks, DoctorCheck{OK: ok, Description: desc})
	}
	info := func(format string, args ...any) {
		report.Info = append(report.Info, fmt.Sprintf(format, args...))
	}

	alive := s.Alive(ctx)
	if err := ctx.Err(); err != nil {
		return report, err
	}
	check(alive, "tmux server "+s.sock+" has session")
	if alive {
		dead := s.paneValue(ctx, "#{pane_dead}")
		if err := ctx.Err(); err != nil {
			return report, err
		}
		check(dead == "0", fmt.Sprintf("app process still running (pane_dead=%s)", dead))
		if runtime.GOOS == "linux" {
			pid := s.paneValue(ctx, "#{pane_pid}")
			if err := ctx.Err(); err != nil {
				return report, err
			}
			exe, readErr := os.Readlink("/proc/" + pid + "/exe")
			expected := s.expectedBinary()
			if readErr != nil {
				check(false, fmt.Sprintf("pane runs our binary (%v)", readErr))
			} else {
				check(exe != "" && exe == expected, fmt.Sprintf("pane runs our binary (%s)", exe))
			}
		} else {
			info("pane binary check skipped (needs /proc)")
		}
	}
	st, err := os.Stat(filepath.Join(s.home, ".config", "JenkTui"))
	check(err == nil && st.IsDir(), fmt.Sprintf("isolated HOME exists (%s)", s.home))
	logData, err := os.ReadFile(s.LogPath())
	check(err == nil && len(logData) > 0, "app log written under isolated HOME")
	check(!regexp.MustCompile(`panic|fatal error`).Match(logData), "no panic in jenktui.log")
	check(!hasRouterBug(logData), "no router bug in jenktui.log")
	if len(logData) > 0 {
		// The router logs every bounded-history eviction at ERRO.
		info("%d ERRO lines in jenktui.log (router evictions are normal; read others with: jt log %s 200)",
			bytes.Count(logData, []byte("ERRO")), s.run)
	}
	code, _, getErr := s.JenkinsGet(ctx, "/api/json")
	if err := ctx.Err(); err != nil {
		return report, err
	}
	check(code == http.StatusOK, fmt.Sprintf("Jenkins %s auth OK (HTTP %d)", s.cfg.JenkinsURL, code))
	if getErr != nil {
		info("jenkins request error: %v", getErr)
	}
	if s.cfg.CACertPath != "" {
		info("ca_cert_path %s", s.cfg.CACertPath)
	}
	seeded := s.jenkinsStatus(ctx, "/job/DevTeam/job/Frontend/job/mobile-app/api/json")
	if err := ctx.Err(); err != nil {
		return report, err
	}
	check(seeded == http.StatusOK, fmt.Sprintf("seed data present (mobile-app HTTP %d)", seeded))
	if b, err := os.ReadFile(filepath.Join(s.evid, "build.txt")); err == nil {
		info("build %s", strings.TrimSpace(string(b)))
	}
	sc := bufio.NewScanner(bytes.NewReader(logData))
	for sc.Scan() {
		if strings.Contains(sc.Text(), "Starting JenkTui") {
			info("%s", ansiEscape.ReplaceAllString(sc.Text(), ""))
			break
		}
	}
	if report.Failed() {
		return report, ErrDoctorFailed
	}
	return report, nil
}

// Down stops this RUN's private tmux server, preserves evidence (final screen,
// logs, runs.db backup — never server.json), and removes isolated state.
// It is safe to call repeatedly, safe after a failed Up, does not create an
// evidence directory for an unknown RUN, removes owned state even if log copy
// fails, and still tears down cleanly when ctx is already cancelled.
func (s *Session) Down(ctx context.Context) (DownResult, error) {
	res := DownResult{
		RunID:       s.run,
		EvidenceDir: s.evid,
	}
	teardownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	alive := s.Alive(teardownCtx)
	hasState := pathExists(s.state)
	hasEvid := pathExists(s.evid)
	if !alive && !hasState && !hasEvid {
		return res, nil
	}

	var errs []error
	evidReady := true
	if err := os.MkdirAll(s.evid, evidDirMode); err != nil {
		evidReady = false
		errs = append(errs, fmt.Errorf("create evidence dir: %w", err))
	}

	if alive {
		if evidReady {
			if screen, err := s.plainScreen(teardownCtx); err == nil {
				if err := os.WriteFile(filepath.Join(s.evid, "final-screen.txt"), []byte(screen), 0o644); err != nil {
					errs = append(errs, fmt.Errorf("writing final-screen.txt: %w", err))
				}
			}
		}
		if ctx.Err() == nil && !s.PaneDead(teardownCtx) {
			_, _ = s.tmux(teardownCtx, "send-keys", "-t", "jt", "C-c")
			timer := time.NewTimer(100 * time.Millisecond)
			defer timer.Stop()
			for i := 0; i < 20 && !s.PaneDead(teardownCtx); i++ {
				if i > 0 {
					timer.Reset(100 * time.Millisecond)
				}
				select {
				case <-ctx.Done():
					i = 20
				case <-timer.C:
				}
			}
		}
		// Only this RUN's private server, never by process name.
		_, _ = s.tmux(teardownCtx, "kill-server")
	}
	// Preserve proof before deleting state. Never copy server.json: it holds
	// credentials. Evidence errors must not prevent deleting owned state.
	if evidReady {
		if logs := filepath.Join(s.data, "logs"); dirExists(logs) {
			dst := filepath.Join(s.evid, "logs")
			if err := os.RemoveAll(dst); err != nil {
				errs = append(errs, fmt.Errorf("removing old evidence logs: %w", err))
			} else if err := os.CopyFS(dst, os.DirFS(logs)); err != nil {
				errs = append(errs, fmt.Errorf("copying logs: %w", err))
			}
		}
		if _, err := os.Stat(s.DBPath()); err == nil {
			if err := backupDB(teardownCtx, s.DBPath(), filepath.Join(s.evid, "runs.db")); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("runs.db backup failed: %v", err))
			}
		}
		if err := s.transcriptf("down"); err != nil {
			errs = append(errs, err)
		}
	}
	if hasState {
		if filepath.Dir(s.state) != filepath.Clean(s.cfg.StateRoot) {
			errs = append(errs, fmt.Errorf("refusing to delete %s", s.state))
		} else if err := os.RemoveAll(s.state); err != nil {
			errs = append(errs, err)
		}
	}
	return res, errors.Join(errs...)
}

func (s *Session) killServer() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.tmux(ctx, "kill-server")
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func openReadOnly(path string) (*sql.DB, error) {
	uri := &url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(path),
		RawQuery: "mode=ro",
	}
	return sql.Open("sqlite", uri.String())
}

// backupDB writes a transactionally consistent copy, even if the app was
// killed mid-write.
func backupDB(ctx context.Context, src, dst string) error {
	if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
		return err
	}
	db, err := openReadOnly(src)
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.ExecContext(ctx, "VACUUM INTO ?", dst)
	return err
}

func (s *Session) appCommand() []string {
	cmd := []string{"env"}
	if s.cfg.IsolateNotifications {
		cmd = append(cmd,
			"-u", "DISPLAY",
			"-u", "WAYLAND_DISPLAY",
			"DBUS_SESSION_BUS_ADDRESS=unix:path="+filepath.Join(s.state, "no-notification-bus"),
		)
	}
	cmd = append(cmd, "HOME="+s.home, "TERM=xterm-256color", "COLORTERM=truecolor")
	if s.cfg.Development {
		cmd = append(cmd, "DEVELOPMENT=1")
	}
	if s.cfg.Editor != "" {
		cmd = append(cmd, "EDITOR="+s.cfg.Editor)
	}
	return append(cmd, s.bin)
}

func hasRouterBug(logData []byte) bool {
	return bytes.Contains(logData, []byte("router bug:"))
}

func orNone(value string) string {
	if value == "" {
		return "none"
	}
	return value
}

func resolvePath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func (s *Session) expectedBinary() string {
	if raw, err := os.ReadFile(filepath.Join(s.state, "binary-path")); err == nil {
		if p := strings.TrimSpace(string(raw)); p != "" {
			return resolvePath(p)
		}
	}
	return resolvePath(s.bin)
}
