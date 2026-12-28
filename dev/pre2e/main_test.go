package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	baseSHA = "1111111111111111111111111111111111111111"
	headSHA = "2222222222222222222222222222222222222222"
)

func eventJSON(action, base, head string) []byte {
	return fmt.Appendf(nil, `{"action":%q,"pull_request":{"draft":false,"base":{"sha":%q},"head":{"sha":%q}}}`, action, base, head)
}

func TestSelectPR(t *testing.T) {
	for _, tc := range []struct {
		name, raw, suite, reason string
		validate                 bool
	}{
		{"docs", "M\x00README.md\x00D\x00docs/old.md\x00", "skip", "only allowlisted documentation changed", false},
		{"mixed docs and app", "M\x00docs/e2e.md\x00M\x00src/ui/model.go\x00", "smoke", "application change", false},
		{"mixed app and harness", "M\x00main.go\x00M\x00dev/driver/driver.go\x00", "full", "E2E tooling, fixture, dependency, or workflow change", true},
		{"app renamed to doc", "R100\x00src/x.go\x00docs/x.md\x00", "smoke", "application change", false},
		{"doc renamed to app", "R090\x00docs/x.md\x00src/x.go\x00", "smoke", "application change", false},
		{"newline in name", "A\x00docs/weird\nname.md\x00", "skip", "only allowlisted documentation changed", false},
		{"unknown plus docs", "A\x00new-script.sh\x00M\x00README.md\x00", "full", "unclassified path impact", true},
		{"empty", "", unavailable.Suite, unavailable.Reason, unavailable.Validate},
		{"partial rename", "M\x00README.md\x00R100\x00docs/x.md\x00", unavailable.Suite, unavailable.Reason, unavailable.Validate},
		{"unterminated diff", "M\x00README.md", unavailable.Suite, unavailable.Reason, unavailable.Validate},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// GitHub sends PR refs but no push-style "before" at ready_for_review.
			got := selectPR(eventJSON("ready_for_review", baseSHA, headSHA), func(base, head string) ([]byte, error) {
				if base != baseSHA || head != headSHA {
					t.Fatalf("unexpected git refs: %q, %q", base, head)
				}
				return []byte(tc.raw), nil
			})
			want := selection{tc.suite, tc.validate, tc.reason}
			if got != want {
				t.Errorf("selectPR = %+v, want %+v", got, want)
			}
		})
	}
}

func TestFrameworkPaths(t *testing.T) {
	for _, path := range []string{
		"dev/e2e/navigation_scenario.go", "dev/driver/frame.go", "dev/jt/main.go", "dev/pre2e/main.go",
		"dev/smoke/main.go", "dev/seed/jobs.go", "dev/docker/Dockerfile", "dev/scenariolint/main.go",
		".agents/skills/verify-jenktui/features/favorites.md", ".agents/skills/jenktui-e2e-tests/SKILL.md",
		"go.mod", "go.sum", ".github/workflows/pr.yaml", "Taskfile.yml", "flake.lock",
	} {
		if got := selectPaths([]string{path, "main.go"}); got != (selection{"full", true, "E2E tooling, fixture, dependency, or workflow change"}) {
			t.Errorf("%q: unexpected selection %+v", path, got)
		}
	}
}

func TestMissingDiff(t *testing.T) {
	for _, data := range [][]byte{nil, []byte("{"), eventJSON("synchronize", baseSHA, ""), eventJSON("synchronize", "--output=/tmp/not-a-sha", headSHA)} {
		got := selectPR(data, func(_, _ string) ([]byte, error) {
			t.Fatal("git must not be called for invalid event data")
			return nil, nil
		})
		if got != unavailable {
			t.Errorf("invalid event: got %+v, want %+v", got, unavailable)
		}
	}
	got := selectPR(eventJSON("opened", baseSHA, headSHA), func(_, _ string) ([]byte, error) {
		return []byte("M\x00README.md\x00"), errors.New("missing git history")
	})
	if got != unavailable {
		t.Errorf("git failure: got %+v, want %+v", got, unavailable)
	}
}

func TestGitDiffFromMergeBase(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("original\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	git("init", "-b", "base")
	write("main.go")
	git("add", ".")
	git("commit", "-m", "initial")
	git("branch", "pr")
	write("go.mod") // base-only change must not upgrade smoke to full
	git("add", ".")
	git("commit", "-m", "base changes")
	base := git("rev-parse", "HEAD")
	git("switch", "pr")
	git("mv", "main.go", "README.md")
	git("commit", "-m", "rename main")
	head := git("rev-parse", "HEAD")
	got := selectPR(eventJSON("ready_for_review", base, head), func(base, head string) ([]byte, error) {
		return gitDiff(t.Context(), dir, base, head)
	})
	if got.Suite != "smoke" || got.Validate {
		t.Errorf("rename on diverged PR selected %+v, want smoke", got)
	}
}
