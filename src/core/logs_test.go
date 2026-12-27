package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/serverconfig"
)

const sampleProgressiveHTML = `Started by user admin
Running on Jenkins in /var/jenkins/workspace/flaky-tests
<span class="pipeline-new-node" nodeId="5" enclosingId="" startId="" label="Build">[Pipeline] { (Build)</span>
<span class="pipeline-node-5">Building project...</span>
<span class="pipeline-new-node" nodeId="6" enclosingId="5" startId="" label="">[Pipeline] sh</span>
<span class="pipeline-node-6">+ echo build ok</span>
<span class="pipeline-new-node" nodeId="7" enclosingId="" startId="5" label="">[Pipeline] }</span>
<span class="pipeline-new-node" nodeId="10" enclosingId="" startId="" label="Test">[Pipeline] { (Test)</span>
<span class="pipeline-new-node" nodeId="11" enclosingId="10" startId="" label="">[Pipeline] sh</span>
<span class="pipeline-node-11">Running test suite...</span>
<span class="pipeline-node-11">FAILURE: TestUserAuth - expected 200, got 503</span>
<span class="pipeline-node-11">FAILURE: TestPaymentFlow - timeout after 30s</span>
<span class="pipeline-node-11">script returned exit code 1</span>
<span class="pipeline-new-node" nodeId="12" enclosingId="" startId="10" label="">[Pipeline] }</span>
<span style="display: none">hidden-annotation</span>ERROR: script returned exit code 1
Finished: FAILURE
`

const samplePlainConsole = `Started by user admin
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

func newTestLogServer(t *testing.T, wfapiStatus int, stagesJSON string, htmlStatus int, htmlBody string, plainBody string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/job/QA/job/flaky-tests/api/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name": "flaky-tests",
			"url":  "http://" + r.Host + "/job/QA/job/flaky-tests/",
		})
	})
	mux.HandleFunc("/job/QA/job/flaky-tests/7/api/json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"number":   7,
			"result":   "FAILURE",
			"building": false,
			"url":      "http://" + r.Host + "/job/QA/job/flaky-tests/7/",
		})
	})
	mux.HandleFunc("/job/QA/job/flaky-tests/7/wfapi/describe", func(w http.ResponseWriter, r *http.Request) {
		if wfapiStatus != http.StatusOK {
			w.WriteHeader(wfapiStatus)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(stagesJSON))
	})
	mux.HandleFunc("/job/QA/job/flaky-tests/7/logText/progressiveHtml", func(w http.ResponseWriter, r *http.Request) {
		if htmlStatus != http.StatusOK {
			w.WriteHeader(htmlStatus)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(htmlBody))
	})
	mux.HandleFunc("/job/QA/job/flaky-tests/7/consoleText", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte(plainBody))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func sampleStagesJSON(status1, status2 string) string {
	return `{
		"id": "7",
		"name": "#7",
		"status": "FAILED",
		"stages": [
			{"id": "5", "name": "Build", "status": "` + status1 + `", "startTimeMillis": 1000, "durationMillis": 500},
			{"id": "10", "name": "Test", "status": "` + status2 + `", "startTimeMillis": 1500, "durationMillis": 1200}
		]
	}`
}

func TestSearchBuildLogWithContextAndStage(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "FAILED"), http.StatusOK, sampleProgressiveHTML, samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.Service.SearchBuildLog(context.Background(), "QA/flaky-tests", "7", core.LogSearchOptions{
		Query:   "FAILURE:",
		Context: 1,
	})
	if err != nil {
		t.Fatalf("SearchBuildLog: %v", err)
	}
	if res.Source != core.LogSourceProgressiveHTML {
		t.Fatalf("Source = %q, want %q", res.Source, core.LogSourceProgressiveHTML)
	}
	if len(res.Matches) != 2 {
		t.Fatalf("Matches len = %d, want 2: %+v", len(res.Matches), res.Matches)
	}
	first := res.Matches[0]
	if first.StageID != "10" || first.StageName != "Test" {
		t.Fatalf("first match stage = (%q, %q), want (10, Test)", first.StageID, first.StageName)
	}
	if len(first.Before) != 1 || !strings.Contains(first.Before[0].Text, "Running test suite") {
		t.Fatalf("unexpected before context: %+v", first.Before)
	}
	if len(first.After) != 1 || !strings.Contains(first.After[0].Text, "TestPaymentFlow") {
		t.Fatalf("unexpected after context: %+v", first.After)
	}
}

func TestSearchBuildLogRegexCaseInsensitiveAndTruncate(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "FAILED"), http.StatusOK, sampleProgressiveHTML, samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.Service.SearchBuildLog(context.Background(), "QA/flaky-tests", "#7", core.LogSearchOptions{
		Query:           `failure:\s+test\w+`,
		Regex:           true,
		CaseInsensitive: true,
		MaxMatches:      1,
	})
	if err != nil {
		t.Fatalf("SearchBuildLog: %v", err)
	}
	if !res.Truncated || len(res.Matches) != 1 {
		t.Fatalf("expected truncated single match, got truncated=%v len=%d", res.Truncated, len(res.Matches))
	}
}

func TestGetFailedStageLog(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "FAILED"), http.StatusOK, sampleProgressiveHTML, samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.Service.GetFailedStageLog(context.Background(), "QA/flaky-tests", "7")
	if err != nil {
		t.Fatalf("GetFailedStageLog: %v", err)
	}
	if res.Stage.ID != "10" || res.Stage.Name != "Test" {
		t.Fatalf("Stage = %+v, want ID=10 Name=Test", res.Stage)
	}
	if len(res.FailedStages) != 1 {
		t.Fatalf("FailedStages len = %d, want 1", len(res.FailedStages))
	}
	joined := joinLogLines(res.Lines)
	if !strings.Contains(joined, "FAILURE: TestUserAuth") {
		t.Fatalf("failed stage log missing failure line: %q", joined)
	}
	if strings.Contains(joined, "Building project...") {
		t.Fatalf("failed stage log leaked Build stage line: %q", joined)
	}
}

func TestGetFailedStageLogNoneFailed(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "SUCCESS"), http.StatusOK, sampleProgressiveHTML, samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	_, err = sess.Service.GetFailedStageLog(context.Background(), "QA/flaky-tests", "7")
	if !errors.Is(err, core.ErrNoFailedStage) {
		t.Fatalf("err = %v, want ErrNoFailedStage", err)
	}
}

func TestGetStageLogByNameAndNotFound(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "FAILED"), http.StatusOK, sampleProgressiveHTML, samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.Service.GetStageLog(context.Background(), "QA/flaky-tests", "7", "build")
	if err != nil {
		t.Fatalf("GetStageLog: %v", err)
	}
	if res.Stage.Name != "Build" || !strings.Contains(joinLogLines(res.Lines), "Building project...") {
		t.Fatalf("unexpected Build stage log: %+v", res)
	}

	_, err = sess.Service.GetStageLog(context.Background(), "QA/flaky-tests", "7", "DoesNotExist")
	if !errors.Is(err, core.ErrStageNotFound) {
		t.Fatalf("err = %v, want ErrStageNotFound", err)
	}
}

func TestGetOutsideStageLogProgressiveHTML(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "FAILED"), http.StatusOK, sampleProgressiveHTML, samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	res, err := sess.Service.GetOutsideStageLog(context.Background(), "QA/flaky-tests", "7")
	if err != nil {
		t.Fatalf("GetOutsideStageLog: %v", err)
	}
	if len(res.Regions) != 2 {
		t.Fatalf("Regions len = %d, want 2 (pre_stage + post_stage): %+v", len(res.Regions), res.Regions)
	}
	if res.Regions[0].Region != core.OutsideRegionPreStage || !strings.Contains(joinLogLines(res.Regions[0].Lines), "Started by user admin") {
		t.Fatalf("unexpected pre_stage region: %+v", res.Regions[0])
	}
	postText := joinLogLines(res.Regions[1].Lines)
	if res.Regions[1].Region != core.OutsideRegionPostStage || !strings.Contains(postText, "Finished: FAILURE") {
		t.Fatalf("unexpected post_stage region: %+v", res.Regions[1])
	}
	if strings.Contains(postText, "hidden-annotation") {
		t.Fatalf("hidden display:none text leaked into output: %q", postText)
	}
}

func TestConsoleTextFallbackWhenProgressiveHTMLUnavailable(t *testing.T) {
	srv := newTestLogServer(t, http.StatusOK, sampleStagesJSON("SUCCESS", "FAILED"), http.StatusNotFound, "", samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	failed, err := sess.Service.GetFailedStageLog(context.Background(), "QA/flaky-tests", "7")
	if err != nil {
		t.Fatalf("GetFailedStageLog fallback: %v", err)
	}
	if failed.Source != core.LogSourceConsoleText {
		t.Fatalf("Source = %q, want %q", failed.Source, core.LogSourceConsoleText)
	}
	if !strings.Contains(joinLogLines(failed.Lines), "FAILURE: TestUserAuth") {
		t.Fatalf("fallback stage log missing failure line: %+v", failed.Lines)
	}

	outside, err := sess.Service.GetOutsideStageLog(context.Background(), "QA/flaky-tests", "7")
	if err != nil {
		t.Fatalf("GetOutsideStageLog fallback: %v", err)
	}
	if outside.OutsideLines < 3 {
		t.Fatalf("expected pre and post outside lines, got %+v", outside)
	}
}

func TestSearchBuildLogInvalidBuildID(t *testing.T) {
	srv := newTestLogServer(t, http.StatusNotFound, "", http.StatusNotFound, "", samplePlainConsole)
	sess, err := core.OpenClient(serverconfig.ServerConfig{ID: "local", JenkinsURL: srv.URL})
	if err != nil {
		t.Fatalf("OpenClient: %v", err)
	}
	defer func() { _ = sess.Close() }()

	_, err = sess.Service.SearchBuildLog(context.Background(), "QA/flaky-tests", "not-a-number", core.LogSearchOptions{Query: "ERROR"})
	var stepErr *core.StepError
	if !errors.As(err, &stepErr) || stepErr.Step != core.StepParseBuildID {
		t.Fatalf("err = %v, want StepParseBuildID", err)
	}
}

func joinLogLines(lines []core.LogLine) string {
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = l.Text
	}
	return strings.Join(parts, "\n")
}
