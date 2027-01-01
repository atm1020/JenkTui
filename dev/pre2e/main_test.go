package main

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
		{"release manifest", "M\x00.release-please-manifest.json\x00", "skip", "only release manifest or allowlisted documentation changed", false},
		{"release manifest and changelog", "M\x00.release-please-manifest.json\x00M\x00CHANGELOG.md\x00", "skip", "only release manifest or allowlisted documentation changed", false},
		{"release manifest and app", "M\x00.release-please-manifest.json\x00M\x00src/ui/model.go\x00", "smoke", "application change", false},
		{"release manifest and workflow", "M\x00.release-please-manifest.json\x00M\x00.github/workflows/pr.yaml\x00", "full", "E2E tooling, fixture, dependency, or workflow change", true},
		{"release manifest and unknown", "M\x00.release-please-manifest.json\x00A\x00new-script.sh\x00", "full", "unclassified path impact", true},
		{"release config", "M\x00release-please-config.json\x00M\x00CHANGELOG.md\x00", "full", "unclassified path impact", true},
		{"nested release manifest", "M\x00sub/.release-please-manifest.json\x00", "full", "unclassified path impact", true},
		{"other root dotfile JSON", "M\x00.other-manifest.json\x00", "full", "unclassified path impact", true},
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
		"dev/pre2e/seeded-image.sh",
		"go.mod", "go.sum", ".github/workflows/pr.yaml", ".github/workflows/e2e-seeded-image.yml", ".github/workflows/e2e-main.yml", "Taskfile.yml", "flake.lock",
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

// The images of the fake docker, as "name platform label id layers".
const (
	testRegistry     = "ghcr.io/atm1020/jenktui-smoke-seeded"
	seededName       = "jenktui-smoke-seeded:0123abcd"
	plainName        = "docker-jenkins-lts:latest"
	remoteSeededName = testRegistry + ":0123abcd-linux-amd64"
	remoteBaseName   = testRegistry + ":0123abcd-linux-amd64-base"
	seededFields     = `linux/amd64 0123abcd sha256:5eed ["sha256:a","sha256:b"]`
	plainFields      = `linux/amd64 - sha256:91a1 ["sha256:a"]`
	seededImage      = seededName + " " + seededFields + "\n"
	plainImage       = plainName + " " + plainFields + "\n"
	remoteSeeded     = remoteSeededName + " " + seededFields + "\n"
	remoteBase       = remoteBaseName + " " + plainFields + "\n"
)

func imageFile(dir, store, ref string) string {
	return filepath.Join(dir, store, strings.ReplaceAll(ref, "/", "_"))
}

// addImages puts images into store ("images" for local, "remote" for registry).
func addImages(t *testing.T, dir, store, images string) {
	t.Helper()
	for line := range strings.Lines(images) {
		name, fields, _ := strings.Cut(line, " ")
		if err := os.WriteFile(imageFile(dir, store, name), []byte(fields), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// seededImageScript runs seeded-image.sh against a fake docker and go.
func seededImageScript(t *testing.T, name string) (dir string, run func(env []string, args ...string) (stdout, calls string, err error)) {
	t.Helper()
	script, err := filepath.Abs(name)
	if err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	for _, store := range []string{"images", "remote"} {
		if err := os.Mkdir(filepath.Join(dir, store), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		"docker": `echo "docker $*" >> calls
key() { printf '%s' "$1" | tr '/' '_'; }
case "$1 $2" in
"version --format") echo linux/amd64 ;;
"manifest inspect")
	[ -z "$FAIL_INSPECT" ] || { echo denied >&2; exit 1; }
	if [ "$3" != -v ]; then [ -f "remote/$(key "$3")" ]; exit; fi
	[ -f "remote/$(key "$4")" ] || { echo "manifest unknown" >&2; exit 1; }
	sum=$(sha256sum < "remote/$(key "$4")")
	printf '{"Descriptor":{"digest":"sha256:%s"}}\n' "${sum%% *}" ;;
"pull "*)
	[ -z "$FAIL_PULL" ] && [ -f "remote/$(key "$2")" ] || exit 1
	cp "remote/$(key "$2")" "images/$(key "$2")" ;;
"tag "*)
	[ -f "images/$(key "$2")" ] || exit 1
	cp "images/$(key "$2")" "images/$(key "$3")" ;;
"push "*)
	[ -z "$FAIL_PUSH" ] && [ -f "images/$(key "$2")" ] || exit 1
	cp "images/$(key "$2")" "remote/$(key "$2")"
	echo "$2" >> pushed ;;
"image inspect")
	format= name=$3
	[ "$3" != --format ] || { format=$4 name=$5; }
	read -r platform label id layers 2>/dev/null < "images/$(key "$name")" || exit 1
	case "$format" in
	*Architecture*) echo "$platform" ;;
	*Labels*) echo "$label" ;;
	*Id*) echo "$id" ;;
	*Layers*) echo "$layers" ;;
	esac ;;
"build -t")
	echo noise
	[ -z "$FAIL_PLAIN" ] && echo '` + plainFields + `' > "images/$(key "$3")" ;;
esac
`,
		"go": `echo "go $*" >> calls
case "$3" in
tag) [ -z "$FAIL_TAG" ] && echo jenktui-smoke-seeded:0123abcd ;;
build-image)
	echo noise
	[ -z "$FAIL_SEEDED" ] && echo '` + seededFields + `' > images/jenktui-smoke-seeded:0123abcd ;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return dir, func(env []string, args ...string) (string, string, error) {
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{script}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(),
			"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"JENKTUI_SEEDED_REGISTRY="+testRegistry,
			"JENKTUI_SEEDED_PULL=",
			"JENKTUI_PLAIN_IMAGE=",
			// Keep a test run in CI out of the real step summary.
			"GITHUB_STEP_SUMMARY="+filepath.Join(dir, "step-summary")), env...)
		out, err := cmd.Output()
		calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
		return string(out), string(calls), err
	}
}

func TestSeededImagePrepare(t *testing.T) {
	t.Parallel()
	const build = "docker build -t " + plainName + " -f dev/docker/Dockerfile dev/docker\n"
	both := remoteSeeded + remoteBase
	arm := func(image string) string { return strings.Replace(image, "amd64", "arm64", 1) }
	for _, tc := range []struct {
		name, remote, env, outcome string
		fails                      bool
	}{
		{name: "registry hit", remote: both, outcome: "registry"},
		{name: "uppercase registry lowercased", remote: both, env: "JENKTUI_SEEDED_REGISTRY=ghcr.io/Atm1020/JenkTui-Smoke-Seeded", outcome: "registry"},
		{name: "not in registry", outcome: "built"},
		{name: "missing base tag", remote: remoteSeeded, outcome: "built"},
		{name: "missing seeded tag", remote: remoteBase, outcome: "built"},
		{name: "pull disabled", remote: both, env: "JENKTUI_SEEDED_PULL=false", outcome: "built"},
		{name: "registry disabled", remote: both, env: "JENKTUI_SEEDED_REGISTRY=", outcome: "built"},
		{name: "seeded platform mismatch", remote: arm(remoteSeeded) + remoteBase, outcome: "built"},
		{name: "base platform mismatch", remote: remoteSeeded + arm(remoteBase), outcome: "built"},
		{name: "fixture label mismatch", remote: strings.Replace(remoteSeeded, " 0123abcd ", " 4567 ", 1) + remoteBase, outcome: "built"},
		{name: "mismatched base layers", remote: remoteSeeded + strings.Replace(remoteBase, "sha256:a", "sha256:c", 1), outcome: "built"},
		{name: "seeded build fails", env: "FAIL_SEEDED=1", outcome: "none"},
		{name: "plain build fails", env: "FAIL_PLAIN=1", fails: true},
		{name: "required and present", remote: both, env: "JENKTUI_SEEDED_REQUIRE=true", outcome: "registry"},
		{name: "required and missing", env: "JENKTUI_SEEDED_REQUIRE=true", outcome: "unavailable", fails: true},
		{name: "required and rejected", remote: arm(remoteSeeded) + remoteBase, env: "JENKTUI_SEEDED_REQUIRE=true", outcome: "unavailable", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, run := seededImageScript(t, "seeded-image.sh")
			addImages(t, dir, "remote", tc.remote)
			var env []string
			if tc.env != "" {
				env = []string{tc.env}
			}
			out, calls, err := run(env, "prepare")
			if (err != nil) != tc.fails {
				t.Fatalf("err = %v, calls:\n%s", err, calls)
			}
			if tc.fails {
				want := ""
				if tc.outcome != "" {
					want = "outcome=" + tc.outcome + "\n"
				}
				if tc.outcome != "" && strings.Contains(calls, build) || strings.Contains(calls, "build-image") || out != want {
					t.Errorf("carried on after the failure: %q\n%s", out, calls)
				}
				return
			}
			if want := "outcome=" + tc.outcome + "\n"; out != want {
				t.Errorf("stdout = %q, want %q", out, want)
			}
			built := tc.outcome != "registry"
			if strings.Contains(calls, build) != built || strings.Contains(calls, "build-image") != built {
				t.Errorf("built = %t expected, calls:\n%s", built, calls)
			}
			if tc.outcome == "registry" {
				for _, local := range []string{seededName, plainName} {
					if _, err := os.Stat(imageFile(dir, "images", local)); err != nil {
						t.Errorf("local %s not tagged after registry hit: %v", local, err)
					}
				}
			}
			summary, _ := os.ReadFile(filepath.Join(dir, "step-summary"))
			if want := "outcome=" + tc.outcome + ", hash=0123abcd, seconds="; !strings.Contains(string(summary), want) {
				t.Errorf("step summary = %q, want %q in it", summary, want)
			}
		})
	}
}

func TestSeededImageExists(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, remote, env, want string
	}{
		{"both present", remoteSeeded + remoteBase, "", "exists=true\n"},
		{"seeded missing", remoteBase, "", "exists=false\n"},
		{"base missing", remoteSeeded, "", "exists=false\n"},
		{"tag fails", remoteSeeded + remoteBase, "FAIL_TAG=1", "exists=false\n"},
		{"registry empty", remoteSeeded + remoteBase, "JENKTUI_SEEDED_REGISTRY=", "exists=false\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, run := seededImageScript(t, "seeded-image.sh")
			addImages(t, dir, "remote", tc.remote)
			var env []string
			if tc.env != "" {
				env = []string{tc.env}
			}
			if out, _, err := run(env, "exists"); err != nil || out != tc.want {
				t.Errorf("out = %q, err = %v, want %q", out, err, tc.want)
			}
		})
	}
}

func TestSeededImagePush(t *testing.T) {
	t.Parallel()
	summary := func(mode, hash, image string) string {
		return fmt.Sprintf(`{"passed": true, "environment": {"startup_mode": %q, "fixture_image_hash": %q, "image": %q}}`, mode, hash, image)
	}
	booted := summary("pre-seeded", "0123abcd", seededName+" (sha256:5eed)")
	images := seededImage + plainImage
	for _, tc := range []struct {
		name, summary, images, env string
		ok                         bool
	}{
		{name: "booted image", summary: booted, ok: true},
		{name: "cold start", summary: summary("cold-seeded", "0123abcd", seededName+" (sha256:5eed)")},
		{name: "other fixture hash", summary: summary("pre-seeded", "4567", seededName+" (sha256:5eed)")},
		{name: "tag moved after the boot", summary: summary("pre-seeded", "0123abcd", seededName+" (sha256:0ld)")},
		{name: "no image ID", summary: summary("pre-seeded", "0123abcd", seededName)},
		{name: "rebuilt plain image", summary: booted, images: seededImage + strings.Replace(plainImage, "sha256:a", "sha256:c", 1)},
		{name: "no seeded image", summary: booted, images: plainImage},
		{name: "no summary"},
		{name: "broken summary", summary: "{"},
		{name: "registry empty", summary: booted, env: "JENKTUI_SEEDED_REGISTRY="},
		{name: "push fails", summary: booted, env: "FAIL_PUSH=1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, run := seededImageScript(t, "seeded-image.sh")
			addImages(t, dir, "images", cmp.Or(tc.images, images))
			path := filepath.Join(dir, "summary.json")
			if tc.summary != "" {
				if err := os.WriteFile(path, []byte(tc.summary), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var env []string
			if tc.env != "" {
				env = []string{tc.env}
			}
			// verify accepts the same boots as push, which also needs a registry.
			if tc.env == "" {
				if _, calls, err := run(nil, "verify", path); (err == nil) != tc.ok {
					t.Errorf("verify err = %v (want ok=%t), calls:\n%s", err, tc.ok, calls)
				}
			}
			out, calls, err := run(env, "push", path)
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v (want ok=%t), out = %q, calls:\n%s", err, tc.ok, out, calls)
			}
			if !tc.ok {
				if _, statErr := os.Stat(filepath.Join(dir, "pushed")); !os.IsNotExist(statErr) {
					t.Errorf("unexpected push on failure")
				}
				return
			}
			if out != "pushed=true\n" {
				t.Errorf("stdout = %q, want pushed=true", out)
			}
			pushed, _ := os.ReadFile(filepath.Join(dir, "pushed"))
			wantPushed := remoteBaseName + "\n" + remoteSeededName + "\n"
			if string(pushed) != wantPushed {
				t.Errorf("pushed = %q, want %q", pushed, wantPushed)
			}
		})
	}
}

// fakeDigest is the registry digest that the fake docker reports for an entry.
func fakeDigest(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(imageFile(dir, "remote", name))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}

// resolve tells an unpublished image from a registry that it could not read.
func TestSeededImageResolve(t *testing.T) {
	t.Parallel()
	both := remoteSeeded + remoteBase
	for _, tc := range []struct {
		name, remote, env string
		published, fails  bool
	}{
		{name: "both present", remote: both, published: true},
		{name: "seeded missing", remote: remoteBase},
		{name: "base missing", remote: remoteSeeded},
		{name: "registry empty", remote: both, env: "JENKTUI_SEEDED_REGISTRY="},
		{name: "registry unreadable", remote: both, env: "FAIL_INSPECT=1", fails: true},
		{name: "tag fails", remote: both, env: "FAIL_TAG=1", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, run := seededImageScript(t, "seeded-image.sh")
			addImages(t, dir, "remote", tc.remote)
			want := "exists=false\n"
			switch {
			case tc.fails:
				want = ""
			case tc.published:
				want = "exists=true\ntag=" + seededName + "\nseeded_digest=" + fakeDigest(t, dir, remoteSeededName) +
					"\nbase_digest=" + fakeDigest(t, dir, remoteBaseName) + "\n"
			}
			out, _, err := run([]string{tc.env}, "resolve")
			if (err != nil) != tc.fails || out != want {
				t.Errorf("out = %q, err = %v, want %q (fails=%t)", out, err, want, tc.fails)
			}
		})
	}
}

// With pinned digests a leg pulls those images even after the tags moved, and
// verify records them only for a suite that booted them.
func TestSeededImagePinned(t *testing.T) {
	t.Parallel()
	seededDigest := "sha256:" + strings.Repeat("1", 64)
	baseDigest := "sha256:" + strings.Repeat("2", 64)
	seededRef, baseRef := testRegistry+"@"+seededDigest, testRegistry+"@"+baseDigest
	env := []string{"JENKTUI_SEEDED_DIGEST=" + seededDigest, "JENKTUI_BASE_DIGEST=" + baseDigest}
	moved := strings.NewReplacer("sha256:5eed", "sha256:0ff", "sha256:91a1", "sha256:0fe").Replace(remoteSeeded + remoteBase)
	pinned := strings.Replace(remoteSeeded, remoteSeededName, seededRef, 1) +
		strings.Replace(remoteBase, remoteBaseName, baseRef, 1)
	const leg = `{"run_id":"1"}`
	prepare := func(t *testing.T) (dir, summary string, run func([]string, ...string) (string, string, error)) {
		t.Helper()
		dir, run = seededImageScript(t, "seeded-image.sh")
		addImages(t, dir, "remote", moved+pinned)
		out, calls, err := run(env, "prepare")
		if err != nil || out != "outcome=registry\n" {
			t.Fatalf("out = %q, err = %v, calls:\n%s", out, err, calls)
		}
		if want := "docker pull " + seededRef + "\ndocker pull " + baseRef + "\n"; !strings.Contains(calls, want) ||
			strings.Count(calls, "docker pull ") != 2 || strings.Contains(calls, "docker build") {
			t.Errorf("want exactly %q, calls:\n%s", want, calls)
		}
		summary = filepath.Join(dir, "summary.json")
		data := `{"environment":{"startup_mode":"pre-seeded","fixture_image_hash":"0123abcd","image":"x (sha256:5eed)"}}`
		for path, body := range map[string]string{summary: data, filepath.Join(dir, "leg.json"): leg} {
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir, summary, run
	}

	t.Run("booted", func(t *testing.T) {
		t.Parallel()
		dir, summary, run := prepare(t)
		if _, calls, err := run(env, "verify", summary); err != nil {
			t.Fatalf("verify: %v, calls:\n%s", err, calls)
		}
		got, err := os.ReadFile(filepath.Join(dir, "leg.json"))
		want := `{"run_id":"1","seeded_digest":"` + seededDigest + `","base_digest":"` + baseDigest + `"}` + "\n"
		if err != nil || string(got) != want {
			t.Errorf("leg.json = %q, err = %v, want %q", got, err, want)
		}
	})
	// The local tags still match the summary, only the pinned images differ.
	for name, other := range map[string]string{
		"other seeded image": strings.Replace(pinned, "sha256:5eed", "sha256:0ff", 1),
		"other base image":   strings.Replace(pinned, "sha256:91a1", "sha256:0fe", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, summary, run := prepare(t)
			addImages(t, dir, "images", other)
			if _, _, err := run(env, "verify", summary); err == nil {
				t.Error("verify accepted an image that is not the pinned one")
			}
			if got, _ := os.ReadFile(filepath.Join(dir, "leg.json")); string(got) != leg {
				t.Errorf("leg.json = %q, want it unchanged", got)
			}
		})
	}
	t.Run("pinned image gone", func(t *testing.T) {
		t.Parallel()
		dir, run := seededImageScript(t, "seeded-image.sh")
		addImages(t, dir, "remote", moved)
		out, calls, err := run(env, "prepare")
		if err == nil || out != "outcome=unavailable\n" || strings.Contains(calls, "docker build") {
			t.Errorf("out = %q, err = %v, calls:\n%s", out, err, calls)
		}
	})
	for name, bad := range map[string][]string{
		"one digest":   env[:1],
		"not a digest": {env[0], "JENKTUI_BASE_DIGEST=latest"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, run := seededImageScript(t, "seeded-image.sh")
			if _, calls, err := run(bad, "prepare"); err == nil || calls != "" {
				t.Errorf("err = %v, calls = %q", err, calls)
			}
		})
	}
}

// stubScript stands in for seeded-image.sh and reports the arguments it got.
func stubScript(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "dev", "pre2e"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dev", "pre2e", "seeded-image.sh"), []byte("echo \"$*\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

const runJob = "terminal-e2e-regression"

// workflowSteps returns the steps of a job by step name, the last job's when job
// is empty or not given.
func workflowSteps(t *testing.T, file string, job ...string) (text string, names []string, steps map[string]string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", file))
	if err != nil {
		t.Fatal(err)
	}
	body := string(data)
	if len(job) > 0 && job[0] != "" {
		_, after, ok := strings.Cut(body, "\n  "+job[0]+":\n")
		if !ok {
			t.Fatalf("%s has no job %q", file, job[0])
		}
		if next := regexp.MustCompile(`(?m)^  [\w-]+:$`).FindStringIndex(after); next != nil {
			after = after[:next[0]]
		}
		body = after
	}
	jobs := strings.Split(body, "\n    steps:\n")
	steps = map[string]string{}
	for _, block := range strings.Split("\n"+jobs[len(jobs)-1], "\n      - name: ")[1:] {
		name, body, _ := strings.Cut(block, "\n")
		names = append(names, name)
		steps[name] = body
	}
	return string(data), names, steps
}

// stepFields reads the fields of a step, with the entries of env and with named
// like "env.ARCHIVE". A block value becomes one line.
func stepFields(step string) map[string]string {
	fields := map[string]string{}
	var parent, key string
	for line := range strings.Lines(step) {
		text := strings.TrimSpace(line)
		indent := len(line) - len(strings.TrimLeft(line, " "))
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if indent < 8 {
			break
		}
		name, value, ok := strings.Cut(text, ":")
		switch {
		case indent == 8 && ok:
			parent, key = name, name
		case indent == 10 && ok && (parent == "env" || parent == "with"):
			key = parent + "." + name
		default:
			fields[key] = strings.TrimSpace(fields[key] + " " + text)
			continue
		}
		if value = strings.TrimSpace(value); value != "|" && value != ">-" {
			fields[key] = value
		}
	}
	return fields
}

// runBlock returns the shell script of a step.
func runBlock(t *testing.T, step string) string {
	t.Helper()
	_, block, ok := strings.Cut(step, "        run: |\n")
	if !ok {
		t.Fatalf("no run block in:\n%s", step)
	}
	var script strings.Builder
	for line := range strings.Lines(block) {
		if line != "\n" && !strings.HasPrefix(line, "          ") {
			break
		}
		script.WriteString(strings.TrimPrefix(line, "          "))
	}
	return script.String()
}

const (
	prepareStep = "Prepare disposable Jenkins images"
	liveStep    = "Run selected live suite"
)

func TestWorkflowSeededImageRegistry(t *testing.T) {
	t.Parallel()
	const (
		registry = "ghcr.io/${{ github.repository_owner }}/jenktui-smoke-seeded"
		skip     = "steps.selection.outputs.suite != 'skip'"
	)
	for file, job := range map[string]string{
		"e2e-regression.yml": runJob,
		"pr.yaml":            "",
	} {
		needSkip := file == "pr.yaml"
		t.Run(file, func(t *testing.T) {
			t.Parallel()
			text, names, steps := workflowSteps(t, file, job)
			prepIdx := slices.Index(names, prepareStep)
			liveIdx := slices.IndexFunc(names, func(n string) bool { return strings.HasPrefix(n, liveStep) })
			if prepIdx < 0 || liveIdx <= prepIdx {
				t.Fatalf("step %q must precede %q in %q", prepareStep, liveStep, names)
			}
			// Read-only consumer workflows must not request package write or actions/cache.
			for _, forbidden := range []string{"packages: write", "actions/cache", "continue-on-error:"} {
				if strings.Contains(text, forbidden) {
					t.Errorf("%s must not contain %q", file, forbidden)
				}
			}
			fields := stepFields(steps[prepareStep])
			if fields["env.JENKTUI_SEEDED_REGISTRY"] != registry {
				t.Errorf("JENKTUI_SEEDED_REGISTRY = %q, want %q", fields["env.JENKTUI_SEEDED_REGISTRY"], registry)
			}
			if needSkip && !strings.Contains(fields["if"], skip) {
				t.Errorf("step %q lacks %q", prepareStep, skip)
			}

			// A dispatch can check out a ref that has no script.
			dir, _ := seededImageScript(t, "seeded-image.sh")
			run := func(env ...string) (string, error) {
				output := filepath.Join(t.TempDir(), "output")
				cmd := exec.CommandContext(t.Context(), "bash", "-eo", "pipefail", "-c", runBlock(t, steps[prepareStep]))
				cmd.Dir = dir
				cmd.Env = append(append(os.Environ(),
					"PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"),
					"GITHUB_OUTPUT="+output), env...)
				err := cmd.Run()
				got, _ := os.ReadFile(output)
				return string(got), err
			}
			if got, err := run(); err != nil || got != "outcome=none\n" {
				t.Errorf("prepare without the script = %q, %v", got, err)
			}
			if _, err := run("FAIL_PLAIN=1"); err == nil {
				t.Error("a failed plain build must fail the step")
			}

			stubScript(t, dir)
			if got, err := run(); err != nil || got != "prepare\n" {
				t.Errorf("prepare ran with %q, %v", got, err)
			}
		})
	}
}

func TestPlanLegs(t *testing.T) {
	t.Parallel()
	const single = "mode=single\nlegs=[{\"shard\":\"\",\"suffix\":\"\"}]\nreason="
	published := remoteSeeded + remoteBase
	required := []string{"JENKTUI_SEEDED_REQUIRE=true"}
	unreadable := []string{"FAIL_INSPECT=1"}
	for _, tc := range []struct {
		name, suite, sharding, remote, want string
		env                                 []string
		fails                               bool
	}{
		{name: "published image", suite: "full", sharding: "auto", remote: published, want: "mode=sharded\nlegs=[" +
			`{"shard":"1/4","suffix":"-shard-1-of-4"},{"shard":"2/4","suffix":"-shard-2-of-4"},` +
			`{"shard":"3/4","suffix":"-shard-3-of-4"},{"shard":"4/4","suffix":"-shard-4-of-4"}]` +
			"\nshard_count=4\nimage_hash=0123abcd\nseeded_digest=SEEDED\nbase_digest=BASE" +
			"\nreason=published seeded image " + seededName + "\n"},
		{name: "smoke", suite: "smoke", sharding: "auto", remote: published, want: single + "the smoke suite is not sharded\n"},
		{name: "sharding off", suite: "full", sharding: "off", remote: published, want: single + "sharding is off\n"},
		{name: "required but off", suite: "full", sharding: "off", env: required, want: single + "sharding is off\n"},
		{name: "unpublished image", suite: "full", sharding: "auto", want: single + "no published seeded image for this revision\n"},
		{
			name: "unreadable registry", suite: "full", sharding: "auto", remote: published, env: unreadable,
			want: single + "the seeded image registry could not be read\n",
		},
		{name: "required and unpublished", suite: "full", sharding: "auto", env: required, fails: true},
		{
			name: "required and unreadable", suite: "full", sharding: "auto", remote: published,
			env: append(unreadable, required...), fails: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir, run := seededImageScript(t, "plan-legs.sh")
			addImages(t, dir, "remote", tc.remote)
			want := tc.want
			if strings.Contains(want, "SEEDED") {
				want = strings.NewReplacer("SEEDED", fakeDigest(t, dir, remoteSeededName),
					"BASE", fakeDigest(t, dir, remoteBaseName)).Replace(want)
			}
			if out, _, err := run(tc.env, tc.suite, tc.sharding); (err != nil) != tc.fails || out != want {
				t.Errorf("out = %q, err = %v, want %q (fails=%t)", out, err, want, tc.fails)
			}
		})
	}
}

// Only the full suite has shards. A bad argument stops before any build.
func TestRunLiveRejectsArguments(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"smoke", "1/4"}, {"full", "4"}, {"full", "1/4", "extra"}} {
		output := filepath.Join(t.TempDir(), "output")
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{"run-live.sh", args[0], output}, args[1:]...)...)
		var exit *exec.ExitError
		if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("%q: err = %v, want exit 2", args, err)
		}
	}
}

// A leg's record is written before the build, so it exists however the leg ends.
func TestRunLiveRecordsTheLeg(t *testing.T) {
	t.Parallel()
	head, err := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		env  []string
		run  string
		tail string
	}{
		{env: []string{"GITHUB_RUN_ID=1234", "GITHUB_RUN_ATTEMPT=2"}, run: "1234", tail: "2"},
		{env: []string{"GITHUB_RUN_ID=", "GITHUB_RUN_ATTEMPT="}, run: "local", tail: "0"},
	} {
		output := filepath.Join(t.TempDir(), "output")
		cmd := exec.CommandContext(t.Context(), "bash", "run-live.sh", "full", output, "1/4")
		cmd.Env = append(os.Environ(), append(tc.env, "PATH="+bin+":"+os.Getenv("PATH"), "GITHUB_STEP_SUMMARY=")...)
		if err := cmd.Run(); err == nil {
			t.Fatal("run succeeded without a build")
		}
		got, err := os.ReadFile(filepath.Join(output, "leg.json"))
		if err != nil {
			t.Fatal(err)
		}
		want := fmt.Sprintf(`{"run_id":%q,"run_attempt":%q,"sha":%q,"shard":"1/4"}`+"\n",
			tc.run, tc.tail, strings.TrimSpace(string(head)))
		if string(got) != want {
			t.Errorf("leg.json = %s, want %s", got, want)
		}
	}
}

func TestShardedRegressionWorkflow(t *testing.T) {
	t.Parallel()
	text, names, steps := workflowSteps(t, "e2e-regression.yml", "verdict")
	for _, want := range []string{
		"\n      fail-fast: false\n",
		"\n        include: ${{ fromJSON(needs.plan.outputs.legs) }}\n",
		"\n    needs: [plan, terminal-e2e-regression]\n    # A failed, skipped or cancelled job must still end in a red verdict.\n    if: always()\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("e2e-regression.yml lacks %q", want)
		}
	}
	// Jobs after the plan must test the revision it verified, not a moving ref.
	_, later, _ := strings.Cut(text, "\n  terminal-e2e-regression:\n")
	if strings.Contains(later, "inputs.ref") || strings.Count(later, "ref: ${{ needs.plan.outputs.sha }}") != 2 {
		t.Error("jobs after the plan must check out needs.plan.outputs.sha")
	}

	_, _, run := workflowSteps(t, "e2e-regression.yml", runJob)
	// Every leg pulls and proves the digests that the plan resolved.
	for _, step := range []string{prepareStep, "Require a start from the published image"} {
		fields := stepFields(run[step])
		if fields["env.JENKTUI_SEEDED_DIGEST"] != "${{ needs.plan.outputs.seeded_digest }}" ||
			fields["env.JENKTUI_BASE_DIGEST"] != "${{ needs.plan.outputs.base_digest }}" {
			t.Errorf("%s: pinned digests = %q", step, fields)
		}
	}
	for _, want := range []string{
		`-shard-seeded-digest "$SEEDED_DIGEST" -shard-base-digest "$BASE_DIGEST"`,
		"\n      seeded_digest: ${{ steps.legs.outputs.seeded_digest }}\n",
		"\n          JENKTUI_SEEDED_REQUIRE: ${{ inputs.require_seeded_image == true }}\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("e2e-regression.yml lacks %q", want)
		}
	}
	const suffix = "${{ needs.plan.outputs.suite }}${{ matrix.suffix }}"
	const attempt = "-attempt-${{ github.run_attempt }}"
	for step, prefix := range map[string]string{
		"Upload sanitized suite summary":        "terminal-e2e-regression-summary-",
		"Upload sanitized live failure bundles": "terminal-e2e-regression-failure-",
	} {
		if got := stepFields(run[step])["with.name"]; got != prefix+suffix+attempt {
			t.Errorf("%s: name = %q", step, got)
		}
	}
	const pattern = "terminal-e2e-regression-summary-full-shard-*" + attempt
	if got := stepFields(steps["Download shard summaries"])["with.pattern"]; got != pattern {
		t.Errorf("download pattern = %q", got)
	}
	// An artifact that a later attempt replaced would lose the earlier evidence.
	if strings.Contains(text, "overwrite:") {
		t.Error("e2e-regression.yml overwrites an artifact")
	}

	const require = "Require passing jobs"
	if len(names) == 0 || names[len(names)-1] != require || stepFields(steps[require])["if"] != "always()" {
		t.Fatalf("step %q must always end the verdict job: %q", require, names)
	}
	for _, tc := range []struct {
		plan, run string
		ok        bool
	}{
		{"success", "success", true},
		{"success", "failure", false},
		{"success", "cancelled", false},
		{"success", "skipped", false},
		{"failure", "skipped", false},
		{"cancelled", "success", false},
	} {
		cmd := exec.CommandContext(t.Context(), "bash", "-eo", "pipefail", "-c", runBlock(t, steps[require]))
		cmd.Env = append(os.Environ(), "PLAN_RESULT="+tc.plan, "RUN_RESULT="+tc.run,
			"GITHUB_STEP_SUMMARY="+filepath.Join(t.TempDir(), "summary"))
		if err := cmd.Run(); (err == nil) != tc.ok {
			t.Errorf("plan %s, suite jobs %s: err = %v, want success = %t", tc.plan, tc.run, err, tc.ok)
		}
	}
}

// A push to main runs the publisher and then the regression of the same commit.
// A failed publisher skips the regression, as it has no condition of its own.
func TestMainWorkflowOrdersImageBeforeRegression(t *testing.T) {
	t.Parallel()
	read := func(file string) string {
		text, _, _ := workflowSteps(t, file)
		return text
	}
	_, jobs, ok := strings.Cut(read("e2e-main.yml"), "\njobs:\n")
	if !ok {
		t.Fatal("e2e-main.yml has no jobs")
	}
	const want = `  seeded-image:
    uses: ./.github/workflows/e2e-seeded-image.yml
    permissions:
      contents: read
      packages: write

  regression:
    needs: seeded-image
    uses: ./.github/workflows/e2e-regression.yml
    with:
      ref: ${{ github.sha }}
      suite: full
      require_seeded_image: true
    permissions:
      contents: read
`
	if jobs != want {
		t.Errorf("e2e-main.yml jobs = %q, want %q", jobs, want)
	}
	// Neither may also start by itself on a push, which would not wait.
	for _, file := range []string{"e2e-seeded-image.yml", "e2e-regression.yml"} {
		if strings.Contains(read(file), "\n  push:") {
			t.Errorf("%s must not run on push", file)
		}
	}
	if !strings.Contains(read("e2e-seeded-image.yml"), "\n    if: github.ref == 'refs/heads/main'\n") {
		t.Error("the publish job must be limited to main")
	}

	_, names, steps := workflowSteps(t, "e2e-regression.yml", runJob)
	const verifyStep = "Require a start from the published image"
	live := slices.IndexFunc(names, func(n string) bool { return strings.HasPrefix(n, liveStep) })
	if live < 0 || slices.Index(names, verifyStep) <= live {
		t.Fatalf("step %q must follow the live suite in %q", verifyStep, names)
	}
	// A failed suite still records which pinned images it booted.
	if got := stepFields(steps[verifyStep])["if"]; got != "(success() || failure()) && (inputs.require_seeded_image == true || matrix.shard != '')" {
		t.Errorf("verify step if = %q", got)
	}
	if got := stepFields(steps[prepareStep])["env.JENKTUI_SEEDED_REQUIRE"]; got != "${{ inputs.require_seeded_image == true || matrix.shard != '' }}" {
		t.Errorf("JENKTUI_SEEDED_REQUIRE = %q", got)
	}
}

// Only the dedicated publish workflow on main gets packages: write, checks out
// github.sha (never an arbitrary ref input), verifies the image with smoke, and
// pushes only when smoke succeeds.
func TestPublishSeededImageWorkflow(t *testing.T) {
	t.Parallel()
	text, names, steps := workflowSteps(t, "e2e-seeded-image.yml")
	for _, want := range []string{
		"packages: write",
		"ref: ${{ github.sha }}",
		"JENKTUI_SEEDED_REGISTRY: ghcr.io/${{ github.repository_owner }}/jenktui-smoke-seeded",
		"docker login ghcr.io",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("e2e-seeded-image.yml lacks %q", want)
		}
	}
	for _, forbidden := range []string{"pull_request", "inputs.ref"} {
		if strings.Contains(text, forbidden) {
			t.Errorf("e2e-seeded-image.yml must not contain %q", forbidden)
		}
	}
	ordered := []string{
		"Log in to GitHub Container Registry",
		"Check seeded image in registry",
		"Build disposable Jenkins images",
		"Verify seeded image with smoke suite",
		"Push seeded Jenkins image",
	}
	at := -1
	for _, name := range ordered {
		next := slices.Index(names, name)
		if next <= at {
			t.Fatalf("step %q missing or out of order in %q", name, names)
		}
		at = next
	}
	if got := stepFields(steps["Build disposable Jenkins images"])["env.JENKTUI_SEEDED_PULL"]; got != `"false"` {
		t.Errorf("JENKTUI_SEEDED_PULL = %q, want \"false\"", got)
	}
	if got := stepFields(steps["Push seeded Jenkins image"])["if"]; !strings.Contains(got, "steps.live.outcome == 'success'") {
		t.Errorf("push step must require smoke verification success, got if=%q", got)
	}
}

// A bare off, yes, null or number in a choice list is not read as text, and
// GitHub then rejects a dispatch that sends that word.
func TestWorkflowChoiceValuesAreText(t *testing.T) {
	notText := regexp.MustCompile(`^(?i:y|n|yes|no|true|false|on|off|null|~|[-+]?\.?[0-9].*|[-+]?\.(inf|nan))?$`)
	files, err := filepath.Glob("../../.github/workflows/*.y*ml")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(string(data), "\n")
		indent := func(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }
		for i, line := range lines {
			if strings.TrimSpace(line) != "type: choice" {
				continue
			}
			// The input's own keys: every nearby line at this depth or deeper.
			first, last := i, i
			for first > 0 && indent(lines[first-1]) >= indent(line) {
				first--
			}
			for last+1 < len(lines) && (indent(lines[last+1]) >= indent(line) || strings.TrimSpace(lines[last+1]) == "") {
				last++
			}
			for _, key := range lines[first : last+1] {
				key = strings.TrimSpace(key)
				value, ok := strings.CutPrefix(key, "- ")
				if !ok {
					value, ok = strings.CutPrefix(key, "default: ")
				}
				if ok {
					found++
					if notText.MatchString(value) {
						t.Errorf("%s: quote the choice value %q", filepath.Base(file), value)
					}
				} else if strings.HasPrefix(key, "options:") && key != "options:" {
					t.Errorf("%s: list choice options one per line, got %q", filepath.Base(file), key)
				}
			}
		}
	}
	if found == 0 {
		t.Fatal("found no choice values to check")
	}
}
