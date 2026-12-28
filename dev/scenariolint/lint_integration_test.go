package main

import (
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var lintFixtures = flag.Bool("lint-fixtures", false, "check the configured golangci-lint rules against scenario fixtures")

func TestLintFixtures(t *testing.T) {
	if !*lintFixtures {
		t.Skip("run task test:e2e:lint to exercise golangci-lint fixtures")
	}
	config, err := os.ReadFile("../../.golangci.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []string{"broken", "compliant"} {
		t.Run(fixture, func(t *testing.T) {
			work := t.TempDir()
			if err := os.CopyFS(work, os.DirFS(filepath.Join("testdata", fixture))); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{
				".golangci.yml":      string(config),
				"go.mod":             "module github.com/atm1020/jenktui\n\ngo 1.25\n",
				"src/example/app.go": "package example\nconst Internal = true\n",
				"dev/driver/driver.go": `package driver
import ("context"; "time")
func PollObservation(ctx context.Context, timeout, interval time.Duration, observe func(context.Context) (bool, error)) error {
	time.Sleep(interval)
	return nil
}`,
			} {
				file := filepath.Join(work, name)
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			findings, err := check(os.DirFS(work))
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), "golangci-lint", "run", "--path-mode=abs", "--enable-only=depguard,forbidigo", "./...")
			cmd.Dir = work
			out, err := cmd.CombinedOutput()
			if fixture == "compliant" {
				if err != nil || len(findings) != 0 {
					t.Fatalf("compliant fixture rejected: %v, %v\n%s", err, findings, out)
				}
				return
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 1 {
				t.Fatalf("expected lint violations, got %v\n%s", err, out)
			}
			for _, want := range []string{
				"[E2E-TMUX] direct process execution", "[E2E-APP] application internals", "[E2E-DB] direct database access",
				"[E2E-DB] direct filesystem mutation", "[E2E-JENKINS] direct network access", "[E2E-SLEEP] fixed sleep",
				"[E2E-WAIT] blocking sync wait",
			} {
				if !strings.Contains(string(out), want) {
					t.Errorf("missing %q:\n%s", want, out)
				}
			}
			if !strings.Contains(string(out), "broken_scenario_test.go:20:") || len(findings) != 1 || findings[0].id != "E2E-WAIT" {
				t.Errorf("expected located aliased sleep and manual loop, got %v\n%s", findings, out)
			}
		})
	}
}
