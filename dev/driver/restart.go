package driver

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// PanePID returns the OS process ID of the running application inside the
// session's private tmux pane.
func (s *Session) PanePID(ctx context.Context) (int, error) {
	if err := s.needRunning(ctx); err != nil {
		return 0, err
	}
	raw := s.paneValue(ctx, "#{pane_pid}")
	pid, err := strconv.Atoi(raw)
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("invalid pane pid %q for RUN=%s", raw, s.run)
	}
	return pid, nil
}

// Restart stops any running process in this RUN's private tmux server and
// starts a fresh JenkTui process against the same isolated HOME, preserving
// that RUN's config.json, server.json, runs.db, logs, and evidence directory.
//
// Unlike Up, Restart never overwrites config.json or server.json; unlike Down,
// Restart never deletes StateDir. Callers must have previously initialized the
// session with Up and must still call Down when finished.
func (s *Session) Restart(ctx context.Context) (UpResult, error) {
	if err := ctx.Err(); err != nil {
		return UpResult{}, err
	}
	cfgDir := filepath.Join(s.home, ".config", "JenkTui")
	tmuxConf := filepath.Join(s.state, "tmux.conf")
	if !dirExists(cfgDir) || !pathExists(tmuxConf) {
		return UpResult{}, fmt.Errorf("%w: RUN=%s has no initialized state to restart (call Up first)", ErrNotRunning, s.run)
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		return UpResult{}, errors.New("tmux not installed")
	}
	if code, _, err := s.JenkinsGet(ctx, "/api/json"); code != http.StatusOK {
		if err != nil {
			return UpResult{}, fmt.Errorf("cannot reach jenkins at %s: %w", s.cfg.JenkinsURL, err)
		}
		return UpResult{}, fmt.Errorf("jenkins at %s answered HTTP %d", s.cfg.JenkinsURL, code)
	}

	// Stop only this RUN's private tmux server while preserving StateDir and HOME.
	if s.Alive(ctx) {
		if !s.PaneDead(ctx) {
			_, _ = s.tmux(ctx, "send-keys", "-t", "jt", "C-c")
			timer := time.NewTimer(100 * time.Millisecond)
			for i := 0; i < 20 && !s.PaneDead(ctx); i++ {
				if i > 0 {
					timer.Reset(100 * time.Millisecond)
				}
				select {
				case <-ctx.Done():
					timer.Stop()
					s.killServer()
					return UpResult{}, ctx.Err()
				case <-timer.C:
				}
			}
			timer.Stop()
		}
		_, _ = s.tmux(ctx, "kill-server")
	}

	if err := ctx.Err(); err != nil {
		return UpResult{}, err
	}

	appCmd := s.appCommand()
	args := []string{
		"-f", tmuxConf, "new-session", "-d", "-s", "jt",
		"-x", fmt.Sprint(s.cfg.Cols), "-y", fmt.Sprint(s.cfg.Rows),
	}
	if _, err := s.tmux(ctx, append(args, appCmd...)...); err != nil {
		return UpResult{}, err
	}
	if _, err := s.tmux(ctx, "set", "-g", "window-size", "manual"); err != nil {
		s.killServer()
		return UpResult{}, err
	}
	if err := s.transcriptf("restart: %s (HOME=%s, %dx%d, jenkins=%s)", s.bin, s.home, s.cfg.Cols, s.cfg.Rows, s.cfg.JenkinsURL); err != nil {
		s.killServer()
		return UpResult{}, err
	}

	screen, err := s.waitFor(ctx, readyPattern, s.cfg.ReadyTimeout, false)
	if err != nil {
		if ctx.Err() != nil {
			s.killServer()
			return UpResult{}, err
		}
		return UpResult{}, fmt.Errorf("restarted app did not reach the home view (%w)", err)
	}
	state := "home"
	if strings.Contains(screen, "Select Jenkins server") {
		state = "server-picker"
	}
	if err := s.transcriptf("ready: %s", state); err != nil {
		return UpResult{}, err
	}
	if err := os.Chmod(s.home, 0o700); err != nil {
		return UpResult{}, err
	}
	return UpResult{
		RunID:       s.run,
		State:       state,
		EvidenceDir: s.evid,
		BinaryPath:  s.bin,
	}, nil
}
