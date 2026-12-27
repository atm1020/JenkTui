package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/serverconfig"
)

func testAbortRunner(abortFn func(ctx context.Context, settings Settings, job, buildID string) (AbortOutcome, error)) Runner {
	return Runner{
		LoadSettings: func(opts SettingsOptions) (Settings, error) {
			id := opts.ServerID
			if id == "" {
				id = "local"
			}
			noDB := opts.NoDB != nil && *opts.NoDB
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
				NoDB:           noDB,
			}, nil
		},
		AbortBuild: abortFn,
	}
}

func TestAbortContract(t *testing.T) {
	t.Parallel()

	t.Run("running build stops and exits 0", func(t *testing.T) {
		t.Parallel()
		var gotJob, gotBuild, gotServer string
		r := testAbortRunner(func(_ context.Context, settings Settings, job, buildID string) (AbortOutcome, error) {
			gotServer = settings.Server.ID
			gotJob = job
			gotBuild = buildID
			return AbortOutcome{
				JobName: "long-running-scan",
				JobURL:  "http://127.0.0.1:8080/job/Ops/job/Monitoring/job/long-running-scan/",
			}, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "--server", "ci", "--timeout", "10s", "--json", "Ops/Monitoring/long-running-scan", "42"}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("code = %d, want %d; stdout=%s stderr=%s", code, ExitOK, stdout.String(), stderr.String())
		}
		if gotServer != "ci" || gotJob != "Ops/Monitoring/long-running-scan" || gotBuild != "42" {
			t.Fatalf("got server=%q job=%q build=%q", gotServer, gotJob, gotBuild)
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if !out.OK || out.Status != "aborted" || out.ServerID != "ci" || out.Job != "long-running-scan" || out.Build != "42" || out.JobURL == "" || out.Error != nil {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("finished build exits 6 with clear JSON", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{
				JobName: "smoke-tests",
				JobURL:  "http://127.0.0.1:8080/job/QA/job/smoke-tests/",
			}, core.ErrBuildFinished
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "QA/smoke-tests", "7"}, &stdout, &stderr)
		if code != ExitBuildFinished {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitBuildFinished, stdout.String())
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "finished" || out.Build != "7" || out.Job != "smoke-tests" {
			t.Fatalf("unexpected output: %+v", out)
		}
		if out.Error == nil || out.Error.Code != "build_finished" || !strings.Contains(out.Error.Message, "finished") {
			t.Fatalf("unexpected error detail: %+v", out.Error)
		}
	})

	t.Run("unknown build (ErrBuildNotFound) exits 7 with clear JSON", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{
				JobName: "smoke-tests",
				JobURL:  "http://127.0.0.1:8080/job/QA/job/smoke-tests/",
			}, &core.StepError{Step: core.StepGetBuild, Err: core.ErrBuildNotFound}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "QA/smoke-tests", "99999"}, &stdout, &stderr)
		if code != ExitBuildNotFound {
			t.Fatalf("code = %d, want %d; stdout=%s", code, ExitBuildNotFound, stdout.String())
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "not_found" || out.Build != "99999" || out.Job != "smoke-tests" {
			t.Fatalf("unexpected output: %+v", out)
		}
		if out.Error == nil || out.Error.Code != "build_not_found" || !strings.Contains(out.Error.Message, "99999") {
			t.Fatalf("unexpected error detail: %+v", out.Error)
		}
	})

	t.Run("refused stop exits 3", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{JobName: "locked-job"}, core.ErrStopRefused
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "locked-job", "12"}, &stdout, &stderr)
		if code != ExitRefused {
			t.Fatalf("code = %d, want %d", code, ExitRefused)
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "refused" || out.Error == nil || out.Error.Code != "abort_refused" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("job lookup failure exits 1", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{}, &core.StepError{Step: core.StepGetJob, Err: errors.New("404")}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "QA/missing", "1"}, &stdout, &stderr)
		if code != ExitError {
			t.Fatalf("code = %d, want %d", code, ExitError)
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "error" || out.Error == nil || out.Error.Code != "job_lookup_failed" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("non-404 build lookup failure exits 1", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{JobName: "smoke-tests"}, &core.StepError{Step: core.StepGetBuild, Err: errors.New("500")}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "QA/smoke-tests", "7"}, &stdout, &stderr)
		if code != ExitError {
			t.Fatalf("code = %d, want %d", code, ExitError)
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "error" || out.Error == nil || out.Error.Code != "build_lookup_failed" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("stop timeout exits 4 as unknown outcome", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{JobName: "slow-job"}, &core.StepError{Step: core.StepStopBuild, Err: context.DeadlineExceeded}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "--timeout", "100ms", "slow-job", "3"}, &stdout, &stderr)
		if code != ExitUnknown {
			t.Fatalf("code = %d, want %d", code, ExitUnknown)
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "unknown" || out.Error == nil || out.Error.Code != "abort_timeout_unknown" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("StepParseBuildID exits 2", func(t *testing.T) {
		t.Parallel()
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
			return AbortOutcome{JobName: "smoke-tests"}, &core.StepError{Step: core.StepParseBuildID, Err: errors.New("invalid build id")}
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "smoke-tests", "7"}, &stdout, &stderr)
		if code != ExitUsage {
			t.Fatalf("code = %d, want %d", code, ExitUsage)
		}

		var out AbortOutput
		if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
			t.Fatalf("invalid JSON %q: %v", stdout.String(), err)
		}
		if out.OK || out.Status != "usage_error" || out.Error == nil || out.Error.Code != "usage_error" {
			t.Fatalf("unexpected output: %+v", out)
		}
	})

	t.Run("usage errors exit 2", func(t *testing.T) {
		t.Parallel()
		cases := [][]string{
			{"abort"},
			{"abort", "job"},
			{"abort", "job", "1", "extra"},
			{"abort", "", "1"},
			{"abort", "job", "latest"},
			{"abort", "job", "0"},
			{"abort", "job", "-5"},
			{"abort", "--timeout", "not-a-duration", "job", "1"},
			{"abort", "--timeout", "0s", "job", "1"},
			{"abort", "--unknown-flag", "job", "1"},
		}
		for _, args := range cases {
			var stdout, stderr bytes.Buffer
			r := testAbortRunner(func(_ context.Context, _ Settings, _ string, _ string) (AbortOutcome, error) {
				t.Fatalf("AbortBuild should not be called for invalid args %v", args)
				return AbortOutcome{}, nil
			})
			code := r.Run(context.Background(), args, &stdout, &stderr)
			if code != ExitUsage {
				t.Fatalf("args=%v: code = %d, want %d; stdout=%s", args, code, ExitUsage, stdout.String())
			}
			var got ErrorOutput
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("args=%v: invalid JSON %q: %v", args, stdout.String(), err)
			}
			if got.OK || got.Status != "usage_error" || got.Error.Code != "usage_error" {
				t.Fatalf("args=%v: unexpected output: %+v", args, got)
			}
		}
	})

	t.Run("leading zeros normalized in build number", func(t *testing.T) {
		t.Parallel()
		var gotBuild string
		r := testAbortRunner(func(_ context.Context, _ Settings, _ string, buildID string) (AbortOutcome, error) {
			gotBuild = buildID
			return AbortOutcome{JobName: "smoke-tests"}, nil
		})

		var stdout, stderr bytes.Buffer
		code := r.Run(context.Background(), []string{"abort", "smoke-tests", "042"}, &stdout, &stderr)
		if code != ExitOK || gotBuild != "42" {
			t.Fatalf("code=%d gotBuild=%q; want code=0 build=\"42\"", code, gotBuild)
		}
	})

	t.Run("abort --help exits 0 and names abort", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		code := Run(context.Background(), []string{"abort", "--help"}, &stdout, &stderr)
		if code != ExitOK {
			t.Fatalf("code = %d, want %d", code, ExitOK)
		}
		if !strings.Contains(stderr.String(), "jenktui-cli abort") {
			t.Fatalf("help output missing abort usage: %q", stderr.String())
		}
	})
}
