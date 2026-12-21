package build

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/ui/components/logviewer"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func drainLogViewerCmds(t *testing.T, m *Model, cmd tea.Cmd) (lastFooterURL string) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil {
			continue
		}
		for _, msg := range messages(cur) {
			switch typed := msg.(type) {
			case util.FooterUrlMsg:
				lastFooterURL = typed.Url
			case StepLogFetchedMsg, FullLogDownloadedMsg, FullLogReindexedMsg, ScopedLogExtractedMsg, ScopedLogAppendedMsg, logviewer.FileReadyMsg, logviewer.ChunkLoadedMsg, logviewer.SearchCompletedMsg:
				_, next := m.Update(msg)
				queue = append(queue, next)
			}
		}
	}
	return lastFooterURL
}

func TestInlineLogProgressiveHTMLJumpAndFourScopes(t *testing.T) {
	var htmlHits, stepLogHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/webapp/16/api/json":
			_, _ = w.Write([]byte(`{"number":16,"result":"FAILURE"}`))
		case "/job/webapp/16/logText/progressiveHtml":
			htmlHits.Add(1)
			w.Header().Set("X-Text-Size", strconv.Itoa(len(sampleParallelProgressiveHTML)))
			_, _ = w.Write([]byte(sampleParallelProgressiveHTML))
		case "/job/webapp/16/execution/node/22/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{
				"id":"22","name":"Integration","status":"FAILED","execNode":"agent-2",
				"stageFlowNodes":[
					{"id":"28","name":"Shell Script","status":"SUCCESS","startTimeMillis":2000,"durationMillis":6000}
				]
			}`))
		case "/job/webapp/16/execution/node/20/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{
				"id":"20","name":"Unit","status":"SUCCESS","execNode":"agent-1",
				"stageFlowNodes":[
					{"id":"26","name":"Shell Script","status":"SUCCESS","startTimeMillis":2000,"durationMillis":4000}
				]
			}`))
		case "/job/webapp/16/execution/node/26/wfapi/log/api/json",
			"/job/webapp/16/execution/node/28/wfapi/log/api/json":
			stepLogHits.Add(1)
			_, _ = w.Write([]byte(`{"nodeId":"28","nodeStatus":"SUCCESS","text":"fallback\n"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.DataLogsDir = t.TempDir()
	ctx.CacheDir = t.TempDir()
	base := int64(1_700_000_000_000)
	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/webapp", Raw: &gojenkins.JobResponse{Name: "webapp", URL: srv.URL + "/job/webapp/"}}
	run := gojenkins.PipelineRun{
		ID: "16", Name: "#16", Job: job, Base: "/job/webapp/16", Status: "FAILED",
		StartTime: base, EndTime: base + 10_000, Duration: 10_000,
		Stages: []gojenkins.PipelineNode{
			{ID: "6", Name: "Install", Status: "SUCCESS", StartTime: base, Duration: 2000},
			{ID: "20", Name: "Unit", Status: "SUCCESS", StartTime: base + 2000, Duration: 4000},
			{ID: "22", Name: "Integration", Status: "FAILED", StartTime: base + 2010, Duration: 6000},
		},
	}

	m := NewModel(ctx, run, 160, 42)
	defer func() { _ = m.CleanUp() }()

	_, cmd := m.Update(m.fetchBuild()())
	drainLogViewerCmds(t, m, cmd)

	// Single progressiveHtml request powers full log + all scoped views.
	if htmlHits.Load() != 1 {
		t.Fatalf("progressiveHtml hits = %d, want 1", htmlHits.Load())
	}
	if stepLogHits.Load() != 0 {
		t.Fatalf("wfapi/log hits = %d, want 0 when progressiveHtml indexed steps", stepLogHits.Load())
	}
	// Auto-focused failed stage Integration (ID 22) -> step 28 -> jumped to line 15 in full log!
	if m.logPane.viewer == nil {
		t.Fatal("full log viewer did not load")
	}
	if got := m.logPane.viewer.CursorLine(); got != 15 {
		t.Fatalf("initial full-log cursor line = %d, want 15 (+ integration-test-1)", got)
	}

	// Switch to previous stage Unit (ID 20) via 'k' in [1] stages -> full log immediately jumps to Unit's line!
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	for _, msg := range messages(cmd) {
		if _, ok := msg.(NodeDownloadedMsg); ok {
			_, next := m.Update(msg)
			drainLogViewerCmds(t, m, next)
		}
	}
	if got := m.logPane.viewer.CursorLine(); got != 13 {
		t.Fatalf("after switching to Unit, full-log cursor line = %d, want 13 (+ unit-test-1)", got)
	}

	// Press 's' (Stage scope): shows ONLY Unit lines, cleanly de-interleaved from Integration!
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	if m.activePane != paneStages {
		t.Fatalf("cycling log scope with 's' stole focus to %v, want paneStages", m.activePane)
	}
	stageView := ansi.Strip(m.View())
	if !strings.Contains(stageView, "[1] stages") || !strings.Contains(stageView, "[2] steps") || !strings.Contains(stageView, "[3] log") {
		t.Fatalf("view missing numbered panel titles:\n%s", stageView)
	}
	if !strings.Contains(stageView, "Stage: Unit") || !strings.Contains(stageView, "+ unit-test-1") || !strings.Contains(stageView, "+ unit-done") {
		t.Fatalf("stage scope missing Unit lines:\n%s", stageView)
	}
	if strings.Contains(stageView, "+ integration-test-1") || strings.Contains(stageView, "NoSuchMethodError") {
		t.Fatalf("stage scope leaked Integration or Post-stage lines:\n%s", stageView)
	}

	// Press 's' again (Step scope): shows ONLY step 26 lines with ZERO extra HTTP calls!
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	stepView := ansi.Strip(m.View())
	if !strings.Contains(stepView, "+ unit-test-2") || strings.Contains(stepView, "+ integration-test-1") {
		t.Fatalf("step scope did not isolate step 26:\n%s", stepView)
	}
	if stepLogHits.Load() != 0 {
		t.Fatalf("step scope issued %d wfapi/log calls, want 0 (served from progressiveHtml index)", stepLogHits.Load())
	}

	// Press 's' again (Outside stages scope): shows Pre-stage setup AND Post-stage NoSuchMethodError!
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	outsideView := ansi.Strip(m.View())
	for _, want := range []string{"Outside Stages", "Pre-stage", "Started by user admin", "Post-stage", "NoSuchMethodError", "Finished: FAILURE"} {
		if !strings.Contains(outsideView, want) {
			t.Fatalf("outside-stage scope missing %q:\n%s", want, outsideView)
		}
	}
	if strings.Contains(outsideView, "+ unit-test-1") || strings.Contains(outsideView, "+ integration-test-1") {
		t.Fatalf("outside-stage scope leaked stage lines:\n%s", outsideView)
	}

	// Press 'S' (Shift+s) cycles backward to Step scope, then 's' returns to Outside.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.mode != logModeStep {
		t.Fatalf("after S: mode=%v, want logModeStep", m.logPane.mode)
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.mode != logModeOutside {
		t.Fatalf("after s: mode=%v, want logModeOutside", m.logPane.mode)
	}

	// Press 'L' switches back to Full Console log, focuses Log pane, and sets footer to console.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'L', Text: "L"})
	footerURL := drainLogViewerCmds(t, m, cmd)
	if !strings.HasSuffix(footerURL, "console") {
		t.Fatalf("footer URL = %q, want console suffix in full log mode", footerURL)
	}
	if m.activePane != paneLog || m.logPane.mode != logModeFull {
		t.Fatalf("after L: activePane=%v mode=%v, want paneLog/logModeFull", m.activePane, m.logPane.mode)
	}
	if htmlHits.Load() != 1 {
		t.Fatalf("re-opening terminal full log re-fetched progressiveHtml (%d hits)", htmlHits.Load())
	}

	// Pressing 'L' again toggles back to the last scoped mode (Outside) and drops /console footer.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'L', Text: "L"})
	footerURL = drainLogViewerCmds(t, m, cmd)
	if strings.HasSuffix(footerURL, "console") || m.logPane.mode != logModeOutside {
		t.Fatalf("after second L: footer=%q mode=%v, want build URL and logModeOutside", footerURL, m.logPane.mode)
	}

	// Press 'z' to zoom log pane full-screen; 'esc' leaves zoom.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.logPane.zoomed {
		t.Fatal("z did not zoom log pane")
	}
	if strings.Contains(ansi.Strip(m.View()), "Build #16") {
		t.Fatal("zoomed log should hide build summary bar")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.logPane.zoomed {
		t.Fatal("esc did not leave zoomed log mode")
	}
}

func TestInlineLogFallsBackToConsoleTextAndStepAPIWhenProgressiveHTMLMissing(t *testing.T) {
	var step1Hits, step2Hits, fullHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/42/api/json":
			_, _ = w.Write([]byte(`{"number":42,"result":"SUCCESS"}`))
		case "/job/demo/42/execution/node/10/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{
				"id":"10","name":"Build","status":"SUCCESS","execNode":"agent-1",
				"stageFlowNodes":[
					{"id":"101","name":"Checkout step","status":"SUCCESS","startTimeMillis":1000,"durationMillis":500},
					{"id":"102","name":"Compile step","status":"SUCCESS","startTimeMillis":1500,"durationMillis":900},
					{"id":"103","name":"Empty wrapper","status":"SUCCESS","startTimeMillis":2400,"durationMillis":10}
				]
			}`))
		case "/job/demo/42/execution/node/101/wfapi/log/api/json":
			step1Hits.Add(1)
			_, _ = w.Write([]byte(`{"nodeId":"101","nodeStatus":"SUCCESS","length":20,"hasMore":false,"text":"checkout line alpha\n"}`))
		case "/job/demo/42/execution/node/102/wfapi/log/api/json":
			step2Hits.Add(1)
			_, _ = w.Write([]byte(`{"nodeId":"102","nodeStatus":"SUCCESS","length":20,"hasMore":false,"text":"compile line beta\n"}`))
		case "/job/demo/42/execution/node/103/wfapi/log/api/json":
			_, _ = w.Write([]byte(`{"nodeId":"103","nodeStatus":"SUCCESS","length":0,"hasMore":false,"text":""}`))
		case "/job/demo/42/consoleText/":
			fullHits.Add(1)
			_, _ = w.Write([]byte("Started by user admin\n[Pipeline] stage\n[Pipeline] { (Build)\ncheckout line alpha\ncompile line beta\n[Pipeline] // stage\nFinished: SUCCESS\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.DataLogsDir = t.TempDir()
	ctx.CacheDir = t.TempDir()
	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
	run := gojenkins.PipelineRun{
		ID: "42", Name: "#42", Job: job, Base: "/job/demo/42", Status: "SUCCESS",
		StartTime: 1000, EndTime: 3000, Duration: 2000,
		Stages: []gojenkins.PipelineNode{{ID: "10", Name: "Build", Status: "SUCCESS", StartTime: 1000, Duration: 2000}},
	}

	m := NewModel(ctx, run, 140, 40)
	defer func() { _ = m.CleanUp() }()

	_, cmd := m.Update(m.fetchBuild()())
	drainLogViewerCmds(t, m, cmd)

	if fullHits.Load() != 1 {
		t.Fatalf("consoleText fallback hits = %d, want 1", fullHits.Load())
	}

	// Cycle to Step mode ('s' twice: full -> stage -> step): falls back to wfapi/log and caches terminal steps.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	if step1Hits.Load() != 1 {
		t.Fatalf("step1 hits = %d, want 1", step1Hits.Load())
	}
	if got := ansi.Strip(m.View()); !strings.Contains(got, "checkout line alpha") {
		t.Fatalf("step 1 fallback missing text:\n%s", got)
	}

	// Focus Steps pane ('2'), move to step 2 and back to step 1: step 1 served from cache.
	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	drainLogViewerCmds(t, m, cmd)
	if step2Hits.Load() != 1 {
		t.Fatalf("step2 hits = %d, want 1", step2Hits.Load())
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	drainLogViewerCmds(t, m, cmd)
	if step1Hits.Load() != 1 {
		t.Fatalf("step1 hits after revisit = %d, want 1 (cached)", step1Hits.Load())
	}

	// Empty step renders a calm inline placeholder instead of an error dialog.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	drainLogViewerCmds(t, m, cmd)
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	drainLogViewerCmds(t, m, cmd)
	if got := ansi.Strip(m.View()); !strings.Contains(got, "No log output for this step") {
		t.Fatalf("empty step missing calm placeholder:\n%s", got)
	}
}

func TestInlineLogFocusSwitchSearchCaptureAndNewModelForLog(t *testing.T) {
	var consoleHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/api/json":
			_, _ = fmt.Fprintf(w, `{"name":"demo","url":"http://%s/job/demo/"}`, r.Host)
		case "/job/demo/7/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{"id":"7","name":"#7","status":"SUCCESS","stages":[{"id":"6","name":"Test","status":"SUCCESS"}]}`))
		case "/job/demo/7/api/json":
			_, _ = w.Write([]byte(`{"number":7,"result":"SUCCESS"}`))
		case "/job/demo/7/execution/node/6/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{"id":"6","name":"Test","status":"SUCCESS","stageFlowNodes":[{"id":"61","name":"go test","status":"SUCCESS"}]}`))
		case "/job/demo/7/consoleText/":
			consoleHits.Add(1)
			_, _ = w.Write([]byte("line one\nERROR: boom here\nline three\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.CacheDir = t.TempDir()
	ctx.DataLogsDir = t.TempDir()

	m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "7", 140, 40)
	defer func() { _ = m.CleanUp() }()

	if !m.logPane.zoomed || m.activePane != paneLog || m.logPane.mode != logModeFull {
		t.Fatalf("NewModelForLogFromURL state = zoomed:%v pane:%v mode:%v", m.logPane.zoomed, m.activePane, m.logPane.mode)
	}

	initCmd := m.Init()
	var buildMsg tea.Msg
	for _, msg := range messages(initCmd) {
		switch msg.(type) {
		case BuildFetchedMsg:
			buildMsg = msg
		case FullLogDownloadedMsg:
			_, next := m.Update(msg)
			drainLogViewerCmds(t, m, next)
		}
	}
	initialViewer := m.logPane.viewer
	if buildMsg != nil {
		_, next := m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)
	}

	if consoleHits.Load() != 2 {
		t.Fatalf("consoleText hits = %d, want 2 (initial snapshot + in-place terminal drain)", consoleHits.Load())
	}
	if m.logPane.viewer != initialViewer {
		t.Fatal("BuildFetchedMsg replaced already-loaded log viewer")
	}

	if got := ansi.Strip(m.View()); !strings.Contains(got, "ERROR: boom here") {
		t.Fatalf("zoomed full log view missing console output:\n%s", got)
	}

	// Search inside inline log captures input (including digits like '1') until Enter or Esc.
	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.IsCapturingInput() {
		t.Fatal("IsCapturingInput() = false while log search box is focused")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if m.activePane != paneLog || !m.logPane.zoomed {
		t.Fatal("digit '1' inside search input escaped and switched panes")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	for _, r := range "boom" {
		_, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	drainLogViewerCmds(t, m, cmd)
	if m.IsCapturingInput() {
		t.Fatal("IsCapturingInput() remained true after search completed with matches")
	}
	if got := ansi.Strip(m.View()); !strings.Contains(got, "1/1") {
		t.Fatalf("search match counter missing from embedded log header:\n%s", got)
	}

	// Tab unzooms and cycles forward across all 3 panes: log -> stages -> steps -> log.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.logPane.zoomed || m.activePane != paneStages {
		t.Fatalf("Tab from zoomed log: zoomed=%v pane=%v, want false/paneStages", m.logPane.zoomed, m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activePane != paneSteps {
		t.Fatalf("Tab from stages: pane=%v, want paneSteps", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activePane != paneLog {
		t.Fatalf("Tab from steps: pane=%v, want paneLog", m.activePane)
	}

	// Shift+Tab cycles backward: log -> steps -> stages -> log.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.activePane != paneSteps {
		t.Fatalf("Shift+Tab from log: pane=%v, want paneSteps", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.activePane != paneStages {
		t.Fatalf("Shift+Tab from steps: pane=%v, want paneStages", m.activePane)
	}

	// 'z' from stages zooms the stages view; 'z' again unzooms back to 3-pane stages.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.stagesZoomed || m.logPane.zoomed || m.activePane != paneStages {
		t.Fatalf("z from stages: stagesZoomed=%v logZoomed=%v pane=%v, want true/false/paneStages",
			m.stagesZoomed, m.logPane.zoomed, m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.stagesZoomed || m.activePane != paneStages {
		t.Fatalf("unzoom stages with z: stagesZoomed=%v pane=%v, want false/paneStages", m.stagesZoomed, m.activePane)
	}

	// Direct numeric pane jumps ('1'/'2'/'3'), including unzooming from zoomed log.
	_, _ = m.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.logPane.zoomed || m.activePane != paneLog {
		t.Fatal("z from log did not zoom log")
	}
	// Pressing z again returns to the pre-zoom pane (log).
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.logPane.zoomed || m.activePane != paneLog {
		t.Fatalf("unzoom with z: zoomed=%v pane=%v, want false/paneLog", m.logPane.zoomed, m.activePane)
	}
	// Zoom again and jump straight to Steps with '2'.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	if m.logPane.zoomed || m.activePane != paneSteps {
		t.Fatalf("'2' from zoomed log: zoomed=%v pane=%v, want false/paneSteps", m.logPane.zoomed, m.activePane)
	}
	// Esc from Steps returns to Stages; Enter drills Stages -> Steps -> Log; Esc backs out Log -> Steps -> Stages.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.activePane != paneStages {
		t.Fatalf("Esc from steps: pane=%v, want paneStages", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.activePane != paneSteps {
		t.Fatalf("Enter from stages: pane=%v, want paneSteps", m.activePane)
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	for _, msg := range messages(cmd) {
		if _, ok := msg.(FetchNodeLogMsg); ok {
			_, next := m.Update(msg)
			drainLogViewerCmds(t, m, next)
		}
	}
	if m.activePane != paneLog {
		t.Fatalf("Enter from steps: pane=%v, want paneLog", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.activePane != paneSteps {
		t.Fatalf("Esc from log: pane=%v, want paneSteps (lastNonLogPane)", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if m.activePane != paneStages {
		t.Fatalf("'1' did not focus paneStages (got %v)", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	if m.activePane != paneLog {
		t.Fatalf("'3' did not focus paneLog (got %v)", m.activePane)
	}
	// Esc from Log returns to Stages because Stages was lastNonLogPane!
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.activePane != paneStages {
		t.Fatalf("Esc from log after '1'->'3': pane=%v, want paneStages", m.activePane)
	}
}

func TestInlineLogCancelsOnCleanupAndRejectsStaleGeneration(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.DataLogsDir = t.TempDir()
	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
	m := NewModel(ctx, gojenkins.PipelineRun{ID: "42", Job: job, Base: "/job/demo/42", Status: "SUCCESS"}, 120, 40)
	m.loading = false

	cmd := m.loadStepLog("Build", gojenkins.PipelineNode{ID: "101", Name: "sh", Status: "SUCCESS"}, true)
	gen := m.logPane.generation
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("step log fetch did not start")
	}

	_ = m.CleanUp()
	select {
	case msg := <-done:
		fetched, ok := msg.(StepLogFetchedMsg)
		if !ok || fetched.Error == nil {
			t.Fatalf("cancelled fetch result = %#v, want StepLogFetchedMsg error", msg)
		}
		if _, next := m.Update(StepLogFetchedMsg{model: m, Generation: gen, NodeID: "101", FilePath: "/tmp/stale.log"}); next != nil || m.logPane.viewer != nil {
			t.Fatal("stale StepLogFetchedMsg mutated cleaned-up log pane")
		}
	case <-time.After(time.Second):
		t.Fatal("CleanUp did not cancel in-flight step log fetch")
	}
}

func TestUnifiedBuildLayoutNeverOverflowsAcrossWidths(t *testing.T) {
	cfg := config.GetDefaultConfig()
	run := gojenkins.PipelineRun{
		ID: "42", Name: "#42", Status: "SUCCESS", StartTime: 1_700_000_000_000, Duration: 5000,
		Stages: []gojenkins.PipelineNode{
			{ID: "6", Name: "Checkout Repository With Long Title", Status: "SUCCESS", StartTime: 1_700_000_000_000, Duration: 2000},
			{ID: "7", Name: "Run Integration Test Suite", Status: "SUCCESS", StartTime: 1_700_000_002_000, Duration: 3000},
		},
	}
	for _, width := range []int{40, 60, 80, 120, 160} {
		m := NewModel(&appcontext.ProgramContext{Config: cfg}, run, width, 30)
		m.loading = false
		m.build = &gojenkins.Build{Raw: &gojenkins.BuildResponse{}}
		m.rebuildStageGraph("", false)
		_, _ = m.Update(NodeDownloadedMsg{
			model: m, Generation: m.nodeGeneration,
			PipelineNode: gojenkins.PipelineNode{
				ID: "6", Name: "Checkout Repository With Long Title", Status: "SUCCESS",
				StageFlowNodes: []gojenkins.PipelineNode{{ID: "61", Name: "git checkout very-long-branch-name", Status: "SUCCESS", Duration: 1500}},
			},
		})
		_, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		plain := ansi.Strip(m.View())
		for lineNo, line := range strings.Split(plain, "\n") {
			if w := ansi.StringWidth(line); w > width {
				t.Fatalf("width=%d line %d overflowed (%d > %d): %q", width, lineNo, w, width, line)
			}
		}
		_ = m.CleanUp()
	}
}

func TestDownloadFullConsoleLogHonorsCancelledContext(t *testing.T) {
	requestReachedServer := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestReachedServer <- struct{}{}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	jenkins := gojenkins.CreateJenkins(nil, srv.URL)
	job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: srv.URL + "/job/demo/"}}
	run := &gojenkins.PipelineRun{ID: "42", Base: "/job/demo/42", Job: job}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := downloadFullConsoleLog(ctx, run, t.TempDir()); !errors.Is(err, context.Canceled) {
		t.Fatalf("downloadFullConsoleLog error = %v, want context.Canceled", err)
	}
	select {
	case <-requestReachedServer:
		t.Fatal("cancelled request reached the server")
	default:
	}
}

func TestBuildThreePaneEdgeCasesAndConfiguredBridges(t *testing.T) {
	var consoleHits atomic.Int32
	var failConsole atomic.Bool
	failConsole.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/8/api/json":
			_, _ = w.Write([]byte(`{"number":8,"result":"SUCCESS"}`))
		case "/job/demo/8/execution/node/10/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{"id":"10","name":"EmptyStage","status":"SUCCESS","stageFlowNodes":[]}`))
		case "/job/demo/8/consoleText/":
			consoleHits.Add(1)
			if failConsole.Load() {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				http.Error(w, "temporary error", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("line 1\nline 2\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.Config.KeyMapConfig.Logviewer.Search = appcontext.KeyBinding{"?"}
	ctx.Config.KeyMapConfig.Logviewer.Wrap = appcontext.KeyBinding{"W"}
	ctx.CacheDir = t.TempDir()
	ctx.DataLogsDir = t.TempDir()

	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
	run := gojenkins.PipelineRun{
		ID: "8", Name: "#8", Job: job, Base: "/job/demo/8", Status: "SUCCESS",
		Stages: []gojenkins.PipelineNode{{ID: "10", Name: "EmptyStage", Status: "SUCCESS"}},
	}

	m := NewModel(ctx, run, 140, 40)
	defer func() { _ = m.CleanUp() }()

	_, cmd := m.Update(m.fetchBuild()())
	drainLogViewerCmds(t, m, cmd)

	// First consoleText attempt failed -> loadErr is populated.
	if m.logPane.loadErr == nil {
		t.Fatal("expected initial log load error")
	}

	// Stage has no steps: Enter from [1] stages drills straight to [3] log.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.activePane != paneLog {
		t.Fatalf("Enter on stage with no steps: activePane=%v, want paneLog", m.activePane)
	}

	// Enter in [3] log while loadErr != nil retries the failed log load.
	failConsole.Store(false)
	hitsBeforeRetry := consoleHits.Load()
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.loadErr != nil || m.logPane.viewer == nil {
		t.Fatalf("Enter retry did not recover log pane (err=%v viewer=%v)", m.logPane.loadErr, m.logPane.viewer)
	}
	if consoleHits.Load() <= hitsBeforeRetry {
		t.Fatalf("Enter retry did not issue a new consoleText request (hits=%d, before=%d)", consoleHits.Load(), hitsBeforeRetry)
	}

	// Back to [1] stages (mode is still logModeFull): pressing 'L' focuses [3] log
	// instead of silently switching away from full log.
	_, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'L', Text: "L"})
	footerURL := drainLogViewerCmds(t, m, cmd)
	if m.activePane != paneLog || m.logPane.mode != logModeFull || !strings.HasSuffix(footerURL, "console") {
		t.Fatalf("L from stages in full mode: pane=%v mode=%v footer=%q", m.activePane, m.logPane.mode, footerURL)
	}

	// Configured wrap ('W') and search ('?') bridges work from [1] stages without hardcoded '/' or 'w'.
	_, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	beforeWrap := m.logPane.viewer.WrapEnabled()
	_, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if m.logPane.viewer.WrapEnabled() != beforeWrap {
		t.Fatal("unconfigured 'w' toggled wrap when wrap key was configured to 'W'")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'W', Text: "W"})
	if m.logPane.viewer.WrapEnabled() == beforeWrap {
		t.Fatal("configured wrap key 'W' did not toggle wrap from stages pane")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	if m.activePane != paneLog || !m.IsCapturingInput() {
		t.Fatalf("configured search key '?' from stages: pane=%v capturing=%v", m.activePane, m.IsCapturingInput())
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Pane-specific KeyMap help reflects active pane.
	_, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	var stagesHelp []string
	for _, b := range m.KeyMap().ShortHelp() {
		stagesHelp = append(stagesHelp, b.Help().Desc)
	}
	if !strings.Contains(strings.Join(stagesHelp, ","), "open steps") {
		t.Fatalf("stages KeyMap().ShortHelp() missing 'open steps': %v", stagesHelp)
	}

	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	var stepsHelp []string
	for _, b := range m.KeyMap().ShortHelp() {
		stepsHelp = append(stepsHelp, b.Help().Desc)
	}
	if !strings.Contains(strings.Join(stepsHelp, ","), "focus step log") {
		t.Fatalf("steps KeyMap().ShortHelp() missing 'focus step log': %v", stepsHelp)
	}
}

func TestLiveLogAutoFollowDynamicAppendPauseResumeAndCompletion(t *testing.T) {
	var chunkIndex atomic.Int32
	chunks := []struct {
		nextSize string
		moreData bool
		body     string
	}{
		{
			nextSize: "100",
			moreData: true,
			body: "Started by user admin\n" +
				`<span class="pipeline-new-node" nodeId="10" enclosingId="2" label="Build">[Pipeline] { (Build)` + "\n</span>" +
				`<span class="pipeline-new-node" nodeId="11" enclosingId="10">[Pipeline] sh` + "\n</span>" +
				`<span class="pipeline-node-11">step line 1` + "\nstep line 2\n</span>",
		},
		{
			nextSize: "200",
			moreData: true,
			body:     `<span class="pipeline-node-11">step line 3` + "\nstep line 4\n</span>",
		},
		{
			nextSize: "300",
			moreData: true,
			body:     `<span class="pipeline-node-11">step line 5` + "\nstep line 6\n</span>",
		},
		{
			nextSize: "400",
			moreData: false,
			body:     `<span class="pipeline-node-11">step line 7` + "\n</span>Finished: SUCCESS\n",
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/25/api/json":
			_, _ = w.Write([]byte(`{"number":25,"building":true}`))
		case "/job/demo/25/execution/node/10/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{
				"id":"10","name":"Build","status":"IN_PROGRESS","execNode":"agent-1",
				"stageFlowNodes":[{"id":"11","name":"Shell Script","status":"IN_PROGRESS","startTimeMillis":1000,"durationMillis":2000}]
			}`))
		case "/job/demo/25/logText/progressiveHtml":
			idx := int(chunkIndex.Add(1)) - 1
			if idx >= len(chunks) {
				idx = len(chunks) - 1
			}
			c := chunks[idx]
			w.Header().Set("X-Text-Size", c.nextSize)
			if c.moreData {
				w.Header().Set("X-More-Data", "true")
			}
			_, _ = w.Write([]byte(c.body))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.CacheDir = t.TempDir()
	ctx.DataLogsDir = t.TempDir()
	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
	run := gojenkins.PipelineRun{
		ID: "25", Name: "#25", Job: job, Base: "/job/demo/25", Status: "IN_PROGRESS",
		StartTime: 1_700_000_000_000,
		Stages:    []gojenkins.PipelineNode{{ID: "10", Name: "Build", Status: "IN_PROGRESS", StartTime: 1_700_000_000_000}},
	}

	m := NewModel(ctx, run, 160, 42)
	m.entered = true
	m.logPane.liveInterval = time.Millisecond // non-blocking in drainLogViewerCmds; ticks driven explicitly
	defer func() { _ = m.CleanUp() }()

	// Initial load on an in-progress build auto-enables live follow and lands at the bottom.
	_, cmd := m.Update(m.fetchBuild()())
	drainLogViewerCmds(t, m, cmd)

	if !m.logPane.live || !m.logPane.following {
		t.Fatalf("in-progress build live=%v following=%v, want true/true", m.logPane.live, m.logPane.following)
	}
	if m.logPane.viewer == nil {
		t.Fatal("live log viewer did not open")
	}
	if got := m.logPane.viewer.CursorLine(); got != 5 {
		t.Fatalf("initial live CursorLine() = %d, want 5 (tail)", got)
	}
	initialViewer := m.logPane.viewer
	initialViewer.ToggleWrap() // must survive live incremental appends

	view := ansi.Strip(m.View())
	if !strings.Contains(view, "● LIVE") || !strings.Contains(view, "[F] ■ follow") {
		t.Fatalf("live view missing ● LIVE or [F] ■ follow indicator:\n%s", view)
	}

	// Periodic poll snapshot refreshing the same stage must NOT yank cursor away from the tail.
	_, snapCmd := m.Update(NodeDownloadedMsg{
		model:      m,
		Generation: m.nodeGeneration,
		PipelineNode: gojenkins.PipelineNode{
			ID: "10", Name: "Build", Status: "IN_PROGRESS",
			StageFlowNodes: []gojenkins.PipelineNode{{ID: "11", Name: "Shell Script", Status: "IN_PROGRESS"}},
		},
	})
	drainLogViewerCmds(t, m, snapCmd)
	if got := m.logPane.viewer.CursorLine(); got != 5 {
		t.Fatalf("poll node refresh yanked cursor from 5 to %d", got)
	}

	// Tick 1: chunk 2 arrives -> appended in place without recreating viewer, cursor follows to line 7.
	_, cmd = m.Update(LiveLogTickMsg{model: m, Generation: m.logPane.fullLogGen})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.viewer != initialViewer {
		t.Fatal("live incremental append replaced logviewer instance instead of appending in place")
	}
	if !m.logPane.viewer.WrapEnabled() {
		t.Fatal("live incremental append lost wrap setting")
	}
	if got, want := m.logPane.viewer.TotalLines(), 7; got != want {
		t.Fatalf("after chunk 2 TotalLines() = %d, want %d", got, want)
	}
	if got := m.logPane.viewer.CursorLine(); got != 7 {
		t.Fatalf("after chunk 2 CursorLine() = %d, want 7", got)
	}

	// Focus log pane and scroll up with 'k' -> auto-pauses follow (○ PAUSED).
	_, _ = m.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	if !m.logPane.live || m.logPane.following {
		t.Fatalf("after 'k' live=%v following=%v, want true/false", m.logPane.live, m.logPane.following)
	}
	pausedCursor := m.logPane.viewer.CursorLine()
	if view := ansi.Strip(m.View()); !strings.Contains(view, "○ PAUSED") || !strings.Contains(view, "[F] □ follow") {
		t.Fatalf("paused live view missing ○ PAUSED or [F] □ follow:\n%s", view)
	}

	// Tick 2 while paused: chunk 3 arrives -> TotalLines grows to 9, cursor stays put.
	_, cmd = m.Update(LiveLogTickMsg{model: m, Generation: m.logPane.fullLogGen})
	drainLogViewerCmds(t, m, cmd)
	if got := m.logPane.viewer.TotalLines(); got != 9 {
		t.Fatalf("paused chunk 3 TotalLines() = %d, want 9", got)
	}
	if got := m.logPane.viewer.CursorLine(); got != pausedCursor {
		t.Fatalf("paused chunk 3 moved cursor from %d to %d", pausedCursor, got)
	}

	// Pressing 'G' jumps to bottom and resumes follow (● LIVE), pulling chunk 4 immediately!
	// Wait: hold chunk 4 for the completion drain test by pausing with 'F' first, then testing 'F' toggle!
	// Here pressing 'F' toggles follow ON, jumps to line 9, and fetches chunk 4 (which completes the stream).
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'F', Text: "F"})
	if !m.logPane.following {
		t.Fatal("'F' did not resume follow")
	}
	// Simulate build finishing via ApplyPollSnapshot before/as chunk 4 drains.
	_ = m.ApplyPollSnapshot(poll.Snapshot{
		Target: poll.Target{Kind: poll.TargetExactRun, JobURL: job.Raw.URL, BuildNumber: 25},
		Runs: []poll.RunSnapshot{{
			BuildNumber: 25, Name: "#25", Status: buildstatus.StatusSuccess, Activity: buildstatus.ActivityFinished,
			StartTimeMillis: 1_700_000_000_000, EndTimeMillis: 1_700_000_010_000, DurationMillis: 10_000,
			Stages: []poll.StageSnapshot{{ID: "10", Name: "Build", Status: buildstatus.StatusSuccess}},
		}},
	})
	drainLogViewerCmds(t, m, cmd)

	if m.logPane.live || m.logPane.following {
		t.Fatalf("finished build kept live=%v following=%v, want false/false", m.logPane.live, m.logPane.following)
	}
	if got := m.logPane.viewer.TotalLines(); got != 11 {
		t.Fatalf("final TotalLines() = %d, want 11", got)
	}
	finalView := ansi.Strip(m.View())
	if !strings.Contains(finalView, "Finished: SUCCESS") {
		t.Fatalf("final log missing completion line:\n%s", finalView)
	}
	if strings.Contains(finalView, "● LIVE") || strings.Contains(finalView, "○ PAUSED") {
		t.Fatalf("finished build still shows live indicator:\n%s", finalView)
	}

	// Pressing 'F' on a finished build emits a calm footer notice and stays non-live.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'F', Text: "F"})
	if m.logPane.live || m.logPane.following {
		t.Fatal("'F' enabled follow on a finished build")
	}
	foundNotice := false
	for _, msg := range messages(cmd) {
		if noti, ok := msg.(util.FooterNotiMsg); ok && strings.Contains(noti.Message, "finished") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Fatal("'F' on a finished build did not emit a footer notification")
	}
}

func TestLiveLogDynamicScopedStageAndEmptyWaitingStart(t *testing.T) {
	var call atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/30/api/json":
			_, _ = w.Write([]byte(`{"number":30,"building":true}`))
		case "/job/demo/30/execution/node/10/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{
				"id":"10","name":"Test","status":"IN_PROGRESS","execNode":"agent-1",
				"stageFlowNodes":[{"id":"11","name":"go test","status":"IN_PROGRESS"}]
			}`))
		case "/job/demo/30/logText/progressiveHtml":
			switch call.Add(1) {
			case 1:
				// Initial response: 0 bytes emitted yet, build still running.
				w.Header().Set("X-Text-Size", "0")
				w.Header().Set("X-More-Data", "true")
			case 2:
				w.Header().Set("X-Text-Size", "120")
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte(
					"Started by user admin\n" +
						`<span class="pipeline-new-node" nodeId="10" enclosingId="2" label="Test">[Pipeline] { (Test)` + "\n</span>" +
						`<span class="pipeline-new-node" nodeId="11" enclosingId="10">[Pipeline] sh` + "\n</span>" +
						`<span class="pipeline-node-11">running test 1` + "\n</span>",
				))
			default:
				w.Header().Set("X-Text-Size", "180")
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte(`<span class="pipeline-node-11">running test 2` + "\n</span>"))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.CacheDir = t.TempDir()
	ctx.DataLogsDir = t.TempDir()
	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
	run := gojenkins.PipelineRun{
		ID: "30", Name: "#30", Job: job, Base: "/job/demo/30", Status: "IN_PROGRESS",
		Stages: []gojenkins.PipelineNode{{ID: "10", Name: "Test", Status: "IN_PROGRESS"}},
	}

	m := NewModel(ctx, run, 150, 36)
	m.entered = true
	m.logPane.liveInterval = time.Millisecond
	defer func() { _ = m.CleanUp() }()

	_, cmd := m.Update(m.fetchBuild()())
	drainLogViewerCmds(t, m, cmd)

	// Empty initial response shows calm waiting message + ● LIVE badge.
	if m.logPane.viewer != nil {
		t.Fatal("expected nil viewer while 0 lines emitted")
	}
	if got := ansi.Strip(m.View()); !strings.Contains(got, "Waiting for live log output") || !strings.Contains(got, "● LIVE") {
		t.Fatalf("empty live build missing waiting placeholder or LIVE badge:\n%s", got)
	}

	// Next tick delivers first lines -> viewer opens automatically at the tail.
	_, cmd = m.Update(LiveLogTickMsg{model: m, Generation: m.logPane.fullLogGen})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.viewer == nil || m.logPane.viewer.TotalLines() != 4 {
		t.Fatalf("viewer after first non-empty chunk = %v (lines=%d), want 4 lines", m.logPane.viewer, m.logPane.viewer.TotalLines())
	}

	// Switch to Stage scope ('s') -> opens at tail of stage Test, and next live tick appends directly!
	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.mode != logModeStage || m.logPane.viewer == nil {
		t.Fatalf("stage scope did not open (mode=%v viewer=%v)", m.logPane.mode, m.logPane.viewer)
	}
	stageViewer := m.logPane.viewer
	beforeStageLines := stageViewer.TotalLines()

	_, cmd = m.Update(LiveLogTickMsg{model: m, Generation: m.logPane.fullLogGen})
	drainLogViewerCmds(t, m, cmd)
	if m.logPane.viewer != stageViewer {
		t.Fatal("live stage append recreated viewer instead of appending in place")
	}
	if got := stageViewer.TotalLines(); got != beforeStageLines+1 {
		t.Fatalf("stage scope lines = %d, want %d", got, beforeStageLines+1)
	}
	if !strings.Contains(ansi.Strip(m.View()), "running test 2") {
		t.Fatalf("stage scope missing newly streamed line:\n%s", ansi.Strip(m.View()))
	}
}

func TestNewModelForLogFromURLAutoFollowsInProgressBuild(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/api/json":
			_, _ = fmt.Fprintf(w, `{"name":"demo","url":"http://%s/job/demo/"}`, r.Host)
		case "/job/demo/11/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{"id":"11","name":"#11","status":"IN_PROGRESS","stages":[{"id":"6","name":"Run","status":"IN_PROGRESS"}]}`))
		case "/job/demo/11/api/json":
			_, _ = w.Write([]byte(`{"number":11,"building":true}`))
		case "/job/demo/11/execution/node/6/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{"id":"6","name":"Run","status":"IN_PROGRESS","stageFlowNodes":[{"id":"61","name":"sh","status":"IN_PROGRESS"}]}`))
		case "/job/demo/11/logText/progressiveHtml":
			if hits.Add(1) == 1 {
				w.Header().Set("X-Text-Size", "50")
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte("booting\nstep 1\n"))
				return
			}
			w.Header().Set("X-Text-Size", "80")
			w.Header().Set("X-More-Data", "true")
			_, _ = w.Write([]byte("step 2 live\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.CacheDir = t.TempDir()
	ctx.DataLogsDir = t.TempDir()

	m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "11", 140, 35)
	m.logPane.liveInterval = time.Millisecond
	defer func() { _ = m.CleanUp() }()

	initCmd := m.Init()
	for _, msg := range messages(initCmd) {
		switch msg.(type) {
		case BuildFetchedMsg, FullLogDownloadedMsg:
			_, next := m.Update(msg)
			drainLogViewerCmds(t, m, next)
		}
	}

	if !m.logPane.zoomed || !m.logPane.live || !m.logPane.following {
		t.Fatalf("zoomed live log state = zoomed:%v live:%v following:%v, want true/true/true",
			m.logPane.zoomed, m.logPane.live, m.logPane.following)
	}
	if got := m.logPane.viewer.CursorLine(); got != 2 {
		t.Fatalf("initial zoomed live cursor = %d, want 2", got)
	}

	_, cmd := m.Update(LiveLogTickMsg{model: m, Generation: m.logPane.fullLogGen})
	drainLogViewerCmds(t, m, cmd)
	if got := m.logPane.viewer.CursorLine(); got != 3 {
		t.Fatalf("after live tick cursor = %d, want 3", got)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "step 2 live") || !strings.Contains(view, "● LIVE") {
		t.Fatalf("zoomed live view missing new line or LIVE badge:\n%s", view)
	}
}

func TestLiveLogCancelsOnCleanupAndRejectsStaleTicks(t *testing.T) {
	started := make(chan struct{})
	var call atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/job/demo/44/logText/progressiveHtml" {
			http.NotFound(w, r)
			return
		}
		if call.Add(1) == 1 {
			w.Header().Set("X-Text-Size", "20")
			w.Header().Set("X-More-Data", "true")
			_, _ = w.Write([]byte("line 1\n"))
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()

	ctx := buildLoadContext(srv)
	ctx.CacheDir = t.TempDir()
	job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
	m := NewModel(ctx, gojenkins.PipelineRun{ID: "44", Job: job, Base: "/job/demo/44", Status: "IN_PROGRESS"}, 120, 35)
	m.entered = true
	m.loading = false
	m.logPane.liveInterval = time.Millisecond

	cmd := m.loadFullLog(true)
	drainLogViewerCmds(t, m, cmd)
	staleGen := m.logPane.fullLogGen

	// Start incremental fetch that blocks on server.
	fetchCmd := m.fetchNextLiveLogChunk()
	done := make(chan tea.Msg, 1)
	go func() { done <- fetchCmd() }()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("incremental live fetch did not start")
	}

	_ = m.CleanUp()
	select {
	case msg := <-done:
		dl, ok := msg.(FullLogDownloadedMsg)
		if !ok || dl.Error == nil {
			t.Fatalf("cancelled live fetch = %#v, want error", msg)
		}
		// Stale tick and stale response must both be ignored after CleanUp.
		if _, next := m.Update(LiveLogTickMsg{model: m, Generation: staleGen}); next != nil {
			t.Fatal("stale LiveLogTickMsg scheduled work after CleanUp")
		}
		if _, next := m.Update(FullLogDownloadedMsg{model: m, Generation: staleGen, NewLines: []string{"stale"}, TotalLines: 2, Incremental: true}); next != nil {
			t.Fatal("stale FullLogDownloadedMsg mutated cleaned-up pane")
		}
	case <-time.After(time.Second):
		t.Fatal("CleanUp did not cancel in-flight incremental live fetch")
	}
}

func splitLogInitMsgs(t *testing.T, cmd tea.Cmd) (buildMsg, logMsg tea.Msg) {
	t.Helper()
	for _, msg := range messages(cmd) {
		switch msg.(type) {
		case BuildFetchedMsg:
			buildMsg = msg
		case FullLogDownloadedMsg:
			logMsg = msg
		}
	}
	if buildMsg == nil || logMsg == nil {
		t.Fatalf("Init missing expected messages (build=%v log=%v)", buildMsg != nil, logMsg != nil)
	}
	return buildMsg, logMsg
}

func newStartRecorder() (record func(string), snapshot func() []string) {
	var mu sync.Mutex
	var starts []string
	return func(start string) {
			mu.Lock()
			starts = append(starts, start)
			mu.Unlock()
		}, func() []string {
			mu.Lock()
			defer mu.Unlock()
			return append([]string(nil), starts...)
		}
}

func TestNewModelForLogFromURLLoadsFullLogOnce(t *testing.T) {
	t.Run("terminal progressiveHtml log arrives before build metadata", func(t *testing.T) {
		var htmlHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/job/demo/12/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"12","name":"#12","status":"SUCCESS","endTimeMillis":2000,"stages":[{"id":"10","name":"Build","status":"SUCCESS"}]}`))
			case "/job/demo/12/api/json":
				_, _ = w.Write([]byte(`{"number":12,"result":"SUCCESS"}`))
			case "/job/demo/12/execution/node/10/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"10","name":"Build","status":"SUCCESS","stageFlowNodes":[{"id":"11","name":"sh","status":"SUCCESS"}]}`))
			case "/job/demo/12/logText/progressiveHtml":
				htmlHits.Add(1)
				body := "Started by user admin\n" +
					`<span class="pipeline-new-node" nodeId="10" enclosingId="2">[Pipeline] { (Build)` + "\n</span>" +
					`<span class="pipeline-new-node" nodeId="11" enclosingId="10">[Pipeline] sh` + "\n</span>" +
					`<span class="pipeline-node-11">build output line` + "\n</span>" +
					"Finished: SUCCESS\n"
				w.Header().Set("X-Text-Size", strconv.Itoa(len(body)))
				_, _ = w.Write([]byte(body))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := buildLoadContext(srv)
		ctx.CacheDir = t.TempDir()
		ctx.DataLogsDir = t.TempDir()

		m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "12", 140, 35)
		defer func() { _ = m.CleanUp() }()

		buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
		_, next := m.Update(logMsg)
		drainLogViewerCmds(t, m, next)
		initialViewer := m.logPane.viewer
		if initialViewer == nil {
			t.Fatal("initial log viewer did not open")
		}

		_, next = m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)

		if htmlHits.Load() != 1 {
			t.Fatalf("progressiveHtml hits = %d, want 1", htmlHits.Load())
		}
		if m.logPane.viewer != initialViewer {
			t.Fatal("BuildFetchedMsg replaced already-loaded log viewer")
		}
		if !m.logPane.fullLogTerminal {
			t.Fatal("fullLogTerminal = false after terminal BuildFetchedMsg")
		}

		_, cmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
		drainLogViewerCmds(t, m, cmd)
		if htmlHits.Load() != 1 {
			t.Fatalf("stage scope re-fetched progressiveHtml (%d hits)", htmlHits.Load())
		}
		if got := ansi.Strip(m.View()); !strings.Contains(got, "build output line") || strings.Contains(got, "Started by user admin") {
			t.Fatalf("stage scope did not isolate stage 10:\n%s", got)
		}
	})

	t.Run("terminal progressiveText log arrives before build metadata", func(t *testing.T) {
		var textHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/job/demo/13/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"13","name":"#13","status":"SUCCESS","endTimeMillis":2000,"stages":[{"id":"10","name":"Build","status":"SUCCESS"}]}`))
			case "/job/demo/13/api/json":
				_, _ = w.Write([]byte(`{"number":13,"result":"SUCCESS"}`))
			case "/job/demo/13/execution/node/10/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"10","name":"Build","status":"SUCCESS","stageFlowNodes":[{"id":"11","name":"sh","status":"SUCCESS"}]}`))
			case "/job/demo/13/logText/progressiveText":
				textHits.Add(1)
				body := "Started by user admin\n[Pipeline] { (Build)\ncompile ok\n[Pipeline] // stage\nFinished: SUCCESS\n"
				w.Header().Set("X-Text-Size", strconv.Itoa(len(body)))
				_, _ = w.Write([]byte(body))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := buildLoadContext(srv)
		ctx.CacheDir = t.TempDir()
		ctx.DataLogsDir = t.TempDir()

		m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "13", 140, 35)
		defer func() { _ = m.CleanUp() }()

		buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
		_, next := m.Update(logMsg)
		drainLogViewerCmds(t, m, next)
		initialViewer := m.logPane.viewer

		_, next = m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)

		if textHits.Load() != 1 {
			t.Fatalf("progressiveText hits = %d, want 1", textHits.Load())
		}
		if m.logPane.viewer != initialViewer {
			t.Fatal("BuildFetchedMsg replaced already-loaded progressiveText viewer")
		}
		if !m.logPane.fullLogTerminal {
			t.Fatal("fullLogTerminal = false after terminal BuildFetchedMsg")
		}

		_, cmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
		drainLogViewerCmds(t, m, cmd)
		if textHits.Load() != 1 {
			t.Fatalf("stage scope re-fetched progressiveText (%d hits)", textHits.Load())
		}
		if got := ansi.Strip(m.View()); !strings.Contains(got, "compile ok") || strings.Contains(got, "Finished: SUCCESS") {
			t.Fatalf("plain-text stage scope did not isolate stage Build:\n%s", got)
		}
	})

	t.Run("consoleText snapshot drains final output in place once terminal metadata arrives", func(t *testing.T) {
		for _, buildFirst := range []bool{false, true} {
			name := "log_before_build"
			if buildFirst {
				name = "build_before_log"
			}
			t.Run(name, func(t *testing.T) {
				var consoleHits atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/job/demo/18/wfapi/describe/api/json":
						_, _ = w.Write([]byte(`{"id":"18","name":"#18","status":"SUCCESS","endTimeMillis":2000,"stages":[{"id":"10","name":"Build","status":"SUCCESS"}]}`))
					case "/job/demo/18/api/json":
						_, _ = w.Write([]byte(`{"number":18,"result":"SUCCESS"}`))
					case "/job/demo/18/execution/node/10/wfapi/describe/api/json":
						_, _ = w.Write([]byte(`{"id":"10","name":"Build","status":"SUCCESS","stageFlowNodes":[{"id":"11","name":"sh","status":"SUCCESS"}]}`))
					case "/job/demo/18/consoleText/":
						if consoleHits.Add(1) == 1 {
							// Snapshot taken before build finished (no trailing newline on last partial line).
							_, _ = w.Write([]byte("Started by user admin\n[Pipeline] { (Build)\ncompile"))
							return
						}
						// Final output once build is terminal, including unterminated final line.
						_, _ = w.Write([]byte("Started by user admin\n[Pipeline] { (Build)\ncompile ok\n[Pipeline] // stage\nFinished: SUCCESS"))
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()

				ctx := buildLoadContext(srv)
				ctx.CacheDir = t.TempDir()
				ctx.DataLogsDir = t.TempDir()

				m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "18", 140, 35)
				defer func() { _ = m.CleanUp() }()

				buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
				var initialViewer *logviewer.Model
				if buildFirst {
					_, next := m.Update(buildMsg)
					drainLogViewerCmds(t, m, next)
					_, next = m.Update(logMsg)
					drainLogViewerCmds(t, m, next)
					initialViewer = m.logPane.viewer
				} else {
					_, next := m.Update(logMsg)
					drainLogViewerCmds(t, m, next)
					initialViewer = m.logPane.viewer
					if initialViewer == nil {
						t.Fatal("initial consoleText viewer did not open")
					}
					_, next = m.Update(buildMsg)
					drainLogViewerCmds(t, m, next)
				}

				if consoleHits.Load() != 2 {
					t.Fatalf("consoleText hits = %d, want 2 (initial snapshot + terminal drain)", consoleHits.Load())
				}
				if m.logPane.viewer != initialViewer {
					t.Fatal("terminal consoleText drain replaced already-loaded viewer")
				}
				if !m.logPane.fullLogTerminal {
					t.Fatal("fullLogTerminal = false after consoleText drain")
				}
				if got := m.logPane.viewer.TotalLines(); got != 5 {
					t.Fatalf("TotalLines() = %d, want 5", got)
				}
				if view := ansi.Strip(m.View()); !strings.Contains(view, "Finished: SUCCESS") {
					t.Fatalf("drained consoleText missing final output:\n%s", view)
				}

				_, cmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
				drainLogViewerCmds(t, m, cmd)
				if consoleHits.Load() != 2 {
					t.Fatalf("stage scope re-fetched consoleText (%d hits)", consoleHits.Load())
				}
				if got := ansi.Strip(m.View()); !strings.Contains(got, "compile ok") || strings.Contains(got, "Finished: SUCCESS") {
					t.Fatalf("drained consoleText stage scope did not isolate stage Build:\n%s", got)
				}
			})
		}
	})

	t.Run("terminal build metadata arrives before log download completes", func(t *testing.T) {
		var htmlHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/job/demo/14/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"14","name":"#14","status":"SUCCESS","endTimeMillis":2000,"stages":[{"id":"10","name":"Build","status":"SUCCESS"}]}`))
			case "/job/demo/14/api/json":
				_, _ = w.Write([]byte(`{"number":14,"result":"SUCCESS"}`))
			case "/job/demo/14/execution/node/10/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"10","name":"Build","status":"SUCCESS","stageFlowNodes":[{"id":"11","name":"sh","status":"SUCCESS"}]}`))
			case "/job/demo/14/logText/progressiveHtml":
				htmlHits.Add(1)
				body := "Started by user admin\n" +
					`<span class="pipeline-new-node" nodeId="10" enclosingId="2">[Pipeline] { (Build)` + "\n</span>" +
					`<span class="pipeline-new-node" nodeId="11" enclosingId="10">[Pipeline] sh` + "\n</span>" +
					`<span class="pipeline-node-11">build output line` + "\n</span>" +
					"Finished: SUCCESS\n"
				w.Header().Set("X-Text-Size", strconv.Itoa(len(body)))
				_, _ = w.Write([]byte(body))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := buildLoadContext(srv)
		ctx.CacheDir = t.TempDir()
		ctx.DataLogsDir = t.TempDir()

		m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "14", 140, 35)
		defer func() { _ = m.CleanUp() }()

		buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
		_, next := m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)
		_, next = m.Update(logMsg)
		drainLogViewerCmds(t, m, next)

		if htmlHits.Load() != 1 {
			t.Fatalf("progressiveHtml hits = %d, want 1", htmlHits.Load())
		}
		if !m.logPane.fullLogTerminal {
			t.Fatal("fullLogTerminal = false after BuildFetchedMsg + FullLogDownloadedMsg")
		}
		_, cmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
		drainLogViewerCmds(t, m, cmd)
		if got := ansi.Strip(m.View()); !strings.Contains(got, "build output line") || strings.Contains(got, "Started by user admin") {
			t.Fatalf("stage scope did not isolate stage 10:\n%s", got)
		}
	})

	t.Run("active build log arrives before build metadata without restarting stream", func(t *testing.T) {
		recordStart, getStarts := newStartRecorder()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/job/demo/15/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"15","name":"#15","status":"IN_PROGRESS","stages":[{"id":"6","name":"Run","status":"IN_PROGRESS"}]}`))
			case "/job/demo/15/api/json":
				_, _ = w.Write([]byte(`{"number":15,"building":true}`))
			case "/job/demo/15/execution/node/6/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"6","name":"Run","status":"IN_PROGRESS","stageFlowNodes":[{"id":"61","name":"sh","status":"IN_PROGRESS"}]}`))
			case "/job/demo/15/logText/progressiveHtml":
				start := r.URL.Query().Get("start")
				recordStart(start)
				if start == "0" {
					w.Header().Set("X-Text-Size", "50")
					w.Header().Set("X-More-Data", "true")
					_, _ = w.Write([]byte("booting\nstep 1\n"))
					return
				}
				w.Header().Set("X-Text-Size", "80")
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte("step 2 live\n"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := buildLoadContext(srv)
		ctx.CacheDir = t.TempDir()
		ctx.DataLogsDir = t.TempDir()

		m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "15", 140, 35)
		m.logPane.liveInterval = time.Millisecond
		defer func() { _ = m.CleanUp() }()

		buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
		_, next := m.Update(logMsg)
		drainLogViewerCmds(t, m, next)
		initialViewer := m.logPane.viewer
		if initialViewer == nil {
			t.Fatal("initial live viewer did not open")
		}

		_, next = m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)

		if got := getStarts(); len(got) != 1 || got[0] != "0" {
			t.Fatalf("progressiveHtml starts after BuildFetchedMsg = %v, want [0] (no duplicate fetch)", got)
		}
		if m.logPane.viewer != initialViewer {
			t.Fatal("BuildFetchedMsg replaced live viewer")
		}
		if !m.logPane.live || !m.logPane.following {
			t.Fatalf("live=%v following=%v, want true/true", m.logPane.live, m.logPane.following)
		}

		_, next = m.Update(LiveLogTickMsg{model: m, Generation: m.logPane.fullLogGen})
		drainLogViewerCmds(t, m, next)
		if got := getStarts(); len(got) != 2 || got[1] != "50" {
			t.Fatalf("progressiveHtml starts after live tick = %v, want [0 50]", got)
		}
		if m.logPane.viewer != initialViewer {
			t.Fatal("incremental tick replaced live viewer")
		}
		if got := m.logPane.viewer.TotalLines(); got != 3 {
			t.Fatalf("TotalLines() = %d, want 3", got)
		}
	})

	t.Run("build finishes between initial live log and build metadata drains incrementally", func(t *testing.T) {
		recordStart, getStarts := newStartRecorder()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/job/demo/16/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"16","name":"#16","status":"SUCCESS","endTimeMillis":2000,"stages":[{"id":"6","name":"Run","status":"SUCCESS"}]}`))
			case "/job/demo/16/api/json":
				_, _ = w.Write([]byte(`{"number":16,"result":"SUCCESS"}`))
			case "/job/demo/16/execution/node/6/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"6","name":"Run","status":"SUCCESS","stageFlowNodes":[{"id":"61","name":"sh","status":"SUCCESS"}]}`))
			case "/job/demo/16/logText/progressiveHtml":
				start := r.URL.Query().Get("start")
				recordStart(start)
				if start == "0" {
					w.Header().Set("X-Text-Size", "50")
					w.Header().Set("X-More-Data", "true")
					_, _ = w.Write([]byte("booting\nstep 1\n"))
					return
				}
				w.Header().Set("X-Text-Size", "80")
				_, _ = w.Write([]byte("Finished: SUCCESS\n"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := buildLoadContext(srv)
		ctx.CacheDir = t.TempDir()
		ctx.DataLogsDir = t.TempDir()

		m := NewModelForLogFromURL(ctx, srv.URL+"/job/demo/", "16", 140, 35)
		m.logPane.liveInterval = time.Millisecond
		defer func() { _ = m.CleanUp() }()

		buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
		_, next := m.Update(logMsg)
		drainLogViewerCmds(t, m, next)
		initialViewer := m.logPane.viewer

		_, next = m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)

		if got := getStarts(); len(got) != 2 || got[0] != "0" || got[1] != "50" {
			t.Fatalf("progressiveHtml starts = %v, want [0 50] (incremental drain, not restart)", got)
		}
		if m.logPane.viewer != initialViewer {
			t.Fatal("completion drain replaced log viewer")
		}
		if m.logPane.live || !m.logPane.fullLogTerminal {
			t.Fatalf("after drain live=%v fullLogTerminal=%v, want false/true", m.logPane.live, m.logPane.fullLogTerminal)
		}
		if got := m.logPane.viewer.TotalLines(); got != 3 {
			t.Fatalf("TotalLines() = %d, want 3", got)
		}
	})

	t.Run("NewModelForLog active build does not restart stream on BuildFetchedMsg", func(t *testing.T) {
		recordStart, getStarts := newStartRecorder()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/job/demo/17/api/json":
				_, _ = w.Write([]byte(`{"number":17,"building":true}`))
			case "/job/demo/17/execution/node/6/wfapi/describe/api/json":
				_, _ = w.Write([]byte(`{"id":"6","name":"Run","status":"IN_PROGRESS","stageFlowNodes":[{"id":"61","name":"sh","status":"IN_PROGRESS"}]}`))
			case "/job/demo/17/logText/progressiveHtml":
				recordStart(r.URL.Query().Get("start"))
				w.Header().Set("X-Text-Size", "50")
				w.Header().Set("X-More-Data", "true")
				_, _ = w.Write([]byte("booting\nstep 1\n"))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		ctx := buildLoadContext(srv)
		ctx.CacheDir = t.TempDir()
		ctx.DataLogsDir = t.TempDir()
		job := &gojenkins.Job{Jenkins: ctx.Jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"}}
		run := gojenkins.PipelineRun{
			ID: "17", Name: "#17", Job: job, Base: "/job/demo/17", Status: "IN_PROGRESS",
			Stages: []gojenkins.PipelineNode{{ID: "6", Name: "Run", Status: "IN_PROGRESS"}},
		}

		m := NewModelForLog(ctx, run, 140, 35)
		m.logPane.liveInterval = time.Millisecond
		defer func() { _ = m.CleanUp() }()

		buildMsg, logMsg := splitLogInitMsgs(t, m.Init())
		_, next := m.Update(logMsg)
		drainLogViewerCmds(t, m, next)
		initialViewer := m.logPane.viewer

		_, next = m.Update(buildMsg)
		drainLogViewerCmds(t, m, next)

		if got := getStarts(); len(got) != 1 || got[0] != "0" {
			t.Fatalf("progressiveHtml starts = %v, want [0]", got)
		}
		if m.logPane.viewer != initialViewer {
			t.Fatal("BuildFetchedMsg replaced already-loaded live viewer")
		}
	})
}
