package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeTmuxRunner struct {
	live     map[string]bool
	attached []string
	onAttach func(sockPath string, f *fakeTmuxRunner) error
}

func (f *fakeTmuxRunner) HasSession(_ context.Context, sockPath string) bool {
	return f.live[sockPath]
}

func (f *fakeTmuxRunner) Attach(_ context.Context, sockPath string) error {
	f.attached = append(f.attached, sockPath)
	if f.onAttach != nil {
		return f.onAttach(sockPath, f)
	}
	return nil
}

func newTestWatchEnv(t *testing.T, sockDir string, runner tmuxRunner) (watchEnv, *bytes.Buffer) {
	t.Helper()
	var stderr bytes.Buffer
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
		stderr: &stderr,
	}
	return env, &stderr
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

func TestAttachAndHasSessionArgs(t *testing.T) {
	sock := "/tmp/tmux-1000/jtv-demo"
	wantAttach := []string{"-S", sock, "attach", "-r", "-f", "ignore-size", "-t", "jt"}
	if got := attachArgs(sock); !reflect.DeepEqual(got, wantAttach) {
		t.Errorf("attachArgs = %v, want %v", got, wantAttach)
	}
	wantHas := []string{"-S", sock, "has-session", "-t", "jt"}
	if got := hasSessionArgs(sock); !reflect.DeepEqual(got, wantHas) {
		t.Errorf("hasSessionArgs = %v, want %v", got, wantHas)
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

	env, _ := newTestWatchEnv(t, dir, &fakeTmuxRunner{})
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

	env, _ := newTestWatchEnv(t, dir, &fakeTmuxRunner{})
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
	env, _ := newTestWatchEnv(t, filepath.Join(t.TempDir(), "does-not-exist"), &fakeTmuxRunner{})
	got, err := env.discoverSockets()
	if err != nil || len(got) != 0 {
		t.Fatalf("got=%v err=%v, want nil, nil", got, err)
	}
}

func TestAttachToSocket(t *testing.T) {
	dir := t.TempDir()
	sock := writeFakeSocket(t, dir, "jtv-demo", time.Unix(1700000000, 0))
	runner := &fakeTmuxRunner{live: map[string]bool{sock: true}}
	env, stderr := newTestWatchEnv(t, dir, runner)

	if err := env.attachToSocket(context.Background(), "jtv-demo"); err != nil {
		t.Fatalf("attachToSocket: %v", err)
	}
	if !reflect.DeepEqual(runner.attached, []string{sock}) {
		t.Errorf("attached = %v, want [%s]", runner.attached, sock)
	}
	if !strings.Contains(stderr.String(), "read-only") || !strings.Contains(stderr.String(), "Ctrl+b d") {
		t.Errorf("stderr note missing expected hints: %q", stderr.String())
	}
}

func TestAttachToSocketRejectsBadPrefixAndDeadSession(t *testing.T) {
	dir := t.TempDir()
	deadSock := writeFakeSocket(t, dir, "jtv-dead", time.Unix(1700000000, 0))
	runner := &fakeTmuxRunner{live: map[string]bool{deadSock: false}}
	env, _ := newTestWatchEnv(t, dir, runner)

	if err := env.attachToSocket(context.Background(), "default"); err == nil || !strings.Contains(err.Error(), "must start with") {
		t.Errorf("bad prefix: err = %v", err)
	}
	if err := env.attachToSocket(context.Background(), "jtv-dead"); err == nil || !strings.Contains(err.Error(), "no live tmux session") {
		t.Errorf("dead session: err = %v", err)
	}
	if err := env.attachToSocket(context.Background(), "jtv-missing"); err == nil || !strings.Contains(err.Error(), "no live tmux socket") {
		t.Errorf("missing socket: err = %v", err)
	}
}

func TestWatchNoActiveRun(t *testing.T) {
	dir := t.TempDir()
	env, _ := newTestWatchEnv(t, dir, &fakeTmuxRunner{live: map[string]bool{}})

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

func TestWatchReattachesAcrossScenarios(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	s1 := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", base)

	runner := &fakeTmuxRunner{live: map[string]bool{s1: true}}
	var s2 string
	runner.onAttach = func(sockPath string, f *fakeTmuxRunner) error {
		f.live[sockPath] = false
		if sockPath == s1 {
			s2 = writeFakeSocket(t, dir, "jtv-331-1037332f-02-scen-b", base.Add(10*time.Second))
			f.live[s2] = true
		}
		return errors.New("server exited")
	}

	env, stderr := newTestWatchEnv(t, dir, runner)
	err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("watch: %v", err)
	}
	want := []string{s1, s2}
	if !reflect.DeepEqual(runner.attached, want) {
		t.Fatalf("attached = %v, want %v", runner.attached, want)
	}
	if !strings.Contains(stderr.String(), "E2E run finished") {
		t.Errorf("expected finished message in stderr, got %q", stderr.String())
	}
}

func TestWatchManualDetachStopsCleanly(t *testing.T) {
	dir := t.TempDir()
	s1 := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", time.Unix(1700000000, 0))
	runner := &fakeTmuxRunner{live: map[string]bool{s1: true}}
	// Attach returns nil while session stays live => user pressed Ctrl+b d.
	env, stderr := newTestWatchEnv(t, dir, runner)
	if err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 500 * time.Millisecond}); err != nil {
		t.Fatalf("watch: %v", err)
	}
	if len(runner.attached) != 1 {
		t.Fatalf("attached %d times, want 1", len(runner.attached))
	}
	if !strings.Contains(stderr.String(), "detached from jtv-331-1037332f-01-scen-a") {
		t.Errorf("stderr = %q, want detach notice", stderr.String())
	}
}

func TestWatchAttachErrorWhileSessionLive(t *testing.T) {
	dir := t.TempDir()
	s1 := writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", time.Unix(1700000000, 0))
	attachErr := errors.New("open terminal failed: not a terminal")
	runner := &fakeTmuxRunner{
		live: map[string]bool{s1: true},
		onAttach: func(_ string, _ *fakeTmuxRunner) error {
			return attachErr
		},
	}
	env, _ := newTestWatchEnv(t, dir, runner)
	err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 500 * time.Millisecond})
	if !errors.Is(err, attachErr) {
		t.Fatalf("err = %v, want wrapped %v", err, attachErr)
	}
	if !strings.Contains(err.Error(), "jtv-331-1037332f-01-scen-a") {
		t.Errorf("err = %q, want socket name", err.Error())
	}
	if len(runner.attached) != 1 {
		t.Fatalf("attached %d times, want 1 (must not spin on attach error)", len(runner.attached))
	}
}

func TestWatchPrefersE2EOverManualDecoy(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	// Exact failing case: live manual decoy newer than live E2E, plus a dead newer E2E socket.
	liveE2E := writeFakeSocket(t, dir, "jtv-331-1037332f-25-param-builds-d", base)
	decoy := writeFakeSocket(t, dir, "jtv-demo", base.Add(10*time.Second))
	deadE2E := writeFakeSocket(t, dir, "jtv-354-8f66e559-20-log-heavy-nav-", base.Add(20*time.Second))

	runner := &fakeTmuxRunner{
		live: map[string]bool{
			liveE2E: true,
			decoy:   true,
			deadE2E: false,
		},
		onAttach: func(sockPath string, f *fakeTmuxRunner) error {
			f.live[sockPath] = false
			return errors.New("server exited")
		},
	}
	env, stderr := newTestWatchEnv(t, dir, runner)
	if err := env.watch(context.Background(), watchOptions{poll: 50 * time.Millisecond, gap: 200 * time.Millisecond}); err != nil {
		t.Fatalf("watch: %v", err)
	}
	want := []string{liveE2E}
	if !reflect.DeepEqual(runner.attached, want) {
		t.Fatalf("attached = %v, want %v (must ignore jtv-demo and dead E2E)", runner.attached, want)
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
	env, stderr := newTestWatchEnv(t, dir, runner)

	err := env.watch(context.Background(), watchOptions{wait: 0})
	if err == nil || !strings.Contains(err.Error(), "no active E2E run found") || !strings.Contains(err.Error(), "jtv-demo") || !strings.Contains(err.Error(), "jt attach demo") || !strings.Contains(err.Error(), "--all") {
		t.Fatalf("wait=0 err = %v", err)
	}
	if len(runner.attached) != 0 {
		t.Fatalf("must not attach to decoy, attached=%v", runner.attached)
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
	env, _ := newTestWatchEnv(t, dir, runner)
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

type blockingTmuxRunner struct {
	mu       sync.Mutex
	live     map[string]bool
	attached []string
	onAttach func(ctx context.Context, sockPath string, r *blockingTmuxRunner) error
}

func (r *blockingTmuxRunner) HasSession(_ context.Context, sockPath string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.live[sockPath]
}

func (r *blockingTmuxRunner) Attach(ctx context.Context, sockPath string) error {
	r.mu.Lock()
	r.attached = append(r.attached, sockPath)
	fn := r.onAttach
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, sockPath, r)
	}
	return nil
}

func TestWatchAllSwitchesFromManualToE2E(t *testing.T) {
	dir := t.TempDir()
	base := time.Unix(1700000000, 0)
	decoy := writeFakeSocket(t, dir, "jtv-demo", base)
	var e2eSock string

	runner := &blockingTmuxRunner{
		live: map[string]bool{decoy: true},
	}
	runner.onAttach = func(ctx context.Context, sockPath string, r *blockingTmuxRunner) error {
		if sockPath == decoy {
			// Simulate an E2E scenario appearing while attached to jtv-demo.
			e2eSock = writeFakeSocket(t, dir, "jtv-331-1037332f-01-scen-a", base.Add(5*time.Second))
			r.mu.Lock()
			r.live[e2eSock] = true
			r.mu.Unlock()
			<-ctx.Done()
			return ctx.Err()
		}
		// User detaches cleanly from the E2E session (it remains live).
		return nil
	}

	env, stderr := newTestWatchEnv(t, dir, runner)
	env.sleep = sleepContext
	env.now = time.Now

	if err := env.watch(context.Background(), watchOptions{all: true, poll: 10 * time.Millisecond, gap: 200 * time.Millisecond}); err != nil {
		t.Fatalf("watch --all: %v", err)
	}
	want := []string{decoy, e2eSock}
	if !reflect.DeepEqual(runner.attached, want) {
		t.Fatalf("attached = %v, want %v", runner.attached, want)
	}
	if !runner.HasSession(context.Background(), decoy) {
		t.Errorf("manual session jtv-demo must remain live after switching")
	}
	if !strings.Contains(stderr.String(), "switching from jtv-demo to E2E session jtv-331-1037332f-01-scen-a") {
		t.Errorf("stderr = %q, want switch message", stderr.String())
	}
}

func TestAttachDispatch(t *testing.T) {
	isolate(t)
	if code, out, _ := runJT(t, "attach", "--help"); code != 0 || !strings.HasPrefix(out, "jt attach RUN") || !strings.Contains(out, "ignore-size") {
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
	if code, out, _ := runJT(t, "watch", "--help"); code != 0 || !strings.HasPrefix(out, "jt watch ") || !strings.Contains(out, "--gap") || !strings.Contains(out, "--all") {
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
