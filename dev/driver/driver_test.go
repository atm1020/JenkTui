package driver

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
		"http://127.0.0.1:8080":       true,
		"http://localhost:8081":       true,
		"https://127.0.0.1:8443":      true,
		"https://localhost:8443":      true,
		"http://127.0.0.1.evil:8080":  false,
		"https://127.0.0.1.evil:8443": false,
		"http://10.0.0.5:8080":        false,
		"https://jenkins.corp:443":    false,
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

	switch cfg.Mode {
	case "exit-immediately":
		fmt.Println("CRASHED before ready")
		os.Exit(1)
	case "hang":
		fmt.Println("Loading forever...")
		select {}
	case "server-picker":
		fmt.Println("Select Jenkins server")
	default:
		fmt.Println("Jenkins   2.492.1")
		fmt.Println("footer: home")
	}

	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "DIE" {
			fmt.Println("DYING ON COMMAND")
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
