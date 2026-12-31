package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

type suiteSummary struct {
	RunID       string `json:"run_id"`
	DurationMS  int64  `json:"duration_ms"`
	BuildMS     int64  `json:"build_ms"`
	EnvSetupMS  int64  `json:"env_setup_ms"`
	Passed      bool   `json:"passed"`
	Canceled    bool   `json:"canceled"`
	Error       string `json:"error"`
	Environment *struct {
		InstanceID       string `json:"instance_id"`
		ContainerName    string `json:"container_name"`
		VolumeName       string `json:"volume_name"`
		Image            string `json:"image"`
		JenkinsURL       string `json:"jenkins_url"`
		JenkinsVersion   string `json:"jenkins_version"`
		FixtureVersion   string `json:"fixture_version"`
		SeedProfile      string `json:"seed_profile"`
		StartupMode      string `json:"startup_mode"`
		FixtureImageHash string `json:"fixture_image_hash"`
		FallbackReason   string `json:"fallback_reason"`
	} `json:"environment"`
	Counts struct {
		Selected        int `json:"selected"`
		Executed        int `json:"executed"`
		Missing         int `json:"missing"`
		Passed          int `json:"passed"`
		Skipped         int `json:"skipped"`
		Failed          int `json:"failed"`
		ExpectedFailure int `json:"expected_failure"`
		UnexpectedPass  int `json:"unexpected_pass"`
	} `json:"counts"`
	MissingIDs []string `json:"missing_ids"`
	Scenarios  []struct {
		ID              string `json:"id"`
		Suite           string `json:"suite"`
		Passed          bool   `json:"passed"`
		Skipped         bool   `json:"skipped"`
		ExpectedFailure bool   `json:"expected_failure"`
		SkippedChecks   []struct {
			Check string `json:"check"`
			Issue string `json:"issue"`
		} `json:"skipped_checks"`
		DurationMS int64  `json:"duration_ms"`
		Error      string `json:"error"`
	} `json:"scenarios"`
}

func formatSummaryReport(path string, w io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var s suiteSummary
	dec := json.NewDecoder(f)
	if err := dec.Decode(&s); err != nil {
		return fmt.Errorf("decoding summary %s: %w", path, err)
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return fmt.Errorf("summary %s must contain exactly one JSON object", path)
	}

	verdict := "failed"
	if s.Canceled {
		verdict = "canceled"
	} else if s.Passed {
		verdict = "passed"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "- Run ID: `%s`\n", s.RunID)
	fmt.Fprintf(&b, "- Verdict: %s\n", verdict)
	fmt.Fprintf(&b, "- Counts: selected=%d, executed=%d, missing=%d, passed=%d, skipped=%d, failed=%d, expected-failure=%d, unexpected-pass=%d\n",
		s.Counts.Selected, s.Counts.Executed, s.Counts.Missing, s.Counts.Passed,
		s.Counts.Skipped, s.Counts.Failed, s.Counts.ExpectedFailure, s.Counts.UnexpectedPass)
	if len(s.MissingIDs) > 0 {
		fmt.Fprintf(&b, "- Missing scenarios: `%s`\n", strings.Join(s.MissingIDs, "`, `"))
	}
	fmt.Fprintf(&b, "- Timings: total=%dms, build=%dms, env-setup=%dms\n", s.DurationMS, s.BuildMS, s.EnvSetupMS)
	if e := s.Environment; e != nil {
		fmt.Fprintf(&b, "- Environment: jenkins=%s, seed=%s, fixture=%s, image=%s, container=`%s`, volume=`%s`, url=`%s`\n",
			e.JenkinsVersion, e.SeedProfile, e.FixtureVersion, e.Image, e.ContainerName, e.VolumeName, e.JenkinsURL)
		if e.StartupMode != "" {
			fmt.Fprintf(&b, "- Jenkins startup: mode=%s", e.StartupMode)
			if e.FixtureImageHash != "" {
				fmt.Fprintf(&b, ", fixture image hash=`%s`", e.FixtureImageHash)
			}
			if e.FallbackReason != "" {
				fmt.Fprintf(&b, ", fallback reason: %s", strings.Join(strings.Fields(e.FallbackReason), " "))
			}
			b.WriteString("\n")
		}
	} else {
		b.WriteString("- Environment: not started\n")
	}
	if s.Error != "" {
		fmt.Fprintf(&b, "- Error: %s\n", s.Error)
	}
	for _, sc := range s.Scenarios {
		status := scenarioStatus(sc.Passed, sc.Skipped, sc.ExpectedFailure)
		if status == "failed" || status == "unexpected-pass" || status == "skipped" {
			fmt.Fprintf(&b, "  - `%s` (%s): %s (%dms)\n", sc.ID, sc.Suite, status, sc.DurationMS)
		} else if len(sc.SkippedChecks) > 0 {
			var labels []string
			for _, skip := range sc.SkippedChecks {
				labels = append(labels, fmt.Sprintf("%s %s", skip.Check, skip.Issue))
			}
			fmt.Fprintf(&b, "  - `%s` (%s): %s (%dms; skipped checks: %s)\n", sc.ID, sc.Suite, status, sc.DurationMS, strings.Join(labels, ", "))
		}
	}
	_, err = io.WriteString(w, b.String())
	return err
}

func scenarioStatus(passed, skipped, expectedFailure bool) string {
	switch {
	case skipped:
		return "skipped"
	case passed && expectedFailure:
		return "unexpected-pass"
	case expectedFailure:
		return "expected-failure"
	case passed:
		return "passed"
	default:
		return "failed"
	}
}
