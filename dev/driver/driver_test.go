package driver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func isolateEnv(t *testing.T) string {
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

func TestIsLocalURL(t *testing.T) {
	for url, want := range map[string]bool{
		"http://127.0.0.1:8080":           true,
		"http://localhost:8081":           true,
		"https://127.0.0.1:8443":          true,
		"https://localhost:8443":          true,
		"http://localhost:8080@evil.com/": false,
		"http://127.0.0.1:80@evil.com":    false,
		"http://user:pw@localhost:8080":   false,
		"http://localhost":                false,
		"http://127.0.0.1":                false,
		"http://localhost:":               false,
		"http://127.0.0.1.evil:8080":      false,
		"https://127.0.0.1.evil:8443":     false,
		"http://10.0.0.5:8080":            false,
		"https://jenkins.corp:443":        false,
		"ftp://127.0.0.1:8080":            false,
	} {
		if got := IsLocalURL(url); got != want {
			t.Errorf("IsLocalURL(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestLoadConfigGuards(t *testing.T) {
	isolateEnv(t)
	t.Setenv("JT_JENKINS_URL", "https://jenkins.example.com")
	if _, err := LoadConfigFromEnv(context.Background()); !errors.Is(err, ErrNonLocalURL) || !strings.Contains(err.Error(), "not local") {
		t.Errorf("remote Jenkins accepted: %v", err)
	}
	t.Setenv("JT_JENKINS_URL", "")
	t.Setenv("JT_CONFIG_JSON", "{nope")
	if _, err := LoadConfigFromEnv(context.Background()); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("bad JT_CONFIG_JSON: %v", err)
	}
	t.Setenv("JT_CONFIG_JSON", "")
	t.Setenv("JT_COLS", "wide")
	if _, err := LoadConfigFromEnv(context.Background()); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("JT_COLS=wide accepted: %v", err)
	}
}

func TestLoadConfigRejectsUnreadableCACert(t *testing.T) {
	isolateEnv(t)
	t.Setenv("JT_JENKINS_URL", "https://127.0.0.1:8443")
	t.Setenv("JT_CA_CERT", filepath.Join(t.TempDir(), "absent.pem"))
	if _, err := LoadConfigFromEnv(context.Background()); err == nil {
		t.Error("an unreadable JT_CA_CERT was accepted")
	}
}

func TestServerJSONCarriesCACertPath(t *testing.T) {
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, []byte("cert"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(Config{
		JenkinsURL: "https://127.0.0.1:8443", User: "u", Token: "t",
		CACertPath: caPath, SecondServer: true, StateRoot: t.TempDir(), EvidenceRoot: t.TempDir(),
	}, "x")
	if err != nil {
		t.Fatal(err)
	}

	raw, err := s.serverJSON()
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Servers []struct {
			CACertPath string `json:"ca_cert_path"`
		} `json:"servers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Servers) != 2 {
		t.Fatalf("got %d servers, want 2", len(parsed.Servers))
	}
	for i, server := range parsed.Servers {
		if server.CACertPath != caPath {
			t.Errorf("server %d ca_cert_path = %q, want %q", i, server.CACertPath, caPath)
		}
	}

	withoutCA, err := NewSession(Config{
		JenkinsURL: "http://127.0.0.1:8080", User: "u", Token: "t",
		StateRoot: t.TempDir(), EvidenceRoot: t.TempDir(),
	}, "x")
	if err != nil {
		t.Fatal(err)
	}
	raw, err = withoutCA.serverJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ca_cert_path") {
		t.Errorf("server.json carries ca_cert_path with none configured: %s", raw)
	}
}

func TestServerJSON(t *testing.T) {
	s, err := NewSession(Config{
		JenkinsURL: "http://127.0.0.1:8080", User: "u", Token: "t",
		SecondServer: true, StateRoot: t.TempDir(), EvidenceRoot: t.TempDir(),
	}, "x")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := s.serverJSON()
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Servers []serverEntry }
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Servers) != 2 || got.Servers[0].ID != "local" || got.Servers[1].ID != "local-b" || got.Servers[1].APIToken != "t" {
		t.Errorf("servers = %+v", got.Servers)
	}
}

func TestFooterRow(t *testing.T) {
	screen := "Health Score\n\n   admin  DevTeam  Frontend  mobile-app   Added to favorites  \n\n   \n"
	if got := FooterRow(screen); !strings.Contains(got, "mobile-app") {
		t.Errorf("FooterRow = %q", got)
	}
	if got := FooterRow("\n \n"); got != "" {
		t.Errorf("blank screen footer = %q", got)
	}
}

func TestQueryTableAndBackup(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "runs.db")
	db, err := sql.Open("sqlite", src)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `create table favorites(server_id text, name text, note text);
		insert into favorites values ('local', 'mobile-app', null), ('local', 'two
lines', 'x')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	ro, err := openReadOnly(src)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	var out bytes.Buffer
	if err := queryTable(ctx, ro, "select * from favorites", &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[0], "server_id") || !strings.HasPrefix(lines[1], "---") ||
		!strings.Contains(lines[3], "two lines") {
		t.Errorf("table:\n%s", out.String())
	}
	if _, err := ro.ExecContext(ctx, "delete from favorites"); err == nil {
		t.Error("read-only connection allowed a write")
	}

	dst := filepath.Join(dir, "evidence.db")
	for range 2 { // repeatable: down may run twice
		if err := backupDB(ctx, src, dst); err != nil {
			t.Fatal(err)
		}
	}
	copyDB, _ := openReadOnly(dst)
	defer copyDB.Close()
	var n int
	if err := copyDB.QueryRowContext(ctx, "select count(*) from favorites").Scan(&n); err != nil || n != 2 {
		t.Errorf("backup rows = %d, %v", n, err)
	}
}

func TestLogTailNoteAndListRuns(t *testing.T) {
	isolateEnv(t)
	cfg, err := LoadConfigFromEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(cfg, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(s.LogPath()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.LogPath(), []byte("a\nb\nc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tail, err := s.LogTail(2)
	if err != nil || tail != "b\nc\n" {
		t.Errorf("LogTail(2) = %q, %v", tail, err)
	}
	if err := s.Note("hello world"); err != nil {
		t.Fatal(err)
	}
	transcript, _ := os.ReadFile(filepath.Join(s.EvidenceDir(), "transcript.log"))
	if !strings.HasSuffix(string(transcript), " note: hello world\n") {
		t.Errorf("transcript = %q", transcript)
	}

	runs, err := ListRuns(cfg.StateRoot)
	if err != nil || len(runs) != 1 || runs[0].RunID != "demo" {
		t.Errorf("ListRuns = %+v, %v", runs, err)
	}
}

func TestLoadConfigEditorAndAppCommand(t *testing.T) {
	isolateEnv(t)
	cfg, err := LoadConfigFromEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Editor != "" {
		t.Errorf("default cfg.Editor = %q, want empty", cfg.Editor)
	}
	s, err := NewSession(cfg, "demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, arg := range s.appCommand() {
		if strings.HasPrefix(arg, "EDITOR=") {
			t.Errorf("appCommand unexpectedly sets %q when JT_EDITOR is unset", arg)
		}
	}

	t.Setenv("JT_EDITOR", "/tmp/fake-editor.sh")
	cfg, err = LoadConfigFromEnv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Editor != "/tmp/fake-editor.sh" {
		t.Errorf("cfg.Editor = %q, want %q", cfg.Editor, "/tmp/fake-editor.sh")
	}
	s, err = NewSession(cfg, "demo")
	if err != nil {
		t.Fatal(err)
	}
	cmd := s.appCommand()
	if !slices.Contains(cmd, "EDITOR=/tmp/fake-editor.sh") {
		t.Errorf("appCommand = %v, want EDITOR=/tmp/fake-editor.sh", cmd)
	}
	if cmd[len(cmd)-1] != s.BinaryPath() {
		t.Errorf("appCommand last arg = %q, want binary %q", cmd[len(cmd)-1], s.BinaryPath())
	}
}

func TestHasRouterBug(t *testing.T) {
	tests := []struct {
		name string
		log  string
		want bool
	}{
		{
			name: "empty",
			log:  "",
			want: false,
		},
		{
			name: "benign router evictions",
			log: "2026/01/01 00:00:00 INFO Starting JenkTui\n" +
				"2026/01/01 00:00:05 ERRO evicting oldest history entry id=job:a\n",
			want: false,
		},
		{
			name: "router bug",
			log: "2026/01/01 00:00:00 INFO Starting JenkTui\n" +
				"2026/01/01 00:00:05 ERRO evicting oldest history entry id=job:a\n" +
				"2026/01/01 00:00:06 ERRO router bug: evicting the current view from history evicted=job:b\n",
			want: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := hasRouterBug([]byte(tt.log)); got != tt.want {
				t.Errorf("hasRouterBug() = %v, want %v", got, tt.want)
			}
		})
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
	"encoding/json"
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

	var cfg struct {
		Mode string ` + "`json:\"mode\"`" + `
	}
	if raw, err := os.ReadFile(filepath.Join(home, ".config", "JenkTui", "config.json")); err == nil {
		_ = json.Unmarshal(raw, &cfg)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		os.Exit(0)
	}()

	printFooter := func(label string) {
		text := fmt.Sprintf(" admin · Local │ footer: %s   ? help ", label)
		if pad := 80 - len([]rune(text)); pad > 0 {
			text += strings.Repeat(" ", pad)
		}
		fmt.Printf("\x1b[48;2;24;24;37m%s\x1b[0m\n", text)
	}

	switch cfg.Mode {
	case "exit-immediately":
		fmt.Println("fake-jenktui starting")
		fmt.Println("CRASHED before ready")
		time.Sleep(100 * time.Millisecond)
		os.Exit(1)
	case "hang":
		fmt.Println("Loading forever...")
		select {}
	case "server-picker":
		fmt.Println("Select Jenkins server")
	default:
		fmt.Println("Jenkins   2.492.1")
		printFooter("home")
	}

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "DIE" {
			fmt.Println("DYING ON COMMAND")
			time.Sleep(100 * time.Millisecond)
			os.Exit(1)
		}
		fmt.Printf("ECHO:%s\n", line)
		printFooter(line)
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

func TestBinaryPathValidation(t *testing.T) {
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "plain.txt")
	if err := os.WriteFile(nonExec, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	execFile := filepath.Join(dir, "jenktui")
	if err := os.WriteFile(execFile, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{
		"missing":        filepath.Join(dir, "nope"),
		"directory":      dir,
		"not executable": nonExec,
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NormalizeConfig(Config{BinaryPath: path, StateRoot: dir, EvidenceRoot: dir})
			if !errors.Is(err, ErrInvalidConfig) {
				t.Errorf("NormalizeConfig(%s) = %v, want ErrInvalidConfig", name, err)
			}
		})
	}

	s, err := NewSession(Config{BinaryPath: execFile, StateRoot: dir, EvidenceRoot: dir}, "prebuilt")
	if err != nil {
		t.Fatalf("valid prebuilt binary rejected: %v", err)
	}
	if s.BinaryPath() != execFile {
		t.Errorf("BinaryPath() = %q, want %q", s.BinaryPath(), execFile)
	}
	cmd := s.appCommand()
	if cmd[len(cmd)-1] != execFile {
		t.Errorf("appCommand binary = %q, want %q", cmd[len(cmd)-1], execFile)
	}

	defaultSess, err := NewSession(Config{StateRoot: dir, EvidenceRoot: dir}, "default")
	if err != nil {
		t.Fatal(err)
	}
	wantDefault := filepath.Join(dir, "default", "jenktui")
	if defaultSess.BinaryPath() != wantDefault {
		t.Errorf("default BinaryPath() = %q, want %q", defaultSess.BinaryPath(), wantDefault)
	}
}

func TestBuildBinaryRequiresArgs(t *testing.T) {
	if _, err := BuildBinary(context.Background(), "", filepath.Join(t.TempDir(), "bin")); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("empty repo: got %v, want ErrInvalidConfig", err)
	}
	if _, err := BuildBinary(context.Background(), t.TempDir(), ""); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("empty outputPath: got %v, want ErrInvalidArg", err)
	}
}

func TestPrebuiltBinaryLaunchDoctorAndDown(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	stateRoot := filepath.Join(root, "state")
	evidRoot := filepath.Join(root, "evidence")
	runID := "prebuilt-ok"

	// Intentionally leave Repo empty to prove build-on-launch is skipped.
	cfg := Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    stateRoot,
		EvidenceRoot: evidRoot,
	}
	s, err := NewSession(cfg, runID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.Down(context.Background())
	})

	ctx := context.Background()
	res, err := s.Up(ctx)
	if err != nil {
		t.Fatalf("Up failed: %v", err)
	}
	if res.State != "home" || res.BinaryPath != bin {
		t.Errorf("UpResult = %+v, want state=home binary=%s", res, bin)
	}

	// Doctor from a second handle that did NOT set BinaryPath must still pass
	// the binary check via the recorded binary-path metadata.
	attacher, err := NewSession(Config{
		JenkinsURL:   jenkins.URL,
		StateRoot:    stateRoot,
		EvidenceRoot: evidRoot,
	}, runID)
	if err != nil {
		t.Fatal(err)
	}
	report, err := attacher.Doctor(ctx)
	if err != nil {
		var buf bytes.Buffer
		report.Format(&buf)
		t.Fatalf("Doctor failed: %v\n%s", err, buf.String())
	}

	if err := attacher.Type(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := attacher.SendKeys(ctx, "Enter"); err != nil {
		t.Fatal(err)
	}
	if _, err := attacher.Wait(ctx, regexp.MustCompile(`ECHO:hello`), 5*time.Second); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}

	if _, err := s.Down(ctx); err != nil {
		t.Fatalf("Down failed: %v", err)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Errorf("Down must not delete caller-supplied prebuilt binary: %v", err)
	}
}

func TestInvalidArguments(t *testing.T) {
	dir := t.TempDir()
	for _, badRun := range []string{"", "../escape", "a/b", "has space", "dot.name"} {
		if _, err := NewSession(Config{StateRoot: dir, EvidenceRoot: dir}, badRun); !errors.Is(err, ErrInvalidRunID) {
			t.Errorf("NewSession(%q) = %v, want ErrInvalidRunID", badRun, err)
		}
	}
	for name, cfg := range map[string]Config{
		"small cols":        {Cols: 10, StateRoot: dir, EvidenceRoot: dir},
		"small rows":        {Rows: 10, StateRoot: dir, EvidenceRoot: dir},
		"negative ready":    {ReadyTimeout: -time.Second, StateRoot: dir, EvidenceRoot: dir},
		"negative interval": {PollInterval: -time.Millisecond, StateRoot: dir, EvidenceRoot: dir},
		"non-local url":     {JenkinsURL: "https://jenkins.example.com", StateRoot: dir, EvidenceRoot: dir},
		"bad json":          {ConfigJSON: "{bad", StateRoot: dir, EvidenceRoot: dir},
	} {
		if _, err := NormalizeConfig(cfg); err == nil {
			t.Errorf("NormalizeConfig(%s) succeeded, want error", name)
		}
	}

	s, err := NewSession(Config{StateRoot: dir, EvidenceRoot: dir}, "args-check")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.SendKeys(ctx); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("SendKeys() = %v, want ErrInvalidArg", err)
	}
	if _, err := s.Jenkins(ctx, "job/QA/api/json"); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("Jenkins(no-slash) = %v, want ErrInvalidArg", err)
	}
	if _, err := s.LogTail(0); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("LogTail(0) = %v, want ErrInvalidArg", err)
	}
	if _, err := s.LogTail(-3); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("LogTail(-3) = %v, want ErrInvalidArg", err)
	}
}

func TestCancellation(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	cfg := Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
		PollInterval: 50 * time.Millisecond,
	}

	s, err := NewSession(cfg, "cancel-live")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.Down(context.Background()) })

	// Pre-cancelled context must return context.Canceled, not ErrNotRunning.
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := s.Up(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Errorf("Up(canceled) = %v, want context.Canceled", err)
	}
	if err := s.SendKeys(canceledCtx, "Enter"); !errors.Is(err, context.Canceled) {
		t.Errorf("SendKeys(canceled) = %v, want context.Canceled", err)
	}
	if err := s.Type(canceledCtx, "hi"); !errors.Is(err, context.Canceled) {
		t.Errorf("Type(canceled) = %v, want context.Canceled", err)
	}
	if _, err := s.Screen(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Errorf("Screen(canceled) = %v, want context.Canceled", err)
	}
	if _, err := s.Snap(canceledCtx, "shot"); !errors.Is(err, context.Canceled) {
		t.Errorf("Snap(canceled) = %v, want context.Canceled", err)
	}
	if _, err := s.Wait(canceledCtx, regexp.MustCompile("x"), time.Second); !errors.Is(err, context.Canceled) {
		t.Errorf("Wait(canceled) = %v, want context.Canceled", err)
	}

	// Start the session, then cancel mid-Wait.
	bg := context.Background()
	if _, err := s.Up(bg); err != nil {
		t.Fatalf("Up failed: %v", err)
	}
	waitCtx, cancelWait := context.WithTimeout(bg, 150*time.Millisecond)
	defer cancelWait()
	if _, err := s.Wait(waitCtx, regexp.MustCompile("NEVER_APPEARS"), 10*time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Wait(mid-cancel) = %v, want context.DeadlineExceeded", err)
	}
	if !s.Alive(bg) || s.PaneDead(bg) {
		t.Fatal("session should remain alive after a cancelled Wait")
	}

	// Down with an already-cancelled context must still kill tmux and clean state.
	if _, err := s.Down(canceledCtx); err != nil {
		t.Fatalf("Down(canceled) failed: %v", err)
	}
	if s.Alive(bg) {
		t.Error("Down(canceled) left tmux server running")
	}
	if _, err := os.Stat(s.StateDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Down(canceled) left state dir behind: %v", err)
	}

	// Cancel mid-Up while binary hangs before ready: must not leak tmux server.
	hangCfg := cfg
	hangCfg.ConfigJSON = `{"mode":"hang"}`
	hangCfg.ReadyTimeout = 10 * time.Second
	hangSess, err := NewSession(hangCfg, "cancel-up")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = hangSess.Down(bg) })

	upCtx, cancelUp := context.WithTimeout(bg, 350*time.Millisecond)
	defer cancelUp()
	if _, err := hangSess.Up(upCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Up(hang, canceled) = %v, want context.DeadlineExceeded", err)
	}
	if hangSess.Alive(bg) {
		t.Error("cancelled Up left an orphan tmux server running")
	}
	if _, err := hangSess.Down(bg); err != nil {
		t.Fatalf("Down after cancelled Up failed: %v", err)
	}
}

func TestDeadPane(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	s, err := NewSession(Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
		PollInterval: 50 * time.Millisecond,
	}, "dead-pane")
	if err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	t.Cleanup(func() { _, _ = s.Down(bg) })

	if _, err := s.Up(bg); err != nil {
		t.Fatalf("Up failed: %v", err)
	}

	// Invalid arg checks against a live session.
	if _, err := s.Wait(bg, nil, time.Second); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("Wait(nil) = %v, want ErrInvalidArg", err)
	}
	if _, err := s.Wait(bg, regexp.MustCompile("x"), 0); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("Wait(0) = %v, want ErrInvalidArg", err)
	}
	if _, err := s.Snap(bg, "../bad"); !errors.Is(err, ErrInvalidArg) {
		t.Errorf("Snap(../bad) = %v, want ErrInvalidArg", err)
	}
	for _, dot := range []string{".", ".."} {
		if _, err := s.Snap(bg, dot); !errors.Is(err, ErrInvalidArg) {
			t.Errorf("Snap(%q) = %v, want ErrInvalidArg", dot, err)
		}
	}

	// Instruct the fake app to exit so the pane dies while remain-on-exit keeps tmux alive.
	if err := s.Type(bg, "DIE"); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKeys(bg, "Enter"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !s.PaneDead(bg) {
		if time.Now().After(deadline) {
			t.Fatal("pane did not die after DIE command")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !s.Alive(bg) {
		t.Fatal("remain-on-exit should keep tmux session alive after process exit")
	}

	// Sending input to a dead pane must fail with ErrPaneDead.
	if err := s.SendKeys(bg, "Enter"); !errors.Is(err, ErrPaneDead) {
		t.Errorf("SendKeys(dead) = %v, want ErrPaneDead", err)
	}
	if err := s.Type(bg, "still-there"); !errors.Is(err, ErrPaneDead) {
		t.Errorf("Type(dead) = %v, want ErrPaneDead", err)
	}

	// Waiting for a missing pattern on a dead pane must fail immediately with WaitError + ErrPaneDead.
	_, err = s.Wait(bg, regexp.MustCompile("NEVER_MATCH"), 10*time.Second)
	var we *WaitError
	if !errors.Is(err, ErrPaneDead) || !errors.As(err, &we) || !strings.Contains(we.Screen, "DYING ON COMMAND") {
		t.Errorf("Wait(dead) = %v (WaitError=%+v), want ErrPaneDead with screen", err, we)
	}

	// Reading the dead pane's final screen and snapping it must still work.
	screen, err := s.Screen(bg)
	if err != nil || !strings.Contains(screen, "DYING ON COMMAND") {
		t.Errorf("Screen(dead) = %q, %v", screen, err)
	}
	snap, err := s.Snap(bg, "after-crash")
	if err != nil {
		t.Fatalf("Snap(dead) failed: %v", err)
	}
	if raw, err := os.ReadFile(snap.TxtPath); err != nil || !strings.Contains(string(raw), "DYING ON COMMAND") {
		t.Errorf("snap txt = %q, %v", raw, err)
	}

	// Doctor must detect the dead pane and return ErrDoctorFailed.
	report, err := s.Doctor(bg)
	if !errors.Is(err, ErrDoctorFailed) {
		t.Fatalf("Doctor(dead) = %v, want ErrDoctorFailed", err)
	}
	var docBuf bytes.Buffer
	report.Format(&docBuf)
	if !strings.Contains(docBuf.String(), "FAIL app process still running (pane_dead=1)") {
		t.Errorf("Doctor output missing dead-pane FAIL:\n%s", docBuf.String())
	}

	// Down must clean up cleanly and be safe to repeat.
	for range 2 {
		if _, err := s.Down(bg); err != nil {
			t.Fatalf("Down(dead) failed: %v", err)
		}
	}
	if s.Alive(bg) {
		t.Error("tmux server still alive after Down")
	}
	if _, err := os.Stat(filepath.Join(s.EvidenceDir(), "final-screen.txt")); err != nil {
		t.Errorf("final-screen.txt missing: %v", err)
	}
}

func TestFailedStartupAndRepeatedCleanup(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	bin := buildFakeApp(t)
	root := t.TempDir()
	stateRoot := filepath.Join(root, "state")
	evidRoot := filepath.Join(root, "evidence")
	bg := context.Background()

	t.Run("jenkins returns 500", func(t *testing.T) {
		badJenkins := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer badJenkins.Close()
		s, err := NewSession(Config{
			BinaryPath:   bin,
			JenkinsURL:   badJenkins.URL,
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
		}, "fail-http500")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Up(bg); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
			t.Fatalf("Up(500) = %v, want HTTP 500 error", err)
		}
		for range 2 {
			if _, err := s.Down(bg); err != nil {
				t.Fatalf("Down after 500 failed: %v", err)
			}
		}
	})

	t.Run("app exits before ready", func(t *testing.T) {
		jenkins := startFakeJenkins(t)
		s, err := NewSession(Config{
			BinaryPath:   bin,
			JenkinsURL:   jenkins.URL,
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			ConfigJSON:   `{"mode":"exit-immediately"}`,
			PollInterval: 50 * time.Millisecond,
		}, "fail-crash")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = s.Down(bg) })

		_, err = s.Up(bg)
		var we *WaitError
		if !errors.Is(err, ErrPaneDead) || !errors.As(err, &we) || !strings.Contains(we.Screen, "CRASHED before ready") {
			t.Fatalf("Up(crash) = %v (screen=%q), want ErrPaneDead with crash screen", err, we.Screen)
		}
		// Repeated Down must preserve logs & final screen, delete state, and NEVER copy server.json.
		for range 2 {
			if _, err := s.Down(bg); err != nil {
				t.Fatalf("Down after crash failed: %v", err)
			}
		}
		if s.Alive(bg) {
			t.Error("tmux server survived Down")
		}
		if _, err := os.Stat(s.StateDir()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("state dir survived Down: %v", err)
		}
		if _, err := os.Stat(filepath.Join(s.EvidenceDir(), "server.json")); !errors.Is(err, os.ErrNotExist) {
			t.Error("server.json must never be copied into evidence")
		}
		if _, err := os.Stat(filepath.Join(s.EvidenceDir(), "logs", "jenktui.log")); err != nil {
			t.Errorf("logs not preserved into evidence: %v", err)
		}
	})

	t.Run("app hangs until ready timeout", func(t *testing.T) {
		jenkins := startFakeJenkins(t)
		s, err := NewSession(Config{
			BinaryPath:   bin,
			JenkinsURL:   jenkins.URL,
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			ConfigJSON:   `{"mode":"hang"}`,
			ReadyTimeout: 400 * time.Millisecond,
			PollInterval: 50 * time.Millisecond,
		}, "fail-timeout")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = s.Down(bg) })

		_, err = s.Up(bg)
		var we *WaitError
		if !errors.Is(err, ErrTimeout) || !errors.As(err, &we) || !strings.Contains(we.Screen, "Loading forever") {
			t.Fatalf("Up(hang) = %v (WaitError=%+v), want ErrTimeout with screen", err, we)
		}
		for range 2 {
			if _, err := s.Down(bg); err != nil {
				t.Fatalf("Down after timeout failed: %v", err)
			}
		}
		if s.Alive(bg) {
			t.Error("tmux server survived Down")
		}
	})
}

func TestSessionIsolationAndDuplicateUp(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	cfg := Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
		PollInterval: 50 * time.Millisecond,
	}
	bg := context.Background()

	a, err := NewSession(cfg, "iso-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewSession(cfg, "iso-b")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = a.Down(bg)
		_, _ = b.Down(bg)
	})

	if _, err := a.Up(bg); err != nil {
		t.Fatalf("a.Up: %v", err)
	}
	if _, err := a.Up(bg); !errors.Is(err, ErrAlreadyRunning) {
		t.Errorf("duplicate a.Up = %v, want ErrAlreadyRunning", err)
	}
	if _, err := b.Up(bg); err != nil {
		t.Fatalf("b.Up: %v", err)
	}

	// Shutting down session A must never affect session B.
	if _, err := a.Down(bg); err != nil {
		t.Fatalf("a.Down: %v", err)
	}
	if a.Alive(bg) {
		t.Error("a should be stopped")
	}
	if !b.Alive(bg) || b.PaneDead(bg) {
		t.Fatal("stopping session a affected unrelated session b")
	}
	if err := b.Type(bg, "still-alive"); err != nil {
		t.Fatal(err)
	}
	if err := b.SendKeys(bg, "Enter"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Wait(bg, regexp.MustCompile("ECHO:still-alive"), 5*time.Second); err != nil {
		t.Fatalf("b unresponsive after a.Down: %v", err)
	}
}

func TestEvidenceErrorsAndDirMode(t *testing.T) {
	root := t.TempDir()
	stateRoot := filepath.Join(root, "state")

	// Normal Note creates evidence dir with mode 0700.
	evidRoot := filepath.Join(root, "evidence")
	s, err := NewSession(Config{StateRoot: stateRoot, EvidenceRoot: evidRoot}, "evid-mode")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Note("hello"); err != nil {
		t.Fatalf("Note failed: %v", err)
	}
	st, err := os.Stat(s.EvidenceDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := st.Mode().Perm(); got != 0o700 {
		t.Errorf("evidence dir mode = %#o, want 0700", got)
	}

	// EvidenceRoot pointing at a file forces Note and QueryDB transcript writes to fail.
	blockingFile := filepath.Join(root, "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	broken, err := NewSession(Config{StateRoot: stateRoot, EvidenceRoot: blockingFile}, "evid-fail")
	if err != nil {
		t.Fatal(err)
	}
	if err := broken.Note("cannot write"); err == nil {
		t.Error("Note succeeded when evidence dir cannot be created")
	}

	// QueryDB must surface transcript write error even when SQLite query succeeds.
	if err := os.MkdirAll(filepath.Dir(broken.DBPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", broken.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(context.Background(), `create table t(v text); insert into t values ('ok')`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err := broken.QueryDB(context.Background(), "select v from t"); err == nil {
		t.Error("QueryDB succeeded when transcript append failed")
	}
}

func TestWaitErrorPreservedWhenTranscriptFails(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	s, err := NewSession(Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
		PollInterval: 50 * time.Millisecond,
	}, "wait-join")
	if err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	t.Cleanup(func() {
		_ = os.RemoveAll(filepath.Join(s.EvidenceDir(), "transcript.log"))
		_, _ = s.Down(bg)
	})
	if _, err := s.Up(bg); err != nil {
		t.Fatalf("Up failed: %v", err)
	}
	// Replace transcript.log with a directory so appending fails during Wait timeout.
	tp := filepath.Join(s.EvidenceDir(), "transcript.log")
	if err := os.Remove(tp); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(tp, 0o700); err != nil {
		t.Fatal(err)
	}

	_, err = s.Wait(bg, regexp.MustCompile("NEVER"), 150*time.Millisecond)
	if !errors.Is(err, ErrTimeout) {
		t.Errorf("Wait error = %v, want primary ErrTimeout preserved via errors.Join", err)
	}
	if !strings.Contains(err.Error(), "open transcript") {
		t.Errorf("Wait error = %v, want transcript write error joined", err)
	}
}

func TestDownUnknownRunAndLogCopyFailure(t *testing.T) {
	root := t.TempDir()
	stateRoot := filepath.Join(root, "state")
	evidRoot := filepath.Join(root, "evidence")
	bg := context.Background()

	// Unknown RUN must succeed without creating an evidence dir.
	unknown, err := NewSession(Config{StateRoot: stateRoot, EvidenceRoot: evidRoot}, "never-known")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unknown.Down(bg); err != nil {
		t.Fatalf("Down(unknown) failed: %v", err)
	}
	if _, err := os.Stat(unknown.EvidenceDir()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Down(unknown) created evidence dir %s", unknown.EvidenceDir())
	}

	// When copying logs fails, Down must still delete owned state and return the copy error.
	s, err := NewSession(Config{StateRoot: stateRoot, EvidenceRoot: evidRoot}, "copy-fail")
	if err != nil {
		t.Fatal(err)
	}
	logsDir := filepath.Join(s.DataDir(), "logs")
	if err := os.MkdirAll(logsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logsDir, "jenktui.log"), []byte("log line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Make the evidence dir read-only so CopyFS into s.evid/logs fails.
	if err := os.MkdirAll(s.EvidenceDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(s.EvidenceDir(), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(s.EvidenceDir(), 0o700) })

	_, err = s.Down(bg)
	if err == nil || !strings.Contains(err.Error(), "copying logs") {
		t.Errorf("Down(log copy fail) err = %v, want copying logs error", err)
	}
	if _, statErr := os.Stat(s.StateDir()); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("Down did not remove owned state dir after log copy failure: %v", statErr)
	}
}

func TestOpenReadOnlyEscapesSpecialURIPath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "dir?with#special%chars name")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "runs?1#2%3.db")
	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(src)}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, `create table items(v text); insert into items values ('escaped')`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	ro, err := openReadOnly(src)
	if err != nil {
		t.Fatalf("openReadOnly failed: %v", err)
	}
	defer ro.Close()
	var out bytes.Buffer
	if err := queryTable(ctx, ro, "select v from items", &out); err != nil {
		t.Fatalf("queryTable on special path failed: %v", err)
	}
	if !strings.Contains(out.String(), "escaped") {
		t.Errorf("unexpected table output: %q", out.String())
	}

	dst := filepath.Join(dir, "backup.db")
	if err := backupDB(ctx, src, dst); err != nil {
		t.Fatalf("backupDB on special path failed: %v", err)
	}
}

func TestConfigRedactsToken(t *testing.T) {
	const secret = "super-secret-jenkins-token-12345"
	cfg := Config{
		JenkinsURL:   "http://127.0.0.1:8080",
		User:         "admin",
		Token:        secret,
		StateRoot:    "/tmp/state",
		EvidenceRoot: "/tmp/evidence",
	}
	type wrapper struct {
		C Config
	}
	outputs := map[string]string{
		"%v":          fmt.Sprintf("%v", cfg),
		"%+v":         fmt.Sprintf("%+v", cfg),
		"%#v":         fmt.Sprintf("%#v", cfg),
		"%s":          fmt.Sprintf("%s", cfg),
		"ptr %v":      fmt.Sprintf("%v", &cfg),
		"ptr %+v":     fmt.Sprintf("%+v", &cfg),
		"ptr %#v":     fmt.Sprintf("%#v", &cfg),
		"wrapped %+v": fmt.Sprintf("%+v", wrapper{C: cfg}),
		"wrapped %#v": fmt.Sprintf("%#v", wrapper{C: cfg}),
		"String()":    cfg.String(),
		"GoString()":  cfg.GoString(),
	}
	for label, got := range outputs {
		if strings.Contains(got, secret) {
			t.Errorf("%s leaked Token: %s", label, got)
		}
		if !strings.Contains(got, "[REDACTED]") {
			t.Errorf("%s missing [REDACTED]: %s", label, got)
		}
	}
}

func TestWaitErrorFormattingAndTranscript(t *testing.T) {
	tests := []struct {
		name string
		err  *WaitError
		want string
	}{
		{
			name: "timeout",
			err:  &WaitError{Err: ErrTimeout, Pattern: "Ready", Timeout: 5 * time.Second},
			want: "timed out after 5s waiting for /Ready/",
		},
		{
			name: "dead pane",
			err:  &WaitError{Err: ErrPaneDead, Pattern: "Ready", Timeout: 5 * time.Second},
			want: "app exited while waiting for /Ready/",
		},
		{
			name: "other cause",
			err:  &WaitError{Err: errors.New("socket disappeared"), Pattern: "Ready", Timeout: 5 * time.Second},
			want: "wait for /Ready/ failed: socket disappeared",
		},
		{
			name: "nil cause",
			err:  &WaitError{Pattern: "Ready"},
			want: "wait for /Ready/ failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("Error() = %q, want %q", got, tt.want)
			}
		})
	}

	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	s, err := NewSession(Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
		PollInterval: 50 * time.Millisecond,
	}, "wait-transcript")
	if err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	t.Cleanup(func() { _, _ = s.Down(bg) })
	if _, err := s.Up(bg); err != nil {
		t.Fatalf("Up failed: %v", err)
	}

	// DeadlineExceeded via context records DEADLINE EXCEEDED, not CANCELED.
	dlCtx, dlCancel := context.WithTimeout(bg, 100*time.Millisecond)
	defer dlCancel()
	if _, err := s.Wait(dlCtx, regexp.MustCompile("NEVER_DL"), 10*time.Second); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait(deadline) = %v, want context.DeadlineExceeded", err)
	}
	// Explicit cancel records CANCELED.
	cCtx, cCancel := context.WithCancel(bg)
	go func() {
		time.Sleep(100 * time.Millisecond)
		cCancel()
	}()
	if _, err := s.Wait(cCtx, regexp.MustCompile("NEVER_CANCEL"), 10*time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("Wait(cancel) = %v, want context.Canceled", err)
	}
	// Real timeout records TIMEOUT.
	if _, err := s.Wait(bg, regexp.MustCompile("NEVER_TIMEOUT"), 150*time.Millisecond); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Wait(timeout) = %v, want ErrTimeout", err)
	}

	raw, err := os.ReadFile(filepath.Join(s.EvidenceDir(), "transcript.log"))
	if err != nil {
		t.Fatal(err)
	}
	transcript := string(raw)
	for _, want := range []string{
		"wait DEADLINE EXCEEDED: /NEVER_DL/",
		"wait CANCELED: /NEVER_CANCEL/",
		"wait TIMEOUT: /NEVER_TIMEOUT/",
	} {
		if !strings.Contains(transcript, want) {
			t.Errorf("transcript missing %q:\n%s", want, transcript)
		}
	}
}

func TestDoctorCancellation(t *testing.T) {
	root := t.TempDir()
	// Pre-cancelled context must return context.Canceled, not ErrDoctorFailed.
	s, err := NewSession(Config{
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
	}, "doc-cancel")
	if err != nil {
		t.Fatal(err)
	}
	canceledCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	if _, err := s.Doctor(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Errorf("Doctor(canceled) = %v, want context.Canceled", err)
	}

	// Mid-call cancellation while waiting on Jenkins HTTP must return context.DeadlineExceeded.
	slowJenkins := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer slowJenkins.Close()
	slowSess, err := NewSession(Config{
		JenkinsURL:   slowJenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
	}, "doc-mid-cancel")
	if err != nil {
		t.Fatal(err)
	}
	midCtx, midCancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer midCancel()
	if _, err := slowSess.Doctor(midCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Doctor(mid-cancel) = %v, want context.DeadlineExceeded", err)
	}
}

func TestAppCommandIsolateNotifications(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	baseCfg := Config{
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
	}
	normalSess, err := NewSession(baseCfg, "norm-app-cmd")
	if err != nil {
		t.Fatal(err)
	}
	normalCmd := strings.Join(normalSess.appCommand(), " ")
	if strings.Contains(normalCmd, "-u DISPLAY") || strings.Contains(normalCmd, "DBUS_SESSION_BUS_ADDRESS") {
		t.Errorf("default appCommand should not isolate notifications: %s", normalCmd)
	}
	if !strings.HasPrefix(normalCmd, "env HOME="+normalSess.home+" ") {
		t.Errorf("unexpected default env prefix: %s", normalCmd)
	}

	isoCfg := baseCfg
	isoCfg.IsolateNotifications = true
	isoSess, err := NewSession(isoCfg, "iso-app-cmd")
	if err != nil {
		t.Fatal(err)
	}
	isoCmd := strings.Join(isoSess.appCommand(), " ")
	for _, want := range []string{
		"env -u DISPLAY -u WAYLAND_DISPLAY",
		"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(isoSess.state, "no-notification-bus"),
		"HOME=" + isoSess.home,
	} {
		if !strings.Contains(isoCmd, want) {
			t.Errorf("isolated appCommand missing %q: %s", want, isoCmd)
		}
	}
}
