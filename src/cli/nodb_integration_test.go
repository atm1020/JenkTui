package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/serverconfig"
)

// These tests cover how trigger --wait (ATM-14), abort (ATM-13), and the log
// commands (ATM-16) behave in no-database mode (ATM-15). Each feature was first
// built and tested separately, so they drive the real default runner (real
// settings resolution, real session opening) against one fake Jenkins and then
// inspect the filesystem.

const integrationPlainConsole = `Started by user admin
[Pipeline] { (Build)
Building project...
[Pipeline] // stage
[Pipeline] { (Test)
Running test suite...
FAILURE: TestUserAuth - expected 200, got 503
[Pipeline] // stage
ERROR: outside error line
Finished: FAILURE
`

const integrationStages = `{
	"id": "7", "name": "#7", "status": "FAILED",
	"stages": [
		{"id": "5", "name": "Build", "status": "SUCCESS", "startTimeMillis": 1000, "durationMillis": 500},
		{"id": "10", "name": "Test", "status": "FAILED", "startTimeMillis": 1500, "durationMillis": 1200}
	]
}`

// fakeJenkins serves job QA/svc: build 3 succeeded (what a triggered build
// becomes), build 4 is running (abort target), build 7 failed with a log.
type fakeJenkins struct {
	*httptest.Server
	stops atomic.Int32
}

func newFakeJenkins(t *testing.T) *fakeJenkins {
	t.Helper()
	f := &fakeJenkins{}
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/crumbIssuer/api/json", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, map[string]string{})
	})
	mux.HandleFunc("/job/QA/job/svc/api/json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"name": "svc", "url": "http://" + r.Host + "/job/QA/job/svc/", "nextBuildNumber": 3})
	})
	mux.HandleFunc("/job/QA/job/svc/build", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "http://"+r.Host+"/queue/item/55/")
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("/queue/item/55/api/json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"executable": map[string]any{"number": 3, "url": "http://" + r.Host + "/job/QA/job/svc/3/"}})
	})
	mux.HandleFunc("/job/QA/job/svc/3/api/json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"number": 3, "url": "http://" + r.Host + "/job/QA/job/svc/3/", "building": false, "result": "SUCCESS"})
	})
	mux.HandleFunc("/job/QA/job/svc/4/api/json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"number": 4, "url": "http://" + r.Host + "/job/QA/job/svc/4/", "building": true, "result": nil})
	})
	mux.HandleFunc("/job/QA/job/svc/4/stop", func(w http.ResponseWriter, _ *http.Request) {
		f.stops.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/job/QA/job/svc/7/api/json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"number": 7, "url": "http://" + r.Host + "/job/QA/job/svc/7/", "building": false, "result": "FAILURE"})
	})
	mux.HandleFunc("/job/QA/job/svc/7/wfapi/describe", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(integrationStages))
	})
	mux.HandleFunc("/job/QA/job/svc/7/logText/progressiveHtml", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/job/QA/job/svc/7/consoleText", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(integrationPlainConsole))
	})
	f.Server = httptest.NewServer(mux)
	t.Cleanup(f.Close)
	return f
}

// isolateHome points HOME at an empty directory holding only server.json (and
// optionally config.json), moves the working directory into another empty
// directory, and returns both so callers can look for stray files.
func isolateHome(t *testing.T, jenkinsURL, configJSON string) (home, cwd string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv(EnvNoDB, "")
	cfgDir, err := config.GetConfigDir()
	if err != nil {
		t.Fatalf("GetConfigDir: %v", err)
	}
	server := []serverconfig.ServerConfig{{ID: "local", Name: "Local", JenkinsURL: jenkinsURL, Username: "u", APIToken: "t"}}
	if err := serverconfig.Save(cfgDir, server); err != nil {
		t.Fatalf("Save server.json: %v", err)
	}
	if configJSON != "" {
		if err := os.WriteFile(filepath.Join(cfgDir, config.ConfigFileName), []byte(configJSON), 0o600); err != nil {
			t.Fatalf("write config.json: %v", err)
		}
	}
	cwd = t.TempDir()
	t.Chdir(cwd)
	return home, cwd
}

// strayDatabaseFiles lists runs.db* files anywhere under root.
func strayDatabaseFiles(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasPrefix(d.Name(), "runs.db") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return found
}

type noDBCase struct {
	name     string
	args     []string
	wantExit int
	check    func(t *testing.T, out map[string]any, f *fakeJenkins)
}

func noDBCases() []noDBCase {
	return []noDBCase{
		{
			name:     "trigger --wait",
			args:     []string{"trigger", "--wait", "--timeout", "30s", "QA/svc"},
			wantExit: ExitOK,
			check: func(t *testing.T, out map[string]any, _ *fakeJenkins) {
				if out["status"] != "completed" || out["result"] != "SUCCESS" || out["build_number"] != float64(3) {
					t.Errorf("unexpected wait payload: %v", out)
				}
				if _, has := out["intent_id"]; has {
					t.Errorf("no-db wait must not report an intent_id: %v", out)
				}
			},
		},
		{
			name:     "abort",
			args:     []string{"abort", "QA/svc", "4"},
			wantExit: ExitOK,
			check: func(t *testing.T, out map[string]any, f *fakeJenkins) {
				if out["status"] != "aborted" || f.stops.Load() != 1 {
					t.Errorf("status=%v stops=%d, want aborted and exactly one stop", out["status"], f.stops.Load())
				}
			},
		},
		{
			name:     "log --search",
			args:     []string{"log", "--search", "FAILURE:", "QA/svc", "7"},
			wantExit: ExitOK,
			check: func(t *testing.T, out map[string]any, _ *fakeJenkins) {
				if out["mode"] != "search" || out["match_count"] != float64(1) {
					t.Errorf("unexpected search payload: %v", out)
				}
			},
		},
		{
			name:     "log --failed-stage",
			args:     []string{"log", "--failed-stage", "QA/svc", "7"},
			wantExit: ExitOK,
			check: func(t *testing.T, out map[string]any, _ *fakeJenkins) {
				if out["mode"] != "failed_stage" {
					t.Errorf("unexpected failed-stage payload: %v", out)
				}
			},
		},
		{
			name:     "log --stage",
			args:     []string{"log", "--stage", "Build", "QA/svc", "7"},
			wantExit: ExitOK,
			check: func(t *testing.T, out map[string]any, _ *fakeJenkins) {
				if out["mode"] != "stage" {
					t.Errorf("unexpected stage payload: %v", out)
				}
			},
		},
		{
			name:     "log --outside",
			args:     []string{"log", "--outside", "QA/svc", "7"},
			wantExit: ExitOK,
			check: func(t *testing.T, out map[string]any, _ *fakeJenkins) {
				if out["mode"] != "outside" {
					t.Errorf("unexpected outside payload: %v", out)
				}
			},
		},
	}
}

func runDefault(t *testing.T, args []string) (int, map[string]any) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(context.Background(), args, &stdout, &stderr)
	var out map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\nstdout=%q\nstderr=%q", err, stdout.String(), stderr.String())
	}
	return code, out
}

func TestNoDBModeWorksForWaitAbortAndLogCommands(t *testing.T) {
	// Not parallel: each case changes HOME and the working directory.
	activations := []struct {
		name       string
		configJSON string
		env        string
		flag       bool
	}{
		{name: "flag", configJSON: `{"no_db":false}`, flag: true},
		{name: "env", configJSON: `{"no_db":false}`, env: "1"},
		{name: "config", configJSON: `{"no_db":true}`},
	}

	for _, act := range activations {
		for _, tc := range noDBCases() {
			t.Run(act.name+"/"+tc.name, func(t *testing.T) {
				jenkins := newFakeJenkins(t)
				home, cwd := isolateHome(t, jenkins.URL, act.configJSON)
				if act.env != "" {
					t.Setenv(EnvNoDB, act.env)
				}

				args := append([]string{}, tc.args...)
				if act.flag {
					args = append([]string{args[0], "--no-db"}, args[1:]...)
				}
				code, out := runDefault(t, args)
				if code != tc.wantExit || out["ok"] != true {
					t.Fatalf("exit=%d payload=%v, want exit %d and ok=true", code, out, tc.wantExit)
				}
				tc.check(t, out, jenkins)

				if found := strayDatabaseFiles(t, home); len(found) > 0 {
					t.Errorf("runs.db created under HOME in no-db mode: %v", found)
				}
				if found := strayDatabaseFiles(t, cwd); len(found) > 0 {
					t.Errorf("runs.db created in the working directory (empty DataDir resolved relative?): %v", found)
				}
				if entries, err := os.ReadDir(cwd); err != nil || len(entries) != 0 {
					t.Errorf("working directory not empty after no-db run: %v (err=%v)", entries, err)
				}
				if runtime.GOOS == "linux" {
					if _, err := os.Stat(filepath.Join(home, ".local", "share")); err == nil {
						t.Errorf("data directory created in no-db mode")
					}
				}
			})
		}
	}
}

// Control: the same wait command in database mode does create runs.db, so the
// assertions above are able to fail.
func TestWaitInDatabaseModeCreatesRunsDB(t *testing.T) {
	jenkins := newFakeJenkins(t)
	home, _ := isolateHome(t, jenkins.URL, `{"no_db":false}`)

	code, out := runDefault(t, []string{"trigger", "--wait", "--timeout", "30s", "QA/svc"})
	if code != ExitOK || out["ok"] != true {
		t.Fatalf("exit=%d payload=%v", code, out)
	}
	if id, _ := out["intent_id"].(string); id == "" {
		t.Errorf("database-mode wait must report an intent_id: %v", out)
	}
	if found := strayDatabaseFiles(t, home); len(found) == 0 {
		t.Errorf("expected runs.db under HOME in database mode, found none")
	}
}

// An invalid JENKTUI_NO_DB must fail every subcommand the same way instead of
// silently falling back to database mode.
func TestInvalidNoDBEnvFailsEverySubcommand(t *testing.T) {
	for _, tc := range noDBCases() {
		t.Run(tc.name, func(t *testing.T) {
			jenkins := newFakeJenkins(t)
			isolateHome(t, jenkins.URL, "")
			t.Setenv(EnvNoDB, "maybe")

			code, out := runDefault(t, tc.args)
			errObj, _ := out["error"].(map[string]any)
			if code != ExitError || out["ok"] != false || errObj["code"] != "config_error" {
				t.Fatalf("exit=%d payload=%v, want config_error exit %d", code, out, ExitError)
			}
		})
	}
}
