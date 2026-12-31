package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type fakeEnvBackend struct {
	startCalls     int
	verifyCalls    int
	downCalls      int
	downIDs        []string
	downCtxExpired []bool
	lastStartOpts  EnvStartOptions

	startFn  func(ctx context.Context, opts EnvStartOptions) (EnvInfo, error)
	verifyFn func(ctx context.Context, opts EnvStartOptions) error
	downFn   func(ctx context.Context, instanceID string, repoRoot string, stdout, stderr io.Writer) error
}

func (f *fakeEnvBackend) Start(ctx context.Context, opts EnvStartOptions) (EnvInfo, error) {
	f.startCalls++
	f.lastStartOpts = opts
	if f.startFn != nil {
		return f.startFn(ctx, opts)
	}
	return EnvInfo{
		InstanceID:     opts.InstanceID,
		ContainerName:  "jenktui-smoke-" + opts.InstanceID,
		VolumeName:     "jenktui-smoke-" + opts.InstanceID + "-home",
		JenkinsURL:     fmt.Sprintf("http://127.0.0.1:%d", opts.Port),
		JenkinsVersion: "2.541.2",
		User:           "admin",
		Token:          "super-secret-token",
		SeedProfile:    opts.SeedProfile,
	}, nil
}

func (f *fakeEnvBackend) Verify(ctx context.Context, opts EnvStartOptions) error {
	f.verifyCalls++
	if f.verifyFn != nil {
		return f.verifyFn(ctx, opts)
	}
	return nil
}

func (f *fakeEnvBackend) Down(ctx context.Context, instanceID string, repoRoot string, stdout, stderr io.Writer) error {
	f.downCalls++
	f.downIDs = append(f.downIDs, instanceID)
	f.downCtxExpired = append(f.downCtxExpired, ctx.Err() != nil)
	if f.downFn != nil {
		return f.downFn(ctx, instanceID, repoRoot, stdout, stderr)
	}
	return nil
}

func testRegistry(t *testing.T, scenarios ...Scenario) *Registry {
	t.Helper()
	reg := NewRegistry()
	for _, sc := range scenarios {
		if err := reg.Register(sc); err != nil {
			t.Fatalf("Register(%s) failed: %v", sc.ID, err)
		}
	}
	return reg
}

func noopRun(_ context.Context, _ *ScenarioContext) error { return nil }

func TestRegistrySelectionAndValidation(t *testing.T) {
	t.Parallel()

	reg := testRegistry(t,
		Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Description: "first", Run: noopRun},
		Scenario{ID: "beta", Suite: "smoke", SeedProfile: SeedProfileSmoke, Description: "second", Run: noopRun},
		Scenario{ID: "gamma", Suite: "full", SeedProfile: SeedProfile("full"), Description: "other suite", Run: noopRun},
	)

	t.Run("default selects smoke suite in registration order", func(t *testing.T) {
		t.Parallel()
		got, err := reg.Select(Selection{})
		if err != nil {
			t.Fatalf("Select default failed: %v", err)
		}
		if len(got) != 2 || got[0].ID != "alpha" || got[1].ID != "beta" {
			t.Fatalf("unexpected default selection: %+v", got)
		}
	})

	t.Run("explicit scenario IDs preserve order in both directions", func(t *testing.T) {
		t.Parallel()
		ab, err := reg.Select(Selection{ScenarioIDs: []string{"alpha,beta"}})
		if err != nil {
			t.Fatalf("Select alpha,beta failed: %v", err)
		}
		ba, err := reg.Select(Selection{ScenarioIDs: []string{"beta", "alpha"}})
		if err != nil {
			t.Fatalf("Select beta,alpha failed: %v", err)
		}
		if ab[0].ID != "alpha" || ab[1].ID != "beta" {
			t.Fatalf("expected [alpha beta], got [%s %s]", ab[0].ID, ab[1].ID)
		}
		if ba[0].ID != "beta" || ba[1].ID != "alpha" {
			t.Fatalf("expected [beta alpha], got [%s %s]", ba[0].ID, ba[1].ID)
		}
	})

	t.Run("rejects unknown scenario ID", func(t *testing.T) {
		t.Parallel()
		if _, err := reg.Select(Selection{ScenarioIDs: []string{"does-not-exist"}}); !errors.Is(err, ErrUnknownScenario) {
			t.Fatalf("got %v, want ErrUnknownScenario", err)
		}
	})

	t.Run("rejects unknown suite", func(t *testing.T) {
		t.Parallel()
		if _, err := reg.Select(Selection{Suite: "nonexistent"}); !errors.Is(err, ErrUnknownSuite) {
			t.Fatalf("got %v, want ErrUnknownSuite", err)
		}
	})

	t.Run("rejects duplicate scenario ID", func(t *testing.T) {
		t.Parallel()
		if _, err := reg.Select(Selection{ScenarioIDs: []string{"alpha", "alpha"}}); !errors.Is(err, ErrDuplicateScenario) {
			t.Fatalf("got %v, want ErrDuplicateScenario", err)
		}
	})

	t.Run("rejects suite mismatch", func(t *testing.T) {
		t.Parallel()
		if _, err := reg.Select(Selection{Suite: "smoke", ScenarioIDs: []string{"gamma"}}); !errors.Is(err, ErrSuiteMismatch) {
			t.Fatalf("got %v, want ErrSuiteMismatch", err)
		}
	})

	t.Run("rejects incompatible seed profiles in one run", func(t *testing.T) {
		t.Parallel()
		if _, err := reg.Select(Selection{ScenarioIDs: []string{"alpha", "gamma"}}); !errors.Is(err, ErrIncompatibleProfiles) {
			t.Fatalf("got %v, want ErrIncompatibleProfiles", err)
		}
	})

	t.Run("rejects empty registry", func(t *testing.T) {
		t.Parallel()
		empty := NewRegistry()
		if _, err := empty.Select(Selection{}); !errors.Is(err, ErrEmptySelection) {
			t.Fatalf("got %v, want ErrEmptySelection", err)
		}
	})

	t.Run("rejects explicitly empty scenario lists and blank suite", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			sel  Selection
		}{
			{name: "comma only", sel: Selection{ScenarioIDs: []string{","}}},
			{name: "empty string", sel: Selection{ScenarioIDs: []string{""}}},
			{name: "whitespace only", sel: Selection{ScenarioIDs: []string{"   "}}},
			{name: "empty middle part", sel: Selection{ScenarioIDs: []string{"alpha,,beta"}}},
			{name: "trailing comma", sel: Selection{ScenarioIDs: []string{"alpha,"}}},
			{name: "blank suite", sel: Selection{Suite: "   "}},
			{name: "explicit empty suite", sel: Selection{Suite: "", SuiteSet: true}},
		}
		for _, tc := range cases {
			if got, err := reg.Select(tc.sel); !errors.Is(err, ErrEmptySelection) {
				t.Errorf("%s: Select(%+v) = (%v, %v), want ErrEmptySelection", tc.name, tc.sel, got, err)
			}
		}
	})
}

func TestFullSuiteIncludesSmokeOnceAndAllowsFullOnlyScenarios(t *testing.T) {
	reg := testRegistry(t,
		Scenario{ID: "smoke-one", Suite: DefaultSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
		Scenario{ID: "full-only", Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
		Scenario{ID: "smoke-two", Suite: DefaultSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
	)
	for _, tc := range []struct {
		sel  Selection
		want []string
	}{
		{Selection{}, []string{"smoke-one", "smoke-two"}},
		{Selection{Suite: FullSuiteName}, []string{"smoke-one", "full-only", "smoke-two"}},
		{Selection{Suite: FullSuiteName, ScenarioIDs: []string{"full-only,smoke-one"}}, []string{"full-only", "smoke-one"}},
	} {
		chosen, err := reg.Select(tc.sel)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, sc := range chosen {
			ids = append(ids, sc.ID)
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("Select(%+v) = %v, want %v", tc.sel, ids, tc.want)
		}
	}
}

func TestSuiteLifecycleBuildsOnceStartsOnceAndCleansUp(t *testing.T) {
	t.Parallel()

	var order []string
	reg := testRegistry(t,
		Scenario{
			ID: "first", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(_ context.Context, sc *ScenarioContext) error {
				order = append(order, sc.Scenario.ID)
				return nil
			},
		},
		Scenario{
			ID: "second", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(_ context.Context, sc *ScenarioContext) error {
				order = append(order, sc.Scenario.ID)
				return nil
			},
		},
	)

	root := t.TempDir()
	stateRoot := filepath.Join(root, "state")
	evidRoot := filepath.Join(root, "evidence")

	// Create sibling directories belonging to another run to prove cleanup isolation.
	siblingState := filepath.Join(stateRoot, "other-run")
	siblingEvid := filepath.Join(evidRoot, "other-run")
	for _, dir := range []string{siblingState, siblingEvid} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	buildCalls := 0
	env := &fakeEnvBackend{}
	runner := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:     root,
		StateRoot:    stateRoot,
		EvidenceRoot: evidRoot,
		RunID:        "e2e-happy",
		Selection:    Selection{ScenarioIDs: []string{"second", "first"}},
		Builder: func(_ context.Context, _, out string) (string, error) {
			buildCalls++
			if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
				return "", err
			}
			if err := os.WriteFile(out, []byte("#!/bin/sh\n"), 0o700); err != nil {
				return "", err
			}
			return out, nil
		},
		Env: env,
	})

	report, err := runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !report.Passed {
		t.Fatalf("expected report.Passed=true, got %+v", report)
	}
	if buildCalls != 1 {
		t.Fatalf("expected binary built once, got %d", buildCalls)
	}
	if env.startCalls != 1 || env.downCalls != 1 {
		t.Fatalf("expected env start=1 down=1, got start=%d down=%d", env.startCalls, env.downCalls)
	}
	if !slices.Equal(order, []string{"second", "first"}) {
		t.Fatalf("expected execution order [second first], got %v", order)
	}

	// Suite state directory must be removed, sibling run must be untouched.
	if _, err := os.Stat(filepath.Join(stateRoot, "e2e-happy")); !os.IsNotExist(err) {
		t.Fatalf("suite state dir still exists after cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(siblingState, "keep.txt")); err != nil {
		t.Fatalf("sibling state dir was affected: %v", err)
	}
	if _, err := os.Stat(filepath.Join(siblingEvid, "keep.txt")); err != nil {
		t.Fatalf("sibling evidence dir was affected: %v", err)
	}

	// Summary must exist and must NEVER contain the Jenkins token.
	summaryBytes, err := os.ReadFile(filepath.Join(report.EvidenceDir, "summary.json"))
	if err != nil {
		t.Fatalf("reading summary.json: %v", err)
	}
	if strings.Contains(string(summaryBytes), "super-secret-token") {
		t.Fatalf("summary.json leaked Jenkins token: %s", string(summaryBytes))
	}
	var parsed SuiteReport
	if err := json.Unmarshal(summaryBytes, &parsed); err != nil {
		t.Fatalf("parsing summary.json: %v", err)
	}
	if len(parsed.Scenarios) != 2 || !parsed.Passed {
		t.Fatalf("unexpected parsed summary: %+v", parsed)
	}
}

func TestSuiteRejectsUnknownIDAndEmptyRunBeforeBuildOrDocker(t *testing.T) {
	t.Parallel()

	buildCalls := 0
	env := &fakeEnvBackend{}
	builder := func(_ context.Context, _, out string) (string, error) {
		buildCalls++
		return out, nil
	}

	reg := testRegistry(t, Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Run: noopRun})
	_, err := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:     t.TempDir(),
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
		Selection:    Selection{ScenarioIDs: []string{"unknown"}},
		Builder:      builder,
		Env:          env,
	}).Run(context.Background())
	if !errors.Is(err, ErrUnknownScenario) {
		t.Fatalf("expected ErrUnknownScenario, got %v", err)
	}

	_, err = NewSuiteRunner(NewRegistry(), SuiteConfig{
		RepoRoot:     t.TempDir(),
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
		Builder:      builder,
		Env:          env,
	}).Run(context.Background())
	if !errors.Is(err, ErrEmptySelection) {
		t.Fatalf("expected ErrEmptySelection, got %v", err)
	}

	if buildCalls != 0 || env.startCalls != 0 || env.downCalls != 0 {
		t.Fatalf("selection failures must not build or touch env: build=%d start=%d down=%d",
			buildCalls, env.startCalls, env.downCalls)
	}
}

func TestSuiteCleansUpOnStartupFailureAssertionFailureAndCancellation(t *testing.T) {
	t.Parallel()

	t.Run("startup failure tears down owned environment and state", func(t *testing.T) {
		t.Parallel()
		reg := testRegistry(t, Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Run: noopRun})
		stateRoot := t.TempDir()
		evidRoot := t.TempDir()
		env := &fakeEnvBackend{
			startFn: func(_ context.Context, _ EnvStartOptions) (EnvInfo, error) {
				return EnvInfo{}, errors.New("jenkins failed to boot")
			},
		}
		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			RunID:        "e2e-startfail",
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          env,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "jenkins failed to boot") {
			t.Fatalf("expected startup error, got %v", err)
		}
		if report.Passed || len(report.Scenarios) != 0 {
			t.Fatalf("expected no scenarios executed on startup failure: %+v", report)
		}
		if env.downCalls != 1 || env.downIDs[0] != "e2e-startfail" {
			t.Fatalf("expected env.Down called once for e2e-startfail, got calls=%d ids=%v", env.downCalls, env.downIDs)
		}
		if _, statErr := os.Stat(filepath.Join(stateRoot, "e2e-startfail")); !os.IsNotExist(statErr) {
			t.Fatalf("state dir should be removed after startup failure: %v", statErr)
		}
	})

	t.Run("assertion failure tears down owned environment and preserves summary", func(t *testing.T) {
		t.Parallel()
		reg := testRegistry(t, Scenario{
			ID: "failing", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(_ context.Context, _ *ScenarioContext) error {
				return errors.New("expected Jenkins 2.541.2 on home screen")
			},
		})
		stateRoot := t.TempDir()
		evidRoot := t.TempDir()
		env := &fakeEnvBackend{}
		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			RunID:        "e2e-assertfail",
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          env,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "expected Jenkins 2.541.2") {
			t.Fatalf("expected assertion failure, got %v", err)
		}
		if report.Passed || len(report.Scenarios) != 1 || report.Scenarios[0].Passed {
			t.Fatalf("unexpected failure report: %+v", report)
		}
		if env.downCalls != 1 {
			t.Fatalf("expected env.Down once after assertion failure, got %d", env.downCalls)
		}
		if _, statErr := os.Stat(filepath.Join(stateRoot, "e2e-assertfail")); !os.IsNotExist(statErr) {
			t.Fatalf("state dir should be removed after assertion failure: %v", statErr)
		}
	})

	t.Run("cancellation stops remaining scenarios and tears down with active context", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(context.Background())
		secondRan := false
		reg := testRegistry(t,
			Scenario{
				ID: "first", Suite: "smoke", SeedProfile: SeedProfileSmoke,
				Run: func(_ context.Context, _ *ScenarioContext) error {
					cancel()
					return context.Canceled
				},
			},
			Scenario{
				ID: "second", Suite: "smoke", SeedProfile: SeedProfileSmoke,
				Run: func(_ context.Context, _ *ScenarioContext) error {
					secondRan = true
					return nil
				},
			},
		)
		stateRoot := t.TempDir()
		evidRoot := t.TempDir()
		env := &fakeEnvBackend{}
		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    stateRoot,
			EvidenceRoot: evidRoot,
			RunID:        "e2e-cancel",
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          env,
		}).Run(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if !report.Canceled {
			t.Fatalf("expected report.Canceled=true")
		}
		if secondRan {
			t.Fatal("second scenario must not run after cancellation")
		}
		if env.downCalls != 1 {
			t.Fatalf("expected env.Down once after cancellation, got %d", env.downCalls)
		}
		if env.downCtxExpired[0] {
			t.Fatal("env.Down must receive a non-cancelled teardown context")
		}
		if _, statErr := os.Stat(filepath.Join(stateRoot, "e2e-cancel")); !os.IsNotExist(statErr) {
			t.Fatalf("state dir should be removed after cancellation: %v", statErr)
		}
	})

	t.Run("build failure skips env start and cleans up state", func(t *testing.T) {
		t.Parallel()
		reg := testRegistry(t, Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Run: noopRun})
		stateRoot := t.TempDir()
		env := &fakeEnvBackend{}
		_, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     t.TempDir(),
			StateRoot:    stateRoot,
			EvidenceRoot: t.TempDir(),
			RunID:        "e2e-buildfail",
			Builder: func(_ context.Context, _, _ string) (string, error) {
				return "", errors.New("compile error")
			},
			Env: env,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "compile error") {
			t.Fatalf("expected build error, got %v", err)
		}
		if env.startCalls != 0 || env.downCalls != 0 {
			t.Fatalf("build failure must not call env: start=%d down=%d", env.startCalls, env.downCalls)
		}
		if _, statErr := os.Stat(filepath.Join(stateRoot, "e2e-buildfail")); !os.IsNotExist(statErr) {
			t.Fatalf("state dir should be removed after build failure: %v", statErr)
		}
	})
}

func TestRunCLIRejectsUnknownAndEmptyOffline(t *testing.T) {
	t.Parallel()

	reg := testRegistry(t, Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Description: "a", Run: noopRun})

	var out, errOut bytes.Buffer
	code := runCLI(context.Background(), []string{"-list"}, reg, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "alpha") {
		t.Fatalf("-list failed: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = runCLI(context.Background(), []string{"-scenario", "missing"}, reg, &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "unknown scenario") {
		t.Fatalf("expected exit 2 for unknown scenario, got code=%d err=%q", code, errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = runCLI(context.Background(), []string{}, NewRegistry(), &out, &errOut)
	if code != 2 || !strings.Contains(errOut.String(), "empty scenario selection") {
		t.Fatalf("expected exit 2 for empty registry, got code=%d err=%q", code, errOut.String())
	}

	// Explicitly empty CLI selections must exit 2 before building or starting Docker.
	emptyCases := [][]string{
		{"-scenario", ","},
		{"-scenario", ""},
		{"-scenario", "   "},
		{"-scenario", "alpha,,beta"},
		{"-suite", ""},
		{"-suite", "   "},
	}
	regTwo := testRegistry(t,
		Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Description: "a", Run: noopRun},
		Scenario{ID: "beta", Suite: "smoke", SeedProfile: SeedProfileSmoke, Description: "b", Run: noopRun},
	)
	for _, args := range emptyCases {
		buildCalls := 0
		env := &fakeEnvBackend{}
		out.Reset()
		errOut.Reset()
		code = runCLIWithDeps(context.Background(), args, regTwo, cliDeps{
			repoRoot: t.TempDir(),
			builder: func(_ context.Context, _, outPath string) (string, error) {
				buildCalls++
				return outPath, nil
			},
			env: env,
		}, &out, &errOut)
		if code != 2 || !strings.Contains(errOut.String(), "empty scenario selection") {
			t.Errorf("args=%v: got code=%d err=%q, want exit 2 with empty scenario selection", args, code, errOut.String())
		}
		if buildCalls != 0 || env.startCalls != 0 || env.downCalls != 0 {
			t.Errorf("args=%v: must not build or start env (build=%d start=%d down=%d)", args, buildCalls, env.startCalls, env.downCalls)
		}
	}

	// No flags at all still runs the default smoke suite.
	var ran []string
	regDefault := testRegistry(t,
		Scenario{
			ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(_ context.Context, sc *ScenarioContext) error {
				ran = append(ran, sc.Scenario.ID)
				return nil
			},
		},
		Scenario{
			ID: "beta", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(_ context.Context, sc *ScenarioContext) error {
				ran = append(ran, sc.Scenario.ID)
				return nil
			},
		},
	)
	buildCalls := 0
	env := &fakeEnvBackend{}
	out.Reset()
	errOut.Reset()
	code = runCLIWithDeps(context.Background(), []string{
		"-state-root", t.TempDir(),
		"-evidence-root", t.TempDir(),
	}, regDefault, cliDeps{
		repoRoot: t.TempDir(),
		builder: func(_ context.Context, _, outPath string) (string, error) {
			buildCalls++
			return outPath, nil
		},
		env: env,
	}, &out, &errOut)
	if code != 0 || buildCalls != 1 || env.startCalls != 1 || !slices.Equal(ran, []string{"alpha", "beta"}) {
		t.Fatalf("no-flags default run failed: code=%d build=%d start=%d ran=%v err=%q",
			code, buildCalls, env.startCalls, ran, errOut.String())
	}
}

func TestNewSuiteRunIDAndPortAllocator(t *testing.T) {
	t.Parallel()

	id, err := newSuiteRunID()
	if err != nil {
		t.Fatalf("newSuiteRunID failed: %v", err)
	}
	if !suiteRunIDPattern.MatchString(id) {
		t.Fatalf("run ID %q does not match smoke pattern %s", id, suiteRunIDPattern.String())
	}

	port, err := allocateLoopbackPort(context.Background())
	if err != nil {
		t.Fatalf("allocateLoopbackPort failed: %v", err)
	}
	if port < 1024 || protectedDevPorts[port] {
		t.Fatalf("allocated unsafe port %d", port)
	}
}

func TestGenerateDisposableAPIToken(t *testing.T) {
	t.Parallel()

	const wantToken = "11fedcba9876543210abcdef1234567890"
	var gotCrumb, gotCookie, gotName string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != "admin" || p != "admin" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/crumbIssuer/api/json":
			http.SetCookie(w, &http.Cookie{Name: "JSESSIONID", Value: "sess-123", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"crumbRequestField":"Jenkins-Crumb","crumb":"crumb-xyz"}`))
		case "/me/descriptorByName/jenkins.security.ApiTokenProperty/generateNewToken":
			gotCrumb = r.Header.Get("Jenkins-Crumb")
			if c, err := r.Cookie("JSESSIONID"); err == nil {
				gotCookie = c.Value
			}
			_ = r.ParseForm()
			gotName = r.FormValue("newTokenName")
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"status":"ok","data":{"tokenName":%q,"tokenValue":%q}}`, gotName, wantToken)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	got, err := generateDisposableAPIToken(context.Background(), srv.URL, "admin", "admin", "jenktui-e2e-test")
	if err != nil {
		t.Fatalf("generateDisposableAPIToken failed: %v", err)
	}
	if got != wantToken {
		t.Fatalf("token mismatch")
	}
	if gotCrumb != "crumb-xyz" || gotCookie != "sess-123" || gotName != "jenktui-e2e-test" {
		t.Fatalf("unexpected request forwarding: crumb=%q cookie=%q name=%q", gotCrumb, gotCookie, gotName)
	}
}

func TestSuiteReportCountsAndMissing(t *testing.T) {
	t.Parallel()

	reg := testRegistry(t,
		Scenario{ID: "s-pass", Suite: DefaultSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
		Scenario{ID: "s-skip", Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun, Exception: &ScenarioException{Issue: "ATM-67", Reason: "deferred"}},
		Scenario{ID: "s-fail", Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
		Scenario{ID: "s-after", Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
	)

	t.Run("fail-fast records missing trailing scenario", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		env := &fakeEnvBackend{}
		runner := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     tmp,
			StateRoot:    filepath.Join(tmp, "state"),
			EvidenceRoot: filepath.Join(tmp, "evid"),
			FailFast:     true,
			Selection:    Selection{Suite: FullSuiteName, SuiteSet: true},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          env,
			Executor: func(_ context.Context, req ScenarioExecRequest) ScenarioResult {
				if req.Scenario.ID == "s-fail" {
					return ScenarioResult{ID: req.Scenario.ID, Suite: req.Scenario.Suite, Error: "controlled failure"}
				}
				return ScenarioResult{ID: req.Scenario.ID, Suite: req.Scenario.Suite, Passed: true}
			},
		})
		report, err := runner.Run(context.Background())
		if err == nil || report.Passed {
			t.Fatalf("expected failure, got report=%+v err=%v", report, err)
		}
		want := SuiteCounts{Selected: 4, Executed: 2, Missing: 1, Passed: 1, Skipped: 1, Failed: 1}
		if report.Counts != want {
			t.Fatalf("counts = %+v, want %+v", report.Counts, want)
		}
		if !slices.Equal(report.MissingIDs, []string{"s-after"}) {
			t.Fatalf("missing_ids = %v, want [s-after]", report.MissingIDs)
		}
		if !slices.Equal(report.SelectedIDs, []string{"s-pass", "s-skip", "s-fail", "s-after"}) {
			t.Fatalf("selected_ids = %v", report.SelectedIDs)
		}
		if env.downCalls != 1 {
			t.Fatalf("expected teardown once, got %d", env.downCalls)
		}
	})

	t.Run("startup failure marks all selected missing", func(t *testing.T) {
		t.Parallel()
		tmp := t.TempDir()
		env := &fakeEnvBackend{
			startFn: func(context.Context, EnvStartOptions) (EnvInfo, error) {
				return EnvInfo{}, errors.New("boom")
			},
		}
		runner := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:     tmp,
			StateRoot:    filepath.Join(tmp, "state"),
			EvidenceRoot: filepath.Join(tmp, "evid"),
			Selection:    Selection{Suite: FullSuiteName, SuiteSet: true},
			Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:          env,
			Executor: func(_ context.Context, req ScenarioExecRequest) ScenarioResult {
				t.Fatal("executor must not run when startup fails")
				return ScenarioResult{}
			},
		})
		report, err := runner.Run(context.Background())
		if err == nil || report.Passed {
			t.Fatalf("expected startup failure, got err=%v", err)
		}
		want := SuiteCounts{Selected: 4, Missing: 4}
		if report.Counts != want {
			t.Fatalf("counts = %+v, want %+v", report.Counts, want)
		}
		if env.downCalls != 1 {
			t.Fatalf("expected teardown once, got %d", env.downCalls)
		}
	})
}

func TestSuiteControlledFailureRetainsEvidenceAndVerdict(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	stateRoot := filepath.Join(tmp, "state")
	evidRoot := filepath.Join(tmp, "evid")
	failOut := filepath.Join(tmp, "failure-bundles")
	reg := testRegistry(t,
		Scenario{ID: "s-ok", Suite: DefaultSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
		Scenario{ID: "s-boom", Suite: FullSuiteName, SeedProfile: SeedProfileSmoke, Run: noopRun},
	)
	env := &fakeEnvBackend{}
	runner := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:      tmp,
		StateRoot:     stateRoot,
		EvidenceRoot:  evidRoot,
		FailureOutput: failOut,
		Selection:     Selection{Suite: FullSuiteName, SuiteSet: true},
		Builder:       func(_ context.Context, _, out string) (string, error) { return out, nil },
		Env:           env,
		Executor: func(_ context.Context, req ScenarioExecRequest) ScenarioResult {
			if req.Scenario.ID != "s-boom" {
				return ScenarioResult{ID: req.Scenario.ID, Suite: req.Scenario.Suite, Passed: true, DurationMS: 5}
			}
			scDir := filepath.Join(req.SuiteEvidDir, "scenarios", req.Scenario.ID)
			bundleDir := filepath.Join(scDir, BundleDirName)
			if err := WriteFailureBundle(bundleDir, FailureBundleManifest{
				BundleID: "controlled-failure",
				Scenario: BundleScenarioInfo{ID: req.Scenario.ID},
			}); err != nil {
				t.Fatalf("WriteFailureBundle: %v", err)
			}
			return ScenarioResult{
				ID:          req.Scenario.ID,
				Suite:       req.Scenario.Suite,
				Error:       "controlled assertion failure",
				DurationMS:  12,
				EvidenceDir: scDir,
			}
		},
	})

	report, err := runner.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "controlled assertion failure") {
		t.Fatalf("expected original controlled failure verdict, got err=%v", err)
	}
	if report.Passed {
		t.Fatal("report.Passed must be false on controlled failure")
	}
	if env.downCalls != 1 {
		t.Fatalf("expected owned environment teardown, got downCalls=%d", env.downCalls)
	}
	if _, statErr := os.Stat(filepath.Join(stateRoot, report.RunID)); !os.IsNotExist(statErr) {
		t.Fatalf("expected suite state dir to be removed, stat err=%v", statErr)
	}
	manifestPath := filepath.Join(failOut, "scenarios", "s-boom", BundleDirName, bundleManifestFile)
	if _, statErr := os.Stat(manifestPath); statErr != nil {
		t.Fatalf("expected exported failure bundle manifest at %s: %v", manifestPath, statErr)
	}
	summaryBytes, readErr := os.ReadFile(filepath.Join(report.EvidenceDir, "summary.json"))
	if readErr != nil {
		t.Fatalf("reading summary.json: %v", readErr)
	}
	var disk SuiteReport
	if err := json.Unmarshal(summaryBytes, &disk); err != nil {
		t.Fatalf("unmarshaling summary.json: %v", err)
	}
	if disk.Counts != (SuiteCounts{Selected: 2, Executed: 2, Passed: 1, Failed: 1}) {
		t.Fatalf("summary counts = %+v", disk.Counts)
	}
	if disk.Environment == nil || disk.Environment.ContainerName == "" || disk.Environment.JenkinsVersion == "" {
		t.Fatalf("expected resolved environment identity in summary.json, got %+v", disk.Environment)
	}
}

func TestSmokeBackendReadsStartupFactsFromProvenance(t *testing.T) {
	t.Parallel()

	jenkins := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/generateNewToken") {
			_, _ = io.WriteString(w, `{"status":"ok","data":{"tokenValue":"per-run-token"}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer jenkins.Close()

	dir := t.TempDir()
	// Stands in for dev/smoke: writes provenance to the -provenance-out path.
	script := filepath.Join(dir, "smoke-cli")
	body := `#!/bin/sh
while [ "$1" != -provenance-out ]; do shift; done
cat >"$2" <<'JSON'
{"jenkins_url":"` + jenkins.URL + `","jenkins_version":"2.541.2","startup_mode":"cold-seeded","fixture_image_hash":"cca2cac5e9bff739","fallback_reason":"no image"}
JSON
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	info, err := (&SmokeCLIBackend{smokeBin: script}).Start(context.Background(), EnvStartOptions{
		RepoRoot: dir, StateDir: dir, ProvenanceOut: filepath.Join(dir, "provenance.json"),
		SeedProfile: SeedProfileSmoke, Port: 18080, Stdout: io.Discard, Stderr: io.Discard,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	want := StartupFacts{StartupMode: "cold-seeded", FixtureImageHash: "cca2cac5e9bff739", FallbackReason: "no image"}
	if info.StartupFacts != want {
		t.Fatalf("startup facts = %+v, want %+v", info.StartupFacts, want)
	}
}

func TestSuiteRecordsStartupFacts(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		facts   StartupFacts
		wantLog string
		want    StartupFacts
	}{
		{name: "unknown mode"},
		{
			name:    "pre-seeded",
			facts:   StartupFacts{StartupMode: "pre-seeded", FixtureImageHash: "cca2cac5e9bff739"},
			wantLog: ", mode=pre-seeded, fixture image hash=cca2cac5e9bff739\n",
			want:    StartupFacts{StartupMode: "pre-seeded", FixtureImageHash: "cca2cac5e9bff739"},
		},
		{
			name: "fallback with secrets",
			facts: StartupFacts{
				StartupMode:    "cold-seeded",
				FallbackReason: "seed failed:\n\tsuper-secret-token password=hunter2 http://admin:hunter3@127.0.0.1/job",
			},
			wantLog: ", mode=cold-seeded, fallback reason: seed failed: [REDACTED] password=[REDACTED] http://[REDACTED]@127.0.0.1/job\n",
			want: StartupFacts{
				StartupMode:    "cold-seeded",
				FallbackReason: "seed failed: [REDACTED] password=[REDACTED] http://[REDACTED]@127.0.0.1/job",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := &fakeEnvBackend{startFn: func(context.Context, EnvStartOptions) (EnvInfo, error) {
				return EnvInfo{Token: "super-secret-token", StartupFacts: tc.facts}, nil
			}}
			reg := testRegistry(t, Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Run: noopRun})
			var log bytes.Buffer
			report, err := NewSuiteRunner(reg, SuiteConfig{
				RepoRoot: t.TempDir(), StateRoot: t.TempDir(), EvidenceRoot: t.TempDir(),
				Selection: Selection{ScenarioIDs: []string{"alpha"}},
				Env:       env,
				Stdout:    &log,
				Builder:   func(_ context.Context, _, out string) (string, error) { return out, nil },
			}).Run(context.Background())
			if err != nil {
				t.Fatalf("Run: %v\n%s", err, log.String())
			}
			if tc.wantLog == "" && strings.Contains(log.String(), "mode=") || !strings.Contains(log.String(), tc.wantLog) {
				t.Errorf("log, want %q:\n%s", tc.wantLog, log.String())
			}
			raw, err := os.ReadFile(filepath.Join(report.EvidenceDir, "summary.json"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == (StartupFacts{}) && bytes.Contains(raw, []byte("startup_mode")) {
				t.Errorf("summary.json names an unknown mode:\n%s", raw)
			}
			var parsed SuiteReport
			if err := json.Unmarshal(raw, &parsed); err != nil {
				t.Fatal(err)
			}
			if parsed.Environment == nil || parsed.Environment.StartupFacts != tc.want {
				t.Errorf("summary.json environment = %+v, want %+v", parsed.Environment, tc.want)
			}
		})
	}
}

// From a failing dev/smoke process to everything the suite keeps: its stderr is
// for the console only.
func TestSuiteKeepsHelperStderrOutOfTheReport(t *testing.T) {
	t.Parallel()

	const sentinel = "made-up-sentinel-4711"
	dir, failures := t.TempDir(), t.TempDir()
	script := filepath.Join(dir, "smoke-cli")
	body := "#!/bin/sh\n[ \"$1\" = up ] || exit 0\necho " + sentinel + " >&2\nexit 7\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}

	reg := testRegistry(t, Scenario{ID: "alpha", Suite: "smoke", SeedProfile: SeedProfileSmoke, Run: noopRun})
	var log, console bytes.Buffer
	report, err := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot: dir, StateRoot: t.TempDir(), EvidenceRoot: t.TempDir(), FailureOutput: failures,
		Selection: Selection{ScenarioIDs: []string{"alpha"}},
		Env:       &SmokeCLIBackend{smokeBin: script},
		Stdout:    &log,
		Stderr:    &console,
		Builder:   func(_ context.Context, _, out string) (string, error) { return out, nil },
	}).Run(context.Background())
	if err == nil {
		t.Fatalf("Run succeeded:\n%s", log.String())
	}
	if want := "dev/smoke up failed: exit status 7 (details are in the console output)"; !strings.Contains(report.Error, want) {
		t.Errorf("report error = %q, want %q", report.Error, want)
	}
	if !strings.Contains(console.String(), sentinel) {
		t.Errorf("console lost the detail:\n%s", console.String())
	}
	if strings.Contains(err.Error()+report.Error+log.String(), sentinel) {
		t.Errorf("stderr left the console:\n%v\n%s\n%s", err, report.Error, log.String())
	}
	kept := 0
	for _, root := range []string{report.EvidenceDir, failures} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			kept++
			if bytes.Contains(raw, []byte(sentinel)) {
				t.Errorf("%s holds the helper's stderr", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if kept == 0 {
		t.Error("no summary or bundle file was written")
	}
}
