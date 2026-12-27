package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTmuxRunner struct {
	mu        sync.Mutex
	live      map[string]bool
	frames    map[string]string
	sizes     map[string][2]int
	captured  []string
	onCapture func(sockPath string, f *fakeTmuxRunner) (string, error)
}

func (f *fakeTmuxRunner) HasSession(_ context.Context, sockPath string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[sockPath]
}

func (f *fakeTmuxRunner) CapturePane(_ context.Context, sockPath string) (string, error) {
	f.mu.Lock()
	f.captured = append(f.captured, sockPath)
	fn := f.onCapture
	frame := f.frames[sockPath]
	f.mu.Unlock()
	if fn != nil {
		return fn(sockPath, f)
	}
	return frame, nil
}

func (f *fakeTmuxRunner) PaneSize(_ context.Context, sockPath string) (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sz, ok := f.sizes[sockPath]; ok {
		return sz[0], sz[1], nil
	}
	return 80, 24, nil
}

func (f *fakeTmuxRunner) uniqueCaptured() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, s := range f.captured {
		if len(out) == 0 || out[len(out)-1] != s {
			out = append(out, s)
		}
	}
	return out
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *syncBuffer) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf.Reset()
}

func newTestWatchEnv(t *testing.T, sockDir string, runner tmuxRunner) (watchEnv, *syncBuffer, *syncBuffer) {
	t.Helper()
	var stdout, stderr syncBuffer
	now := time.Unix(1700000000, 0)
	env := watchEnv{
		sockDir:  sockDir,
		uid:      1000,
		isSocket: func(fi os.FileInfo) bool { return !fi.IsDir() },
		ownedBy:  func(os.FileInfo, int) bool { return true },
		runner:   runner,
		now:      func() time.Time { return now },
		sleep: func(_ context.Context, d time.Duration) error {
			now = now.Add(d)
			return nil
		},
		termSize: func() (int, int, bool) { return 120, 40, true },
		stdout:   &stdout,
		stderr:   &stderr,
	}
	return env, &stdout, &stderr
}

func writeFakeSocket(t *testing.T, dir, name string, modTime time.Time) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, modTime, modTime); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTmuxArgsNeverAttach(t *testing.T) {
	sock := "/tmp/tmux-1000/jtv-demo"
	wantHas := []string{"-S", sock, "has-session", "-t", "jt"}
	if got := hasSessionArgs(sock); !reflect.DeepEqual(got, wantHas) {
		t.Errorf("hasSessionArgs = %v, want %v", got, wantHas)
	}
	wantCapture := []string{"-S", sock, "capture-pane", "-p", "-e", "-t", "jt"}
	if got := capturePaneArgs(sock); !reflect.DeepEqual(got, wantCapture) {
		t.Errorf("capturePaneArgs = %v, want %v", got, wantCapture)
	}
	wantSize := []string{"-S", sock, "display-message", "-p", "-t", "jt", "#{pane_width} #{pane_height}"}
	if got := paneSizeArgs(sock); !reflect.DeepEqual(got, wantSize) {
		t.Errorf("paneSizeArgs = %v, want %v", got, wantSize)
	}
}

func TestParsePaneSize(t *testing.T) {
	w, h, err := parsePaneSize("160 45\n")
	if err != nil || w != 160 || h != 45 {
		t.Fatalf("got (%d, %d, %v), want (160, 45, nil)", w, h, err)
	}
	for _, bad := range []string{"", "160", "0 45", "160 -1", "abc 45", "160 45 99"} {
		if _, _, err := parsePaneSize(bad); err == nil {
			t.Errorf("parsePaneSize(%q) = nil error, want error", bad)
		}
	}
}

func TestRenderFrameHeaderANSIAndCrop(t *testing.T) {
	wide := "\x1b[32mhello\x1b[0m " + strings.Repeat("x", 80)
	raw := wide + "\nline2\nline3\nline4\n"
	out := renderFrame("jtv-demo", 160, 45, raw, 72, 4, "")

	if !strings.Contains(out, "jtv-demo (160x45)") {
		t.Errorf("header missing socket and pane size: %q", out)
	}
	if !strings.Contains(out, "cropped: viewer 72x4") {
		t.Errorf("header missing crop marker: %q", out)
	}
	// ANSI color code must be preserved.
	if !strings.Contains(out, "\x1b[32mhello\x1b[0m") {
		t.Errorf("ANSI color stripped: %q", out)
	}
	// Horizontal crop marker present on overflowing line.
	if !strings.Contains(out, "…\x1b[0m\x1b[K") {
		t.Errorf("missing horizontal crop marker: %q", out)
	}
	// Vertical crop marker present (4 pane lines, 4 viewer rows => 1 header + 2 body + 1 marker => 2 more rows).
	if !strings.Contains(out, "2 more rows (pane 160x45 > viewer 72x4)") {
		t.Errorf("missing vertical crop marker: %q", out)
	}
}

func TestRenderFrameNoCropWhenViewerFits(t *testing.T) {
	raw := "\x1b[34mok\x1b[0m\nsecond\n"
	out := renderFrame("jtv-demo", 80, 24, raw, 80, 25, "")
	if strings.Contains(out, "cropped") {
		t.Errorf("unexpected crop marker when viewer fits: %q", out)
	}
	if !strings.Contains(out, "\x1b[34mok\x1b[0m") || !strings.Contains(out, "second") {
		t.Errorf("missing frame content: %q", out)
	}
}

func TestDiscoverSocketsFilteringAndOrder(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)

	// Non-jtv socket must be ignored.
	writeFakeSocket(t, dir, "default", base.Add(10*time.Second))
	// Older valid socket.
	oldSock := writeFakeSocket(t, dir, "jtv-old", base)
	// Newer valid socket.
	newSock := writeFakeSocket(t, dir, "jtv-new", base.Add(5*time.Second))
	// Same mtime as newSock, tie-break by name descending.
	tieSock := writeFakeSocket(t, dir, "jtv-zzz", base.Add(5*time.Second))
	// Symlink with jtv- prefix must be ignored.
	if err := os.Symlink(newSock, filepath.Join(dir, "jtv-link")); err != nil {
		t.Fatal(err)
	}

	env, _, _ := newTestWatchEnv(t, dir, &fakeTmuxRunner{})
	// Ensure symlinks fail isSocket just like real Unix sockets.
	env.isSocket = func(fi os.FileInfo) bool {
		return fi.Mode()&os.ModeSymlink == 0 && !fi.IsDir()
	}

	got, err := env.discoverSockets()
	if err != nil {
		t.Fatalf("discoverSockets: %v", err)
	}
	wantPaths := []string{tieSock, newSock, oldSock}
	if len(got) != len(wantPaths) {
		t.Fatalf("got %d sockets (%v), want %d (%v)", len(got), got, len(wantPaths), wantPaths)
	}
	for i, want := range wantPaths {
		if got[i].Path != want {
			t.Errorf("socket[%d] = %s, want %s", i, got[i].Path, want)
		}
	}
}

func TestDiscoverSocketsRejectsForeignOwner(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	mine := writeFakeSocket(t, dir, "jtv-mine", base)
	_ = writeFakeSocket(t, dir, "jtv-other", base.Add(10*time.Second))

	env, _, _ := newTestWatchEnv(t, dir, &fakeTmuxRunner{})
	env.ownedBy = func(fi os.FileInfo, _ int) bool {
		return fi.Name() == "jtv-mine"
	}

	got, err := env.discoverSockets()
	if err != nil {
		t.Fatalf("discoverSockets: %v", err)
	}
	if len(got) != 1 || got[0].Path != mine {
		t.Fatalf("got %v, want only %s", got, mine)
	}
}

func TestDiscoverSocketsMissingDir(t *testing.T) {
	env, _, _ := newTestWatchEnv(t, filepath.Join(t.TempDir(), "does-not-exist"), &fakeTmuxRunner{})
	got, err := env.discoverSockets()
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v, want nil, nil", got, err)
	}
}

func TestAttachToSocketRendersAndRestores(t *testing.T) {
	dir := t.TempDir()
	sock := writeFakeSocket(t, dir, "jtv-demo", time.Unix(1700000000, 0))
	calls := 0
	runner := &fakeTmuxRunner{
		live:  map[string]bool{sock: true},
		sizes: map[string][2]int{sock: {160, 45}},
		onCapture: func(sockPath string, f *fakeTmuxRunner) (string, error) {
			calls++
			if calls == 1 {
				return "\x1b[32mjenktui frame\x1b[0m\n", nil
			}
			f.mu.Lock()
			f.live[sockPath] = false
			f.mu.Unlock()
			return "", errors.New("server exited")
		},
	}
	env, stdout, stderr := newTestWatchEnv(t, dir, runner)

	if err := env.attachToSocket(context.Background(), "jtv-demo", 10*time.Millisecond); err != nil {
		t.Fatalf("attachToSocket: %v", err)
	}
	out := stdout.String()
	if !strings.HasPrefix(out, altScreenEnter) {
		t.Errorf("stdout did not enter alternate screen: %q", out)
	}
	if !strings.HasSuffix(out, altScreenExit) {
		t.Errorf("stdout did not restore terminal on exit: %q", out)
	}
	if !strings.Contains(out, "jtv-demo (160x45)") || !strings.Contains(out, "\x1b[32mjenktui frame\x1b[0m") {
		t.Errorf("stdout missing expected header/content: %q", out)
	}
	if !strings.Contains(stderr.String(), "session jtv-demo ended") {
		t.Errorf("stderr missing ended notice: %q", stderr.String())
	}
}

func TestAttachToSocketRestoresTerminalOnError(t *testing.T) {
	dir := t.TempDir()
	sock := writeFakeSocket(t, dir, "jtv-demo", time.Unix(1700000000, 0))
	capErr := errors.New("capture failed")
	runner := &fakeTmuxRunner{
		live: map[string]bool{sock: true},
		onCapture: func(_ string, _ *fakeTmuxRunner) (string, error) {
			return "", capErr
		},
	}
	env, stdout, _ := newTestWatchEnv(t, dir, runner)

	err := env.attachToSocket(context.Background(), "jtv-demo", 10*time.Millisecond)
	if !errors.Is(err, capErr) {
		t.Fatalf("err = %v, want wrapped %v", err, capErr)
	}
	if !strings.HasSuffix(stdout.String(), altScreenExit) {
		t.Errorf("terminal not restored on capture error: %q", stdout.String())
	}
}

func TestAttachToSocketRejectsBadPrefixAndDeadSession(t *testing.T) {
	dir := t.TempDir()
	deadSock := writeFakeSocket(t, dir, "jtv-dead", time.Unix(1700000000, 0))
	runner := &fakeTmuxRunner{live: map[string]bool{deadSock: false}}
	env, _, _ := newTestWatchEnv(t, dir, runner)

	if err := env.attachToSocket(context.Background(), "default", 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "must start with") {
		t.Errorf("bad prefix: err = %v", err)
	}
	if err := env.attachToSocket(context.Background(), "jtv-dead", 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "no live tmux session") {
		t.Errorf("dead session: err = %v", err)
	}
	if err := env.attachToSocket(context.Background(), "jtv-missing", 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "no live tmux socket") {
		t.Errorf("missing socket: err = %v", err)
	}
}

func TestWatchNoActiveRun(t *testing.T) {
	dir := t.TempDir()
	env, _, _ := newTestWatchEnv(t, dir, &fakeTmuxRunner{live: map[string]bool{}})

	err := env.watch(context.Background(), watchOptions{wait: 0})
	if err == nil || !strings.Contains(err.Error(), "no active E2E run found") {
		t.Fatalf("err = %v, want clear no-active-run error", err)
	}

	err = env.watch(context.Background(), watchOptions{wait: 500 * time.Millisecond, poll: 100 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "within 500ms") {
		t.Fatalf("wait timeout err = %v", err)
	}
}

func TestIsE2ESocket(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"jtv-331-1037332f-25-param-builds-d", true},
		{"jtv-354-8f66e559-20-log-heavy-nav-", true},
		{"jtv-001-deadbeef-01-x", true},
		{"jtv-999-0123abcd-100-some_case", true},
		{"jtv-demo", false},
		{"jtv-live1", false},
		{"jtv-decoy", false},
		{"jtv-scen-1", false},
		{"jtv-331-1037332f-1-short", false},     // index is always %02d
		{"jtv-331-DEADBEEF-01-upper", false},    // newSuiteRunID uses lowercase hex
		{"jtv-331-1037332f-01--leading", false}, // sanitizeSlug trims leading '-'
		{"default", false},
	}
	for _, tc := range cases {
		if got := isE2ESocket(tc.name); got != tc.want {
			t.Errorf("isE2ESocket(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestWatchSwitchesAcrossScenarios(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	s1 := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", base)

	runner := &fakeTmuxRunner{live: map[string]bool{s1: true}}
	seen := map[string]int{}
	var s2 string
	runner.onCapture = func(sockPath string, f *fakeTmuxRunner) (string, error) {
		f.mu.Lock()
		seen[sockPath]++
		n := seen[sockPath]
		f.mu.Unlock()
		if n == 1 {
			return "frame from " + filepath.Base(sockPath) + "\n", nil
		}
		f.mu.Lock()
		f.live[sockPath] = false
		if sockPath == s1 {
			s2 = writeFakeSocket(t, dir, "jtv-331-1037332f-02-scen-b", base.Add(10*time.Second))
			f.live[s2] = true
		}
		f.mu.Unlock()
		return "", errors.New("server exited")
	}

	env, stdout, stderr := newTestWatchEnv(t, dir, runner)
	err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	want := []string{s1, s2}
	if got := runner.uniqueCaptured(); !reflect.DeepEqual(got, want) {
		t.Fatalf("captured = %v, want %v", got, want)
	}
	if !strings.HasSuffix(stdout.String(), altScreenExit) {
		t.Errorf("terminal not restored on exit: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "frame from jtv-331-1037332f-01-scen-a") || !strings.Contains(stdout.String(), "frame from jtv-331-1037332f-02-scen-b") {
		t.Errorf("stdout missing frames from both scenarios: %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "E2E run finished") {
		t.Errorf("expected finished message in stderr, got %q", stderr.String())
	}
}

func TestWatchCancelRestoresTerminal(t *testing.T) {
	dir := t.TempDir()
	s1 := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", time.Unix(1700000000, 0))
	ctx, cancel := context.WithCancel(context.Background())
	runner := &fakeTmuxRunner{
		live: map[string]bool{s1: true},
		onCapture: func(_ string, _ *fakeTmuxRunner) (string, error) {
			cancel()
			return "still running\n", nil
		},
	}
	env, stdout, _ := newTestWatchEnv(t, dir, runner)
	if err := env.watch(ctx, watchOptions{poll: 50 * time.Millisecond, gap: 500 * time.Millisecond}); err != nil {
		t.Fatalf("watch cancel returned error: %v", err)
	}
	if !strings.HasSuffix(stdout.String(), altScreenExit) {
		t.Errorf("terminal not restored on cancel: %q", stdout.String())
	}
}

func TestWatchCaptureErrorWhileSessionLive(t *testing.T) {
	dir := t.TempDir()
	s1 := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", time.Unix(1700000000, 0))
	capErr := errors.New("bad target pane")
	runner := &fakeTmuxRunner{
		live: map[string]bool{s1: true},
		onCapture: func(_ string, _ *fakeTmuxRunner) (string, error) {
			return "", capErr
		},
	}
	env, stdout, _ := newTestWatchEnv(t, dir, runner)
	err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 500 * time.Millisecond})
	if !errors.Is(err, capErr) {
		t.Fatalf("err = %v, want wrapped %v", err, capErr)
	}
	if !strings.Contains(err.Error(), "jtv-331-1037332f-01-scen-a") {
		t.Errorf("err = %q, want socket name", err.Error())
	}
	if !strings.HasSuffix(stdout.String(), altScreenExit) {
		t.Errorf("terminal not restored on error: %q", stdout.String())
	}
}

func TestWatchPrefersE2EOverManualDecoy(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	liveE2E := writeFakeSocket(t, dir, "jtv-331-1037332f-25-param-builds-d", base)
	decoy := writeFakeSocket(t, dir, "jtv-demo", base.Add(10*time.Second))
	deadE2E := writeFakeSocket(t, dir, "jtv-354-8f66e559-20-log-heavy-nav-", base.Add(20*time.Second))

	calls := 0
	runner := &fakeTmuxRunner{
		live: map[string]bool{
			liveE2E: true,
			decoy:   true,
			deadE2E: false,
		},
		onCapture: func(sockPath string, f *fakeTmuxRunner) (string, error) {
			calls++
			if calls == 1 {
				return "e2e frame\n", nil
			}
			f.mu.Lock()
			f.live[sockPath] = false
			f.mu.Unlock()
			return "", errors.New("server exited")
		},
	}
	env, _, stderr := newTestWatchEnv(t, dir, runner)
	if err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 200 * time.Millisecond}); err != nil {
		t.Fatalf("watch: %v", err)
	}
	want := []string{liveE2E}
	if got := runner.uniqueCaptured(); !reflect.DeepEqual(got, want) {
		t.Fatalf("captured = %v, want %v (must ignore jtv-demo and dead E2E)", got, want)
	}
	if count := strings.Count(stderr.String(), "ignoring manual session jtv-demo"); count != 1 {
		t.Errorf("expected ignored notice exactly once while waiting for next scenario, got %d in %q", count, stderr.String())
	}
	if !strings.Contains(stderr.String(), "jt attach demo") {
		t.Errorf("expected jt attach hint in %q", stderr.String())
	}
}

func TestWatchIgnoresManualSessionsWithoutAll(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	decoy := writeFakeSocket(t, dir, "jtv-demo", base)
	deadE2E := writeFakeSocket(t, dir, "jtv-331-1037332f-01-dead-scen", base.Add(5*time.Second))
	runner := &fakeTmuxRunner{
		live: map[string]bool{
			decoy:   true,
			deadE2E: false,
		},
	}
	env, _, stderr := newTestWatchEnv(t, dir, runner)

	err := env.watch(context.Background(), watchOptions{wait: 0})
	if err == nil || !strings.Contains(err.Error(), "no active E2E run found") || !strings.Contains(err.Error(), "jtv-demo") || !strings.Contains(err.Error(), "jt attach demo") || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("wait=0 err = %v", err)
	}
	if len(runner.uniqueCaptured()) != 0 {
		t.Fatalf("must not capture decoy, captured=%v", runner.uniqueCaptured())
	}

	stderr.Reset()
	err = env.watch(context.Background(), watchOptions{wait: 300 * time.Millisecond, poll: 50 * time.Millisecond})
	if err == nil || !strings.Contains(err.Error(), "within 300ms") || !strings.Contains(err.Error(), "jt attach demo") {
		t.Fatalf("wait timeout err = %v", err)
	}
	if count := strings.Count(stderr.String(), "ignoring manual session jtv-demo"); count != 1 {
		t.Errorf("expected single ignored notice during wait, got %d in %q", count, stderr.String())
	}
}

func TestWatchAllFallsBackAndPrefersE2E(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	oldManual := writeFakeSocket(t, dir, "jtv-demo", base)
	newManual := writeFakeSocket(t, dir, "jtv-live1", base.Add(10*time.Second))

	runner := &fakeTmuxRunner{
		live: map[string]bool{
			oldManual: true,
			newManual: true,
		},
	}
	env, _, _ := newTestWatchEnv(t, dir, runner)
	sock, ok, _, err := env.findLiveSocket(context.Background(), true)
	if err != nil || !ok || sock.Path != newManual {
		t.Fatalf("fallback: sock=%v ok=%v err=%v, want %s", sock, ok, err, newManual)
	}

	// Even with --all, a live E2E socket beats a newer live manual session.
	olderE2E := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", base.Add(-10*time.Second))
	runner.live[olderE2E] = true
	sock, ok, _, err = env.findLiveSocket(context.Background(), true)
	if err != nil || !ok || sock.Path != olderE2E {
		t.Fatalf("prefer E2E with --all: sock=%v ok=%v err=%v, want %s", sock, ok, err, olderE2E)
	}
}

func TestWatchAllSwitchesFromManualToE2E(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	decoy := writeFakeSocket(t, dir, "jtv-demo", base)
	var e2eSock string
	ctx, cancel := context.WithCancel(context.Background())

	runner := &fakeTmuxRunner{
		live: map[string]bool{decoy: true},
	}
	runner.onCapture = func(sockPath string, f *fakeTmuxRunner) (string, error) {
		if sockPath == decoy {
			e2eSock = writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", base.Add(5*time.Second))
			f.mu.Lock()
			f.live[e2eSock] = true
			f.mu.Unlock()
			return "manual frame\n", nil
		}
		cancel()
		return "e2e frame\n", nil
	}

	env, stdout, stderr := newTestWatchEnv(t, dir, runner)
	if err := env.watch(ctx, watchOptions{all: true, poll: 10 * time.Millisecond, gap: 200 * time.Millisecond}); err != nil {
		t.Fatalf("watch --all: %v", err)
	}
	want := []string{decoy, e2eSock}
	if got := runner.uniqueCaptured(); !reflect.DeepEqual(got, want) {
		t.Fatalf("captured = %v, want %v", got, want)
	}
	if !runner.HasSession(context.Background(), decoy) {
		t.Errorf("manual session jtv-demo must remain live after switching")
	}
	if !strings.Contains(stderr.String(), "switching from jtv-demo to E2E session jtv-331-1037332f-01-scen-a") {
		t.Errorf("stderr = %q, want switch message", stderr.String())
	}
	if !strings.Contains(stdout.String(), "e2e frame") {
		t.Errorf("stdout missing e2e frame: %q", stdout.String())
	}
}

func TestWatchDoesNotBlockSendKeys(t *testing.T) {
	tmuxBin, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}

	tmpDir := t.TempDir()
	sockName := fmt.Sprintf("jtv-%03d-%08x-01-sendkeys", os.Getpid()%1000, time.Now().UnixNano()&0xffffffff)
	t.Setenv("TMUX_TMPDIR", tmpDir)

	sockDir := filepath.Join(tmpDir, fmt.Sprintf("tmux-%d", os.Getuid()))
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatalf("mkdir sockDir: %v", err)
	}
	sockPath := filepath.Join(sockDir, sockName)

	// Start a throwaway private tmux session running cat so typed keys appear verbatim.
	startCmd := exec.CommandContext(context.Background(), tmuxBin, "-S", sockPath, "new-session", "-d", "-x", "80", "-y", "24", "-s", tmuxSessionName, "cat")
	if out, err := startCmd.CombinedOutput(); err != nil {
		t.Fatalf("tmux new-session failed: %v: %s", err, out)
	}
	t.Cleanup(func() {
		_ = exec.CommandContext(context.Background(), tmuxBin, "-S", sockPath, "kill-server").Run()
	})

	env, err := defaultWatchEnv(nil, nil)
	if err != nil {
		t.Fatalf("defaultWatchEnv: %v", err)
	}
	var stdout, stderr syncBuffer
	env.stdout = &stdout
	env.stderr = &stderr
	env.termSize = func() (int, int, bool) { return 80, 24, true }

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- env.watch(ctx, watchOptions{poll: 50 * time.Millisecond, gap: 200 * time.Millisecond})
	}()

	// Wait until watch has entered the alternate screen and rendered the initial frame.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stdout.String(), sockName) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !strings.Contains(stdout.String(), sockName) {
		cancel()
		watchErr := <-done
		t.Fatalf("watch never rendered initial frame for %s; err=%v stdout=%q stderr=%q", sockName, watchErr, stdout.String(), stderr.String())
	}

	// Regression check: send-keys from another process must succeed (exit 0)
	// while watch is actively viewing the session.
	sendCmd := exec.CommandContext(context.Background(), tmuxBin, "-S", sockPath, "send-keys", "-t", tmuxSessionName, "hello-atm77", "Enter")
	if out, err := sendCmd.CombinedOutput(); err != nil {
		cancel()
		<-done
		t.Fatalf("tmux send-keys failed while watch was running: %v: %s", err, out)
	}

	// Wait for the viewer to display the typed text.
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(stdout.String(), "hello-atm77") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("watch returned error on cancel: %v", err)
	}
	if !strings.Contains(stdout.String(), "hello-atm77") {
		t.Fatalf("viewer did not show typed text; stdout=%q", stdout.String())
	}
	if !strings.HasSuffix(stdout.String(), altScreenExit) {
		t.Errorf("viewer did not restore terminal on exit")
	}
}

func TestAttachDispatch(t *testing.T) {
	isolate(t)
	if code, out, _ := runJT(t, "attach", "--help"); code != 0 || !strings.HasPrefix(out, "jt attach RUN") || !strings.Contains(out, "capture-pane") {
		t.Errorf("attach --help: code=%d out=%q", code, out)
	}
	if code, _, stderr := runJT(t, "attach"); code != 2 || !strings.Contains(stderr, "attach needs a RUN id") {
		t.Errorf("attach missing RUN: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "attach", "../bad"); code != 2 || !strings.Contains(stderr, "must match") {
		t.Errorf("attach bad RUN: code=%d stderr=%q", code, stderr)
	}
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	if code, _, stderr := runJT(t, "attach", "missing-run"); code != 1 || !strings.Contains(stderr, "no live tmux socket for jtv-missing-run") {
		t.Errorf("attach missing socket: code=%d stderr=%q", code, stderr)
	}
}

func TestWatchDispatch(t *testing.T) {
	isolate(t)
	if code, out, _ := runJT(t, "watch", "--help"); code != 0 || !strings.HasPrefix(out, "jt watch ") || !strings.Contains(out, "--gap") || !strings.Contains(out, "--all") || !strings.Contains(out, "capture-pane") {
		t.Errorf("watch --help: code=%d out=%q", code, out)
	}
	if code, _, stderr := runJT(t, "watch", "extra"); code != 2 || !strings.Contains(stderr, "no positional arguments") {
		t.Errorf("watch extra arg: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "watch", "--poll", "0s"); code != 2 || !strings.Contains(stderr, "--poll must be positive") {
		t.Errorf("watch bad poll: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "watch", "--wait", "-1s"); code != 2 || !strings.Contains(stderr, "--wait must be non-negative") {
		t.Errorf("watch bad wait: code=%d stderr=%q", code, stderr)
	}
	t.Setenv("TMUX_TMPDIR", t.TempDir())
	if code, _, stderr := runJT(t, "watch"); code != 1 || !strings.Contains(stderr, "no active E2E run found") {
		t.Errorf("watch no active run: code=%d stderr=%q", code, stderr)
	}
}
