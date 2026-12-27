package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	tmuxSocketPrefix = "jtv-"
	tmuxSessionName  = "jt"

	defaultWatchPoll = 250 * time.Millisecond
	defaultWatchGap  = 15 * time.Second
)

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
	sockDir    string
	uid        int
	isSocket   func(os.FileInfo) bool
	ownedBy    func(os.FileInfo, int) bool
	runner     tmuxRunner
	now        func() time.Time
	sleep      func(context.Context, time.Duration) error
	stderr     io.Writer
	attachNote func(w io.Writer, sockName string)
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
	isSocket := env.isSocket
	if isSocket == nil {
		isSocket = func(fi os.FileInfo) bool { return fi.Mode()&os.ModeSocket != 0 }
	}
	if !isSocket(info) {
		return socketInfo{}, fmt.Errorf("refusing %s: not a Unix socket", sockPath)
	}
	ownedBy := env.ownedBy
	if ownedBy == nil {
		ownedBy = socketOwnedBy
	}
	if !ownedBy(info, env.uid) {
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

// findLiveSocket returns the newest owned jtv-* socket with a live jt session.
func (env watchEnv) findLiveSocket(ctx context.Context) (socketInfo, bool, error) {
	sockets, err := env.discoverSockets()
	if err != nil {
		return socketInfo{}, false, err
	}
	for _, sock := range sockets {
		if ctx.Err() != nil {
			return socketInfo{}, false, ctx.Err()
		}
		if env.runner.HasSession(ctx, sock.Path) {
			return sock, true, nil
		}
	}
	return socketInfo{}, false, nil
}

func (env watchEnv) waitForLiveSocket(ctx context.Context, timeout, poll time.Duration) (socketInfo, bool, error) {
	deadline := env.now().Add(timeout)
	for {
		sock, ok, err := env.findLiveSocket(ctx)
		if err != nil || ok {
			return sock, ok, err
		}
		remaining := deadline.Sub(env.now())
		if remaining <= 0 {
			return socketInfo{}, false, nil
		}
		wait := poll
		if wait <= 0 || wait > remaining {
			wait = remaining
		}
		if err := env.sleep(ctx, wait); err != nil {
			return socketInfo{}, false, err
		}
	}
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
	if env.attachNote != nil {
		env.attachNote(env.stderr, sock.Name)
	} else if env.stderr != nil {
		fmt.Fprintf(env.stderr, "jt: attaching read-only to %s (session %s; detach with Ctrl+b d)\n", sock.Name, tmuxSessionName)
	}
	return env.runner.Attach(ctx, sock.Path)
}

type watchOptions struct {
	wait time.Duration
	poll time.Duration
	gap  time.Duration
}

func (env watchEnv) watch(ctx context.Context, opts watchOptions) error {
	if opts.poll <= 0 {
		opts.poll = defaultWatchPoll
	}
	if opts.gap <= 0 {
		opts.gap = defaultWatchGap
	}

	sock, ok, err := env.findLiveSocket(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	if !ok {
		if opts.wait <= 0 {
			return fmt.Errorf("no active E2E run found (no live %s* tmux socket in %s)", tmuxSocketPrefix, env.sockDir)
		}
		if env.stderr != nil {
			fmt.Fprintf(env.stderr, "jt: waiting up to %s for an active E2E run in %s...\n", opts.wait, env.sockDir)
		}
		sock, ok, err = env.waitForLiveSocket(ctx, opts.wait, opts.poll)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if !ok {
			return fmt.Errorf("no active E2E run found within %s (no live %s* tmux socket in %s)", opts.wait, tmuxSocketPrefix, env.sockDir)
		}
	}

	for {
		if env.stderr != nil {
			fmt.Fprintf(env.stderr, "jt: watching %s (read-only, no resize; Ctrl+b d detaches, Ctrl+C stops watch)\n", sock.Name)
		}
		attachErr := env.runner.Attach(ctx, sock.Path)
		if ctx.Err() != nil || errors.Is(attachErr, context.Canceled) {
			return nil
		}
		// If the session is still live after Attach returns: a nil error means
		// the user detached manually (stop cleanly), while a non-nil error means
		// attach failed (return it instead of spinning in a reattach loop).
		if env.runner.HasSession(ctx, sock.Path) {
			if attachErr != nil {
				return fmt.Errorf("attach to %s failed while session is still live: %w", sock.Name, attachErr)
			}
			if env.stderr != nil {
				fmt.Fprintf(env.stderr, "jt: detached from %s\n", sock.Name)
			}
			return nil
		}
		if env.stderr != nil {
			fmt.Fprintf(env.stderr, "jt: %s ended; waiting up to %s for next scenario...\n", sock.Name, opts.gap)
		}
		next, found, err := env.waitForLiveSocket(ctx, opts.gap, opts.poll)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			return err
		}
		if !found {
			if env.stderr != nil {
				fmt.Fprintf(env.stderr, "jt: no next scenario found; E2E run finished\n")
			}
			return nil
		}
		sock = next
	}
}
