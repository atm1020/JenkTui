package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

var nextFakePID atomic.Int64

type fakeDriverSession struct {
	cfg   driver.Config
	runID string
	state string
	home  string
	evid  string
	db    string
	sock  string

	pid           int
	alive         bool
	upCalls       int
	restartCalls  int
	downCalls     int
	doctorCalls   int
	snaps         []string
	redactedTypes []string
	resizes       [][2]int
	screen        string
	upErr         error
	restartErr    error
	doctorFn      func(call int) (driver.DoctorReport, error)
	leakSensitive bool
	leakFileRel   string
	leakFileBody  []byte
}

func newFakeDriverSession(cfg driver.Config, runID string) *fakeDriverSession {
	state := filepath.Join(cfg.StateRoot, runID)
	home := filepath.Join(state, "home")
	evid := filepath.Join(cfg.EvidenceRoot, runID)
	db := filepath.Join(home, ".local", "share", "JenkTui", "runs.db")
	return &fakeDriverSession{
		cfg:    cfg,
		runID:  runID,
		state:  state,
		home:   home,
		evid:   evid,
		db:     db,
		sock:   "jtv-" + runID,
		screen: fmt.Sprintf("Server    %s\nJenkins   2.541.2\nadmin · Local │ home\n", cfg.JenkinsURL),
	}
}

func (f *fakeDriverSession) Up(_ context.Context) (driver.UpResult, error) {
	f.upCalls++
	if f.upErr != nil {
		return driver.UpResult{}, f.upErr
	}
	cfgDir := filepath.Join(f.home, ".config", "JenkTui")
	logDir := filepath.Join(f.home, ".local", "share", "JenkTui", "logs")
	for _, d := range []string{cfgDir, logDir, f.evid} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return driver.UpResult{}, err
		}
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "server.json"), []byte(`{"servers":[{"api_token":"secret"}]}`), 0o600); err != nil {
		return driver.UpResult{}, err
	}
	cfgContent := f.cfg.ConfigJSON
	if cfgContent == "" {
		cfgContent = driver.DefaultConfigJSON
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "config.json"), []byte(cfgContent), 0o600); err != nil {
		return driver.UpResult{}, err
	}
	if err := os.WriteFile(f.db, []byte("sqlite-initial"), 0o600); err != nil {
		return driver.UpResult{}, err
	}
	if err := os.WriteFile(filepath.Join(logDir, "jenktui.log"), []byte("Starting JenkTui\n"), 0o600); err != nil {
		return driver.UpResult{}, err
	}
	f.pid = int(nextFakePID.Add(1) + 1000)
	f.alive = true
	return driver.UpResult{
		RunID:       f.runID,
		State:       "home",
		EvidenceDir: f.evid,
		BinaryPath:  f.cfg.BinaryPath,
	}, nil
}

func (f *fakeDriverSession) Restart(_ context.Context) (driver.UpResult, error) {
	f.restartCalls++
	if f.restartErr != nil {
		return driver.UpResult{}, f.restartErr
	}
	// Preserve HOME (config.json, server.json, runs.db, logs) and launch a fresh PID.
	f.pid = int(nextFakePID.Add(1) + 1000)
	f.alive = true
	return driver.UpResult{
		RunID:       f.runID,
		State:       "home",
		EvidenceDir: f.evid,
		BinaryPath:  f.cfg.BinaryPath,
	}, nil
}

func (f *fakeDriverSession) Down(_ context.Context) (driver.DownResult, error) {
	f.downCalls++
	f.alive = false
	if err := os.MkdirAll(f.evid, 0o700); err != nil {
		return driver.DownResult{}, err
	}
	_ = os.WriteFile(filepath.Join(f.evid, "final-screen.txt"), []byte(f.screen), 0o644)
	if f.leakSensitive {
		_ = os.WriteFile(filepath.Join(f.evid, "server.json"), []byte(`{"servers":[{"api_token":"leaked"}]}`), 0o600)
	}
	if f.leakFileRel != "" {
		dst := filepath.Join(f.evid, f.leakFileRel)
		_ = os.MkdirAll(filepath.Dir(dst), 0o700)
		_ = os.WriteFile(dst, f.leakFileBody, 0o600)
	}
	// Copy logs and runs.db (never server.json), then delete isolated state dir.
	if data, err := os.ReadFile(f.db); err == nil {
		_ = os.WriteFile(filepath.Join(f.evid, "runs.db"), data, 0o644)
	}
	_ = os.RemoveAll(f.state)
	return driver.DownResult{RunID: f.runID, EvidenceDir: f.evid}, nil
}

func (f *fakeDriverSession) Doctor(_ context.Context) (driver.DoctorReport, error) {
	f.doctorCalls++
	if f.doctorFn != nil {
		return f.doctorFn(f.doctorCalls)
	}
	return driver.DoctorReport{
		Checks: []driver.DoctorCheck{
			{OK: true, Description: "tmux server " + f.sock + " has session"},
			{OK: true, Description: "app process still running (pane_dead=0)"},
			{OK: true, Description: "no panic in jenktui.log"},
			{OK: true, Description: "no router bug in jenktui.log"},
		},
	}, nil
}

func (f *fakeDriverSession) Screen(_ context.Context) (string, error)     { return f.screen, nil }
func (f *fakeDriverSession) ScreenANSI(_ context.Context) (string, error) { return f.screen, nil }
func (f *fakeDriverSession) Snap(_ context.Context, name string) (driver.SnapResult, error) {
	f.snaps = append(f.snaps, name)
	if err := os.MkdirAll(f.evid, 0o700); err != nil {
		return driver.SnapResult{}, err
	}
	txt := filepath.Join(f.evid, name+".txt")
	ansi := filepath.Join(f.evid, name+".ansi")
	if err := os.WriteFile(txt, []byte(f.screen), 0o644); err != nil {
		return driver.SnapResult{}, err
	}
	if err := os.WriteFile(ansi, []byte(f.screen), 0o644); err != nil {
		return driver.SnapResult{}, err
	}
	return driver.SnapResult{TxtPath: txt, ANSIPath: ansi}, nil
}

func (f *fakeDriverSession) Wait(_ context.Context, re *regexp.Regexp, _ time.Duration) (string, error) {
	if !re.MatchString(f.screen) {
		return "", driver.ErrTimeout
	}
	return f.screen, nil
}

func (f *fakeDriverSession) WaitCrumb(_ context.Context, re *regexp.Regexp, _ time.Duration) (string, error) {
	row := driver.FooterRow(f.screen)
	if !re.MatchString(row) {
		return "", driver.ErrTimeout
	}
	return f.screen, nil
}

func (f *fakeDriverSession) evalAssert(spec driver.CheckSpec, mode string, timeout time.Duration) (driver.CheckResult, error) {
	frame := driver.ParseFrame(f.screen)
	res := driver.Evaluate(frame, spec)
	if res.OK {
		return res, nil
	}
	var rect *driver.Rect
	if res.HasRegion {
		r := res.Region.Outer
		rect = &r
	}
	return res, &driver.AssertError{
		Err:           res.RegionErr,
		Spec:          spec,
		ResolvedRect:  rect,
		Mode:          mode,
		Timeout:       timeout,
		FramesChecked: 1,
		Failures:      res.Failures,
		LastFrame:     frame,
	}
}

func (f *fakeDriverSession) AssertNow(_ context.Context, spec driver.CheckSpec) (driver.CheckResult, error) {
	return f.evalAssert(spec, "now", 0)
}

func (f *fakeDriverSession) WaitAssert(_ context.Context, spec driver.CheckSpec, timeout time.Duration) (driver.CheckResult, error) {
	return f.evalAssert(spec, "wait", timeout)
}

func (f *fakeDriverSession) WaitRegionGone(ctx context.Context, region driver.RegionSpec, timeout time.Duration) error {
	_, err := f.WaitAssert(ctx, driver.CheckSpec{Region: region, RegionGone: true}, timeout)
	return err
}

func (f *fakeDriverSession) SendKeys(_ context.Context, _ ...string) error { return nil }

func (f *fakeDriverSession) ObserveKeyTransition(context.Context, string, driver.CheckSpec, driver.CheckSpec) (driver.TransitionResult, error) {
	return driver.TransitionResult{}, errors.New("unexpected transition observation in fake session")
}
func (f *fakeDriverSession) Type(_ context.Context, _ string) error { return nil }
func (f *fakeDriverSession) TypeRedacted(_ context.Context, text string) error {
	f.redactedTypes = append(f.redactedTypes, text)
	return nil
}

func (f *fakeDriverSession) Resize(_ context.Context, cols, rows int) error {
	f.resizes = append(f.resizes, [2]int{cols, rows})
	return nil
}

func (f *fakeDriverSession) QueryDB(_ context.Context, _ string) (string, error) {
	return "cnt\n---\n0\n", nil
}

func (f *fakeDriverSession) Jenkins(_ context.Context, _ string) ([]byte, error) {
	return []byte("{}"), nil
}

func (f *fakeDriverSession) LogTail(_ int) (string, error)          { return "Starting JenkTui\n", nil }
func (f *fakeDriverSession) Note(_ string) error                    { return nil }
func (f *fakeDriverSession) PanePID(_ context.Context) (int, error) { return f.pid, nil }
func (f *fakeDriverSession) RunID() string                          { return f.runID }
func (f *fakeDriverSession) StateDir() string                       { return f.state }
func (f *fakeDriverSession) HomeDir() string                        { return f.home }
func (f *fakeDriverSession) EvidenceDir() string                    { return f.evid }
func (f *fakeDriverSession) DBPath() string                         { return f.db }
func (f *fakeDriverSession) SocketName() string                     { return f.sock }

func TestPerScenarioIsolationAndRestartRetainingState(t *testing.T) {
	t.Parallel()

	var sessions []*fakeDriverSession
	factory := func(cfg driver.Config, runID string) (DriverSession, error) {
		s := newFakeDriverSession(cfg, runID)
		sessions = append(sessions, s)
		return s, nil
	}

	var firstHome, secondHome, firstSock, secondSock, firstEvid, secondEvid string
	var pidBeforeRestart, pidAfterRestart int

	reg := testRegistry(t,
		Scenario{
			ID: "restart-retains-state", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				if err := sc.VerifyBaseline(ctx); err != nil {
					return err
				}
				if _, err := sc.Start(ctx); err != nil {
					return err
				}
				firstHome = sc.Session().HomeDir()
				firstSock = sc.Session().SocketName()
				firstEvid = sc.EvidenceDir()

				var err error
				pidBeforeRestart, err = sc.Session().PanePID(ctx)
				if err != nil {
					return err
				}

				// Mutate config.json and runs.db inside THIS scenario's HOME.
				cfgPath := filepath.Join(firstHome, ".config", "JenkTui", "config.json")
				if err := os.WriteFile(cfgPath, []byte(`{"theme":"Gruvbox"}`), 0o600); err != nil {
					return err
				}
				if err := os.WriteFile(sc.Session().DBPath(), []byte("scenario-1-db-state"), 0o600); err != nil {
					return err
				}

				// Explicit restart retains ONLY this scenario's HOME state while launching a fresh PID.
				if _, err := sc.Restart(ctx); err != nil {
					return err
				}
				pidAfterRestart, err = sc.Session().PanePID(ctx)
				if err != nil {
					return err
				}
				if pidAfterRestart == pidBeforeRestart {
					return fmt.Errorf("expected fresh process PID after restart, still %d", pidAfterRestart)
				}
				gotCfg, err := os.ReadFile(cfgPath)
				if err != nil {
					return err
				}
				if string(gotCfg) != `{"theme":"Gruvbox"}` {
					return fmt.Errorf("config.json not retained across restart: %q", string(gotCfg))
				}
				gotDB, err := os.ReadFile(sc.Session().DBPath())
				if err != nil {
					return err
				}
				if string(gotDB) != "scenario-1-db-state" {
					return fmt.Errorf("runs.db not retained across restart: %q", string(gotDB))
				}
				return nil
			},
		},
		Scenario{
			ID: "clean-fresh-scenario", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				if _, err := sc.Start(ctx); err != nil {
					return err
				}
				secondHome = sc.Session().HomeDir()
				secondSock = sc.Session().SocketName()
				secondEvid = sc.EvidenceDir()

				// Must NOT see scenario 1's theme or runs.db state.
				cfgBytes, err := os.ReadFile(filepath.Join(secondHome, ".config", "JenkTui", "config.json"))
				if err != nil {
					return err
				}
				if strings.Contains(string(cfgBytes), "Gruvbox") {
					return fmt.Errorf("leaked config.json from previous scenario: %s", string(cfgBytes))
				}
				dbBytes, err := os.ReadFile(sc.Session().DBPath())
				if err != nil {
					return err
				}
				if string(dbBytes) != "sqlite-initial" {
					return fmt.Errorf("leaked runs.db from previous scenario: %q", string(dbBytes))
				}
				return nil
			},
		},
	)

	env := &fakeEnvBackend{}
	stateRoot := t.TempDir()
	evidRoot := t.TempDir()

	report, err := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:       t.TempDir(),
		StateRoot:      stateRoot,
		EvidenceRoot:   evidRoot,
		RunID:          "e2e-iso",
		Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
		Env:            env,
		SessionFactory: factory,
	}).Run(context.Background())
	if err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	if !report.Passed || len(report.Scenarios) != 2 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if env.verifyCalls != 1 {
		t.Fatalf("expected 1 baseline verify call, got %d", env.verifyCalls)
	}
	if firstHome == secondHome || firstSock == secondSock || firstEvid == secondEvid {
		t.Fatalf("scenarios did not get isolated paths: home=(%q,%q) sock=(%q,%q) evid=(%q,%q)",
			firstHome, secondHome, firstSock, secondSock, firstEvid, secondEvid)
	}
	if sessions[0].cfg.BinaryPath != sessions[1].cfg.BinaryPath {
		t.Fatalf("expected shared suite BinaryPath, got %q vs %q", sessions[0].cfg.BinaryPath, sessions[1].cfg.BinaryPath)
	}

	// Verify before/after snaps and doctor reports were captured for both scenarios,
	// restart evidence for scenario 1, and NO server.json in either evidence dir.
	for _, f := range []string{
		"before.txt", "before.ansi", "after.txt", "after.ansi",
		"before-restart-1.txt", "after-restart-1.txt",
		"doctor-before.txt", "doctor-restart-1.txt", "doctor-after.txt",
		"final-screen.txt", "runs.db",
	} {
		if _, err := os.Stat(filepath.Join(firstEvid, f)); err != nil {
			t.Errorf("missing scenario 1 evidence %s: %v", f, err)
		}
	}
	for _, evid := range []string{firstEvid, secondEvid} {
		if _, err := os.Stat(filepath.Join(evid, "server.json")); !os.IsNotExist(err) {
			t.Errorf("server.json must not exist in evidence dir %s", evid)
		}
	}
	// Both isolated scenario state dirs must be cleaned up.
	for _, s := range sessions {
		if s.downCalls != 1 {
			t.Errorf("session %s downCalls=%d, want 1", s.runID, s.downCalls)
		}
		if _, err := os.Stat(s.state); !os.IsNotExist(err) {
			t.Errorf("session %s state dir not cleaned up: %s", s.runID, s.state)
		}
	}
}

func TestScenarioHealthFailsOnCrashOrRouterBugAndGuardsSensitiveEvidence(t *testing.T) {
	t.Parallel()

	t.Run("post-drive router bug fails scenario and still runs teardown", func(t *testing.T) {
		t.Parallel()

		var sess *fakeDriverSession
		factory := func(cfg driver.Config, runID string) (DriverSession, error) {
			sess = newFakeDriverSession(cfg, runID)
			sess.doctorFn = func(call int) (driver.DoctorReport, error) {
				if call == 1 {
					return driver.DoctorReport{Checks: []driver.DoctorCheck{{OK: true, Description: "healthy before"}}}, nil
				}
				return driver.DoctorReport{
					Checks: []driver.DoctorCheck{
						{OK: true, Description: "app process still running (pane_dead=0)"},
						{OK: false, Description: "no router bug in jenktui.log"},
					},
				}, driver.ErrDoctorFailed
			}
			return sess, nil
		}

		reg := testRegistry(t, Scenario{
			ID: "router-bug", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				_, err := sc.Start(ctx)
				return err
			},
		})
		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:       t.TempDir(),
			StateRoot:      t.TempDir(),
			EvidenceRoot:   t.TempDir(),
			RunID:          "e2e-rbug",
			Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:            &fakeEnvBackend{},
			SessionFactory: factory,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "no router bug in jenktui.log") {
			t.Fatalf("expected router bug health failure, got %v", err)
		}
		if report.Passed || sess.downCalls != 1 {
			t.Fatalf("expected failed report and session Down=1, got passed=%v down=%d", report.Passed, sess.downCalls)
		}
	})

	t.Run("sensitive server.json in evidence directory is caught and rejected", func(t *testing.T) {
		t.Parallel()

		factory := func(cfg driver.Config, runID string) (DriverSession, error) {
			s := newFakeDriverSession(cfg, runID)
			s.leakSensitive = true
			return s, nil
		}
		reg := testRegistry(t, Scenario{
			ID: "leaks", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				_, err := sc.Start(ctx)
				return err
			},
		})
		_, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:       t.TempDir(),
			StateRoot:      t.TempDir(),
			EvidenceRoot:   t.TempDir(),
			RunID:          "e2e-leak",
			Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:            &fakeEnvBackend{},
			SessionFactory: factory,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "sensitive file") {
			t.Fatalf("expected sensitive evidence error, got %v", err)
		}
	})

	t.Run("actual token value leaked in ansi, log, extensionless, or sqlite file fails without printing token", func(t *testing.T) {
		t.Parallel()

		const secretToken = "11aabbccddeeff00998877665544332211"
		leakCases := []struct {
			name string
			rel  string
			body []byte
		}{
			{name: "ansi capture", rel: "after.ansi", body: []byte("\x1b[32m" + secretToken + "\x1b[0m\n")},
			{name: "app log", rel: filepath.Join("logs", "jenktui.log"), body: []byte("DEBUG auth=" + secretToken + "\n")},
			{name: "extensionless file", rel: "rawdump", body: []byte("token=" + secretToken)},
			{name: "sqlite bytes", rel: "extra.db", body: append([]byte("SQLite format 3\x00"), []byte(secretToken)...)},
		}

		for _, tc := range leakCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				factory := func(cfg driver.Config, runID string) (DriverSession, error) {
					s := newFakeDriverSession(cfg, runID)
					s.leakFileRel = tc.rel
					s.leakFileBody = tc.body
					return s, nil
				}
				env := &fakeEnvBackend{
					startFn: func(_ context.Context, opts EnvStartOptions) (EnvInfo, error) {
						return EnvInfo{
							InstanceID:     opts.InstanceID,
							JenkinsURL:     fmt.Sprintf("http://127.0.0.1:%d", opts.Port),
							JenkinsVersion: "2.541.2",
							User:           "admin",
							Token:          secretToken,
							SeedProfile:    opts.SeedProfile,
						}, nil
					},
				}
				reg := testRegistry(t, Scenario{
					ID: "token-leak", Suite: "smoke", SeedProfile: SeedProfileSmoke,
					Run: func(ctx context.Context, sc *ScenarioContext) error {
						_, err := sc.Start(ctx)
						return err
					},
				})
				_, err := NewSuiteRunner(reg, SuiteConfig{
					RepoRoot:       t.TempDir(),
					StateRoot:      t.TempDir(),
					EvidenceRoot:   t.TempDir(),
					RunID:          "e2e-tokleak",
					Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
					Env:            env,
					SessionFactory: factory,
				}).Run(context.Background())
				if err == nil {
					t.Fatalf("expected token leak in %s to fail, got nil", tc.rel)
				}
				if strings.Contains(err.Error(), secretToken) {
					t.Fatalf("error message leaked secret token value: %v", err)
				}
			})
		}

		// Clean evidence with the same secret token in memory must pass.
		t.Run("clean evidence passes", func(t *testing.T) {
			t.Parallel()

			env := &fakeEnvBackend{
				startFn: func(_ context.Context, opts EnvStartOptions) (EnvInfo, error) {
					return EnvInfo{
						InstanceID:     opts.InstanceID,
						JenkinsURL:     fmt.Sprintf("http://127.0.0.1:%d", opts.Port),
						JenkinsVersion: "2.541.2",
						User:           "admin",
						Token:          secretToken,
						SeedProfile:    opts.SeedProfile,
					}, nil
				},
			}
			reg := testRegistry(t, Scenario{
				ID: "clean-evid", Suite: "smoke", SeedProfile: SeedProfileSmoke,
				Run: func(ctx context.Context, sc *ScenarioContext) error {
					_, err := sc.Start(ctx)
					return err
				},
			})
			report, err := NewSuiteRunner(reg, SuiteConfig{
				RepoRoot:     t.TempDir(),
				StateRoot:    t.TempDir(),
				EvidenceRoot: t.TempDir(),
				RunID:        "e2e-tokclean",
				Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
				Env:          env,
				SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
					return newFakeDriverSession(cfg, runID), nil
				},
			}).Run(context.Background())
			if err != nil || !report.Passed {
				t.Fatalf("expected clean evidence to pass, got report=%+v err=%v", report, err)
			}
		})
	})

	t.Run("defer cleanup runs in LIFO order on panic and owned job names are scoped", func(t *testing.T) {
		t.Parallel()

		var cleanupOrder []string
		var jobA, jobB string
		var sess *fakeDriverSession
		factory := func(cfg driver.Config, runID string) (DriverSession, error) {
			sess = newFakeDriverSession(cfg, runID)
			return sess, nil
		}
		reg := testRegistry(t, Scenario{
			ID: "panics", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				jobA = sc.OwnedJobName("trigger")
				jobB = sc.OwnedJobName("replay")
				sc.DeferCleanup(func(_ context.Context) error {
					cleanupOrder = append(cleanupOrder, "first-registered")
					return nil
				})
				sc.DeferCleanup(func(_ context.Context) error {
					cleanupOrder = append(cleanupOrder, "second-registered")
					return nil
				})
				if _, err := sc.Start(ctx); err != nil {
					return err
				}
				panic("unexpected boom")
			},
		})
		_, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:       t.TempDir(),
			StateRoot:      t.TempDir(),
			EvidenceRoot:   t.TempDir(),
			RunID:          "e2e-panic",
			Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:            &fakeEnvBackend{},
			SessionFactory: factory,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "scenario panicked: unexpected boom") {
			t.Fatalf("expected panic converted to error, got %v", err)
		}
		if !slices.Equal(cleanupOrder, []string{"second-registered", "first-registered"}) {
			t.Fatalf("expected LIFO cleanup order, got %v", cleanupOrder)
		}
		if sess.downCalls != 1 {
			t.Fatalf("expected session Down=1 after panic, got %d", sess.downCalls)
		}
		if jobA == jobB || !strings.HasSuffix(jobA, "-trigger") || !strings.HasSuffix(jobB, "-replay") {
			t.Fatalf("unexpected owned job names: %q, %q", jobA, jobB)
		}
	})
}

func TestMakeScenarioRunIDIsCompactAndValid(t *testing.T) {
	t.Parallel()

	id := makeScenarioRunID("e2e-12262045-deadbeef", 1, "home-restart-preserves-isolated-state")
	if err := driver.ValidateRunID(id); err != nil {
		t.Fatalf("ValidateRunID(%q) failed: %v", id, err)
	}
	if len(id) > 32 {
		t.Fatalf("run ID %q length %d exceeds 32 chars", id, len(id))
	}
}

func TestScenarioFailurePreservesAfterScreenHealthAndOriginalErrorBeforeCleanup(t *testing.T) {
	t.Parallel()

	t.Run("assertion failure captures after screen and doctor before cleanup mutates screen", func(t *testing.T) {
		t.Parallel()

		var sess *fakeDriverSession
		var events []string
		factory := func(cfg driver.Config, runID string) (DriverSession, error) {
			sess = newFakeDriverSession(cfg, runID)
			sess.doctorFn = func(call int) (driver.DoctorReport, error) {
				if call > 1 {
					events = append(events, "doctor-after")
				}
				return driver.DoctorReport{
					Checks: []driver.DoctorCheck{{OK: true, Description: "app process still running (pane_dead=0)"}},
				}, nil
			}
			return sess, nil
		}

		reg := testRegistry(t, Scenario{
			ID: "assert-fail", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				if _, err := sc.Start(ctx); err != nil {
					return err
				}
				sess.screen = "FAILURE_TIME_SCREEN\nadmin · Local │ home\n"
				sc.DeferCleanup(func(_ context.Context) error {
					events = append(events, "cleanup")
					sess.screen = "POST_CLEANUP_MUTATED_SCREEN\n"
					return nil
				})
				return fmt.Errorf("assertion failed: wrong version")
			},
		})

		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:       t.TempDir(),
			StateRoot:      t.TempDir(),
			EvidenceRoot:   t.TempDir(),
			RunID:          "e2e-fail-evid",
			Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:            &fakeEnvBackend{},
			SessionFactory: factory,
		}).Run(context.Background())
		if err == nil || !strings.Contains(err.Error(), "assertion failed: wrong version") {
			t.Fatalf("expected original assertion error preserved, got %v", err)
		}
		if report.Passed || len(report.Scenarios) != 1 {
			t.Fatalf("unexpected report: %+v", report)
		}

		evidDir := report.Scenarios[0].EvidenceDir
		afterBytes, readErr := os.ReadFile(filepath.Join(evidDir, "after.txt"))
		if readErr != nil {
			t.Fatalf("missing after.txt on failure: %v", readErr)
		}
		if !strings.Contains(string(afterBytes), "FAILURE_TIME_SCREEN") {
			t.Fatalf("after.txt should capture pre-cleanup failure screen, got %q", string(afterBytes))
		}
		if _, statErr := os.Stat(filepath.Join(evidDir, "doctor-after.txt")); statErr != nil {
			t.Fatalf("missing doctor-after.txt on failure: %v", statErr)
		}
		if !slices.Equal(events, []string{"doctor-after", "cleanup"}) {
			t.Fatalf("expected doctor-after before cleanup, got order %v", events)
		}
	})

	t.Run("dead app records health failure alongside original error without replacing it", func(t *testing.T) {
		t.Parallel()

		var sess *fakeDriverSession
		factory := func(cfg driver.Config, runID string) (DriverSession, error) {
			sess = newFakeDriverSession(cfg, runID)
			sess.doctorFn = func(call int) (driver.DoctorReport, error) {
				if call == 1 {
					return driver.DoctorReport{Checks: []driver.DoctorCheck{{OK: true, Description: "healthy before"}}}, nil
				}
				return driver.DoctorReport{
					Checks: []driver.DoctorCheck{{OK: false, Description: "app process still running (pane_dead=1)"}},
				}, driver.ErrDoctorFailed
			}
			return sess, nil
		}

		reg := testRegistry(t, Scenario{
			ID: "dead-app", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				if _, err := sc.Start(ctx); err != nil {
					return err
				}
				sess.screen = "CRASH_SCREEN\n"
				return fmt.Errorf("wait timed out before crash check")
			},
		})

		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:       t.TempDir(),
			StateRoot:      t.TempDir(),
			EvidenceRoot:   t.TempDir(),
			RunID:          "e2e-dead-evid",
			Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:            &fakeEnvBackend{},
			SessionFactory: factory,
		}).Run(context.Background())
		if err == nil {
			t.Fatal("expected error for dead app scenario")
		}
		if !strings.Contains(err.Error(), "wait timed out before crash check") {
			t.Fatalf("original error was replaced: %v", err)
		}
		if !strings.Contains(err.Error(), "pane_dead=1") {
			t.Fatalf("health failure was not recorded alongside original error: %v", err)
		}
		evidDir := report.Scenarios[0].EvidenceDir
		if _, statErr := os.Stat(filepath.Join(evidDir, "after.txt")); statErr != nil {
			t.Fatalf("missing after.txt on dead app: %v", statErr)
		}
		docBytes, readErr := os.ReadFile(filepath.Join(evidDir, "doctor-after.txt"))
		if readErr != nil || !strings.Contains(string(docBytes), "pane_dead=1") {
			t.Fatalf("expected doctor-after.txt recording pane_dead=1, err=%v content=%q", readErr, string(docBytes))
		}
		if sess.downCalls != 1 {
			t.Fatalf("expected session Down=1, got %d", sess.downCalls)
		}
	})

	t.Run("failing cleanup preserves original error and pre-cleanup evidence", func(t *testing.T) {
		t.Parallel()

		var sess *fakeDriverSession
		factory := func(cfg driver.Config, runID string) (DriverSession, error) {
			sess = newFakeDriverSession(cfg, runID)
			return sess, nil
		}

		reg := testRegistry(t, Scenario{
			ID: "fail-cleanup", Suite: "smoke", SeedProfile: SeedProfileSmoke,
			Run: func(ctx context.Context, sc *ScenarioContext) error {
				if _, err := sc.Start(ctx); err != nil {
					return err
				}
				sess.screen = "PRE_CLEANUP_FAIL_SCREEN\n"
				sc.DeferCleanup(func(_ context.Context) error {
					sess.screen = "MUTATED_BY_FAILING_CLEANUP\n"
					return fmt.Errorf("cleanup delete job failed")
				})
				return fmt.Errorf("primary assertion failure")
			},
		})

		report, err := NewSuiteRunner(reg, SuiteConfig{
			RepoRoot:       t.TempDir(),
			StateRoot:      t.TempDir(),
			EvidenceRoot:   t.TempDir(),
			RunID:          "e2e-failclean",
			Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
			Env:            &fakeEnvBackend{},
			SessionFactory: factory,
		}).Run(context.Background())
		if err == nil {
			t.Fatal("expected failure")
		}
		if !strings.Contains(err.Error(), "primary assertion failure") {
			t.Fatalf("original error was lost: %v", err)
		}
		if !strings.Contains(err.Error(), "cleanup delete job failed") {
			t.Fatalf("cleanup error was lost: %v", err)
		}
		evidDir := report.Scenarios[0].EvidenceDir
		afterBytes, readErr := os.ReadFile(filepath.Join(evidDir, "after.txt"))
		if readErr != nil || !strings.Contains(string(afterBytes), "PRE_CLEANUP_FAIL_SCREEN") {
			t.Fatalf("expected pre-cleanup after.txt, err=%v content=%q", readErr, string(afterBytes))
		}
		if _, statErr := os.Stat(filepath.Join(evidDir, "doctor-after.txt")); statErr != nil {
			t.Fatalf("missing doctor-after.txt: %v", statErr)
		}
		if sess.downCalls != 1 {
			t.Fatalf("expected session Down=1, got %d", sess.downCalls)
		}
	})
}

func TestFaultProxyAndWithJenkinsURL(t *testing.T) {
	t.Parallel()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "upstream:"+r.URL.Path)
	}))
	defer upstream.Close()

	var proxyURL string
	var gotCfgURL string
	reg := testRegistry(t, Scenario{
		ID: "fault-proxy", Suite: "smoke", SeedProfile: SeedProfileSmoke,
		Run: func(ctx context.Context, sc *ScenarioContext) error {
			fp, err := sc.StartFaultProxy()
			if err != nil {
				return err
			}
			proxyURL = fp.URL()
			if _, err := sc.Start(ctx, WithJenkinsURL(proxyURL)); err != nil {
				return err
			}
			client := &http.Client{Timeout: 2 * time.Second}
			get := func(path string) (int, string, error) {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyURL+path, nil)
				if err != nil {
					return 0, "", err
				}
				resp, err := client.Do(req)
				if err != nil {
					return 0, "", err
				}
				defer func() { _ = resp.Body.Close() }()
				body, err := io.ReadAll(resp.Body)
				return resp.StatusCode, string(body), err
			}

			// Default passthrough before any fault rule.
			code, body, err := get("/job/mobile-app/wfapi/runs")
			if err != nil || code != http.StatusOK || body != "upstream:/job/mobile-app/wfapi/runs" {
				return fmt.Errorf("initial passthrough = (%d, %q, %v)", code, body, err)
			}

			// Status rule injects error only on matching path.
			fp.SetPathStatus("/wfapi/runs", http.StatusForbidden)
			code, body, err = get("/job/mobile-app/wfapi/runs")
			if err != nil || code != http.StatusForbidden || !strings.Contains(body, "403") {
				return fmt.Errorf("injected fault = (%d, %q, %v)", code, body, err)
			}
			code, body, err = get("/api/json")
			if err != nil || code != http.StatusOK || body != "upstream:/api/json" {
				return fmt.Errorf("non-matching passthrough = (%d, %q, %v)", code, body, err)
			}

			// Clear restores passthrough.
			fp.Clear()
			code, body, err = get("/job/mobile-app/wfapi/runs")
			if err != nil || code != http.StatusOK || body != "upstream:/job/mobile-app/wfapi/runs" {
				return fmt.Errorf("post-clear passthrough = (%d, %q, %v)", code, body, err)
			}

			// Synthetic HTML response and metadata recording without exposing header values.
			fp.ResetRequests()
			fp.SetPathResponse("/job/mobile-app/99/", http.StatusNotFound, "text/html; charset=utf-8", "<html><body>synthetic</body></html>")
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxyURL+"/job/mobile-app/99/api/json", nil)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer super-secret-value")
			req.Header.Set("Jenkins-Crumb", "crumb-secret-value")
			resp, err := client.Do(req)
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()
			respBody, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			if resp.StatusCode != http.StatusNotFound || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" || !strings.Contains(string(respBody), "synthetic") {
				return fmt.Errorf("unexpected synthetic HTML response: status=%d ct=%q body=%q", resp.StatusCode, resp.Header.Get("Content-Type"), string(respBody))
			}
			reqs := fp.Requests()
			if len(reqs) != 1 {
				return fmt.Errorf("expected 1 recorded request, got %d", len(reqs))
			}
			meta := reqs[0]
			if meta.Method != http.MethodGet || meta.Path != "/job/mobile-app/99/api/json" || meta.Status != http.StatusNotFound || !meta.HasAuthHeader || !meta.HasCrumbHeader {
				return fmt.Errorf("unexpected request metadata: %+v", meta)
			}
			if strings.Contains(fmt.Sprintf("%+v", meta), "super-secret-value") || strings.Contains(fmt.Sprintf("%+v", meta), "crumb-secret-value") {
				return fmt.Errorf("metadata leaked secret header value: %+v", meta)
			}
			fp.Clear()
			return nil
		},
	})

	env := &fakeEnvBackend{
		startFn: func(_ context.Context, opts EnvStartOptions) (EnvInfo, error) {
			return EnvInfo{
				InstanceID:     opts.InstanceID,
				JenkinsURL:     upstream.URL,
				JenkinsVersion: "2.541.2",
				User:           "admin",
				Token:          "dummy",
				SeedProfile:    opts.SeedProfile,
			}, nil
		},
	}
	factory := func(cfg driver.Config, runID string) (DriverSession, error) {
		gotCfgURL = cfg.JenkinsURL
		return newFakeDriverSession(cfg, runID), nil
	}

	report, err := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:       t.TempDir(),
		StateRoot:      t.TempDir(),
		EvidenceRoot:   t.TempDir(),
		RunID:          "e2e-faultproxy",
		Builder:        func(_ context.Context, _, out string) (string, error) { return out, nil },
		Env:            env,
		SessionFactory: factory,
	}).Run(context.Background())
	if err != nil || !report.Passed {
		t.Fatalf("expected pass, got report=%+v err=%v", report, err)
	}
	if gotCfgURL == "" || gotCfgURL != proxyURL || gotCfgURL == upstream.URL {
		t.Fatalf("WithJenkinsURL did not pass proxy URL to driver: got=%q proxy=%q upstream=%q", gotCfgURL, proxyURL, upstream.URL)
	}
}
