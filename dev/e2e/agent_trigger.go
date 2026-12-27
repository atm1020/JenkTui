package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// TriggerAsAgent launches a controlled second OS process using the real
// core.ActorAgent + store + poll tracker against this scenario's isolated
// runs.db and the suite's disposable Jenkins controller.
func (sc *ScenarioContext) TriggerAsAgent(ctx context.Context, serverID, jobURLPath string) (int64, error) {
	if sc.session == nil {
		return 0, errors.New("cannot trigger as agent before Start")
	}
	if sc.RepoRoot == "" {
		return 0, errors.New("missing repo root for agenttrigger helper")
	}
	dataDir := filepath.Join(sc.session.HomeDir(), ".local", "share", "JenkTui")
	user := sc.Env.User
	if user == "" {
		user = defaultJenkinsUser
	}
	cmd := exec.CommandContext(ctx, "go", "run", "./dev/agenttrigger")
	cmd.Dir = sc.RepoRoot
	cmd.Env = append(os.Environ(),
		"AGENT_TRIGGER_DATA_DIR="+dataDir,
		"AGENT_TRIGGER_SERVER_ID="+serverID,
		"AGENT_TRIGGER_JENKINS_URL="+sc.Env.JenkinsURL,
		"AGENT_TRIGGER_JOB_PATH="+jobURLPath,
		"AGENT_TRIGGER_USER="+user,
		"AGENT_TRIGGER_TOKEN="+sc.Env.Token,
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return 0, fmt.Errorf("running agenttrigger helper: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	for line := range strings.SplitSeq(strings.TrimSpace(stdout.String()), "\n") {
		if after, ok := strings.CutPrefix(strings.TrimSpace(line), "queue_id="); ok {
			id, err := strconv.ParseInt(after, 10, 64)
			if err != nil || id <= 0 {
				return 0, fmt.Errorf("invalid queue_id from agenttrigger: %q", line)
			}
			return id, nil
		}
	}
	return 0, fmt.Errorf("agenttrigger did not emit queue_id (stdout=%q)", stdout.String())
}

// ResizePane resizes the scenario's isolated tmux pane to cols x rows so
// narrow-width truncation can be verified live on the current view.
func (sc *ScenarioContext) ResizePane(ctx context.Context, cols, rows int) error {
	if sc.session == nil {
		return errors.New("cannot resize pane before Start")
	}
	cmd := exec.CommandContext(ctx, "tmux", "-L", sc.session.SocketName(), "resize-window", "-t", "jt", "-x", fmt.Sprint(cols), "-y", fmt.Sprint(rows))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("resizing pane to %dx%d: %w: %s", cols, rows, err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
