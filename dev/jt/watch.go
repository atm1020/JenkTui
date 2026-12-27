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
	"strings"
	"sync"
	"time"
)

const (
	tmuxSocketPrefix = "jtv-"
	tmuxSessionName  = "jt"

	defaultWatchPoll = 250 * time.Millisecond
	defaultWatchGap  = 15 * time.Second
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
type tmuxRunner interface {
	HasSession(ctx context.Context, sockPath string) bool
	Attach(ctx context.Context, sockPath string) error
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
	stderr   io.Writer
}

func (env watchEnv) logf(format string, args ...any) {
	if env.stderr != nil {
		fmt.Fprintf(env.stderr, format, args...)
	}
}

func defaultWatchEnv(stderr io.Writer) (watchEnv, error) {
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

func (execTmuxRunner) Attach(ctx context.Context, sockPath string) error {
	cmd := exec.CommandContext(ctx, "tmux", attachArgs(sockPath)...)
	configureAttachCancel(cmd)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// hasSessionArgs builds the read-only tmux argv that checks whether session jt exists.
func hasSessionArgs(sockPath string) []string {
	return []string{"-S", sockPath, "has-session", "-t", tmuxSessionName}
}

// attachArgs builds the read-only, non-resizing tmux attach argv for session jt.
func attachArgs(sockPath string) []string {
	return []string{"-S", sockPath, "attach", "-r", "-f", "ignore-size", "-t", tmuxSessionName}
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
		return fmt.Sprintf("ignoring manual session %s (attach with: jt attach %s; or pass --all)", names[0], run)
	}
	return fmt.Sprintf("ignoring manual sessions %s (attach with: jt attach RUN; or pass --all)", strings.Join(names, ", "))
}

func (env watchEnv) logIgnoredOnce(ignored []socketInfo, last *string) {
	if len(ignored) == 0 {
		*last = ""
		return
	}
	msg := formatIgnoredHint(ignored)
	if msg != *last {
		*last = msg
		env.logf("jt: %s\n", msg)
	}
}

func (env watchEnv) waitForLiveSocket(ctx context.Context, timeout, poll time.Duration, allowAll bool) (socketInfo, bool, []socketInfo, error) {
	deadline := env.now().Add(timeout)
	var lastIgnored string
	for {
		sock, ok, ignored, err := env.findLiveSocket(ctx, allowAll)
		if err != nil || ok {
			return sock, ok, nil, err
		}
		env.logIgnoredOnce(ignored, &lastIgnored)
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

func (env watchEnv) attachToSocket(ctx context.Context, sockName string) error {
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
	env.logf("jt: attaching read-only to %s (session %s; detach with Ctrl+b d)\n", sock.Name, tmuxSessionName)
	return env.runner.Attach(ctx, sock.Path)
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
		sock, ok, ignored, err = env.waitForLiveSocket(ctx, opts.wait, opts.poll, opts.all)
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

	for {
		env.logf("jt: watching %s (read-only; Ctrl+b d detaches, Ctrl+C stops while waiting)\n", sock.Name)
		attachCtx, cancelAttach := context.WithCancel(ctx)
		pollCtx, cancelPoll := context.WithCancel(ctx)
		switchCh := make(chan socketInfo, 1)
		var wg sync.WaitGroup
		if opts.all && !isE2ESocket(sock.Name) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					if err := env.sleep(pollCtx, opts.poll); err != nil {
						return
					}
					next, found, _, err := env.findLiveSocket(pollCtx, false)
					if err != nil {
						return
					}
					if found {
						switchCh <- next
						cancelAttach()
						return
					}
				}
			}()
		}

		attachErr := env.runner.Attach(attachCtx, sock.Path)
		cancelPoll()
		wg.Wait()
		cancelAttach()

		if ctx.Err() != nil {
			return nil
		}
		select {
		case next := <-switchCh:
			env.logf("jt: switching from %s to E2E session %s\n", sock.Name, next.Name)
			sock = next
			continue
		default:
		}
		if errors.Is(attachErr, context.Canceled) {
			return nil
		}
		// If the session is still live after Attach returns: a nil error means
		// the user detached manually (stop cleanly), while a non-nil error means
		// attach failed (return it instead of spinning in a reattach loop).
		if env.runner.HasSession(ctx, sock.Path) {
			if attachErr != nil {
				return fmt.Errorf("attach to %s failed while session is still live: %w", sock.Name, attachErr)
			}
			env.logf("jt: detached from %s\n", sock.Name)
			return nil
		}
		env.logf("jt: %s ended; waiting up to %s for next scenario...\n", sock.Name, opts.gap)
		next, found, _, err := env.waitForLiveSocket(ctx, opts.gap, opts.poll, opts.all)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if !found {
			env.logf("jt: no next scenario found; E2E run finished\n")
			return nil
		}
		sock = next
	}
}
