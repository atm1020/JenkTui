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
	testImageHash    = "0123456789abcdef"
	leakMarker       = "token=hunter2 at /home/someone/evidence"
	testSeededDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testBaseDigest   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	testImage        = "seeded:" + testImageHash + " (sha256:" + testImageHash + testImageHash + testImageHash + testImageHash + ")"
)

// testLeg is the leg.json of one shard of the run the tests verify.
func testLeg(index int) legRecord {
	return legRecord{
		RunID: "1234", RunAttempt: "2", SHA: "abc123", Shard: fmt.Sprintf("%d/4", index),
		SeededDigest: testSeededDigest, BaseDigest: testBaseDigest,
	}
}

var testVerifyArgs = []string{
	"-shard-count", "4", "-shard-image-hash", testImageHash,
	"-shard-seeded-digest", testSeededDigest, "-shard-base-digest", testBaseDigest,
	"-shard-run-id", "1234", "-shard-run-attempt", "2", "-shard-sha", "abc123",
}

// shardFixture is the summaries a healthy run of four shards uploads, keyed by
// shard index.
func shardFixture(t *testing.T, reg *Registry) map[int]*SuiteReport {
	t.Helper()
	return shardFixtureOf(t, reg, 4)
}

func shardFixtureOf(t *testing.T, reg *Registry, count int) map[int]*SuiteReport {
	t.Helper()
	plan, err := planShards(reg, count, observedWeightsMS)
	if err != nil {
		t.Fatal(err)
	}
	summaries := map[int]*SuiteReport{}
	for _, shard := range plan.Shards {
		report := &SuiteReport{
			RunID: fmt.Sprintf("run-%d", shard.Index), Passed: true,
			BuildMS: 2000, EnvSetupMS: 3000,
			StartedAt: "2027-01-01T00:00:00Z", FinishedAt: "2027-01-01T00:05:00Z",
			DurationMS: int64(shard.Index) * 1000, EvidenceDir: leakMarker,
			Environment: &EnvInfo{
				Image:          testImage,
				JenkinsVersion: "2.568.3",
				StartupFacts:   StartupFacts{StartupMode: "pre-seeded", FixtureImageHash: testImageHash},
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
				res.Skipped, res.DurationMS = true, 0
			case sc.Exception != nil:
				res.ExpectedFailure, res.Error = true, leakMarker
			default:
				res.Passed = true
			}
			selected = append(selected, sc)
			report.Scenarios = append(report.Scenarios, res)
		}
		report.Counts, report.SelectedIDs, report.MissingIDs = computeSuiteCounts(selected, report.Scenarios)
		// A shard of only skipped scenarios builds nothing and starts no Jenkins.
		if !slices.ContainsFunc(selected, func(sc Scenario) bool { return !sc.skips() }) {
			report.DurationMS, report.BuildMS, report.EnvSetupMS, report.Environment = 0, 0, 0, nil
		}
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
		writeLeg(t, shardDir, testLeg(index))
	}
	return dir
}

func writeLeg(t *testing.T, dir string, leg legRecord) {
	t.Helper()
	data, err := json.Marshal(leg)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "leg.json", string(data))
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
	args := append([]string{"-shard-verify", dir, "-shard-result", "success", "-shard-output", output}, testVerifyArgs...)
	code := runCLIWithDeps(t.Context(), args, reg, cliDeps{}, &out, &errOut)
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
			want:  "want exactly two files",
		},
		"empty shard artifact": {
			files: func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "summary-full-shard-1-of-4", "summary.json")); err != nil {
					t.Fatal(err)
				}
			},
			want: "want exactly two files",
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
			summaries: func(_ *testing.T, s map[int]*SuiteReport) {
				s[2].Environment.Image = "other " + testImage[len("seeded:"):]
			},
			want: "shard 2: image differs from shard 1",
		},
		"image without an ID": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[1].Environment.Image = "seeded:tag" },
			want:      "shard 1: does not identify its image",
		},
		"repeated run ID": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[2].RunID = s[1].RunID },
			want:      "shard 2: run ID is missing, malformed or repeated",
		},
		"finished before it started": {
			summaries: func(_ *testing.T, s map[int]*SuiteReport) { s[1].FinishedAt = "2026-01-01T00:00:00Z" },
			want:      "out of order",
		},
		"skip that also passed": {
			summaries: set(skipping, func(r *ScenarioResult) { r.Passed = true }),
			want:      "contradictory outcome",
		},
		"skip that also expected a failure": {
			summaries: set(skipping, func(r *ScenarioResult) { r.ExpectedFailure = true }),
			want:      "contradictory outcome",
		},
		"skip with an error": {
			summaries: set(skipping, func(r *ScenarioResult) { r.Error = "boom" }),
			want:      "contradictory outcome",
		},
		"pass with an error": {
			summaries: set(passing, func(r *ScenarioResult) { r.Error = "boom" }),
			want:      "contradictory outcome",
		},
		"pass that took no time": {
			summaries: set(passing, func(r *ScenarioResult) { r.DurationMS = 0 }),
			want:      "contradictory outcome",
		},
		"no leg record": {
			files: func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "summary-full-shard-1-of-4", "leg.json")); err != nil {
					t.Fatal(err)
				}
			},
			want: "want exactly two files",
		},
		"empty leg record": {
			files: func(t *testing.T, dir string) { write(t, dir, "summary-full-shard-1-of-4/leg.json", "{}") },
			want:  "shard 1: leg.json is not from",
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
			report := verifyTestShards(t, reg, dir, 4, cmp.Or(tc.result, "success"))
			if report.Passed || !strings.Contains(strings.Join(report.Problems, "\n"), tc.want) {
				t.Errorf("passed=%v problems=%q, want %q", report.Passed, report.Problems, tc.want)
			}
		})
	}
}

func verifyTestShards(t *testing.T, reg *Registry, dir string, count int, result string) shardedReport {
	t.Helper()
	leg := testLeg(1)
	report, err := verifyShards(reg, dir, shardExpectation{
		Count: count, ImageHash: testImageHash, SeededDigest: leg.SeededDigest, BaseDigest: leg.BaseDigest,
		RunID: leg.RunID, RunAttempt: leg.RunAttempt, SHA: leg.SHA,
	}, result)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

// Evidence that a passing shard left in an earlier execution must not count.
func TestShardVerifyRejectsOtherExecutions(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	for name, change := range map[string]func(*legRecord){
		"earlier attempt": func(l *legRecord) { l.RunAttempt = "1" },
		"other run":       func(l *legRecord) { l.RunID = "999" },
		"other revision":  func(l *legRecord) { l.SHA = "def456" },
		"other shard":     func(l *legRecord) { l.Shard = "2/4" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeShardDirs(t, shardFixture(t, reg))
			leg := testLeg(1)
			change(&leg)
			writeLeg(t, filepath.Join(dir, "summary-full-shard-1-of-4"), leg)
			report := verifyTestShards(t, reg, dir, 4, "success")
			problems := strings.Join(report.Problems, "\n")
			if report.Passed || len(report.Shards) != 3 || !strings.Contains(problems, "shard 1: leg.json is not from") ||
				!strings.Contains(problems, `"Re-run all jobs"`) {
				t.Errorf("passed=%v shards=%d problems=%q", report.Passed, len(report.Shards), problems)
			}
		})
	}
}

// Removing what a real run always records must turn a passing run into a
// failing one.
func TestShardVerifyRequiresRunRecords(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	for _, path := range []string{
		"run_id", "started_at", "finished_at", "duration_ms", "build_ms", "env_setup_ms", "passed",
		"environment", "environment.image", "environment.jenkins_version", "environment.startup_mode",
		"environment.fixture_image_hash", "counts", "selected_ids", "scenarios",
	} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			dir := writeShardDirs(t, shardFixture(t, reg))
			file := filepath.Join(dir, "summary-full-shard-1-of-4", "summary.json")
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatal(err)
			}
			parent, key := doc, path
			if outer, inner, ok := strings.Cut(path, "."); ok {
				parent, key = doc[outer].(map[string]any), inner
			}
			if _, ok := parent[key]; !ok {
				t.Fatalf("the fixture has no %s to remove", path)
			}
			delete(parent, key)
			data, err = json.Marshal(doc)
			if err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Dir(file), "summary.json", string(data))
			if report := verifyTestShards(t, reg, dir, 4, "success"); report.Passed {
				t.Errorf("passed without %s", path)
			}
		})
	}
}

func TestShardVerifyRejectsBadDigestFlags(t *testing.T) {
	t.Parallel()

	for _, flagName := range []string{"-shard-seeded-digest", "-shard-base-digest"} {
		for _, value := range []string{"", "latest", "sha256:5eed"} {
			args := append([]string{
				"-shard-verify", t.TempDir(), "-shard-result", "success",
				"-shard-output", filepath.Join(t.TempDir(), "summary.json"),
			}, testVerifyArgs...)
			args[slices.Index(args, flagName)+1] = value
			var out, errOut bytes.Buffer
			if code := runCLIWithDeps(t.Context(), args, defaultRegistry(), cliDeps{}, &out, &errOut); code != 2 {
				t.Errorf("%s %q: code=%d err=%q", flagName, value, code, errOut.String())
			}
		}
	}
}

// A shard that booted must prove that it pulled the planned images, and the
// combined report names them.
func TestShardVerifyRequiresPinnedImages(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	other := "sha256:" + strings.Repeat("3", 64)
	for name, change := range map[string]func(*legRecord){
		"nothing recorded": func(l *legRecord) { l.SeededDigest, l.BaseDigest = "", "" },
		"no seeded digest": func(l *legRecord) { l.SeededDigest = "" },
		"no base digest":   func(l *legRecord) { l.BaseDigest = "" },
		"other seeded":     func(l *legRecord) { l.SeededDigest = other },
		"other base":       func(l *legRecord) { l.BaseDigest = other },
		"not a digest":     func(l *legRecord) { l.SeededDigest = "latest" },
		"swapped":          func(l *legRecord) { l.SeededDigest, l.BaseDigest = l.BaseDigest, l.SeededDigest },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := writeShardDirs(t, shardFixture(t, reg))
			leg := testLeg(1)
			change(&leg)
			writeLeg(t, filepath.Join(dir, "summary-full-shard-1-of-4"), leg)
			report := verifyTestShards(t, reg, dir, 4, "success")
			if problems := strings.Join(report.Problems, "\n"); report.Passed ||
				!strings.Contains(problems, "shard 1: leg.json does not prove a boot from the pinned") {
				t.Errorf("passed=%v problems=%q", report.Passed, problems)
			}
		})
	}
	t.Run("combined report", func(t *testing.T) {
		t.Parallel()
		report := verifyTestShards(t, reg, writeShardDirs(t, shardFixture(t, reg)), 4, "success")
		data, err := json.Marshal(report)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{`"seeded_digest":"` + testSeededDigest, `"base_digest":"` + testBaseDigest} {
			if !strings.Contains(string(data), want) {
				t.Errorf("combined report lacks %s", want)
			}
		}
		if text := report.format(); !strings.Contains(text, testSeededDigest) || !strings.Contains(text, testBaseDigest) {
			t.Errorf("markdown does not name the pinned images:\n%s", text)
		}
	})
}

// One scenario per shard makes each registered skip a shard of its own, which
// has no boot to prove.
func TestShardVerifyAcceptsSkipOnlyShards(t *testing.T) {
	t.Parallel()

	reg := defaultRegistry()
	count := len(reg.order)
	summaries := shardFixtureOf(t, reg, count)
	dir := t.TempDir()
	skipOnly := 0
	for index, summary := range summaries {
		if summary.Environment == nil {
			skipOnly++
		}
		shardDir := filepath.Join(dir, fmt.Sprintf("summary-full-shard-%d-of-%d-attempt-2", index, count))
		mkdir(t, dir, filepath.Base(shardDir))
		writeSummaryFile(shardDir, *summary)
		leg := testLeg(index)
		leg.Shard = fmt.Sprintf("%d/%d", index, count)
		writeLeg(t, shardDir, leg)
	}
	if report := verifyTestShards(t, reg, dir, count, "success"); !report.Passed || skipOnly == 0 {
		t.Errorf("passed=%v skip-only=%d problems=%q", report.Passed, skipOnly, report.Problems)
	}
}

func TestShardVerifyFailsWhenNothingWasDownloaded(t *testing.T) {
	t.Parallel()

	output := filepath.Join(t.TempDir(), "summary.json")
	var out, errOut bytes.Buffer
	code := runShardVerify(defaultRegistry(), filepath.Join(t.TempDir(), "absent"),
		shardExpectation{Count: 4, ImageHash: testImageHash, RunID: "1234", RunAttempt: "2", SHA: "abc123"},
		"skipped", output, &out, &errOut)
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
