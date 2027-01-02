// Command scenariolint checks the scenario boundaries that golangci-lint
// cannot express. Run it from the repository root.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"strings"
)

const scenarioDir = "dev/e2e"

// Closed list of runner, fixture and evidence implementation files. New Go
// files are not silently exempted by choosing a different filename.
var frameworkFiles = map[string]bool{
	"main.go": true, "registry.go": true, "suite.go": true, "suite_test.go": true,
	"scenario_context.go": true, "scenario_context_test.go": true,
	"smoke_backend.go": true, "home_fixture_test.go": true,
	"failure_export.go": true, "failure_export_test.go": true,
	"bundle.go": true, "bundle_test.go": true, "bundle_classify.go": true, "bundle_classify_test.go": true,
	"bundle_collect.go": true, "bundle_collect_test.go": true, "bundle_demo_test.go": true,
	"replay_bundle.go": true, "replay_bundle_test.go": true,
	"replay_open_unix.go": true, "replay_open_other.go": true,
	"replay.go": true, "replay_test.go": true,
	"bundle_recorder_test.go": true, "bundle_sanitize.go": true, "bundle_sanitize_test.go": true,
	"coverage_manifest.go": true, "coverage_manifest_test.go": true,
	"coverage_report.go": true, "coverage_report_test.go": true,
	"registration_validation.go": true, "registration_validation_test.go": true,
	"scenario_exception.go": true, "scenario_exception_test.go": true,
	"agent_trigger.go": true, "agent_trigger_test.go": true,
	"shard.go": true, "shard_test.go": true,
	"shard_verify.go": true, "shard_verify_test.go": true,
	"legacy_db.go": true, "legacy_db_test.go": true,
}

type diagnostic struct {
	pos token.Position
	id  string
	msg string
}

func (d diagnostic) String() string { return fmt.Sprintf("%s: [%s] %s", d.pos, d.id, d.msg) }

func scenarioFile(name string) bool {
	return name == "scenarios.go" || name == "scenarios_test.go" ||
		strings.HasSuffix(name, "_scenario.go") || strings.HasSuffix(name, "_scenario_test.go")
}

func check(source fs.FS) ([]diagnostic, error) {
	files := token.NewFileSet()
	var findings []diagnostic
	err := fs.WalkDir(source, scenarioDir, func(filename string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(filename, ".go") {
			return nil
		}
		if path.Dir(filename) == scenarioDir && frameworkFiles[entry.Name()] {
			return nil
		}
		if path.Dir(filename) != scenarioDir || !scenarioFile(entry.Name()) {
			findings = append(findings, diagnostic{
				pos: token.Position{Filename: filename, Line: 1, Column: 1},
				id:  "E2E-SCOPE",
				msg: "unclassified Go file; keep scenario code in dev/e2e/*_scenario.go or *_scenario_test.go, or document and review a specific framework file",
			})
			return nil
		}
		data, err := fs.ReadFile(source, filename)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(files, filename, data, parser.SkipObjectResolution|parser.ParseComments)
		if err != nil {
			return err
		}
		findings = append(findings, checkLintDirectives(files, file)...)
		findings = append(findings, checkWaitSyntax(files, file)...)
		return nil
	})
	return findings, err
}

func checkLintDirectives(files *token.FileSet, file *ast.File) []diagnostic {
	var findings []diagnostic
	for _, group := range file.Comments {
		for _, comment := range group.List {
			text := strings.TrimSpace(strings.TrimSuffix(strings.TrimLeft(comment.Text, "/*"), "*/"))
			if strings.HasPrefix(text, "nolint") || strings.HasPrefix(text, "go:build") || strings.HasPrefix(text, "+build") ||
				(ast.IsGenerated(file) && strings.HasPrefix(text, "Code generated ")) {
				findings = append(findings, diagnostic{
					pos: files.PositionFor(comment.Pos(), false),
					id:  "E2E-SCOPE",
					msg: "scenario directive can hide code from boundary lint; remove it and keep scenario code visible to ordinary Go tooling",
				})
			}
		}
	}
	return findings
}

func checkWaitSyntax(files *token.FileSet, file *ast.File) []diagnostic {
	var findings []diagnostic
	ast.Inspect(file, func(n ast.Node) bool {
		var problem string
		switch n := n.(type) {
		case *ast.ForStmt:
			problem = "manual for loop can hide an unbounded wait"
		case *ast.GoStmt:
			problem = "scenario launches an unmanaged goroutine"
		case *ast.SelectStmt, *ast.SendStmt, *ast.ChanType:
			problem = "scenario uses raw channel operations that can block"
		case *ast.UnaryExpr:
			if n.Op == token.ARROW {
				problem = "scenario receives from a channel that can block"
			}
		}
		if problem != "" {
			findings = append(findings, diagnostic{
				pos: files.PositionFor(n.Pos(), false),
				id:  "E2E-WAIT",
				msg: problem + "; use a bounded driver wait or PollObservation (range over finite data for iteration)",
			})
		}
		return true
	})
	return findings
}

func main() {
	findings, err := check(os.DirFS("."))
	for _, d := range findings {
		fmt.Fprintln(os.Stderr, d)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	if err != nil || len(findings) > 0 {
		os.Exit(1)
	}
}
