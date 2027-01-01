// Command pre2e selects PR E2E work without Docker, tmux, or a GitHub API token.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type selection struct {
	Suite    string
	Validate bool
	Reason   string
}

var unavailable = selection{"full", true, "PR diff unavailable, empty, or incomplete"}

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

type prEvent struct {
	PullRequest struct {
		Base struct{ SHA string }
		Head struct{ SHA string }
	} `json:"pull_request"`
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "-summary" {
		if err := formatSummaryReport(os.Args[2], os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "pre2e: %v\n", err)
			os.Exit(1)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var eventFile string
	if len(os.Args) > 2 {
		fmt.Fprintln(os.Stderr, "usage: pre2e [pull-request-event.json] | pre2e -summary summary.json (defaults to GITHUB_EVENT_PATH)")
		os.Exit(2)
	}
	if len(os.Args) == 2 {
		eventFile = os.Args[1]
	} else {
		eventFile = os.Getenv("GITHUB_EVENT_PATH")
	}
	data, _ := os.ReadFile(eventFile)
	result := selectPR(data, func(base, head string) ([]byte, error) {
		return gitDiff(ctx, ".", base, head)
	})

	// All fields are fixed strings, never derived from event-supplied text or paths.
	fmt.Printf("suite=%s\nvalidate=%t\nreason=%s\n", result.Suite, result.Validate, result.Reason)
}

func selectPR(data []byte, diff func(base, head string) ([]byte, error)) selection {
	var event prEvent
	if json.Unmarshal(data, &event) != nil {
		return unavailable
	}
	base, head := event.PullRequest.Base.SHA, event.PullRequest.Head.SHA
	if !commitSHA.MatchString(base) || !commitSHA.MatchString(head) {
		return unavailable
	}
	raw, err := diff(base, head)
	if err != nil {
		return unavailable
	}
	paths, ok := changedPaths(raw)
	if !ok || len(paths) == 0 {
		return unavailable
	}
	return selectPaths(paths)
}

func gitDiff(ctx context.Context, dir, base, head string) ([]byte, error) {
	// Compare from the PR merge base, not HEAD^ or a push's "before" SHA.
	// Disabling external diffs and using NUL records keeps arbitrary names data-only.
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-ext-diff", "--no-relative", "--name-status", "-z", "--find-renames", base+"..."+head, "--")
	cmd.Dir = dir
	return cmd.Output()
}

func changedPaths(raw []byte) ([]string, bool) {
	if len(raw) == 0 || raw[len(raw)-1] != 0 {
		return nil, false
	}
	fields := bytes.Split(raw[:len(raw)-1], []byte{0})
	var paths []string
	for len(fields) > 0 {
		status := string(fields[0])
		count := 1
		switch {
		case status == "A", status == "D", status == "M", status == "T":
		case renameOrCopy.MatchString(status):
			count = 2
		default:
			return nil, false
		}
		if len(fields) <= count {
			return nil, false
		}
		for _, field := range fields[1 : count+1] {
			if len(field) == 0 {
				return nil, false
			}
			paths = append(paths, string(field))
		}
		fields = fields[count+1:]
	}
	return paths, true
}

var renameOrCopy = regexp.MustCompile(`^[RC][0-9]{1,3}$`)

func selectPaths(paths []string) selection {
	app, framework, unknown, manifest := false, false, false, false
	for _, path := range paths {
		switch {
		case safeDoc(path):
		case path == ".release-please-manifest.json":
			manifest = true
		case path == "main.go", strings.HasPrefix(path, "src/"):
			app = true
		case path == "go.mod", path == "go.sum", path == "Taskfile.yml", path == ".golangci.yml", path == "flake.nix", path == "flake.lock",
			strings.HasPrefix(path, "dev/"), strings.HasPrefix(path, ".github/workflows/"), strings.HasPrefix(path, ".agents/skills/verify-jenktui/"), strings.HasPrefix(path, ".agents/skills/jenktui-e2e-tests/"):
			framework = true
		default:
			unknown = true
		}
	}
	switch {
	case unknown:
		return selection{"full", true, "unclassified path impact"}
	case framework:
		return selection{"full", true, "E2E tooling, fixture, dependency, or workflow change"}
	case app:
		return selection{"smoke", false, "application change"}
	case manifest:
		return selection{"skip", false, "only release manifest or allowlisted documentation changed"}
	default:
		return selection{"skip", false, "only allowlisted documentation changed"}
	}
}

func safeDoc(path string) bool {
	switch path {
	case "README.md", "CHANGELOG.md", "CONTRIBUTING.md", "AGENTS.md", "CODING_STANDARDS.md", "E2E_STANDARDS.md":
		return true
	}
	return strings.HasPrefix(path, "docs/") && strings.HasSuffix(path, ".md")
}
