package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFormatSummaryReport(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "summary.json")
	raw := `{
  "run_id": "e2e-12270400-abcd1234",
  "duration_ms": 42000,
  "build_ms": 1500,
  "env_setup_ms": 18000,
  "passed": false,
  "error": "scenario s-fail: failed: boom",
  "environment": {
    "instance_id": "e2e-12270400-abcd1234",
    "container_name": "jenktui-smoke-e2e-12270400-abcd1234",
    "volume_name": "jenktui-smoke-e2e-12270400-abcd1234-home",
    "image": "docker-jenkins-lts:latest",
    "jenkins_url": "http://127.0.0.1:41234",
    "jenkins_version": "2.541.2",
    "fixture_version": "abc123",
    "seed_profile": "smoke"
  },
  "counts": {
    "selected": 3,
    "executed": 2,
    "missing": 1,
    "passed": 1,
    "skipped": 0,
    "failed": 1
  },
  "missing_ids": ["s-trailing"],
  "scenarios": [
    {"id": "s-ok", "suite": "smoke", "passed": true, "duration_ms": 2000},
    {"id": "s-fail", "suite": "full", "passed": false, "duration_ms": 3000, "error": "boom"}
  ]
}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := formatSummaryReport(path, &out); err != nil {
		t.Fatalf("formatSummaryReport: %v", err)
	}
	got := out.String()
	for _, want := range []string{
		"Run ID: `e2e-12270400-abcd1234`",
		"Verdict: failed",
		"selected=3, executed=2, missing=1, passed=1, skipped=0, failed=1, expected-failure=0, unexpected-pass=0",
		"Missing scenarios: `s-trailing`",
		"total=42000ms, build=1500ms, env-setup=18000ms",
		"jenkins=2.541.2, seed=smoke, fixture=abc123, image=docker-jenkins-lts:latest",
		"`s-fail` (full): failed (3000ms)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Jenkins startup") || strings.Contains(got, "cold-seeded") {
		t.Errorf("summary without startup fields claims a mode:\n%s", got)
	}

	for _, tc := range []struct{ fields, want string }{
		{
			`"startup_mode": "pre-seeded", "fixture_image_hash": "cca2cac5e9bff739",`,
			"- Jenkins startup: mode=pre-seeded, fixture image hash=`cca2cac5e9bff739`\n",
		},
		{
			`"startup_mode": "cold-seeded", "fallback_reason": "no image:\n\tpull failed",`,
			"- Jenkins startup: mode=cold-seeded, fallback reason: no image: pull failed\n",
		},
	} {
		with := strings.Replace(raw, `"environment": {`, `"environment": {`+tc.fields, 1)
		if err := os.WriteFile(path, []byte(with), 0o600); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := formatSummaryReport(path, &out); err != nil {
			t.Fatalf("formatSummaryReport: %v", err)
		}
		if !strings.Contains(out.String(), tc.want) {
			t.Errorf("summary missing %q:\n%s", tc.want, out.String())
		}
	}
}

func TestVerifyRefScript(t *testing.T) {
	script, err := filepath.Abs("verify-ref.sh")
	if err != nil {
		t.Fatal(err)
	}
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
	git("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "f.txt")
	git("commit", "-m", "c1")
	c1 := git("rev-parse", "HEAD")
	git("tag", "v1.0.0")

	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("commit", "-am", "c2")
	c2 := git("rev-parse", "HEAD")

	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "bash", append([]string{script}, args...)...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	if out, err := run(); err == nil {
		t.Fatalf("expected empty args to fail, got out=%s", out)
	}
	if out, err := run("", ""); err == nil {
		t.Fatalf("expected empty ref and SHA to fail, got out=%s", out)
	}
	if out, err := run("main\ninjected=1"); err == nil {
		t.Fatalf("expected newline in ref to fail, got out=%s", out)
	}
	if out, err := run("main", c2); err != nil || !strings.Contains(out, "verified_sha="+c2) {
		t.Fatalf("expected main@c2 to pass, got err=%v out=%s", err, out)
	}
	if out, err := run("v1.0.0"); err == nil {
		t.Fatalf("expected v1.0.0 while HEAD is main to fail, got out=%s", out)
	}
	if out, err := run("--bad-ref"); err == nil {
		t.Fatalf("expected flag-like ref to fail, got out=%s", out)
	}
	git("checkout", "--detach", "v1.0.0")
	if out, err := run("v1.0.0", c1); err != nil || !strings.Contains(out, "verified_ref=v1.0.0") {
		t.Fatalf("expected detached v1.0.0@c1 to pass, got err=%v out=%s", err, out)
	}
	if out, err := run("v1.0.0", c2); err == nil {
		t.Fatalf("expected mismatched SHA to fail, got out=%s", out)
	}
}
