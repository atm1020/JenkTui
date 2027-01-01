package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// shardDirPattern matches the directory of one downloaded shard summary.
var shardDirPattern = regexp.MustCompile(`-shard-([1-9][0-9]*)-of-([1-9][0-9]*)$`)

// shardedReport is the combined result of a sharded run. It reads as a
// SuiteReport, so the summary and coverage readers accept it.
type shardedReport struct {
	SuiteReport
	Shards   []shardResult `json:"shards"`
	Problems []string      `json:"problems,omitempty"`
}

type shardResult struct {
	Index            int         `json:"index"`
	Passed           bool        `json:"passed"`
	DurationMS       int64       `json:"duration_ms"`
	BuildMS          int64       `json:"build_ms"`
	EnvSetupMS       int64       `json:"env_setup_ms"`
	Counts           SuiteCounts `json:"counts"`
	ScenarioIDs      []string    `json:"scenario_ids"`
	Image            string      `json:"image,omitempty"`
	JenkinsVersion   string      `json:"jenkins_version,omitempty"`
	StartupMode      string      `json:"startup_mode,omitempty"`
	FixtureImageHash string      `json:"fixture_image_hash,omitempty"`
}

// verifyShards checks that the shard jobs succeeded and that dir holds exactly
// one passing summary for every shard of the plan, and combines them. Error text and evidence paths from a summary
// are never copied into the result.
func verifyShards(reg *Registry, dir string, count int, imageHash, jobResult string) (shardedReport, error) {
	plan, err := planShards(reg, count, observedWeightsMS)
	if err != nil {
		return shardedReport{}, err
	}
	full, err := reg.Select(Selection{Suite: FullSuiteName})
	if err != nil {
		return shardedReport{}, err
	}
	declared := make(map[string]Scenario, len(full))
	for _, sc := range full {
		declared[sc.ID] = sc
	}

	report := shardedReport{SuiteReport: SuiteReport{RunID: fmt.Sprintf("sharded-%d", count)}}
	problem := func(format string, args ...any) {
		report.Problems = append(report.Problems, fmt.Sprintf(format, args...))
	}

	// A job can fail after its shard wrote a passing summary.
	if jobResult != "success" {
		problem("the shard jobs ended as %q, not success", jobResult)
	}

	found := map[int]string{}
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return shardedReport{}, err
	}
	for _, entry := range entries {
		match := shardDirPattern.FindStringSubmatch(entry.Name())
		if match == nil || !entry.IsDir() {
			problem("unexpected entry %q", entry.Name())
			continue
		}
		index, _ := strconv.Atoi(match[1])
		switch {
		case match[2] != strconv.Itoa(count) || index > count:
			problem("unexpected shard %q in a plan of %d", entry.Name(), count)
		case found[index] != "":
			problem("shard %d has more than one summary", index)
		default:
			found[index] = filepath.Join(dir, entry.Name())
		}
	}

	results := map[string]ScenarioResult{}
	for _, shard := range plan.Shards {
		if found[shard.Index] == "" {
			problem("shard %d: no summary", shard.Index)
			continue
		}
		summary, err := readShardSummary(found[shard.Index])
		if err != nil {
			problem("shard %d: %v", shard.Index, err)
			continue
		}
		before := len(report.Problems)
		fail := func(format string, args ...any) {
			problem("shard %d: "+format, append([]any{shard.Index}, args...)...)
		}
		if summary.Canceled {
			fail("was cancelled")
		}
		if !summary.Passed || summary.Error != "" {
			fail("did not pass")
		}
		if !slices.Equal(summary.SelectedIDs, shard.ScenarioIDs) {
			fail("selected scenarios differ from the plan")
		}
		if len(summary.MissingIDs) > 0 {
			fail("reports missing scenarios")
		}

		seen := map[string]bool{}
		for _, res := range summary.Scenarios {
			sc, known := declared[res.ID]
			switch {
			case !known || !slices.Contains(shard.ScenarioIDs, res.ID):
				fail("unexpected scenario %q", res.ID)
				continue
			case seen[res.ID]:
				fail("scenario %q is reported twice", res.ID)
				continue
			}
			seen[res.ID] = true

			want := coveragePassed
			if sc.skips() {
				want = coverageSkipped
			} else if sc.Exception != nil {
				want = coverageExpectedFailure
			}
			if got := res.status(); got != want {
				fail("scenario %q is %s, want %s", res.ID, got, want)
			}
			var checks []SkippedCheck
			for _, check := range sc.SkippedChecks {
				if slices.ContainsFunc(res.SkippedChecks, func(c SkippedCheck) bool { return c.Check == check.Check }) {
					checks = append(checks, check)
				}
			}
			if len(checks) != len(res.SkippedChecks) || (want == coveragePassed && len(checks) != len(sc.SkippedChecks)) {
				fail("scenario %q skipped checks differ from its registration", res.ID)
			}
			results[res.ID] = ScenarioResult{
				ID: sc.ID, Suite: sc.Suite, Routes: sc.Routes,
				Passed: res.Passed, Skipped: res.Skipped, ExpectedFailure: res.ExpectedFailure,
				Exception: sc.Exception, SkippedChecks: checks, DurationMS: res.DurationMS,
			}
		}
		for _, id := range shard.ScenarioIDs {
			if !seen[id] {
				fail("scenario %q has no result", id)
			}
		}

		selected := make([]Scenario, len(shard.ScenarioIDs))
		for i, id := range shard.ScenarioIDs {
			selected[i] = declared[id]
		}
		counts, _, _ := computeSuiteCounts(selected, summary.Scenarios)
		if counts != summary.Counts {
			fail("counts do not match its scenario results")
		}

		result := shardResult{
			Index: shard.Index, DurationMS: summary.DurationMS, BuildMS: summary.BuildMS,
			EnvSetupMS: summary.EnvSetupMS, Counts: counts, ScenarioIDs: shard.ScenarioIDs,
		}
		// A shard of only skipped scenarios starts no Jenkins.
		if env := summary.Environment; env != nil {
			result.Image, result.JenkinsVersion = env.Image, env.JenkinsVersion
			result.StartupMode, result.FixtureImageHash = env.StartupMode, env.FixtureImageHash
		}
		if slices.ContainsFunc(selected, func(sc Scenario) bool { return !sc.skips() }) {
			if result.StartupMode != "pre-seeded" || result.FixtureImageHash != imageHash {
				fail("did not start pre-seeded from fixture image hash %s", imageHash)
			}
			if i := slices.IndexFunc(report.Shards, func(s shardResult) bool { return s.Image != "" }); i >= 0 &&
				report.Shards[i].Image != result.Image {
				fail("image differs from shard %d", report.Shards[i].Index)
			}
		}
		result.Passed = len(report.Problems) == before
		report.Shards = append(report.Shards, result)

		report.Canceled = report.Canceled || summary.Canceled
		// Shards run side by side, so the slowest one stands for the run.
		report.DurationMS = max(report.DurationMS, summary.DurationMS)
		report.BuildMS = max(report.BuildMS, summary.BuildMS)
		report.EnvSetupMS = max(report.EnvSetupMS, summary.EnvSetupMS)
		if report.StartedAt == "" || summary.StartedAt < report.StartedAt {
			report.StartedAt = summary.StartedAt
		}
		report.FinishedAt = max(report.FinishedAt, summary.FinishedAt)
	}

	for _, sc := range full {
		if res, ok := results[sc.ID]; ok {
			report.Scenarios = append(report.Scenarios, res)
		}
	}
	report.Counts, report.SelectedIDs, report.MissingIDs = computeSuiteCounts(full, report.Scenarios)
	report.Passed = len(report.Problems) == 0
	if !report.Passed {
		report.Error = fmt.Sprintf("sharded run failed verification with %d problem(s)", len(report.Problems))
	}
	return report, nil
}

// readShardSummary reads the summary.json that must be alone in dir.
func readShardSummary(dir string) (SuiteReport, error) {
	var summary SuiteReport
	entries, err := os.ReadDir(dir)
	if err != nil {
		return summary, errors.New("cannot read its directory")
	}
	if len(entries) != 1 || entries[0].Name() != "summary.json" || !entries[0].Type().IsRegular() {
		return summary, errors.New("want exactly one file, summary.json")
	}
	f, err := os.Open(filepath.Join(dir, "summary.json"))
	if err != nil {
		return summary, errors.New("cannot open summary.json")
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&summary); err != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return summary, errors.New("summary.json is not one well-formed suite summary")
	}
	return summary, nil
}

// format renders the run report as Markdown.
func (r shardedReport) format() string {
	var b strings.Builder
	verdict := func(passed bool) string {
		if passed {
			return "passed"
		}
		return "failed"
	}
	fmt.Fprintf(&b, "### Sharded E2E run %s\n\n%s\n\nSlowest shard suite time: %dms.\n\n",
		verdict(r.Passed), formatSuiteCounts(r.Counts), r.DurationMS)
	b.WriteString("| Shard | Verdict | Suite ms | Build ms | Jenkins setup ms | Counts |\n| --- | --- | --- | --- | --- | --- |\n")
	for _, s := range r.Shards {
		fmt.Fprintf(&b, "| %d | %s | %d | %d | %d | %s |\n", s.Index,
			verdict(s.Passed), s.DurationMS, s.BuildMS, s.EnvSetupMS,
			formatSuiteCounts(s.Counts))
	}
	for _, p := range r.Problems {
		fmt.Fprintf(&b, "\n- %s", p)
	}
	b.WriteString("\n")
	return b.String()
}

// runShardVerify writes the combined summary and report of a sharded run. The
// exit code is the verdict.
func runShardVerify(reg *Registry, dir string, count int, imageHash, jobResult, output string, stdout, stderr io.Writer) int {
	report, err := verifyShards(reg, dir, count, imageHash, jobResult)
	if err != nil {
		fmt.Fprintf(stderr, "e2e: shard verify: %v\n", err)
		return 2
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = os.WriteFile(output, append(data, '\n'), 0o600)
	}
	if err != nil {
		fmt.Fprintf(stderr, "e2e: shard verify: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, report.format())
	if !report.Passed {
		return 1
	}
	return 0
}
