package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runJT(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func isolate(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("JT_STATE_ROOT", filepath.Join(root, "state"))
	t.Setenv("JT_EVIDENCE_ROOT", filepath.Join(root, "evidence"))
	t.Setenv("JT_JENKINS_URL", "")
	t.Setenv("JT_CA_CERT", "")
	t.Setenv("JT_BINARY", "")
	t.Setenv("JT_CONFIG_JSON", "")
	t.Setenv("JT_EDITOR", "")
	t.Setenv("JT_COLS", "")
	t.Setenv("JT_ROWS", "")
	return root
}

func TestUsageErrors(t *testing.T) {
	isolate(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"unknown command", []string{"bogus"}, `unknown command "bogus"`},
		{"missing RUN", []string{"keys"}, "keys needs a RUN id"},
		{"bad RUN", []string{"up", "../x"}, "must match"},
		{"too few args", []string{"wait", "demo"}, "wait got 0 argument(s)"},
		{"too many args", []string{"snap", "demo", "a", "b"}, "snap got 2 argument(s)"},
	}
	for _, tt := range tests {
		code, _, stderr := runJT(t, tt.args...)
		if code != 2 || !strings.Contains(stderr, tt.want) {
			t.Errorf("%s: code=%d stderr=%q, want 2 and %q", tt.name, code, stderr, tt.want)
		}
		// Every usage error carries a runnable example.
		if !strings.Contains(stderr, "\n  jt ") {
			t.Errorf("%s: no example invocation in %q", tt.name, stderr)
		}
	}
}

func TestHelp(t *testing.T) {
	isolate(t)
	if code, out, _ := runJT(t); code != 0 || !strings.Contains(out, "jt up      RUN") || !strings.Contains(out, "JT_BINARY") {
		t.Errorf("no args: code=%d", code)
	}
	if code, out, _ := runJT(t, "up", "--help"); code != 0 || !strings.Contains(out, "JT_BINARY") {
		t.Errorf("up --help: code=%d out=%q", code, out)
	}
	if code, out, _ := runJT(t, "wait", "--help"); code != 0 || !strings.HasPrefix(out, "jt wait RUN REGEX") {
		t.Errorf("wait --help: code=%d out=%q", code, out)
	}
	if code, out, _ := runJT(t, "db", "demo", "--help"); code != 0 || !strings.HasPrefix(out, "jt db RUN SQL") {
		t.Errorf("trailing --help: code=%d out=%q", code, out)
	}
}

func TestEveryHelpHasExamples(t *testing.T) {
	helps := map[string]string{"list": helpList}
	for name, cmd := range commands {
		helps[name] = cmd.help
	}
	for name, help := range helps {
		if !strings.Contains(help, "\nExamples:\n  ") || !strings.HasPrefix(exampleOf(help), "jt "+name) {
			t.Errorf("%s --help: first example %q does not invoke it", name, exampleOf(help))
		}
	}
}

func TestLoadConfigGuards(t *testing.T) {
	isolate(t)
	t.Setenv("JT_JENKINS_URL", "https://jenkins.example.com")
	if _, err := loadConfig(context.Background()); err == nil || !strings.Contains(err.Error(), "not local") {
		t.Errorf("remote Jenkins accepted: %v", err)
	}
	if code, _, stderr := runJT(t, "doctor", "demo"); code != 1 || !strings.Contains(stderr, "not local") {
		t.Errorf("remote Jenkins CLI exit: code=%d %q", code, stderr)
	}
	t.Setenv("JT_JENKINS_URL", "")
	t.Setenv("JT_CONFIG_JSON", "{nope")
	if code, _, stderr := runJT(t, "doctor", "demo"); code != 2 || !strings.Contains(stderr, "not valid JSON") {
		t.Errorf("bad JT_CONFIG_JSON: code=%d %q", code, stderr)
	}
	t.Setenv("JT_CONFIG_JSON", "")
	t.Setenv("JT_COLS", "wide")
	if _, err := loadConfig(context.Background()); err == nil {
		t.Error("JT_COLS=wide accepted")
	}
	if code, _, stderr := runJT(t, "doctor", "demo"); code != 2 || !strings.Contains(stderr, "JT_COLS") {
		t.Errorf("bad JT_COLS CLI exit: code=%d %q", code, stderr)
	}
	t.Setenv("JT_COLS", "")
	t.Setenv("JT_BINARY", filepath.Join(t.TempDir(), "missing-bin"))
	if code, _, stderr := runJT(t, "up", "demo"); code != 2 || !strings.Contains(stderr, "JT_BINARY") {
		t.Errorf("bad JT_BINARY CLI exit: code=%d %q", code, stderr)
	}
}

func TestLoadConfigRejectsUnreadableCACert(t *testing.T) {
	isolate(t)
	t.Setenv("JT_JENKINS_URL", "https://127.0.0.1:8443")
	t.Setenv("JT_CA_CERT", filepath.Join(t.TempDir(), "absent.pem"))
	if _, err := loadConfig(context.Background()); err == nil {
		t.Error("an unreadable JT_CA_CERT was accepted")
	}
}

func TestLogTailNoteAndListCLI(t *testing.T) {
	root := isolate(t)
	logPath := filepath.Join(root, "state", "demo", "home", ".local", "share", "JenkTui", "logs", "jenktui.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(logPath, []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := runJT(t, "log", "demo", "2"); code != 0 || out != "b\nc\n" {
		t.Errorf("log 2: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, _, stderr := runJT(t, "note", "demo", "hello", "world"); code != 0 {
		t.Fatalf("note: code=%d stderr=%q", code, stderr)
	}
	transcript, _ := os.ReadFile(filepath.Join(root, "evidence", "demo", "transcript.log"))
	if !strings.HasSuffix(string(transcript), " note: hello world\n") {
		t.Errorf("transcript = %q", transcript)
	}
	if code, out, stderr := runJT(t, "list"); code != 0 || !strings.HasPrefix(out, "demo\t") {
		t.Errorf("list: code=%d out=%q stderr=%q", code, out, stderr)
	}
}

func TestDriveCommandsNeedARunningInstance(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	isolate(t)
	code, _, stderr := runJT(t, "keys", "nosuchrun-jt-test", "Enter")
	if code != 2 || !strings.Contains(stderr, "jt up nosuchrun-jt-test") {
		t.Errorf("code=%d stderr=%q", code, stderr)
	}
}

func TestDownWithoutInstanceIsSafe(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	root := isolate(t)
	for range 2 {
		code, out, stderr := runJT(t, "down", "never-started")
		if code != 0 || !strings.HasPrefix(out, "stopped RUN=never-started") {
			t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "evidence", "never-started", "transcript.log")); err != nil {
		t.Error("down should leave a transcript")
	}
}

func TestMoreUsageErrors(t *testing.T) {
	isolate(t)
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"jenkins no slash", []string{"jenkins", "demo", "job/QA/api/json"}, "must start with /"},
		{"log zero", []string{"log", "demo", "0"}, "must be a positive integer"},
		{"log non-int", []string{"log", "demo", "abc"}, "must be a positive integer"},
	}
	for _, tt := range tests {
		code, _, stderr := runJT(t, tt.args...)
		if code != 2 || !strings.Contains(stderr, tt.want) {
			t.Errorf("%s: code=%d stderr=%q, want 2 and %q", tt.name, code, stderr, tt.want)
		}
		if !strings.Contains(stderr, "\n  jt ") {
			t.Errorf("%s: missing example in %q", tt.name, stderr)
		}
	}
}
