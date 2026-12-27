//go:build unix

package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNewProcessGroupCmdKillsChildGroupOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd, stop := newProcessGroupCmdWithGrace(ctx, 250*time.Millisecond, "sh", "-c", "trap '' TERM; sleep 30 & echo $!; wait")
	defer stop()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("read child pid: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q: %v", line, err)
	}

	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("expected cancelled command to return an error")
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("grandchild pid %d survived process-group cancellation", childPID)
}

func TestNewProcessGroupCmdRunsSIGTERMHandlerBeforeSIGKILL(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "sigterm-ran")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	script := `trap 'printf cleaned > "$1"; exit 0' TERM; echo ready; while :; do sleep 0.1; done`
	cmd, stop := newProcessGroupCmdWithGrace(ctx, 5*time.Second, "sh", "-c", script, "sh", marker)
	defer stop()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(stdout).ReadString('\n'); err != nil {
		t.Fatalf("read readiness line: %v", err)
	}

	start := time.Now()
	cancel()
	_ = cmd.Wait()
	elapsed := time.Since(start)

	got, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("expected SIGTERM handler marker %s: %v", marker, err)
	}
	if string(got) != "cleaned" {
		t.Fatalf("marker content = %q, want %q", got, "cleaned")
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("expected graceful SIGTERM exit before grace period, took %v", elapsed)
	}
}

func TestReproCancelGraceCoversE2ETeardownWindow(t *testing.T) {
	suitePath := filepath.Join("..", "e2e", "suite.go")
	data, err := os.ReadFile(suitePath)
	if err != nil {
		t.Fatalf("read %s: %v", suitePath, err)
	}
	re := regexp.MustCompile(`defaultTeardownWindow\s*=\s*(\d+)\s*\*\s*time\.Second`)
	match := re.FindSubmatch(data)
	if len(match) != 2 {
		t.Fatalf("could not find defaultTeardownWindow in %s", suitePath)
	}
	secs, err := strconv.Atoi(string(match[1]))
	if err != nil {
		t.Fatalf("parse defaultTeardownWindow %q: %v", match[1], err)
	}
	teardownWindow := time.Duration(secs) * time.Second
	if reproCancelGrace <= teardownWindow {
		t.Fatalf("reproCancelGrace (%v) must exceed dev/e2e defaultTeardownWindow (%v)", reproCancelGrace, teardownWindow)
	}
}
