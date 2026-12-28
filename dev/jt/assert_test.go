package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssertHelpAndUsageErrors(t *testing.T) {
	isolate(t)

	if code, out, _ := runJT(t, "assert", "--help"); code != 0 || !strings.HasPrefix(out, "jt assert RUN") {
		t.Fatalf("assert --help: code=%d out=%q", code, out)
	}
	if code, out, _ := runJT(t, "assert", "demo", "--help"); code != 0 || !strings.HasPrefix(out, "jt assert RUN") {
		t.Fatalf("assert demo --help: code=%d out=%q", code, out)
	}

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"missing RUN", []string{"assert"}, "assert needs a RUN id"},
		{"no clauses", []string{"assert", "demo"}, "got 0 argument"},
		{"region without clauses", []string{"assert", "demo", "--dialog", "Favorites"}, "at least one clause"},
		{"conflicting regions", []string{"assert", "demo", "--dialog", "Favorites", "--footer", "--present", "x"}, "at most one region"},
		{"empty dialog title", []string{"assert", "demo", "--dialog", "", "--present", "x"}, "non-empty title"},
		{"empty pane title", []string{"assert", "demo", "--pane", "", "--present", "x"}, "non-empty title"},
		{"bad dialog-re", []string{"assert", "demo", "--dialog-re", "[bad", "--present", "x"}, "bad --dialog-re"},
		{"bad present-re", []string{"assert", "demo", "--present-re", "[bad"}, "bad --present-re"},
		{"gone on screen", []string{"assert", "demo", "--screen", "--gone"}, "requires a dialog or pane"},
		{"gone with present", []string{"assert", "demo", "--dialog", "Favorites", "--gone", "--present", "x"}, "cannot be combined"},
		{"bad align", []string{"assert", "demo", "--align", "diagonal:x"}, "unknown alignment mode"},
		{"bad align columns", []string{"assert", "demo", "--align", "columns:onlyone"}, "at least two"},
		{"bad style", []string{"assert", "demo", "--style", "sparkle:x"}, "unknown attribute"},
		{"bad timeout", []string{"assert", "demo", "--present", "x", "--timeout", "never"}, "bad --timeout"},
		{"negative timeout", []string{"assert", "demo", "--present", "x", "--timeout", "-1s"}, "bad --timeout"},
		{"stable > timeout", []string{"assert", "demo", "--present", "x", "--timeout", "1s", "--stable", "2s"}, "must not exceed timeout"},
		{"contradictory literal with timeout", []string{"assert", "demo", "--present", "x", "--absent", "x", "--timeout", "10s"}, "contradictory"},
		{"contradictory regex with timeout", []string{"assert", "demo", "--present-re", "^x$", "--absent-re", "^x$", "--timeout", "10s"}, "contradictory"},
		{"contradictory selected and no-selection", []string{"assert", "demo", "--dialog", "Favorites", "--selected", "x", "--no-selection", "--timeout", "10s"}, "contradictory"},
		{"unknown flag", []string{"assert", "demo", "--bogus"}, "flag provided but not defined"},
		{"extra positional", []string{"assert", "demo", "--present", "x", "extra"}, "unexpected positional"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, _, stderr := runJT(t, tt.args...)
			if code != 2 || !strings.Contains(stderr, tt.want) {
				t.Errorf("%s: code=%d stderr=%q, want 2 and %q", tt.name, code, stderr, tt.want)
			}
			if !strings.Contains(stderr, "\n  jt assert ") {
				t.Errorf("%s: missing runnable example in stderr: %q", tt.name, stderr)
			}
		})
	}
}

func buildFakePickerApp(t *testing.T) string {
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
)

const (
	accent = "\x1b[38;2;137;180;250m"
	selBG  = "\x1b[48;2;49;50;68m"
	footBG = "\x1b[48;2;24;24;37m"
	reset  = "\x1b[0m"
)

func draw(state string) {
	fmt.Print("\x1b[2J\x1b[H")
	fmt.Println("Jenkins   2.492.1   BACKGROUND_ONLY_TOKEN")
	fmt.Println("")
	switch state {
	case "picker-first":
		fmt.Println("          " + accent + "╭─ Favorites ──────────────────── 2 items ─╮" + reset)
		fmt.Println("          " + accent + "│" + reset + selBG + "\x1b[1m ▸ ⚙  api-service                      Job" + reset + accent + "│" + reset)
		fmt.Println("          " + accent + "│" + reset + selBG + "      DevTeam » Backend                   " + reset + accent + "│" + reset)
		fmt.Println("          " + accent + "│" + reset + "   ⚙  mobile-app                       Job" + accent + "│" + reset)
		fmt.Println("          " + accent + "│" + reset + "      DevTeam » Frontend                  " + accent + "│" + reset)
		fmt.Println("          " + accent + "╰──────────────────────────────────────────╯" + reset)
	case "picker-second":
		fmt.Println("          " + accent + "╭─ Favorites ──────────────────── 2 items ─╮" + reset)
		fmt.Println("          " + accent + "│" + reset + "   ⚙  api-service                      Job" + accent + "│" + reset)
		fmt.Println("          " + accent + "│" + reset + "      DevTeam » Backend                   " + accent + "│" + reset)
		fmt.Println("          " + accent + "│" + reset + selBG + "\x1b[1m ▸ ⚙  mobile-app                       Job" + reset + accent + "│" + reset)
		fmt.Println("          " + accent + "│" + reset + selBG + "      DevTeam » Frontend                  " + reset + accent + "│" + reset)
		fmt.Println("          " + accent + "╰──────────────────────────────────────────╯" + reset)
	default:
		fmt.Println("  Home screen with no dialogs open")
		fmt.Println("")
		fmt.Println("")
		fmt.Println("")
		fmt.Println("")
		fmt.Println("")
	}
	fmt.Println("")
	fmt.Println(footBG + " admin · Local │ home                                          ? help " + reset)
}

func main() {
	home := os.Getenv("HOME")
	logDir := filepath.Join(home, ".local", "share", "JenkTui", "logs")
	_ = os.MkdirAll(logDir, 0o755)
	_ = os.WriteFile(filepath.Join(logDir, "jenktui.log"), []byte("Starting JenkTui version=fake-picker\n"), 0o644)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigCh
		os.Exit(0)
	}()

	draw("home")
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		switch strings.TrimSpace(sc.Text()) {
		case "OPEN":
			draw("picker-first")
		case "DOWN":
			draw("picker-second")
		case "CLOSE":
			draw("home")
		}
	}
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module fakepicker\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(srcDir, "fake-picker")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".")
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake picker app: %v\n%s", err, out)
	}
	return bin
}

func TestAssertCLILiveExitCodesAndDiagnostics(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakePickerApp(t)
	isolate(t)
	t.Setenv("JT_JENKINS_URL", jenkins.URL)
	t.Setenv("JT_BINARY", bin)

	const runID = "assert-cli-picker"
	t.Cleanup(func() { _, _, _ = runJT(t, "down", runID) })

	if code, out, stderr := runJT(t, "up", runID); code != 0 || !strings.Contains(out, "ready RUN="+runID) {
		t.Fatalf("jt up failed: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// Dialog is initially gone -> --gone exits 0, while --absent inside missing dialog exits 1.
	if code, out, stderr := runJT(t, "assert", runID, "--dialog", "Favorites", "--gone"); code != 0 || !strings.Contains(out, "assert ok:") {
		t.Fatalf("initial --gone: code=%d out=%q stderr=%q", code, out, stderr)
	}
	if code, _, stderr := runJT(t, "assert", runID, "--dialog", "Favorites", "--absent", "anything"); code != 1 || !strings.Contains(stderr, "region not found") {
		t.Fatalf("absent on missing dialog: code=%d stderr=%q, want 1 with region not found", code, stderr)
	}

	// Open picker and poll with --timeout until api-service is selected.
	if code, _, stderr := runJT(t, "type", runID, "OPEN"); code != 0 {
		t.Fatalf("type OPEN: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "keys", runID, "Enter"); code != 0 {
		t.Fatalf("keys Enter: code=%d stderr=%q", code, stderr)
	}

	if code, out, stderr := runJT(t, "assert", runID,
		"--dialog", "Favorites",
		"--selected", "api-service",
		"--present", "mobile-app",
		"--absent", "BACKGROUND_ONLY_TOKEN",
		"--align", "columns:api-service,mobile-app",
		"--style", "bold,bg=#313244:api-service",
		"--no-clipping",
		"--timeout", "5s",
	); code != 0 || !strings.Contains(out, "assert ok:") {
		t.Fatalf("matching multi-clause assert: code=%d out=%q stderr=%q", code, out, stderr)
	}

	// Wrong highlighted row -> exit 1 with diagnostic showing region, expected, observed, timeout.
	code, _, stderr := runJT(t, "assert", runID, "--dialog", "Favorites", "--selected", "mobile-app")
	if code != 1 {
		t.Fatalf("wrong selected row exit = %d, want 1 (stderr=%q)", code, stderr)
	}
	for _, want := range []string{`region=dialog("Favorites")`, `selected("mobile-app")`, "api-service", "timeout=0s"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("wrong selected row stderr missing %q:\n%s", want, stderr)
		}
	}

	// Background-only text inside dialog -> exit 1.
	if code, _, stderr := runJT(t, "assert", runID, "--dialog", "Favorites", "--present", "BACKGROUND_ONLY_TOKEN"); code != 1 || !strings.Contains(stderr, `present("BACKGROUND_ONLY_TOKEN")`) {
		t.Fatalf("background text inside dialog: code=%d stderr=%q", code, stderr)
	}

	// Move selection down -> mobile-app selected and stable.
	if code, _, stderr := runJT(t, "type", runID, "DOWN"); code != 0 {
		t.Fatalf("type DOWN: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "keys", runID, "Enter"); code != 0 {
		t.Fatalf("keys Enter: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "assert", runID, "--dialog", "Favorites", "--selected", "mobile-app", "--timeout", "5s", "--stable", "100ms", "--poll", "25ms"); code != 0 {
		t.Fatalf("assert mobile-app selected+stable: code=%d stderr=%q", code, stderr)
	}

	// Close picker and assert it is gone.
	if code, _, stderr := runJT(t, "type", runID, "CLOSE"); code != 0 {
		t.Fatalf("type CLOSE: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "keys", runID, "Enter"); code != 0 {
		t.Fatalf("keys Enter: code=%d stderr=%q", code, stderr)
	}
	if code, _, stderr := runJT(t, "assert", runID, "--dialog", "Favorites", "--gone", "--timeout", "5s"); code != 0 {
		t.Fatalf("assert --gone after close: code=%d stderr=%q", code, stderr)
	}

	// Footer assertion still works.
	if code, _, stderr := runJT(t, "assert", runID, "--footer", "--present", "admin · Local"); code != 0 {
		t.Fatalf("footer assert: code=%d stderr=%q", code, stderr)
	}
}
