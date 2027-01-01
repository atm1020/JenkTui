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
	"time"
)

// shardDirPattern matches the directory of one downloaded shard. The attempt in
// the name only keeps artifacts apart; leg.json is what is checked.
var shardDirPattern = regexp.MustCompile(`-shard-([1-9][0-9]*)-of-([1-9][0-9]*)(?:-attempt-[1-9][0-9]*)?$`)

// digestPattern matches a registry manifest digest.
var digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// imagePattern matches the image a suite reports: its reference and local ID.
var imagePattern = regexp.MustCompile(` \(sha256:[0-9a-f]{64}\)$`)

// shardExpectation is what the shards of one run must prove.
type shardExpectation struct {
	Count      int    `json:"shard_count"`
	ImageHash  string `json:"image_hash"`
	RunID      string `json:"run_id"`
	RunAttempt string `json:"run_attempt"`
	SHA        string `json:"sha"`
	// The registry digests that every shard had to pull.
	SeededDigest string `json:"seeded_digest"`
	BaseDigest   string `json:"base_digest"`
}

// legRecord is the leg.json that run-live.sh writes next to a shard summary. It
// names the job execution that produced the summary. seeded-image.sh verify adds
// the digests once it has proved that the suite booted the images behind them.
type legRecord struct {
	RunID      string `json:"run_id"`
	RunAttempt string `json:"run_attempt"`
	SHA        string `json:"sha"`
	Shard      string `json:"shard"`

	SeededDigest string `json:"seeded_digest,omitempty"`
	BaseDigest   string `json:"base_digest,omitempty"`
}

// shardedReport is the combined result of a sharded run. It reads as a
// SuiteReport, so the summary and coverage readers accept it.
type shardedReport struct {
	SuiteReport
	Expected shardExpectation `json:"provenance"`
	Shards   []shardResult    `json:"shards"`
	Problems []string         `json:"problems,omitempty"`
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
// one complete, passing summary for every shard of the plan, each produced by
// the expected run, attempt and revision, and combines them. Error text and
// evidence paths from a summary are never copied into the result.
func verifyShards(reg *Registry, dir string, want shardExpectation, jobResult string) (shardedReport, error) {
	count := want.Count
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

	report := shardedReport{SuiteReport: SuiteReport{RunID: fmt.Sprintf("sharded-%d", count)}, Expected: want}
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
	runIDs := map[string]bool{}
	stale := false
	for _, shard := range plan.Shards {
		if found[shard.Index] == "" {
			problem("shard %d: no summary", shard.Index)
			stale = true
			continue
		}
		summary, leg, err := readShard(found[shard.Index])
		if err != nil {
			problem("shard %d: %v", shard.Index, err)
			stale = true
			continue
		}
		// A summary from another job execution is not read any further.
		ran := legRecord{RunID: want.RunID, RunAttempt: want.RunAttempt, SHA: want.SHA, Shard: fmt.Sprintf("%d/%d", shard.Index, count)}
		pinned := legRecord{SeededDigest: leg.SeededDigest, BaseDigest: leg.BaseDigest}
		leg.SeededDigest, leg.BaseDigest = "", ""
		if leg != ran {
			problem("shard %d: leg.json is not from run %s attempt %s at %s", shard.Index, want.RunID, want.RunAttempt, want.SHA)
			stale = true
			continue
		}
		before := len(report.Problems)
		fail := func(format string, args ...any) {
			problem("shard %d: "+format, append([]any{shard.Index}, args...)...)
		}
		runnable := slices.ContainsFunc(shard.ScenarioIDs, func(id string) bool { return !declared[id].skips() })
		// A shard of only skips boots nothing and has no digests to prove.
		if (runnable || pinned != (legRecord{})) &&
			(pinned != legRecord{SeededDigest: want.SeededDigest, BaseDigest: want.BaseDigest}) {
			fail("leg.json does not prove a boot from the pinned seeded and base images")
		}
		if !suiteRunIDPattern.MatchString(summary.RunID) || runIDs[summary.RunID] {
			fail("run ID is missing, malformed or repeated")
		}
		runIDs[summary.RunID] = true
		started, startErr := time.Parse(time.RFC3339, summary.StartedAt)
		finished, finishErr := time.Parse(time.RFC3339, summary.FinishedAt)
		if startErr != nil || finishErr != nil || finished.Before(started) {
			fail("start and finish times are missing or out of order")
		}
		if runnable && (summary.DurationMS <= 0 || summary.BuildMS <= 0 || summary.EnvSetupMS <= 0) {
			fail("suite, build and Jenkins setup times are required")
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
			} else if !consistentOutcome(res, want) {
				fail("scenario %q has contradictory outcome fields", res.ID)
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
		if runnable {
			if result.StartupMode != "pre-seeded" || result.FixtureImageHash != want.ImageHash {
				fail("did not start pre-seeded from fixture image hash %s", want.ImageHash)
			}
			if !imagePattern.MatchString(result.Image) || result.JenkinsVersion == "" {
				fail("does not identify its image and Jenkins version")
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

	if stale {
		problem(`only evidence from attempt %s of this run counts; if some jobs were not rerun, use "Re-run all jobs"`, want.RunAttempt)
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

// consistentOutcome reports whether res has only the fields a runner sets for
// its status.
func consistentOutcome(res ScenarioResult, status coverageStatus) bool {
	switch status {
	case coverageSkipped:
		return !res.Passed && !res.ExpectedFailure && res.Error == ""
	case coveragePassed:
		return res.Error == "" && res.DurationMS > 0
	default:
		return res.DurationMS > 0
	}
}

// readShard reads the summary.json and leg.json that must be alone in dir.
func readShard(dir string) (summary SuiteReport, leg legRecord, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return summary, leg, errors.New("cannot read its directory")
	}
	if len(entries) != 2 || entries[0].Name() != "leg.json" || entries[1].Name() != "summary.json" ||
		!entries[0].Type().IsRegular() || !entries[1].Type().IsRegular() {
		return summary, leg, errors.New("want exactly two files, leg.json and summary.json")
	}
	if err := readStrictJSON(filepath.Join(dir, "leg.json"), &leg); err != nil {
		return summary, leg, errors.New("leg.json is not one well-formed leg record")
	}
	if err := readStrictJSON(filepath.Join(dir, "summary.json"), &summary); err != nil {
		return summary, leg, errors.New("summary.json is not one well-formed suite summary")
	}
	return summary, leg, nil
}

// readStrictJSON decodes the one JSON document in path, with no unknown fields.
func readStrictJSON(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return errors.New("more than one JSON document")
	}
	return nil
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
	fmt.Fprintf(&b, "Pinned seeded image %s, base %s.\n\n", r.Expected.SeededDigest, r.Expected.BaseDigest)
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
func runShardVerify(reg *Registry, dir string, want shardExpectation, jobResult, output string, stdout, stderr io.Writer) int {
	report, err := verifyShards(reg, dir, want, jobResult)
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
