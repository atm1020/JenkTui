package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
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
	helps := map[string]string{"list": helpList, "watch": helpWatch}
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
	if _, err := os.Stat(filepath.Join(root, "evidence", "never-started")); !os.IsNotExist(err) {
		t.Error("down on an unknown RUN must not create an evidence directory")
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

func startFakeJenkins(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/json", "/job/DevTeam/job/Frontend/job/mobile-app/api/json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func buildFakeApp(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	src := `package main

import (
	"bufio"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func main() {
	home := os.Getenv("HOME")
	logDir := filepath.Join(home, ".local", "share", "JenkTui", "logs")
	_ = os.MkdirAll(logDir, 0o755)
	_ = os.WriteFile(filepath.Join(logDir, "jenktui.log"), []byte("Starting JenkTui version=fake\n"), 0o644)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		os.Exit(0)
	}()

	fmt.Println("Jenkins   2.492.1")
	fmt.Println("footer: home")

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "DIE" {
			fmt.Println("DYING ON COMMAND")
			time.Sleep(100 * time.Millisecond)
			os.Exit(1)
		}
		fmt.Printf("ECHO:%s\n", line)
		fmt.Printf("footer: %s\n", line)
	}
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module fakeapp\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(srcDir, "fake-jenktui")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".")
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake app: %v\n%s", err, out)
	}
	return bin
}

func TestSharedSessionBetweenGoAndJT(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	bg := context.Background()

	t.Run("Go launches, jt drives and tears down", func(t *testing.T) {
		root := isolate(t)
		stateRoot := filepath.Join(root, "state")
		evidRoot := filepath.Join(root, "evidence")
		t.Setenv("JT_JENKINS_URL", jenkins.URL)
		// Deliberately leave JT_BINARY unset so jt doctor proves it uses the
		// shared binary-path metadata written by the Go driver.
		t.Setenv("JT_BINARY", "")

		const runID = "shared-go-to-jt"
		sess, err := driver.NewSession(driver.Config{
			BinaryPath:   bin,
			JenkinsURL:   jenkins.URL,
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			PollInterval: 50 * time.Millisecond,
		}, runID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = sess.Down(bg) })

		res, err := sess.Up(bg)
		if err != nil {
			t.Fatalf("Go Up failed: %v", err)
		}
		if res.State != "home" {
			t.Fatalf("Up state = %q, want home", res.State)
		}

		// Operate the exact same session through jt.
		if code, out, stderr := runJT(t, "doctor", runID); code != 0 || !strings.Contains(out, "ok   pane runs our binary") {
			t.Fatalf("jt doctor: code=%d out=%q stderr=%q", code, out, stderr)
		}
		if code, _, stderr := runJT(t, "type", runID, "from-jt"); code != 0 {
			t.Fatalf("jt type: code=%d stderr=%q", code, stderr)
		}
		if code, _, stderr := runJT(t, "keys", runID, "Enter"); code != 0 {
			t.Fatalf("jt keys: code=%d stderr=%q", code, stderr)
		}
		if code, out, stderr := runJT(t, "wait", runID, "ECHO:from-jt", "5"); code != 0 || !strings.Contains(out, "wait matched /ECHO:from-jt/") {
			t.Fatalf("jt wait: code=%d out=%q stderr=%q", code, out, stderr)
		}
		if code, out, stderr := runJT(t, "crumb", runID, "footer: from-jt", "5"); code != 0 || !strings.Contains(out, "crumb matched") {
			t.Fatalf("jt crumb: code=%d out=%q stderr=%q", code, out, stderr)
		}
		if code, out, stderr := runJT(t, "screen", runID); code != 0 || !strings.Contains(out, "ECHO:from-jt") {
			t.Fatalf("jt screen: code=%d out=%q stderr=%q", code, out, stderr)
		}
		if code, out, stderr := runJT(t, "snap", runID, "shared-shot"); code != 0 || !strings.Contains(out, "shared-shot.txt") {
			t.Fatalf("jt snap: code=%d out=%q stderr=%q", code, out, stderr)
		}

		// Go API reads the screen state driven by jt.
		screen, err := sess.Screen(bg)
		if err != nil || !strings.Contains(screen, "ECHO:from-jt") {
			t.Fatalf("Go Screen after jt input = %q, %v", screen, err)
		}

		// jt tears down the session started by Go.
		if code, out, stderr := runJT(t, "down", runID); code != 0 || !strings.HasPrefix(out, "stopped RUN="+runID) {
			t.Fatalf("jt down: code=%d out=%q stderr=%q", code, out, stderr)
		}
		if sess.Alive(bg) {
			t.Error("Go Alive still true after jt down")
		}
		if _, err := os.Stat(sess.StateDir()); !os.IsNotExist(err) {
			t.Errorf("state dir still exists after jt down: %v", err)
		}
		transcript, err := os.ReadFile(filepath.Join(sess.EvidenceDir(), "transcript.log"))
		if err != nil {
			t.Fatalf("reading shared transcript: %v", err)
		}
		for _, want := range []string{"up:", "ready: home", "type: from-jt", "keys: Enter", "wait ok: /ECHO:from-jt/", "snap: shared-shot", "down"} {
			if !strings.Contains(string(transcript), want) {
				t.Errorf("transcript missing %q:\n%s", want, transcript)
			}
		}
		if _, err := os.Stat(filepath.Join(sess.EvidenceDir(), "server.json")); !os.IsNotExist(err) {
			t.Error("server.json must not be copied into evidence")
		}
	})

	t.Run("jt launches, Go drives and tears down", func(t *testing.T) {
		root := isolate(t)
		stateRoot := filepath.Join(root, "state")
		evidRoot := filepath.Join(root, "evidence")
		t.Setenv("JT_JENKINS_URL", jenkins.URL)
		t.Setenv("JT_BINARY", bin)

		const runID = "shared-jt-to-go"
		if code, out, stderr := runJT(t, "up", runID); code != 0 || !strings.Contains(out, "ready RUN="+runID+" state=home") {
			t.Fatalf("jt up: code=%d out=%q stderr=%q", code, out, stderr)
		}

		// Attach via Go API without supplying BinaryPath.
		sess, err := driver.NewSession(driver.Config{
			JenkinsURL:   jenkins.URL,
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			PollInterval: 50 * time.Millisecond,
		}, runID)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = sess.Down(bg) })

		report, err := sess.Doctor(bg)
		if err != nil {
			var buf bytes.Buffer
			report.Format(&buf)
			t.Fatalf("Go Doctor on jt-launched session failed: %v\n%s", err, buf.String())
		}

		// Verify CLI live-session invalid argument exit codes while up.
		if code, _, stderr := runJT(t, "wait", runID, "[bad-regex"); code != 2 || !strings.Contains(stderr, "bad REGEX") {
			t.Errorf("jt wait bad regex: code=%d stderr=%q", code, stderr)
		}
		if code, _, stderr := runJT(t, "crumb", runID, "home", "0"); code != 2 || !strings.Contains(stderr, "positive number") {
			t.Errorf("jt crumb bad seconds: code=%d stderr=%q", code, stderr)
		}
		if code, _, stderr := runJT(t, "snap", runID, "../escape"); code != 2 || !strings.Contains(stderr, "must match") {
			t.Errorf("jt snap bad name: code=%d stderr=%q", code, stderr)
		}
		for _, dot := range []string{".", ".."} {
			if code, _, stderr := runJT(t, "snap", runID, dot); code != 2 || !strings.Contains(stderr, "must match") {
				t.Errorf("jt snap %q: code=%d stderr=%q", dot, code, stderr)
			}
		}

		// Drive via Go API and verify through both Go and jt.
		if err := sess.Type(bg, "from-go"); err != nil {
			t.Fatal(err)
		}
		if err := sess.SendKeys(bg, "Enter"); err != nil {
			t.Fatal(err)
		}
		if _, err := sess.Wait(bg, regexp.MustCompile("ECHO:from-go"), 5*time.Second); err != nil {
			t.Fatalf("Go Wait failed: %v", err)
		}
		if _, err := sess.WaitCrumb(bg, regexp.MustCompile("footer: from-go"), 5*time.Second); err != nil {
			t.Fatalf("Go WaitCrumb failed: %v", err)
		}
		if code, out, stderr := runJT(t, "screen", runID); code != 0 || !strings.Contains(out, "ECHO:from-go") {
			t.Fatalf("jt screen after Go input: code=%d out=%q stderr=%q", code, out, stderr)
		}
		// Verify CLI real-timeout text and exit code 1 remain intact.
		if code, _, stderr := runJT(t, "wait", runID, "NEVER_MATCH_CLI", "0.2"); code != 1 ||
			!strings.Contains(stderr, "timed out after 200ms waiting for /NEVER_MATCH_CLI/") ||
			!strings.Contains(stderr, "--- screen ---") {
			t.Errorf("jt wait timeout: code=%d stderr=%q", code, stderr)
		}

		// Kill the app inside the pane and confirm jt keys/type fail with exit 1.
		if err := sess.Type(bg, "DIE"); err != nil {
			t.Fatal(err)
		}
		if err := sess.SendKeys(bg, "Enter"); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for !sess.PaneDead(bg) {
			if time.Now().After(deadline) {
				t.Fatal("pane did not die after DIE")
			}
			time.Sleep(50 * time.Millisecond)
		}
		if code, _, stderr := runJT(t, "keys", runID, "Enter"); code != 1 || !strings.Contains(stderr, "dead") {
			t.Errorf("jt keys on dead pane: code=%d stderr=%q, want exit 1", code, stderr)
		}
		if code, _, stderr := runJT(t, "type", runID, "nope"); code != 1 || !strings.Contains(stderr, "dead") {
			t.Errorf("jt type on dead pane: code=%d stderr=%q, want exit 1", code, stderr)
		}

		// Go API tears down the session started by jt.
		if _, err := sess.Down(bg); err != nil {
			t.Fatalf("Go Down failed: %v", err)
		}
		if code, _, stderr := runJT(t, "screen", runID); code != 2 || !strings.Contains(stderr, "no instance for RUN="+runID) {
			t.Errorf("jt screen after Go Down: code=%d stderr=%q", code, stderr)
		}
		if code, out, _ := runJT(t, "list"); code != 0 || strings.Contains(out, runID) {
			t.Errorf("jt list after Go Down still contains %s: code=%d out=%q", runID, code, out)
		}
		transcript, err := os.ReadFile(filepath.Join(sess.EvidenceDir(), "transcript.log"))
		if err != nil {
			t.Fatalf("reading shared transcript: %v", err)
		}
		for _, want := range []string{"up:", "ready: home", "type: from-go", "keys: Enter", "wait ok: /ECHO:from-go/", "crumb ok: /footer: from-go/", "down"} {
			if !strings.Contains(string(transcript), want) {
				t.Errorf("transcript missing %q:\n%s", want, transcript)
			}
		}
	})
}

func TestCLIEnvIsolatesHome(t *testing.T) {
	isolate(t)
	cfg, err := loadConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s, err := driver.NewSession(cfg, "cli-env")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", "/should-not-leak")
	t.Setenv("JENKINS_TOKEN", "secret-should-not-leak")
	env := s.CLIEnv()
	if !slices.Contains(env, "HOME="+s.HomeDir()) {
		t.Errorf("CLIEnv missing HOME=%s: %v", s.HomeDir(), env)
	}
	for _, entry := range env {
		if strings.HasPrefix(entry, "XDG_") || strings.HasPrefix(entry, "JENKINS_") {
			t.Errorf("CLIEnv leaked host variable %q", entry)
		}
	}
}

func TestCLIRunsIsolatedBinaryAndPropagatesExitCode(t *testing.T) {
	root := isolate(t)
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"cli", "cli-test", "version"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("version exit=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	var ver struct {
		OK      bool   `json:"ok"`
		Version string `json:"version"`
		Full    string `json:"full"`
	}
	if err := json.Unmarshal(out.Bytes(), &ver); err != nil {
		t.Fatalf("version stdout is not valid JSON: %v: %q", err, out.String())
	}
	if !ver.OK || ver.Version == "" || ver.Full == "" {
		t.Errorf("unexpected version payload: %+v", ver)
	}
	serverPath := filepath.Join(root, "state", "cli-test", "home", ".config", "JenkTui", "server.json")
	st, err := os.Stat(serverPath)
	if err != nil {
		t.Fatalf("expected isolated server.json at %s: %v", serverPath, err)
	}
	if perm := st.Mode().Perm(); perm != 0o600 {
		t.Errorf("server.json perm = %o, want 600", perm)
	}

	out.Reset()
	errOut.Reset()
	code = run(context.Background(), []string{"cli", "cli-test", "trigger"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("trigger without job exit=%d, want 2; stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("unexpected stderr on usage_error JSON: %q", errOut.String())
	}
	var trigErr struct {
		OK     bool   `json:"ok"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(out.Bytes(), &trigErr); err != nil {
		t.Fatalf("trigger error stdout is not valid JSON: %v: %q", err, out.String())
	}
	if trigErr.OK || trigErr.Status != "usage_error" {
		t.Errorf("unexpected usage_error payload: %+v", trigErr)
	}

	out.Reset()
	errOut.Reset()
	code = run(context.Background(), []string{"cli", "cli-test", "--help"}, &out, &errOut)
	if code != 0 || !strings.Contains(errOut.String(), "jenktui-cli") {
		t.Errorf("cli --help forwarding: code=%d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}

	transcript, err := os.ReadFile(filepath.Join(root, "evidence", "cli-test", "transcript.log"))
	if err != nil {
		t.Fatalf("expected transcript.log: %v", err)
	}
	if !strings.Contains(string(transcript), "cli exit=0: version") || !strings.Contains(string(transcript), "cli exit=2: trigger") {
		t.Errorf("transcript missing CLI entries:\n%s", transcript)
	}
}
