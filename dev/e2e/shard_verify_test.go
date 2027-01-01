package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	testImageHash = "0123456789abcdef"
	leakMarker    = "token=hunter2 at /home/someone/evidence"
)

// shardFixture is the summaries a healthy run of four shards uploads, keyed by
// shard index.
func shardFixture(t *testing.T, reg *Registry) map[int]*SuiteReport {
	t.Helper()
	plan, err := planShards(reg, 4, observedWeightsMS)
	if err != nil {
		t.Fatal(err)
	}
	summaries := map[int]*SuiteReport{}
	for _, shard := range plan.Shards {
		report := &SuiteReport{
			RunID: fmt.Sprintf("run-%d", shard.Index), Passed: true,
			StartedAt: "2027-01-01T00:00:00Z", FinishedAt: "2027-01-01T00:05:00Z",
			DurationMS: int64(shard.Index) * 1000, EvidenceDir: leakMarker,
			Environment: &EnvInfo{
				Image:        "seeded:" + testImageHash,
				StartupFacts: StartupFacts{StartupMode: "pre-seeded", FixtureImageHash: testImageHash},
			},
		}
		var selected []Scenario
		for _, id := range shard.ScenarioIDs {
			sc := reg.byID[id]
			res := ScenarioResult{
				ID: sc.ID, Suite: sc.Suite, Routes: sc.Routes, DurationMS: 10,
				SkippedChecks: sc.SkippedChecks, Exception: sc.Exception, EvidenceDir: leakMarker,
			}
			switch {
			case sc.skips():
				res.Skipped = true
			case sc.Exception != nil:
				res.ExpectedFailure, res.Error = true, leakMarker
			default:
				res.Passed = true
			}
			selected = append(selected, sc)
			report.Scenarios = append(report.Scenarios, res)
		}
		report.Counts, report.SelectedIDs, report.MissingIDs = computeSuiteCounts(selected, report.Scenarios)
		summaries[shard.Index] = report
	}
	return summaries
}

func writeShardDirs(t *testing.T, summaries map[int]*SuiteReport) string {
	t.Helper()
	dir := t.TempDir()
	for index, summary := range summaries {
		shardDir := filepath.Join(dir, fmt.Sprintf("summary-full-shard-%d-of-4", index))
		if err := os.Mkdir(shardDir, 0o700); err != nil {
			t.Fatal(err)
		}
		writeSummaryFile(shardDir, *summary)
	}
	return dir
}

// findResult returns the first shard and result position matching want.
func findResult(t *testing.T, summaries map[int]*SuiteReport, want func(ScenarioResult) bool) (*SuiteReport, int) {
	t.Helper()
	for index := 1; index <= len(summaries); index++ {
		if i := slices.IndexFunc(summaries[index].Scenarios, want); i >= 0 {
			return summaries[index], i
		}
	}
	t.Fatal("no matching result in the fixture")
	return nil, 0
}

func passing(r ScenarioResult) bool  { return r.Passed }
func skipping(r ScenarioResult) bool { return r.Skipped }
func expected(r ScenarioResult) bool { return r.ExpectedFailure }

func TestShardVerifyCombinesHealthyRun(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	dir := writeShardDirs(t, shardFixture(t, reg))
	output := filepath.Join(t.TempDir(), "summary.json")
	var out, errOut bytes.Buffer
	code := runCLIWithDeps(t.Context(), []string{
		"-shard-verify", dir, "-shard-count", "4", "-shard-image-hash", testImageHash,
		"-shard-result", "success", "-shard-output", output,
	}, reg, cliDeps{}, &out, &errOut)
	if code != 0 {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var combined shardedReport
	if err := json.Unmarshal(data, &combined); err != nil {
		t.Fatal(err)
	}
	c := combined.Counts
	if !combined.Passed || c.Selected != len(reg.order) || c.Missing+c.Failed+c.UnexpectedPass != 0 ||
		c.Skipped == 0 || c.ExpectedFailure == 0 {
		t.Errorf("passed=%v counts=%+v", combined.Passed, c)
	}
	if !slices.Equal(combined.SelectedIDs, reg.scenarioIDs()) {
		t.Errorf("selected = %v, want registration order", combined.SelectedIDs)
	}
	if len(combined.Shards) != 4 || combined.DurationMS != 4000 || !strings.Contains(out.String(), "| 4 | passed | 4000 |") {
		t.Errorf("shards=%d duration=%d report=%q", len(combined.Shards), combined.DurationMS, out.String())
	}
	if strings.Contains(string(data), "hunter2") || strings.Contains(out.String(), "hunter2") {
		t.Errorf("free-form shard text reached the combined result")
	}
	// The coverage reader takes the combined summary like any other.
	if err := writeCoverageReport(&bytes.Buffer{}, "text", output, reg); err != nil {
		t.Errorf("coverage: %v", err)
	}
}

func TestShardVerifyRejects(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	set := func(want func(ScenarioResult) bool, change func(*ScenarioResult)) func(*testing.T, map[int]*SuiteReport) {
		return func(t *testing.T, s map[int]*SuiteReport) {
			report, i := findResult(t, s, want)
			change(&report.Scenarios[i])
		}
	}
	for name, tc := range map[string]struct {
		summaries func(*testing.T, map[int]*SuiteReport)
		files     func(t *testing.T, dir string)
		result    string
		want      string
	}{
		"job failed after passing summaries": {result: "failure", want: `ended as "failure"`},
		"job cancelled":                      {result: "cancelled", want: `ended as "cancelled"`},
		"job skipped":                        {result: "skipped", want: `ended as "skipped"`},
		"missing shard": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { delete(s, 2) },
			want:      "shard 2: no summary",
		},
		"no shards at all": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { clear(s) },
			want:      "shard 4: no summary",
		},
		"duplicate shard": {
			files: func(t *testing.T, dir string) { mkdir(t, dir, "rerun-shard-1-of-4") },
			want:  "shard 1 has more than one summary",
		},
		"shard outside the plan": {
			files: func(t *testing.T, dir string) { mkdir(t, dir, "summary-full-shard-5-of-4") },
			want:  "unexpected shard",
		},
		"shard of another plan": {
			files: func(t *testing.T, dir string) { mkdir(t, dir, "summary-full-shard-1-of-2") },
			want:  "unexpected shard",
		},
		"stray file": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary.json", "{}") },
			want:  `unexpected entry "summary.json"`,
		},
		"extra file beside a summary": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary-full-shard-1-of-4/console.log", "x") },
			want:  "want exactly one file",
		},
		"empty shard artifact": {
			files: func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "summary-full-shard-1-of-4", "summary.json")); err != nil {
					t.Fatal(err)
				}
			},
			want: "want exactly one file",
		},
		"malformed summary": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary-full-shard-1-of-4/summary.json", "{") },
			want:  "not one well-formed",
		},
		"two documents": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary-full-shard-1-of-4/summary.json", "{}{}") },
			want:  "not one well-formed",
		},
		"unknown field": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary-full-shard-1-of-4/summary.json", `{"log":""}`) },
			want:  "not one well-formed",
		},
		"incomplete summary": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary-full-shard-1-of-4/summary.json", "{}") },
			want:  "shard 1: selected scenarios differ",
		},
		"cancelled": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[3].Canceled = true },
			want:      "shard 3: was cancelled",
		},
		"suite error": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[3].Error = "cleanup failed" },
			want:      "shard 3: did not pass",
		},
		"real failure": {
			summaries: set(passing, func(r *ScenarioResult) { r.Passed = false }),
			want:      "is failed, want passed",
		},
		"unexpected skip": {
			summaries: set(passing, func(r *ScenarioResult) { r.Passed, r.Skipped = false, true }),
			want:      "is skipped, want passed",
		},
		"expected failure that passed": {
			summaries: set(expected, func(r *ScenarioResult) { r.Passed, r.ExpectedFailure = true, false }),
			want:      "want expected-failure",
		},
		"registered skip that ran": {
			summaries: set(skipping, func(r *ScenarioResult) { r.Passed, r.Skipped = true, false }),
			want:      "is passed, want skipped",
		},
		"unregistered skipped check": {
			summaries: set(passing, func(r *ScenarioResult) { r.SkippedChecks = []SkippedCheck{{Check: "invented"}} }),
			want:      "skipped checks differ",
		},
		"missing scenario": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[1].Scenarios = s[1].Scenarios[1:] },
			want:      "has no result",
		},
		"duplicate scenario": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[1].Scenarios = append(s[1].Scenarios, s[1].Scenarios[0]) },
			want:      "is reported twice",
		},
		"scenario from another shard": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[1].Scenarios = append(s[1].Scenarios, s[2].Scenarios[0]) },
			want:      "shard 1: unexpected scenario",
		},
		"different assignment": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { slices.Reverse(s[1].SelectedIDs) },
			want:      "selected scenarios differ",
		},
		"wrong counts": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[1].Counts.Passed++ },
			want:      "counts do not match",
		},
		"cold start": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[2].Environment.StartupMode = "cold" },
			want:      "shard 2: did not start pre-seeded",
		},
		"stale image": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[2].Environment.FixtureImageHash = "feed" },
			want:      "shard 2: did not start pre-seeded",
		},
		"no environment": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[2].Environment = nil },
			want:      "shard 2: did not start pre-seeded",
		},
		"different image": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[2].Environment.Image = "other" },
			want:      "shard 2: image differs from shard 1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			summaries := shardFixture(t, reg)
			if tc.summaries != nil {
				tc.summaries(t, summaries)
			}
			dir := writeShardDirs(t, summaries)
			if tc.files != nil {
				tc.files(t, dir)
			}
			report, err := verifyShards(reg, dir, 4, testImageHash, cmp.Or(tc.result, "success"))
			if err != nil {
				t.Fatal(err)
			}
			if report.Passed || !strings.Contains(strings.Join(report.Problems, "\n"), tc.want) {
				t.Errorf("passed=%v problems=%q, want %q", report.Passed, report.Problems, tc.want)
			}
		})
	}
}

func TestShardVerifyFailsWhenNothingWasDownloaded(t *testing.T) {
	t.Parallel()

	output := filepath.Join(t.TempDir(), "summary.json")
	var out, errOut bytes.Buffer
	code := runShardVerify(defaultRegistry(), filepath.Join(t.TempDir(), "absent"), 4, testImageHash, "skipped", output, &out, &errOut)
	if code != 1 || !strings.Contains(out.String(), "Sharded E2E run failed") {
		t.Fatalf("code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	if _, err := os.Stat(output); err != nil {
		t.Errorf("no combined summary: %v", err)
	}
}

func mkdir(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
