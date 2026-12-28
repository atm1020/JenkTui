package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRequireTrustApproval(t *testing.T) {
	ref := makeTestRef()
	err := RequireTrustApproval(false, ref)
	var trustErr *TrustRequiredError
	if !errors.As(err, &trustErr) {
		t.Fatalf("expected TrustRequiredError, got %v", err)
	}
	if !strings.Contains(err.Error(), "--trust-pr-code") {
		t.Fatalf("expected actionable flag in error, got %v", err)
	}
	if err := RequireTrustApproval(true, ref); err != nil {
		t.Fatalf("unexpected error when trusted: %v", err)
	}
}

func TestCheckIdentity(t *testing.T) {
	ref := makeTestRef()
	digest := strings.Repeat("a", 64)
	var m ReproManifest
	m.Revision.GitCommit = ref.Revision
	m.Environment.Image = "docker-jenkins-lts:latest"
	m.Environment.JenkinsVersion = "2.492.1"
	m.Environment.FixtureVersion = "smoke sha256:" + digest
	m.Terminal.Cols = 160
	m.Terminal.Rows = 45
	m.Terminal.Term = "xterm-256color"
	m.Terminal.ColorTerm = "truecolor"

	exactLocal := LocalIdentity{
		Revision:      ref.Revision,
		Image:         "docker-jenkins-lts:latest",
		JenkinsVer:    "2.492.1",
		FixtureDigest: digest,
		Cols:          160,
		Rows:          45,
		Term:          "xterm-256color",
		ColorTerm:     "truecolor",
	}
	rep := CheckIdentity(m, ref, exactLocal)
	if rep.Exact {
		t.Fatalf("expected Exact=false when v1 plugin digests are unverified, got %+v", rep)
	}
	if len(rep.Mismatches) != 1 || rep.Mismatches[0].Field != "plugins" || rep.Mismatches[0].Severity != "unverified" {
		t.Fatalf("expected single unverified plugins entry, got %+v", rep.Mismatches)
	}
	if len(rep.Notes) == 0 {
		t.Fatal("expected note about unrecorded plugin digests")
	}

	// Empty local identity must not claim exact reproduction.
	emptyRep := CheckIdentity(m, ref, LocalIdentity{})
	if emptyRep.Exact {
		t.Fatalf("expected Exact=false for unverified local identity, got %+v", emptyRep)
	}
	emptyFields := make(map[string]string)
	for _, mm := range emptyRep.Mismatches {
		emptyFields[mm.Field] = mm.Severity
	}
	for _, want := range []string{"revision", "image", "jenkins_version", "plugins", "fixture", "terminal.cols", "terminal.rows", "terminal.term", "terminal.colorterm"} {
		if emptyFields[want] != "unverified" {
			t.Fatalf("expected %q severity=unverified, got %q (%+v)", want, emptyFields[want], emptyRep.Mismatches)
		}
	}

	// Missing manifest fields must be marked unrecorded and non-exact.
	var unrecM ReproManifest
	unrecRep := CheckIdentity(unrecM, ref, LocalIdentity{})
	if unrecRep.Exact {
		t.Fatalf("expected Exact=false for unrecorded manifest fields, got %+v", unrecRep)
	}
	unrecFields := make(map[string]string)
	for _, mm := range unrecRep.Mismatches {
		unrecFields[mm.Field] = mm.Severity
	}
	for _, want := range []string{"revision", "image", "jenkins_version", "fixture"} {
		if unrecFields[want] != "unrecorded" {
			t.Fatalf("expected %q severity=unrecorded, got %q (%+v)", want, unrecFields[want], unrecRep.Mismatches)
		}
	}

	diffLocal := exactLocal
	diffLocal.Image = "docker-jenkins-lts:old"
	diffLocal.FixtureDigest = strings.Repeat("b", 64)
	diffLocal.Cols = 120
	rep = CheckIdentity(m, ref, diffLocal)
	if rep.Exact {
		t.Fatal("expected Exact=false on mismatches")
	}
	fields := make(map[string]bool)
	for _, mm := range rep.Mismatches {
		fields[mm.Field] = true
	}
	for _, want := range []string{"image", "fixture", "terminal.cols", "plugins"} {
		if !fields[want] {
			t.Fatalf("missing mismatch field %q in %+v", want, rep.Mismatches)
		}
	}

	// Abbreviated (>=7-char) manifest revision matches full local and requested SHA.
	shortM := m
	shortM.Revision.GitCommit = ref.Revision[:7]
	shortRep := CheckIdentity(shortM, ref, exactLocal)
	if len(shortRep.Mismatches) != 1 || shortRep.Mismatches[0].Field != "plugins" {
		t.Fatalf("expected 7-char manifest revision to match, got %+v", shortRep.Mismatches)
	}

	// Too-short (<7-char) manifest revision must be flagged as a mismatch.
	tooShortM := m
	tooShortM.Revision.GitCommit = ref.Revision[:6]
	tooShortRep := CheckIdentity(tooShortM, ref, exactLocal)
	tooShortFields := make(map[string]string)
	for _, mm := range tooShortRep.Mismatches {
		tooShortFields[mm.Field] = mm.Severity
	}
	if tooShortFields["revision"] != "mismatch" {
		t.Fatalf("expected 6-char manifest revision to mismatch, got %+v", tooShortRep.Mismatches)
	}
}

func TestIsolatedWorkspacePreservesUserRepoAndCleansUp(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v failed: %v (%s)", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "file.txt")
	runGit("commit", "-m", "initial")
	sha := runGit("rev-parse", "HEAD")

	// Dirty the user's working tree and create a feature branch.
	runGit("checkout", "-b", "user-branch")
	if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	evid := filepath.Join(t.TempDir(), "evidence")
	stateParent := t.TempDir()
	ws, err := CreateIsolatedWorkspace(context.Background(), repo, evid, stateParent, sha, true)
	if err != nil {
		t.Fatalf("CreateIsolatedWorkspace failed: %v", err)
	}

	// Verify detached checkout has clean committed content, not dirty user edits.
	got, err := os.ReadFile(filepath.Join(ws.CheckoutDir, "file.txt"))
	if err != nil || string(got) != "v1\n" {
		t.Fatalf("isolated checkout content = %q, err = %v; want v1", got, err)
	}
	// Verify user branch and dirty working tree are untouched.
	if b := runGit("branch", "--show-current"); b != "user-branch" {
		t.Fatalf("user branch changed to %q", b)
	}
	dirty, _ := os.ReadFile(filepath.Join(repo, "file.txt"))
	if string(dirty) != "dirty\n" {
		t.Fatalf("user working tree modified: %q", dirty)
	}

	// Verify DisposableEnv isolates HOME/XDG/JT_STATE_ROOT and allowlists only safe vars.
	env := ws.DisposableEnv([]string{
		"HOME=/real/home",
		"PATH=/usr/bin",
		"CGO_ENABLED=1",
		"GOCACHE=/cache/go",
		"GOMODCACHE=/cache/gomod",
		"GOPATH=/go",
		"GOTOOLCHAIN=local",
		"GOPROXY=https://proxy.golang.org,direct",
		"TERM=xterm-256color",
		"LANG=C.UTF-8",
		"GH_TOKEN=secret-gh",
		"GITHUB_TOKEN=secret-github",
		"JENKINS_API_TOKEN=secret-jenkins",
		"DOCKER_CONFIG=/real/docker",
		"SSH_AUTH_SOCK=/tmp/ssh.sock",
		"AWS_SECRET_ACCESS_KEY=secret-aws",
		"UNRELATED_SECRET=drop-me",
	})
	envMap := make(map[string]string)
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		envMap[k] = v
	}
	if envMap["HOME"] == "/real/home" || !strings.HasPrefix(envMap["HOME"], ws.StateDir) {
		t.Fatalf("HOME not isolated: %q", envMap["HOME"])
	}
	for _, want := range []string{"PATH", "CGO_ENABLED", "GOCACHE", "GOMODCACHE", "GOPATH", "GOTOOLCHAIN", "GOPROXY", "TERM", "LANG"} {
		if envMap[want] == "" {
			t.Fatalf("expected allowlisted env var %q to be preserved: %v", want, envMap)
		}
	}
	for _, forbidden := range []string{"GH_TOKEN", "GITHUB_TOKEN", "JENKINS_API_TOKEN", "DOCKER_CONFIG", "SSH_AUTH_SOCK", "AWS_SECRET_ACCESS_KEY", "UNRELATED_SECRET"} {
		if _, ok := envMap[forbidden]; ok {
			t.Fatalf("secret/non-allowlisted env var %q leaked into DisposableEnv", forbidden)
		}
	}

	// Write evidence and verify Cleanup removes state/worktree while preserving evidence.
	if err := os.WriteFile(filepath.Join(ws.ReplayDir, "replay.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ws.Cleanup(context.Background()); err != nil {
		t.Fatalf("Cleanup failed: %v", err)
	}
	// Idempotent second cleanup.
	if err := ws.Cleanup(context.Background()); err != nil {
		t.Fatalf("second Cleanup failed: %v", err)
	}
	if _, err := os.Stat(ws.StateDir); !os.IsNotExist(err) {
		t.Fatalf("state dir still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ws.ReplayDir, "replay.json")); err != nil {
		t.Fatalf("evidence was not preserved: %v", err)
	}
}

func TestSweepStaleStateRemovesOldOwnedDirsOnly(t *testing.T) {
	parent := t.TempDir()
	stale := filepath.Join(parent, "ci-repro-state-stale")
	foreign := filepath.Join(parent, "ci-repro-state-foreign")
	fresh := filepath.Join(parent, "ci-repro-state-fresh")
	other := filepath.Join(parent, "unrelated-dir")
	for _, dir := range []string{stale, foreign, fresh, other} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, owned := range []string{stale, fresh} {
		if err := os.WriteFile(filepath.Join(owned, reproStateMarker), []byte("jt-repro\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	oldTime := time.Now().Add(-48 * time.Hour)
	for _, old := range []string{stale, foreign, other} {
		if err := os.Chtimes(old, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
	}

	sweepStaleState(context.Background(), "", parent, false)

	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("expected stale jt-owned state dir to be removed, err=%v", err)
	}
	for _, keep := range []string{foreign, fresh, other} {
		if _, err := os.Stat(keep); err != nil {
			t.Fatalf("expected %s to be kept: %v", keep, err)
		}
	}
}

func TestCreateIsolatedWorkspaceRefusesNonEmptyOutputDir(t *testing.T) {
	evid := filepath.Join(t.TempDir(), "evidence")
	if err := os.MkdirAll(evid, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evid, "stale.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := CreateIsolatedWorkspace(context.Background(), "", evid, t.TempDir(), "", false)
	if err == nil || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("expected non-empty output dir error, got %v", err)
	}
}

func TestPrepareEvidenceDirOnlyClearsKnownArtifacts(t *testing.T) {
	evid := filepath.Join(t.TempDir(), "evidence")
	if err := os.MkdirAll(filepath.Join(evid, "ci-bundle"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(evid, "replay-evidence"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{reproInProgressMarker, "repro-report.json", "user-notes.txt"} {
		if err := os.WriteFile(filepath.Join(evid, f), []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Presence of an unrelated user file must refuse without deleting anything.
	err := prepareEvidenceDir(evid)
	if err == nil || !strings.Contains(err.Error(), "user-notes.txt") {
		t.Fatalf("expected refusal mentioning user-notes.txt, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(evid, "user-notes.txt")); statErr != nil {
		t.Fatalf("user file must not be deleted on refusal: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(evid, "repro-report.json")); statErr != nil {
		t.Fatalf("existing artifact must not be deleted on refusal: %v", statErr)
	}

	// Once the user file is removed, known jt artifacts are cleared and reused.
	if err := os.Remove(filepath.Join(evid, "user-notes.txt")); err != nil {
		t.Fatal(err)
	}
	if err := prepareEvidenceDir(evid); err != nil {
		t.Fatalf("expected retry with only known artifacts to succeed: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(evid, "repro-report.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected stale repro-report.json to be removed, err=%v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(evid, reproInProgressMarker)); statErr != nil {
		t.Fatalf("expected fresh %s marker: %v", reproInProgressMarker, statErr)
	}
}

func TestOwnedTmuxDirAndKillServers(t *testing.T) {
	stateDir, err := os.MkdirTemp("/tmp", "jt-tx-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })

	ws := &IsolatedWorkspace{StateDir: stateDir}
	env := ws.DisposableEnv([]string{"PATH=" + os.Getenv("PATH")})
	wantTmuxDir := filepath.Join(stateDir, "tmux")
	gotTmuxDir := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "TMUX_TMPDIR="); ok {
			gotTmuxDir = v
		}
	}
	if gotTmuxDir != wantTmuxDir {
		t.Fatalf("TMUX_TMPDIR = %q, want %q", gotTmuxDir, wantTmuxDir)
	}
	if _, err := os.Stat(wantTmuxDir); err != nil {
		t.Fatalf("expected TMUX_TMPDIR %s to exist: %v", wantTmuxDir, err)
	}

	sockDir := filepath.Join(wantTmuxDir, "tmux-1000")
	if err := os.MkdirAll(sockDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ownedSock := filepath.Join(sockDir, "jtv-owned1")
	otherSock := filepath.Join(sockDir, "other-server")
	for _, p := range []string{ownedSock, otherSock} {
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	fakeBin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "tmux.log")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"" + logFile + "\"\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))

	killOwnedTmuxServers(context.Background(), stateDir)

	logged, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("expected fake tmux log: %v", err)
	}
	wantLine := "-S " + ownedSock + " kill-server"
	if !strings.Contains(string(logged), wantLine) {
		t.Fatalf("tmux log = %q, want %q", string(logged), wantLine)
	}
	if strings.Contains(string(logged), otherSock) {
		t.Fatalf("tmux kill-server must not target non-jtv socket %s, got %q", otherSock, string(logged))
	}
}
