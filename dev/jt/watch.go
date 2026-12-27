package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

const (
	tmuxSocketPrefix = "jtv-"
	tmuxSessionName  = "jt"

	defaultWatchPoll = 200 * time.Millisecond
	defaultWatchGap  = 15 * time.Second

	altScreenEnter = "\x1b[?1049h\x1b[?25l"
	altScreenExit  = "\x1b[?25h\x1b[?1049l\x1b[0m"
)

// e2eSocketPattern matches tmux socket names created by the E2E runner.
// newSuiteRunID (dev/e2e/suite.go) produces e2e-MMDDHHMM-<8hex>;
// makeScenarioRunID (dev/e2e/scenario_context.go) takes its last 12 chars
// (<3digits>-<8hex>), appends -%02d-<sanitized-scenario-prefix>, and
// Session (dev/driver/session.go) prepends "jtv-".
// Truncation to 14 chars after sanitizeSlug may leave a trailing '-' or '_'.
var e2eSocketPattern = regexp.MustCompile(`^jtv-[0-9]{3}-[0-9a-f]{8}-[0-9]{2,}-[a-z0-9][a-z0-9_-]*$`)

func isE2ESocket(name string) bool {
	return e2eSocketPattern.MatchString(name)
}

func manualRunID(sockName string) string {
	return strings.TrimPrefix(sockName, tmuxSocketPrefix)
}

// socketInfo describes a validated jtv-* tmux socket owned by the current user.
type socketInfo struct {
	Name    string
	Path    string
	ModTime time.Time
}

// tmuxRunner abstracts tmux invocations so attach and watch are testable offline.
// Implementations must never attach a client, send keys, resize panes, or
// create/kill servers or sessions.
type tmuxRunner interface {
	HasSession(ctx context.Context, sockPath string) bool
	CapturePane(ctx context.Context, sockPath string) (string, error)
	PaneSize(ctx context.Context, sockPath string) (cols, rows int, err error)
}

// watchEnv groups injectable dependencies for attach and watch.
type watchEnv struct {
	sockDir  string
	uid      int
	isSocket func(os.FileInfo) bool
	ownedBy  func(os.FileInfo, int) bool
	runner   tmuxRunner
	now      func() time.Time
	sleep    func(context.Context, time.Duration) error
	termSize func() (cols, rows int, ok bool)
	stdout   io.Writer
	stderr   io.Writer
}

func (env watchEnv) logf(format string, args ...any) {
	if env.stderr != nil {
		fmt.Fprintf(env.stderr, format, args...)
	}
}

func (env watchEnv) writeOut(s string) error {
	if env.stdout == nil {
		return nil
	}
	_, err := io.WriteString(env.stdout, s)
	return err
}

func defaultWatchEnv(stdout, stderr io.Writer) (watchEnv, error) {
	sockDir, err := defaultTmuxSocketDir()
	if err != nil {
		return watchEnv{}, err
	}
	return watchEnv{
		sockDir:  sockDir,
		uid:      currentUID(),
		isSocket: func(fi os.FileInfo) bool { return fi.Mode()&os.ModeSocket != 0 },
		ownedBy:  socketOwnedBy,
		runner:   execTmuxRunner{},
		now:      time.Now,
		sleep:    sleepContext,
		termSize: func() (int, int, bool) { return terminalSize(os.Stdout) },
		stdout:   stdout,
		stderr:   stderr,
	}, nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type execTmuxRunner struct{}

func (execTmuxRunner) HasSession(ctx context.Context, sockPath string) bool {
	cmd := exec.CommandContext(ctx, "tmux", hasSessionArgs(sockPath)...)
	return cmd.Run() == nil
}

func (execTmuxRunner) CapturePane(ctx context.Context, sockPath string) (string, error) {
	cmd := exec.CommandContext(ctx, "tmux", capturePaneArgs(sockPath)...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (execTmuxRunner) PaneSize(ctx context.Context, sockPath string) (int, int, error) {
	cmd := exec.CommandContext(ctx, "tmux", paneSizeArgs(sockPath)...)
	out, err := cmd.Output()
	if err != nil {
		return 0, 0, err
	}
	return parsePaneSize(string(out))
}

// hasSessionArgs builds the tmux argv that checks whether session jt exists.
func hasSessionArgs(sockPath string) []string {
	return []string{"-S", sockPath, "has-session", "-t", tmuxSessionName}
}

// capturePaneArgs builds the non-attaching tmux argv that captures the visible
// pane with ANSI escape sequences.
func capturePaneArgs(sockPath string) []string {
	return []string{"-S", sockPath, "capture-pane", "-p", "-e", "-t", tmuxSessionName}
}

// paneSizeArgs builds the non-attaching tmux argv that queries pane dimensions.
func paneSizeArgs(sockPath string) []string {
	return []string{"-S", sockPath, "display-message", "-p", "-t", tmuxSessionName, "#{pane_width} #{pane_height}"}
}

func parsePaneSize(raw string) (cols, rows int, err error) {
	fields := strings.Fields(raw)
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("unexpected pane size output %q", strings.TrimSpace(raw))
	}
	cols, err = strconv.Atoi(fields[0])
	if err != nil || cols <= 0 {
		return 0, 0, fmt.Errorf("invalid pane width in %q", strings.TrimSpace(raw))
	}
	rows, err = strconv.Atoi(fields[1])
	if err != nil || rows <= 0 {
		return 0, 0, fmt.Errorf("invalid pane height in %q", strings.TrimSpace(raw))
	}
	return cols, rows, nil
}

// validateSocketPath ensures sockName is a jtv-* name and returns the validated
// path inside env.sockDir if it exists as a socket owned by env.uid.
// It uses Lstat so symlinks are rejected.
func (env watchEnv) validateSocketPath(sockName string) (socketInfo, error) {
	if !strings.HasPrefix(sockName, tmuxSocketPrefix) || strings.ContainsRune(sockName, filepath.Separator) {
		return socketInfo{}, fmt.Errorf("refusing socket %q: must start with %q", sockName, tmuxSocketPrefix)
	}
	sockPath := filepath.Join(env.sockDir, sockName)
	info, err := os.Lstat(sockPath)
	if err != nil {
		return socketInfo{}, err
	}
	if !env.isSocket(info) {
		return socketInfo{}, fmt.Errorf("refusing %s: not a Unix socket", sockPath)
	}
	if !env.ownedBy(info, env.uid) {
		return socketInfo{}, fmt.Errorf("refusing %s: not owned by uid %d", sockPath, env.uid)
	}
	return socketInfo{
		Name:    sockName,
		Path:    sockPath,
		ModTime: info.ModTime(),
	}, nil
}

// discoverSockets returns all valid jtv-* sockets owned by env.uid in env.sockDir,
// ordered newest-first (tie-broken by name descending for determinism).
func (env watchEnv) discoverSockets() ([]socketInfo, error) {
	entries, err := os.ReadDir(env.sockDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var sockets []socketInfo
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, tmuxSocketPrefix) {
			continue
		}
		info, err := env.validateSocketPath(name)
		if err != nil {
			continue
		}
		sockets = append(sockets, info)
	}
	sort.Slice(sockets, func(i, j int) bool {
		if !sockets[i].ModTime.Equal(sockets[j].ModTime) {
			return sockets[i].ModTime.After(sockets[j].ModTime)
		}
		return sockets[i].Name > sockets[j].Name
	})
	return sockets, nil
}

// findLiveSocket returns the newest owned live jtv-* socket, always preferring
// E2E runner sockets over manual ones. When allowAll is false and no E2E socket
// is live, any live manual sockets encountered are returned in ignoredManual so
// the caller can report them. Dead sockets (no live jt session) are skipped.
func (env watchEnv) findLiveSocket(ctx context.Context, allowAll bool) (socketInfo, bool, []socketInfo, error) {
	sockets, err := env.discoverSockets()
	if err != nil {
		return socketInfo{}, false, nil, err
	}
	var fallback socketInfo
	hasFallback := false
	var ignoredManual []socketInfo
	for _, sock := range sockets {
		if ctx.Err() != nil {
			return socketInfo{}, false, nil, ctx.Err()
		}
		if !env.runner.HasSession(ctx, sock.Path) {
			continue
		}
		if isE2ESocket(sock.Name) {
			return sock, true, nil, nil
		}
		if allowAll {
			if !hasFallback {
				fallback = sock
				hasFallback = true
			}
		} else {
			ignoredManual = append(ignoredManual, sock)
		}
	}
	if hasFallback {
		return fallback, true, nil, nil
	}
	return socketInfo{}, false, ignoredManual, nil
}

func formatIgnoredHint(ignored []socketInfo) string {
	names := make([]string, len(ignored))
	for i, s := range ignored {
		names[i] = s.Name
	}
	if len(ignored) == 1 {
		run := manualRunID(ignored[0].Name)
		return fmt.Sprintf("ignoring manual session %s (view with: jt attach %s; or pass --all)", names[0], run)
	}
	return fmt.Sprintf("ignoring manual sessions %s (view with: jt attach RUN; or pass --all)", strings.Join(names, ", "))
}

func (env watchEnv) logIgnoredOnce(ignored []socketInfo, last *string, notify func(string)) {
	if len(ignored) == 0 {
		*last = ""
		return
	}
	msg := formatIgnoredHint(ignored)
	if msg != *last {
		*last = msg
		if notify != nil {
			notify(msg)
		} else {
			env.logf("jt: %s\n", msg)
		}
	}
}

func (env watchEnv) waitForLiveSocket(ctx context.Context, timeout, poll time.Duration, allowAll bool, notify func(string)) (socketInfo, bool, []socketInfo, error) {
	deadline := env.now().Add(timeout)
	var lastIgnored string
	for {
		sock, ok, ignored, err := env.findLiveSocket(ctx, allowAll)
		if err != nil || ok {
			return sock, ok, nil, err
		}
		env.logIgnoredOnce(ignored, &lastIgnored, notify)
		remaining := deadline.Sub(env.now())
		if remaining <= 0 {
			return socketInfo{}, false, ignored, nil
		}
		wait := poll
		if wait <= 0 || wait > remaining {
			wait = remaining
		}
		if err := env.sleep(ctx, wait); err != nil {
			return socketInfo{}, false, ignored, err
		}
	}
}

func (env watchEnv) noActiveRunError(wait time.Duration, ignored []socketInfo) error {
	scope := "no live E2E jtv-* tmux socket"
	if wait <= 0 {
		msg := fmt.Sprintf("no active E2E run found (%s in %s)", scope, env.sockDir)
		if len(ignored) > 0 {
			msg += "; " + formatIgnoredHint(ignored)
		}
		return errors.New(msg)
	}
	msg := fmt.Sprintf("no active E2E run found within %s (%s in %s)", wait, scope, env.sockDir)
	if len(ignored) > 0 {
		msg += "; " + formatIgnoredHint(ignored)
	}
	return errors.New(msg)
}

func truncateLine(line string, maxCols int) string {
	if maxCols <= 0 {
		return line
	}
	if ansi.StringWidth(line) <= maxCols {
		return line
	}
	if maxCols == 1 {
		return ansi.Truncate(line, 1, "")
	}
	return ansi.Truncate(line, maxCols-1, "") + "\x1b[0m…"
}

func renderFrame(sockName string, paneCols, paneRows int, raw string, termCols, termRows int, notice string) string {
	trimmed := strings.TrimSuffix(raw, "\n")
	lines := strings.Split(trimmed, "\n")

	maxLineW := 0
	for _, line := range lines {
		if w := ansi.StringWidth(line); w > maxLineW {
			maxLineW = w
		}
	}
	if paneCols <= 0 {
		paneCols = maxLineW
	}
	if paneRows <= 0 {
		paneRows = len(lines)
	}

	cropW := termCols > 0 && (paneCols > termCols || maxLineW > termCols)
	availBody := len(lines)
	if termRows > 0 {
		availBody = max(termRows-1, 0)
	}
	cropH := termRows > 0 && len(lines) > availBody

	header := fmt.Sprintf("jt: %s (%dx%d)", sockName, paneCols, paneRows)
	if cropW || cropH {
		header += fmt.Sprintf(" [cropped: viewer %dx%d]", termCols, termRows)
	}
	if notice != "" {
		header += " | " + notice
	}
	header += " | Ctrl+C stops"
	header = truncateLine(header, termCols)

	var b strings.Builder
	b.WriteString("\x1b[H\x1b[7m")
	b.WriteString(header)
	b.WriteString("\x1b[0m\x1b[K")

	if termRows == 1 {
		b.WriteString("\x1b[0m\x1b[J")
		return b.String()
	}

	showRows := len(lines)
	moreRows := 0
	if cropH {
		if availBody <= 1 {
			showRows = 0
			moreRows = len(lines)
		} else {
			showRows = availBody - 1
			moreRows = len(lines) - showRows
		}
	}

	for i := range showRows {
		b.WriteByte('\n')
		b.WriteString(truncateLine(lines[i], termCols))
		b.WriteString("\x1b[0m\x1b[K")
	}
	if moreRows > 0 {
		marker := fmt.Sprintf("… %d more rows (pane %dx%d > viewer %dx%d)", moreRows, paneCols, paneRows, termCols, termRows)
		b.WriteByte('\n')
		b.WriteString("\x1b[7m")
		b.WriteString(truncateLine(marker, termCols))
		b.WriteString("\x1b[0m\x1b[K")
	}
	b.WriteString("\x1b[0m\x1b[J")
	return b.String()
}

func renderStatus(msg string, termCols int) string {
	line := truncateLine(msg, termCols)
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[7m")
	b.WriteString(line)
	b.WriteString("\x1b[0m\x1b[K\x1b[0m\x1b[J")
	return b.String()
}

func (env watchEnv) enterAltScreen() func() {
	_ = env.writeOut(altScreenEnter)
	return func() {
		_ = env.writeOut(altScreenExit)
	}
}

func (env watchEnv) viewerSize() (int, int) {
	if env.termSize == nil {
		return 0, 0
	}
	cols, rows, ok := env.termSize()
	if !ok || cols <= 0 || rows <= 0 {
		return 0, 0
	}
	return cols, rows
}

func (env watchEnv) viewSocket(ctx context.Context, sock socketInfo, poll time.Duration, checkE2E bool, notice string) (ended bool, switched socketInfo, err error) {
	var prev string
	for {
		if ctx.Err() != nil {
			return false, socketInfo{}, ctx.Err()
		}
		raw, capErr := env.runner.CapturePane(ctx, sock.Path)
		if capErr != nil {
			if ctx.Err() != nil {
				return false, socketInfo{}, ctx.Err()
			}
			if !env.runner.HasSession(ctx, sock.Path) {
				return true, socketInfo{}, nil
			}
			return false, socketInfo{}, fmt.Errorf("capture-pane on %s failed while session is still live: %w", sock.Name, capErr)
		}
		paneCols, paneRows, _ := env.runner.PaneSize(ctx, sock.Path)
		termCols, termRows := env.viewerSize()
		frame := renderFrame(sock.Name, paneCols, paneRows, raw, termCols, termRows, notice)
		if frame != prev {
			if err := env.writeOut(frame); err != nil {
				return false, socketInfo{}, err
			}
			prev = frame
		}
		if checkE2E {
			next, found, _, findErr := env.findLiveSocket(ctx, false)
			if findErr != nil {
				if errors.Is(findErr, context.Canceled) {
					return false, socketInfo{}, findErr
				}
				return false, socketInfo{}, findErr
			}
			if found {
				return false, next, nil
			}
		}
		if err := env.sleep(ctx, poll); err != nil {
			return false, socketInfo{}, err
		}
	}
}

func (env watchEnv) attachToSocket(ctx context.Context, sockName string, poll time.Duration) error {
	if poll <= 0 {
		poll = defaultWatchPoll
	}
	sock, err := env.validateSocketPath(sockName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("no live tmux socket for %s in %s", sockName, env.sockDir)
		}
		return err
	}
	if !env.runner.HasSession(ctx, sock.Path) {
		return fmt.Errorf("no live tmux session %q on %s", tmuxSessionName, sock.Name)
	}
	restore := env.enterAltScreen()
	ended, _, viewErr := env.viewSocket(ctx, sock, poll, false, "")
	restore()
	if viewErr != nil && !errors.Is(viewErr, context.Canceled) {
		return viewErr
	}
	if ended {
		env.logf("jt: session %s ended\n", sock.Name)
		return nil
	}
	env.logf("jt: stopped viewing %s\n", sock.Name)
	return nil
}

type watchOptions struct {
	wait time.Duration
	poll time.Duration
	gap  time.Duration
	all  bool
}

func (env watchEnv) watch(ctx context.Context, opts watchOptions) error {
	if opts.poll <= 0 {
		opts.poll = defaultWatchPoll
	}
	if opts.gap <= 0 {
		opts.gap = defaultWatchGap
	}

	sock, ok, ignored, err := env.findLiveSocket(ctx, opts.all)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	if !ok {
		if opts.wait <= 0 {
			return env.noActiveRunError(0, ignored)
		}
		env.logf("jt: waiting up to %s for an active E2E run in %s...\n", opts.wait, env.sockDir)
		sock, ok, ignored, err = env.waitForLiveSocket(ctx, opts.wait, opts.poll, opts.all, nil)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if !ok {
			return env.noActiveRunError(opts.wait, ignored)
		}
	}

	var notices []string
	flushNotices := func() {
		for _, n := range notices {
			env.logf("jt: %s\n", n)
		}
	}

	restore := env.enterAltScreen()
	active := true
	cleanup := func() {
		if active {
			restore()
			active = false
		}
		flushNotices()
	}
	defer cleanup()

	var currentNotice string
	for {
		checkE2E := opts.all && !isE2ESocket(sock.Name)
		_, switched, viewErr := env.viewSocket(ctx, sock, opts.poll, checkE2E, currentNotice)
		currentNotice = ""
		if ctx.Err() != nil || errors.Is(viewErr, context.Canceled) {
			return nil
		}
		if viewErr != nil {
			return viewErr
		}
		if switched.Path != "" {
			msg := fmt.Sprintf("switching from %s to E2E session %s", sock.Name, switched.Name)
			notices = append(notices, msg)
			currentNotice = msg
			sock = switched
			continue
		}

		waitMsg := fmt.Sprintf("jt: %s ended; waiting up to %s for next scenario... | Ctrl+C stops", sock.Name, opts.gap)
		termCols, _ := env.viewerSize()
		_ = env.writeOut(renderStatus(waitMsg, termCols))
		notices = append(notices, fmt.Sprintf("%s ended; waiting up to %s for next scenario...", sock.Name, opts.gap))

		next, found, _, waitErr := env.waitForLiveSocket(ctx, opts.gap, opts.poll, opts.all, func(msg string) {
			notices = append(notices, msg)
			cols, _ := env.viewerSize()
			_ = env.writeOut(renderStatus("jt: "+msg+" | Ctrl+C stops", cols))
		})
		if waitErr != nil {
			if errors.Is(waitErr, context.Canceled) {
				return nil
			}
			return waitErr
		}
		if !found {
			notices = append(notices, "no next scenario found; E2E run finished")
			return nil
		}
		sock = next
	}
}
