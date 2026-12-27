package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/cli"
	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/serverconfig"
)

func fakeLogSettings(opts cli.SettingsOptions) (cli.Settings, error) {
	return cli.Settings{
		Server:         serverconfig.ServerConfig{ID: "local", JenkinsURL: "http://127.0.0.1:8080"},
		DataDir:        "/tmp/unused",
		RequestTimeout: 5 * time.Second,
		NoDB:           opts.NoDB != nil && *opts.NoDB,
	}, nil
}

func TestLogSearchJSONContract(t *testing.T) {
	var gotOpts core.LogSearchOptions
	var gotJob, gotBuild string
	runner := cli.Runner{
		LoadSettings: fakeLogSettings,
		SearchBuildLog: func(ctx context.Context, settings cli.Settings, job, buildID string, opts core.LogSearchOptions) (core.LogSearchResult, error) {
			gotJob, gotBuild, gotOpts = job, buildID, opts
			return core.LogSearchResult{
				JobName:    "flaky-tests",
				JobURL:     "http://127.0.0.1:8080/job/QA/job/flaky-tests/",
				BuildID:    "4",
				Source:     core.LogSourceProgressiveHTML,
				TotalLines: 20,
				Query:      opts.Query,
				Context:    opts.Context,
				Matches: []core.LogSearchMatch{
					{
						Line:      12,
						Text:      "FAILURE: TestUserAuth",
						StageID:   "10",
						StageName: "Test",
						Before:    []core.LogLine{{Line: 11, Text: "Running tests..."}},
						After:     []core.LogLine{{Line: 13, Text: "exit 1"}},
					},
				},
			}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	code := runner.Run(context.Background(), []string{"log", "--search", "FAILURE:", "-C", "1", "-i", "--max-matches", "10", "QA/flaky-tests", "4"}, &stdout, &stderr)
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, want 0; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if gotJob != "QA/flaky-tests" || gotBuild != "4" || !gotOpts.CaseInsensitive || gotOpts.Context != 1 || gotOpts.MaxMatches != 10 {
		t.Fatalf("unexpected call args: job=%q build=%q opts=%+v", gotJob, gotBuild, gotOpts)
	}

	var out cli.LogSearchOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode json: %v\nraw: %s", err, stdout.String())
	}
	if !out.OK || out.Mode != "search" || out.MatchCount != 1 || len(out.Matches) != 1 || out.Matches[0].StageName != "Test" {
		t.Fatalf("unexpected output: %+v", out)
	}
}

func TestLogFailedStageJSONContract(t *testing.T) {
	runner := cli.Runner{
		LoadSettings: fakeLogSettings,
		GetFailedStageLog: func(ctx context.Context, settings cli.Settings, job, buildID string) (core.StageLogResult, error) {
			return core.StageLogResult{
				JobName:      "flaky-tests",
				BuildID:      "4",
				BuildStatus:  "FAILED",
				Source:       core.LogSourceProgressiveHTML,
				TotalLines:   20,
				Stage:        core.StageSummary{ID: "10", Name: "Test", Status: "FAILED"},
				FailedStages: []core.StageSummary{{ID: "10", Name: "Test", Status: "FAILED"}},
				Lines:        []core.LogLine{{Line: 12, Text: "FAILURE: TestUserAuth"}},
			}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	code := runner.Run(context.Background(), []string{"log", "--failed-stage", "QA/flaky-tests", "4"}, &stdout, &stderr)
	if code != cli.ExitOK {
		t.Fatalf("exit = %d, want 0; stdout=%s", code, stdout.String())
	}

	var out cli.StageLogOutput
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if !out.OK || out.Mode != "failed_stage" || out.Stage.Name != "Test" || out.LineCount != 1 {
		t.Fatalf("unexpected output: %+v", out)
	}
}

func TestLogStageAndOutsideJSONContract(t *testing.T) {
	runner := cli.Runner{
		LoadSettings: fakeLogSettings,
		GetStageLog: func(ctx context.Context, settings cli.Settings, job, buildID, stage string) (core.StageLogResult, error) {
			return core.StageLogResult{
				JobName: "flaky-tests",
				BuildID: "4",
				Stage:   core.StageSummary{ID: "5", Name: "Build", Status: "SUCCESS"},
				Lines:   []core.LogLine{{Line: 3, Text: "Building..."}},
			}, nil
		},
		GetOutsideStageLog: func(ctx context.Context, settings cli.Settings, job, buildID string) (core.OutsideLogResult, error) {
			return core.OutsideLogResult{
				JobName:      "flaky-tests",
				BuildID:      "4",
				Source:       core.LogSourceProgressiveHTML,
				TotalLines:   20,
				OutsideLines: 2,
				Regions: []core.OutsideLogRegion{
					{Region: core.OutsideRegionPreStage, StartLine: 1, EndLine: 1, Lines: []core.LogLine{{Line: 1, Text: "Started by user admin"}}},
					{Region: core.OutsideRegionPostStage, StartLine: 20, EndLine: 20, Lines: []core.LogLine{{Line: 20, Text: "Finished: FAILURE"}}},
				},
			}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	code := runner.Run(context.Background(), []string{"log", "--stage", "Build", "QA/flaky-tests", "4"}, &stdout, &stderr)
	if code != cli.ExitOK {
		t.Fatalf("stage exit = %d, want 0; stdout=%s", code, stdout.String())
	}
	var stageOut cli.StageLogOutput
	if err := json.Unmarshal(stdout.Bytes(), &stageOut); err != nil {
		t.Fatalf("decode stage json: %v", err)
	}
	if stageOut.Mode != "stage" || stageOut.Stage.Name != "Build" || stageOut.LineCount != 1 {
		t.Fatalf("unexpected stage output: %+v", stageOut)
	}

	stdout.Reset()
	code = runner.Run(context.Background(), []string{"log", "--outside", "QA/flaky-tests", "4"}, &stdout, &stderr)
	if code != cli.ExitOK {
		t.Fatalf("outside exit = %d, want 0; stdout=%s", code, stdout.String())
	}
	var outOut cli.OutsideLogOutput
	if err := json.Unmarshal(stdout.Bytes(), &outOut); err != nil {
		t.Fatalf("decode outside json: %v", err)
	}
	if outOut.Mode != "outside" || outOut.OutsideLines != 2 || len(outOut.Regions) != 2 {
		t.Fatalf("unexpected outside output: %+v", outOut)
	}
}

func TestLogUsageAndErrorCodes(t *testing.T) {
	runner := cli.Runner{
		LoadSettings: fakeLogSettings,
		GetFailedStageLog: func(ctx context.Context, settings cli.Settings, job, buildID string) (core.StageLogResult, error) {
			return core.StageLogResult{}, &core.StepError{Step: core.StepGetStages, Err: core.ErrNoFailedStage}
		},
		GetStageLog: func(ctx context.Context, settings cli.Settings, job, buildID, stage string) (core.StageLogResult, error) {
			return core.StageLogResult{}, &core.StepError{Step: core.StepGetStages, Err: core.ErrStageNotFound}
		},
		SearchBuildLog: func(ctx context.Context, settings cli.Settings, job, buildID string, opts core.LogSearchOptions) (core.LogSearchResult, error) {
			return core.LogSearchResult{}, &core.StepError{Step: core.StepGetBuild, Err: errors.New("404")}
		},
	}

	cases := []struct {
		name     string
		args     []string
		wantExit int
		wantCode string
	}{
		{"missing args", []string{"log"}, cli.ExitUsage, "usage_error"},
		{"missing build", []string{"log", "--outside", "QA/job"}, cli.ExitUsage, "usage_error"},
		{"missing mode", []string{"log", "QA/job", "1"}, cli.ExitUsage, "usage_error"},
		{"conflicting modes", []string{"log", "--failed-stage", "--outside", "QA/job", "1"}, cli.ExitUsage, "usage_error"},
		{"invalid regex", []string{"log", "--search", "[", "--regex", "QA/job", "1"}, cli.ExitUsage, "usage_error"},
		{"negative context", []string{"log", "--search", "err", "--context", "-1", "QA/job", "1"}, cli.ExitUsage, "usage_error"},
		{"no failed stage", []string{"log", "--failed-stage", "QA/job", "1"}, cli.ExitError, "no_failed_stage"},
		{"stage not found", []string{"log", "--stage", "Nope", "QA/job", "1"}, cli.ExitError, "stage_not_found"},
		{"build lookup failed", []string{"log", "--search", "err", "QA/job", "99"}, cli.ExitError, "build_lookup_failed"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runner.Run(context.Background(), tc.args, &stdout, &stderr)
			if code != tc.wantExit {
				t.Fatalf("exit = %d, want %d; stdout=%s", code, tc.wantExit, stdout.String())
			}
			var out cli.ErrorOutput
			if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
				t.Fatalf("decode error json: %v\nraw: %s", err, stdout.String())
			}
			if out.OK || out.Error.Code != tc.wantCode {
				t.Fatalf("got ok=%v code=%q, want ok=false code=%q", out.OK, out.Error.Code, tc.wantCode)
			}
		})
	}
}
