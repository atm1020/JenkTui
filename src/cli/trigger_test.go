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

func testRunner(triggerFn func(ctx context.Context, settings Settings, job string, params map[string]string) (core.TriggerOutcome, error)) Runner {
	return Runner{
		LoadSettings: func(serverID string) (Settings, error) {
			id := serverID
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
			}, nil
		},
		TriggerJob: triggerFn,
	}
}

func TestTriggerContract(t *testing.T) {
	t.Parallel()

	t.Run("plain trigger succeeds", func(t *testing.T) {
		t.Parallel()
		var gotJob string
		var gotParams map[string]string
		r := testRunner(func(_ context.Context, _ Settings, job string, params map[string]string) (core.TriggerOutcome, error) {
			gotJob = job
			gotParams = params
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
		if gotJob != "DevTeam/Frontend/mobile-app" || len(gotParams) != 0 {
			t.Fatalf("job=%q params=%v", gotJob, gotParams)
		}

		var out TriggerOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if !out.OK || out.Status != "triggered" || out.QueueID != 17 || out.IntentID != "intent-1" || out.Actor != "agent" {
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
