package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/serverconfig"
)

func testSettingsLoader(opts SettingsOptions) (Settings, error) {
	id := opts.ServerID
	if id == "" {
		id = "local"
	}
	return Settings{
		Server: serverconfig.ServerConfig{
			ID:         id,
			Name:       "Local",
			JenkinsURL: "http://127.0.0.1:8080",
			Username:   "testuser",
			APIToken:   "test-token",
		},
		DataDir:        "/tmp/unused",
		RequestTimeout: 5 * time.Second,
		NoDB:           opts.NoDB != nil && *opts.NoDB,
	}, nil
}

func testRunner(triggerFn func(ctx context.Context, settings Settings, job string, params map[string]string) (core.TriggerOutcome, error)) Runner {
	return Runner{
		LoadSettings: testSettingsLoader,
		TriggerJob:   triggerFn,
	}
}

func TestTriggerContract(t *testing.T) {
	t.Parallel()

	t.Run("plain trigger defaults to human actor", func(t *testing.T) {
		t.Parallel()
		var gotJob string
		var gotParams map[string]string
		var gotActor core.Actor
		r := testRunner(func(_ context.Context, settings Settings, job string, params map[string]string) (core.TriggerOutcome, error) {
			gotJob = job
			gotParams = params
			gotActor = settings.Actor
			return core.TriggerOutcome{
				JobName:  "mobile-app",
				JobURL:   "http://127.0.0.1:8080/job/DevTeam/job/Frontend/job/mobile-app/",
				IntentID: "intent-1",
				QueueID:  17,
			}, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "DevTeam/Frontend/mobile-app"}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitOK, stdout.String())
		}
		if gotJob != "DevTeam/Frontend/mobile-app" || len(gotParams) != 0 || gotActor != core.ActorHuman {
			t.Fatalf("job=%q params=%v actor=%q", gotJob, gotParams, gotActor)
		}

		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if !out.OK || out.Status != "triggered" || out.QueueID != 17 || out.IntentID != "intent-1" || out.Actor != "human" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("--agent labels trigger as agent actor", func(t *testing.T) {
		t.Parallel()
		var gotActor core.Actor
		r := testRunner(func(_ context.Context, settings Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
			gotActor = settings.Actor
			return core.TriggerOutcome{JobName: "mobile-app", IntentID: "intent-a", QueueID: 18}, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--agent", "DevTeam/Frontend/mobile-app"}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitOK, stdout.String())
		}
		if gotActor != core.ActorAgent {
			t.Fatalf("settings.Actor = %q, want %q", gotActor, core.ActorAgent)
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if !out.OK || out.Status != "triggered" || out.Actor != "agent" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("parameterized trigger passes all params", func(t *testing.T) {
		t.Parallel()
		var gotParams map[string]string
		r := testRunner(func(_ context.Context, _ Settings, _ string, params map[string]string) (core.TriggerOutcome, error) {
			gotParams = params
			return core.TriggerOutcome{JobName: "param-job", IntentID: "intent-2", QueueID: 21}, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{
			"trigger", "--param", "ENV=prod", "-p", "TAG=v1=rc1", "--json", "param-job",
		}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitOK, stdout.String())
		}
		want := map[string]string{"ENV": "prod", "TAG": "v1=rc1"}
		if !maps.Equal(gotParams, want) {
			t.Fatalf("params = %v, want %v", gotParams, want)
		}
	})

	t.Run("queued build with receipt save failure exits 5 with queue_id", func(t *testing.T) {
		t.Parallel()
		r := testRunner(func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
			return core.TriggerOutcome{
				JobName:  "mobile-app",
				IntentID: "intent-3",
				QueueID:  88,
			}, &core.StepError{Step: core.StepTrigger, Err: errors.New("persist accepted queue receipt 88: database is locked")}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "mobile-app"}, &stdout, &stderr)
		if code != ExitQueuedSaveFailed {
			t.Fatalf("code = %d, want %d", code, ExitQueuedSaveFailed)
		}

		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "queued_save_failed" || out.QueueID != 88 || out.IntentID != "intent-3" {
			t.Fatalf("unexpected output: %+v", out)
		}
		if out.Error == nil || out.Error.Code != "queued_save_failed" || !strings.Contains(out.Error.Message, "88") {
			t.Fatalf("unexpected error detail: %+v", out.Error)
		}
	})

	t.Run("timeout during trigger exits 4 as unknown outcome", func(t *testing.T) {
		t.Parallel()
		r := testRunner(func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
			return core.TriggerOutcome{
				JobName:  "slow-job",
				IntentID: "intent-4",
			}, &core.StepError{Step: core.StepTrigger, Err: context.DeadlineExceeded}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--timeout", "100ms", "slow-job"}, &stdout, &stderr)
		if code != ExitUnknown {
			t.Fatalf("code = %d, want %d", code, ExitUnknown)
		}

		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "unknown" || out.IntentID != "intent-4" {
			t.Fatalf("unexpected output: %+v", out)
		}
		if out.Error == nil || out.Error.Code != "trigger_timeout_unknown" {
			t.Fatalf("unexpected error detail: %+v", out.Error)
		}
	})

	t.Run("refused trigger exits 3", func(t *testing.T) {
		t.Parallel()
		r := testRunner(func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
			return core.TriggerOutcome{
				JobName:  "locked-job",
				IntentID: "intent-5",
			}, &core.StepError{Step: core.StepTrigger, Err: errors.New("500 Internal Server Error")}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "locked-job"}, &stdout, &stderr)
		if code != ExitRefused {
			t.Fatalf("code = %d, want %d", code, ExitRefused)
		}

		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "refused" || out.Error == nil || out.Error.Code != "trigger_refused" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("job lookup failure exits 1 even on timeout", func(t *testing.T) {
		t.Parallel()
		r := testRunner(func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
			return core.TriggerOutcome{}, &core.StepError{Step: core.StepGetJob, Err: context.DeadlineExceeded}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "missing-job"}, &stdout, &stderr)
		if code != ExitError {
			t.Fatalf("code = %d, want %d", code, ExitError)
		}

		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "error" || out.Error == nil || out.Error.Code != "job_lookup_failed" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("no-db flag passes override and omits empty intent_id", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name     string
			args     []string
			wantNil  bool
			wantFlag bool
		}{
			{name: "omitted", args: []string{"trigger", "job"}, wantNil: true},
			{name: "enabled", args: []string{"trigger", "--no-db", "job"}, wantFlag: true},
			{name: "explicit true", args: []string{"trigger", "--no-db=true", "job"}, wantFlag: true},
			{name: "explicit false", args: []string{"trigger", "--no-db=false", "job"}, wantFlag: false},
		}

		for _, tc := range cases {
			var gotOpts SettingsOptions
			r := Runner{
				LoadSettings: func(opts SettingsOptions) (Settings, error) {
					gotOpts = opts
					return Settings{
						Server:         serverconfig.ServerConfig{ID: "local"},
						RequestTimeout: 5 * time.Second,
						NoDB:           opts.NoDB != nil && *opts.NoDB,
					}, nil
				},
				TriggerJob: func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
					return core.TriggerOutcome{JobName: "job", QueueID: 9}, nil
				},
			}

			var stdout, stderr bytes.Buffer
			code := r.Run(context.Background(), tc.args, &stdout, &stderr)
			if code != ExitOK {
				t.Fatalf("%s: code = %d, want %d; stdout=%s", tc.name, code, ExitOK, stdout.String())
			}
			if tc.wantNil && gotOpts.NoDB != nil {
				t.Fatalf("%s: got NoDB=%v, want nil", tc.name, *gotOpts.NoDB)
			}
			if !tc.wantNil && (gotOpts.NoDB == nil || *gotOpts.NoDB != tc.wantFlag) {
				t.Fatalf("%s: got NoDB=%v, want %v", tc.name, gotOpts.NoDB, tc.wantFlag)
			}
			if strings.Contains(stdout.String(), `"intent_id"`) {
				t.Fatalf("%s: expected intent_id omitted when empty, got %s", tc.name, stdout.String())
			}
		}
	})

	t.Run("usage errors exit 2", func(t *testing.T) {
		t.Parallel()
		cases := [][]string{
			{"trigger"},
			{"trigger", "a", "b"},
			{"trigger", "--param", "NO_EQUALS", "job"},
			{"trigger", "--param", "=value", "job"},
			{"trigger", "--timeout", "not-a-duration", "job"},
			{"trigger", "--timeout", "0s", "job"},
			{"trigger", "--unknown-flag", "job"},
		}
		for _, args := range cases {
			var stdout, stderr bytes.Buffer
			r := testRunner(func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
				t.Fatalf("TriggerJob should not be called for invalid args %v", args)
				return core.TriggerOutcome{}, nil
			})
			code := r.Run(context.Background(), args, &stdout, &stderr)
			if code != ExitUsage {
				t.Fatalf("args=%v: code = %d, want %d; stdout=%s", args, code, ExitUsage, stdout.String())
			}
		}
	})
}

func testWaitRunner(waitFn func(ctx context.Context, triggerTimeout time.Duration, settings Settings, job string, params map[string]string) (core.TriggerOutcome, core.WaitOutcome, error)) Runner {
	r := testRunner(func(_ context.Context, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, error) {
		panic("TriggerJob should not be called when --wait is set")
	})
	r.TriggerAndWait = waitFn
	return r
}

func TestTriggerWaitContract(t *testing.T) {
	t.Parallel()

	t.Run("success exits 0 with build number and result", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, job string, params map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			if job != "QA/smoke-tests" || params["ENV"] != "ci" {
				t.Fatalf("unexpected job=%q params=%v", job, params)
			}
			trig := core.TriggerOutcome{JobName: "smoke-tests", JobURL: "http://127.0.0.1:8080/job/QA/job/smoke-tests/", IntentID: "intent-w1", QueueID: 41}
			wait := core.WaitOutcome{JobName: "smoke-tests", JobURL: trig.JobURL, IntentID: "intent-w1", QueueID: 41, BuildNumber: 7, BuildURL: trig.JobURL + "7/", Result: "SUCCESS"}
			return trig, wait, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "--agent", "--param", "ENV=ci", "QA/smoke-tests"}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitOK, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if !out.OK || out.Status != "completed" || out.BuildNumber != 7 || out.Result != "SUCCESS" || out.QueueID != 41 || out.Actor != "agent" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("failed build exits 8 with build number and result", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			trig := core.TriggerOutcome{JobName: "flaky-tests", IntentID: "intent-w2", QueueID: 42}
			wait := core.WaitOutcome{JobName: "flaky-tests", IntentID: "intent-w2", QueueID: 42, BuildNumber: 3, Result: "FAILURE"}
			return trig, wait, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "DevTeam/Backend/flaky-tests"}, &stdout, &stderr)
		if code != ExitBuildFailed {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitBuildFailed, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "failed" || out.BuildNumber != 3 || out.Result != "FAILURE" || out.Error == nil || out.Error.Code != "build_failed" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("unstable build exits 8 with build number and result", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			trig := core.TriggerOutcome{JobName: "tests", IntentID: "intent-w3", QueueID: 43}
			wait := core.WaitOutcome{JobName: "tests", IntentID: "intent-w3", QueueID: 43, BuildNumber: 4, Result: "UNSTABLE"}
			return trig, wait, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "tests"}, &stdout, &stderr)
		if code != ExitBuildFailed {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitBuildFailed, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "failed" || out.BuildNumber != 4 || out.Result != "UNSTABLE" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("aborted build exits 9 with build number and result", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			trig := core.TriggerOutcome{JobName: "smoke-tests", IntentID: "intent-w4", QueueID: 44}
			wait := core.WaitOutcome{JobName: "smoke-tests", IntentID: "intent-w4", QueueID: 44, BuildNumber: 9, Result: "ABORTED"}
			return trig, wait, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "smoke-tests"}, &stdout, &stderr)
		if code != ExitBuildAborted {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitBuildAborted, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "aborted" || out.BuildNumber != 9 || out.Result != "ABORTED" || out.Error == nil || out.Error.Code != "build_aborted" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("wait timeout exits 10 and names running build", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			trig := core.TriggerOutcome{JobName: "slow", JobURL: "http://127.0.0.1:8080/job/slow/", IntentID: "intent-w5", QueueID: 45}
			wait := core.WaitOutcome{JobName: "slow", JobURL: trig.JobURL, IntentID: "intent-w5", QueueID: 45, BuildNumber: 12, BuildURL: trig.JobURL + "12/", Building: true}
			return trig, wait, context.DeadlineExceeded
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "--timeout", "100ms", "slow"}, &stdout, &stderr)
		if code != ExitWaitTimeout {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitWaitTimeout, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "timeout" || out.BuildNumber != 12 || out.BuildURL != "http://127.0.0.1:8080/job/slow/12/" || out.QueueID != 45 {
			t.Fatalf("unexpected output: %+v", out)
		}
		if out.Error == nil || out.Error.Code != "wait_timeout" || !strings.Contains(out.Error.Message, "#12") || !strings.Contains(out.Error.Message, "not aborted") {
			t.Fatalf("unexpected error detail: %+v", out.Error)
		}
	})

	t.Run("wait interrupt exits 10 and names running build", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			trig := core.TriggerOutcome{JobName: "slow", JobURL: "http://127.0.0.1:8080/job/slow/", IntentID: "intent-w6", QueueID: 46}
			wait := core.WaitOutcome{JobName: "slow", JobURL: trig.JobURL, IntentID: "intent-w6", QueueID: 46, BuildNumber: 14, BuildURL: trig.JobURL + "14/", Building: true}
			return trig, wait, context.Canceled
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "slow"}, &stdout, &stderr)
		if code != ExitWaitTimeout {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitWaitTimeout, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "interrupted" || out.BuildNumber != 14 || out.BuildURL != "http://127.0.0.1:8080/job/slow/14/" {
			t.Fatalf("unexpected output: %+v", out)
		}
		if out.Error == nil || out.Error.Code != "wait_interrupted" || !strings.Contains(out.Error.Message, "#14") || !strings.Contains(out.Error.Message, "not aborted") {
			t.Fatalf("unexpected error detail: %+v", out.Error)
		}
	})

	t.Run("wait timeout while still queued exits 10 and names queue item", func(t *testing.T) {
		t.Parallel()
		r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
			trig := core.TriggerOutcome{JobName: "queued-job", IntentID: "intent-w7", QueueID: 77}
			wait := core.WaitOutcome{JobName: "queued-job", IntentID: "intent-w7", QueueID: 77}
			return trig, wait, context.DeadlineExceeded
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"trigger", "--wait", "queued-job"}, &stdout, &stderr)
		if code != ExitWaitTimeout {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitWaitTimeout, stdout.String())
		}
		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "timeout" || out.QueueID != 77 || out.BuildNumber != 0 || !strings.Contains(out.Error.Message, "77") {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("trigger errors with --wait preserve exits 3, 4, and 5", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name     string
			outcome  core.TriggerOutcome
			err      error
			wantExit int
		}{
			{
				name:     "refused",
				outcome:  core.TriggerOutcome{JobName: "job", IntentID: "i1"},
				err:      &core.StepError{Step: core.StepTrigger, Err: errors.New("500")},
				wantExit: ExitRefused,
			},
			{
				name:     "timeout unknown",
				outcome:  core.TriggerOutcome{JobName: "job", IntentID: "i2"},
				err:      &core.StepError{Step: core.StepTrigger, Err: context.DeadlineExceeded},
				wantExit: ExitUnknown,
			},
			{
				name:     "queued save failed",
				outcome:  core.TriggerOutcome{JobName: "job", IntentID: "i3", QueueID: 99},
				err:      &core.StepError{Step: core.StepTrigger, Err: errors.New("db locked")},
				wantExit: ExitQueuedSaveFailed,
			},
		}
		for _, tc := range cases {
			r := testWaitRunner(func(_ context.Context, _ time.Duration, _ Settings, _ string, _ map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
				return tc.outcome, core.WaitOutcome{}, tc.err
			})
			var stdout, stderr bytes.Buffer
			code := r.Run(context.Background(), []string{"trigger", "--wait", "job"}, &stdout, &stderr)
			if code != tc.wantExit {
				t.Fatalf("%s: code = %d, want %d; stdout=%s", tc.name, code, tc.wantExit, stdout.String())
			}
		}
	})
}
