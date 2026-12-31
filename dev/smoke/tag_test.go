package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func seededImageTree() map[string]string {
	return map[string]string{
		"dev/docker/Dockerfile":                       "FROM jenkins/jenkins:1@sha256:aa\n",
		"dev/docker/plugins.txt":                      "git\n",
		"dev/docker/.dockerignore":                    "*\n",
		"dev/docker/init.groovy.d/01-security.groovy": "secure()\n",
		"dev/docker/smoke-noop-seed.groovy":           "// no-op\n",
		"dev/seed/smoke.go":                           "package main\n\nimport _ \"example.com/m/src/jenkinshttp\"\n",
		"src/jenkinshttp/client.go":                   "package jenkinshttp\n",
		"dev/smoke/main.go":                           "package main\n",
		"go.mod":                                      "module example.com/m\n\ngo 1.26\n",
	}
}

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func hashTree(t *testing.T, files map[string]string) string {
	t.Helper()
	hash, err := seededImageHash(context.Background(), writeTree(t, files))
	if err != nil {
		t.Fatal(err)
	}
	return hash
}

func TestSeededImageHash(t *testing.T) {
	base := hashTree(t, seededImageTree())

	tests := []struct {
		name, path, content string
		changes             bool
	}{
		{"base pin", "dev/docker/Dockerfile", "FROM jenkins/jenkins:2@sha256:bb\n", true},
		{"plugins", "dev/docker/plugins.txt", "git\ntimestamper\n", true},
		{"init script", "dev/docker/init.groovy.d/01-security.groovy", "open()\n", true},
		{"added init script", "dev/docker/init.groovy.d/02.groovy", "more()\n", true},
		{"no-op seed", "dev/docker/smoke-noop-seed.groovy", "seed()\n", true},
		{"seed source", "dev/seed/smoke.go", "package main // job\n\nimport _ \"example.com/m/src/jenkinshttp\"\n", true},
		{"builder configuration", "dev/smoke/main.go", "package main // JAVA_OPTS\n", true},
		{"imported package", "src/jenkinshttp/client.go", "package jenkinshttp // TLS\n", true},

		{"other dependency", "go.mod", "module example.com/m\n\ngo 1.26\n\nrequire example.com/ui v1.5.0\n", false},
		{"CRLF checkout", "dev/docker/plugins.txt", "git\r\n", false},
		{"documentation", "README.md", "docs\n", false},
		{"unrelated package", "src/ui/app.go", "package ui\n", false},
		{"seed test", "dev/seed/smoke_test.go", "package main\n", false},
		{"builder test", "dev/smoke/main_test.go", "package main\n", false},
		{"older Jenkins image", "dev/docker/Dockerfile.2479", "FROM old\n", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			files := seededImageTree()
			files[tc.path] = tc.content
			// Each tree has its own directory, so unchanged cases also
			// show that the checkout path does not matter.
			if got := hashTree(t, files); (got != base) != tc.changes {
				t.Errorf("hash = %s, base = %s, want change = %t", got, base, tc.changes)
			}
		})
	}
}

func TestSeededImageHashMissingInput(t *testing.T) {
	for name := range seededImageTree() {
		files := seededImageTree()
		delete(files, name)
		if _, err := seededImageHash(context.Background(), writeTree(t, files)); err == nil {
			t.Errorf("hash without %s succeeded, want error", name)
		}
	}
}

// Runs against this repository, so it also fails when a listed input moves.
func TestTagCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	runner := &fakeRunner{}
	if code := runCLI(context.Background(), []string{"tag"}, runner, &stdout, &stderr); code != 0 {
		t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
	}
	if !regexp.MustCompile(`^jenktui-smoke-seeded:[0-9a-f]{16}$`).MatchString(strings.TrimSuffix(stdout.String(), "\n")) {
		t.Errorf("stdout = %q", stdout.String())
	}
	if len(runner.calls) != 0 {
		t.Errorf("tag ran commands: %+v", runner.calls)
	}
}

// The build context must hold exactly what the Dockerfiles copy, so that
// nothing else under dev/docker, such as tls/, reaches the daemon.
func TestDockerContextAllowsOnlyCopiedFiles(t *testing.T) {
	read := func(name string) []string {
		content, err := os.ReadFile(filepath.Join("..", "docker", name))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(string(content), "\n")
	}
	rules := slices.DeleteFunc(read(".dockerignore"), func(line string) bool {
		return line == "" || strings.HasPrefix(line, "#")
	})
	for _, dockerfile := range []string{"Dockerfile", "Dockerfile.2479"} {
		want := []string{"*"}
		for _, line := range read(dockerfile) {
			if fields := strings.Fields(line); len(fields) > 2 && fields[0] == "COPY" {
				want = append(want, "!"+strings.TrimSuffix(fields[1], "/"))
			}
		}
		if !slices.Equal(rules, want) {
			t.Errorf(".dockerignore = %q, %s needs %q", rules, dockerfile, want)
		}
	}
}

func TestSeededImageHashRefusesLocalReplacement(t *testing.T) {
	files := seededImageTree()
	files["go.mod"] += "\nrequire example.com/dep v1.0.0\n\nreplace example.com/dep => ./dep\n"
	files["dep/go.mod"] = "module example.com/dep\n"
	files["dep/dep.go"] = "package dep\n"
	files["dev/seed/dep.go"] = "package main\n\nimport _ \"example.com/dep\"\n"

	_, err := seededImageHash(context.Background(), writeTree(t, files))
	if err == nil || !strings.Contains(err.Error(), "local directory") {
		t.Fatalf("error = %v, want the local replacement refused", err)
	}
}

func TestModuleInput(t *testing.T) {
	dep := func(version string, replace *goModule) goModule {
		return goModule{Path: "example.com/dep", Version: version, Replace: replace}
	}
	inputs := map[string]bool{}
	for _, module := range []goModule{
		dep("v1.0.0", nil),
		dep("v1.0.1", nil),
		dep("v1.0.0", &goModule{Path: "example.com/fork", Version: "v1.0.0"}),
		dep("v1.0.0", &goModule{Path: "example.com/fork", Version: "v1.0.1"}),
	} {
		input, err := moduleInput(module)
		if err != nil || inputs[input] {
			t.Fatalf("moduleInput(%+v) = %q, %v, want a new input", module, input, err)
		}
		inputs[input] = true
	}
}

func TestSeededGoInputsOfThisRepository(t *testing.T) {
	files, modules, err := seededGoInputs(context.Background(), filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, "src/jenkinshttp/client.go") || !slices.ContainsFunc(modules, func(module string) bool {
		return strings.HasPrefix(module, "github.com/atm1020/gojenkins@")
	}) {
		t.Errorf("files = %v, modules = %v, want the HTTP client and gojenkins", files, modules)
	}
	if slices.ContainsFunc(files, func(file string) bool { return strings.HasPrefix(file, "src/ui/") }) {
		t.Errorf("files = %v, want no application UI", files)
	}
}
