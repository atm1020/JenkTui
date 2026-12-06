package build

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/components/logviewer"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func drainSidebarCmds(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil {
			continue
		}
		for _, msg := range messages(cur) {
			switch msg.(type) {
			case BuildFetchedMsg, NodeDownloadedMsg, SidebarNodeDownloadedMsg,
				StepLogFetchedMsg, FullLogDownloadedMsg, ScopedLogExtractedMsg,
				ScopedLogAppendedMsg, logviewer.FileReadyMsg, logviewer.ChunkLoadedMsg:
				_, next := m.Update(msg)
				queue = append(queue, next)
			}
		}
	}
}

func TestZoomedLogSidebarToggleFocusAndReset(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/webapp/16/api/json":
			_, _ = w.Write([]byte(`{"number":16,"result":"FAILURE"}`))
		case "/job/webapp/16/logText/progressiveHtml":
			w.Header().Set("X-Text-Size", strconv.Itoa(len(sampleParallelProgressiveHTML)))
			_, _ = w.Write([]byte(sampleParallelProgressiveHTML))
		case "/job/webapp/16/execution/node/22/wfapi/describe/api/json":
			_, _ = w.Write([]byte(`{
				"id":"22","name":"Integration","status":"FAILED","execNode":"agent-2",
				"stageFlowNodes":[
					{"id":"28","name":"Run Integration","status":"FAILED","startTimeMillis":2000,"durationMillis":6000}
				]
			}`))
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
			{ID: "22", Name: "Integration", Status: "FAILED", StartTime: base + 2000, Duration: 6000},
		},
	}

	m := NewModel(ctx, run, 120, 32)
	_, cmd := m.Update(BuildFetchedMsg{
		model:          m,
		Generation:     m.fetchGeneration,
		PipelineRun:    run,
		FocusedStageID: "22",
		Node: &gojenkins.PipelineNode{
			ID: "22", Name: "Integration", Status: "FAILED", ExecNode: "agent-2",
			StageFlowNodes: []gojenkins.PipelineNode{
				{ID: "28", Name: "Run Integration", Status: "FAILED", Duration: 6000},
			},
		},
		Build: gojenkins.Build{Raw: &gojenkins.BuildResponse{Number: 16, Result: "FAILURE"}},
	})
	drainSidebarCmds(t, m, cmd)

	// Pressing '\' when NOT zoomed is a no-op.
	_, _ = m.Update(tea.KeyPressMsg{Code: '\\', Text: "\\"})
	if m.isLogSidebarOpen() {
		t.Fatal("sidebar should not open when log is not zoomed")
	}

	// Focus log pane, then zoom log with 'z': sidebar defaults to closed.
	_, _ = m.Update(tea.KeyPressMsg{Code: '3', Text: "3"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.logPane.zoomed {
		t.Fatal("expected zoomed log mode")
	}
	if m.isLogSidebarOpen() {
		t.Fatal("sidebar should default to closed on zoom")
	}

	// Open sidebar with '\': focuses paneLogSidebar and expands only the active stage.
	_, openCmd := m.Update(tea.KeyPressMsg{Code: '\\', Text: "\\"})
	drainSidebarCmds(t, m, openCmd)
	if !m.isLogSidebarOpen() || m.activePane != paneLogSidebar {
		t.Fatalf("after '\\': open=%v pane=%v, want true/paneLogSidebar", m.isLogSidebarOpen(), m.activePane)
	}
	if !m.logSidebar.expanded["22"] || m.logSidebar.expanded["6"] || m.logSidebar.expanded["20"] {
		t.Fatalf("expected only active stage 22 expanded, got %v", m.logSidebar.expanded)
	}

	// Tab switches focus between sidebar and log WITHOUT unzooming.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.logPane.zoomed || !m.isLogSidebarOpen() || m.activePane != paneLog {
		t.Fatalf("Tab from sidebar: zoomed=%v open=%v pane=%v", m.logPane.zoomed, m.isLogSidebarOpen(), m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if !m.logPane.zoomed || !m.isLogSidebarOpen() || m.activePane != paneLogSidebar {
		t.Fatalf("Tab from log: zoomed=%v open=%v pane=%v", m.logPane.zoomed, m.isLogSidebarOpen(), m.activePane)
	}

	// Enter focuses the log pane while keeping the sidebar open.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !m.logPane.zoomed || !m.isLogSidebarOpen() || m.activePane != paneLog {
		t.Fatalf("Enter from sidebar: zoomed=%v open=%v pane=%v", m.logPane.zoomed, m.isLogSidebarOpen(), m.activePane)
	}

	// First Esc closes the sidebar (staying zoomed); second Esc unzooms.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if !m.logPane.zoomed || m.isLogSidebarOpen() || m.activePane != paneLog {
		t.Fatalf("first Esc: zoomed=%v open=%v pane=%v, want true/false/paneLog", m.logPane.zoomed, m.isLogSidebarOpen(), m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.logPane.zoomed {
		t.Fatal("second Esc should unzoom back to 3-pane build view")
	}

	// Re-zoom, open sidebar, then press 'z' -> unzooms and resets sidebar to closed.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	_, _ = m.Update(tea.KeyPressMsg{Code: '\\', Text: "\\"})
	if !m.isLogSidebarOpen() {
		t.Fatal("expected sidebar open")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.logPane.zoomed || m.logSidebar.open {
		t.Fatalf("z unzoom should close sidebar: zoomed=%v sidebarOpen=%v", m.logPane.zoomed, m.logSidebar.open)
	}
	// Re-zooming again starts with sidebar closed.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.isLogSidebarOpen() {
		t.Fatal("re-zooming should start with sidebar closed")
	}
}

func TestZoomedLogSidebarTreeExpandFetchAndLiveJump(t *testing.T) {
	var unitFetches atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/webapp/16/api/json":
			_, _ = w.Write([]byte(`{"number":16,"result":"FAILURE"}`))
		case "/job/webapp/16/logText/progressiveHtml":
			w.Header().Set("X-Text-Size", strconv.Itoa(len(sampleParallelProgressiveHTML)))
			_, _ = w.Write([]byte(sampleParallelProgressiveHTML))
		case "/job/webapp/16/execution/node/20/wfapi/describe/api/json":
			unitFetches.Add(1)
			_, _ = w.Write([]byte(`{
				"id":"20","name":"Unit","status":"SUCCESS","execNode":"agent-1",
				"stageFlowNodes":[
					{"id":"26","name":"Run Unit Tests","status":"SUCCESS","startTimeMillis":2000,"durationMillis":4000}
				]
			}`))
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
			{ID: "22", Name: "Integration", Status: "FAILED", StartTime: base + 2000, Duration: 6000},
		},
	}

	// Open directly via NewModelForLog (simulating pressing 'L' from Job/My Runs).
	m := NewModelForLog(ctx, run, 120, 32)
	_, cmd := m.Update(BuildFetchedMsg{
		model:          m,
		Generation:     m.fetchGeneration,
		PipelineRun:    run,
		FocusedStageID: "22",
		Node: &gojenkins.PipelineNode{
			ID: "22", Name: "Integration", Status: "FAILED", ExecNode: "agent-2",
			StageFlowNodes: []gojenkins.PipelineNode{
				{ID: "28", Name: "Run Integration", Status: "FAILED", Duration: 6000},
			},
		},
		Build: gojenkins.Build{Raw: &gojenkins.BuildResponse{Number: 16, Result: "FAILURE"}},
	})
	drainSidebarCmds(t, m, cmd)

	// Open sidebar: active stage 22 is expanded, cursor on step 28.
	_, openCmd := m.Update(tea.KeyPressMsg{Code: '\\', Text: "\\"})
	drainSidebarCmds(t, m, openCmd)
	row, ok := m.logSidebar.currentRow()
	if !ok || row.kind != sidebarRowStep || row.step.ID != "28" {
		t.Fatalf("expected cursor on step 28, got %+v (ok=%v)", row, ok)
	}

	// Press 'h' on step -> jumps to parent stage 22 and live-syncs log to stage 22.
	_, jumpCmd := m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	drainSidebarCmds(t, m, jumpCmd)
	row, ok = m.logSidebar.currentRow()
	if !ok || row.kind != sidebarRowStage || row.stageID != "22" {
		t.Fatalf("after 'h' on step: got %+v, want stage 22", row)
	}

	// Press 'k' to move up to stage 20 ("Unit") -> live-syncs full log to stage 20.
	_, upCmd := m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	drainSidebarCmds(t, m, upCmd)
	row, ok = m.logSidebar.currentRow()
	if !ok || row.kind != sidebarRowStage || row.stageID != "20" {
		t.Fatalf("after 'k': got %+v, want stage 20", row)
	}
	wantUnitLine, found := m.logPane.fullLogIndex.JumpLineForStage("20")
	if !found || m.logPane.viewer.CursorLine() != wantUnitLine {
		t.Fatalf("full log cursor = %d, want stage 20 line %d", m.logPane.viewer.CursorLine(), wantUnitLine)
	}

	// Press 'l' to expand stage 20 -> fetches steps on demand and caches them.
	_, expandCmd := m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	drainSidebarCmds(t, m, expandCmd)
	if unitFetches.Load() != 1 {
		t.Fatalf("unit stage GetNode fetches = %d, want 1", unitFetches.Load())
	}

	// Press 'j' to move onto step 26 ("Run Unit Tests") -> live-syncs full log to step 26.
	_, downCmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	drainSidebarCmds(t, m, downCmd)
	row, ok = m.logSidebar.currentRow()
	if !ok || row.kind != sidebarRowStep || row.step.ID != "26" {
		t.Fatalf("after 'j' into expanded Unit: got %+v, want step 26", row)
	}
	wantStepLine, found := m.logPane.fullLogIndex.JumpLineForStep("26")
	if !found || m.logPane.viewer.CursorLine() != wantStepLine {
		t.Fatalf("full log cursor = %d, want step 26 line %d", m.logPane.viewer.CursorLine(), wantStepLine)
	}

	// Collapse and re-expand stage 20 with 'space': should use cache (still 1 fetch).
	_, _ = m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"}) // parent stage 20
	_, _ = m.Update(tea.KeyPressMsg{Code: ' ', Text: " "}) // collapse
	_, reExpand := m.Update(tea.KeyPressMsg{Code: ' ', Text: " "})
	drainSidebarCmds(t, m, reExpand)
	if unitFetches.Load() != 1 {
		t.Fatalf("re-expanding cached stage should not re-fetch; fetches = %d", unitFetches.Load())
	}

	// Verify rendered view shows both log content and sidebar stage/step names.
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "stages") || !strings.Contains(plain, "Run Unit Tests") {
		t.Fatalf("expected zoomed view with sidebar to contain 'stages' and 'Run Unit Tests':\n%s", plain)
	}
}

func TestZoomedLogSidebarLoadingEmptyParallelAndResponsiveWidths(t *testing.T) {
	ctx := &appcontext.ProgramContext{Config: config.GetDefaultConfig()}
	m := NewModel(ctx, gojenkins.PipelineRun{ID: "7"}, 120, 30)
	m.logPane.zoomed = true
	m.activePane = paneLog

	// While loading with no stages, opening sidebar shows loading indicator.
	_, _ = m.Update(tea.KeyPressMsg{Code: '\\', Text: "\\"})
	if !m.isLogSidebarOpen() {
		t.Fatal("expected sidebar open while loading")
	}
	if plain := ansi.Strip(m.View()); !strings.Contains(plain, "Loading stages") {
		t.Fatalf("expected loading state in sidebar:\n%s", plain)
	}

	// Finished loading with 0 stages (freestyle build) shows empty state.
	m.loading = false
	m.sections.invalidate()
	if plain := ansi.Strip(m.View()); !strings.Contains(plain, "No stages available") {
		t.Fatalf("expected empty state in sidebar for stage-less build:\n%s", plain)
	}

	// Parallel group hierarchy: cursor skips non-navigable group header.
	m.stageGraph = stagegraph.Graph{
		Source: stagegraph.SourcePluginGraph,
		Nodes: []stagegraph.StageNode{
			{
				ID: "grp", Name: "Tests", Status: buildstatus.PipelineStatus("SUCCESS"), IsParallel: true, IsWrapper: true,
				Children: []stagegraph.StageNode{
					{ID: "b1", Name: "Unit", Status: buildstatus.PipelineStatus("SUCCESS"), DurationMillis: 1200},
					{ID: "b2", Name: "E2E", Status: buildstatus.PipelineStatus("FAILED"), DurationMillis: 3400},
				},
			},
		},
	}
	m.syncNavStages("", false)
	m.logSidebar.rebuild(m.stageGraph)
	row, ok := m.logSidebar.currentRow()
	if !ok || row.kind != sidebarRowStage || row.stageID != "b1" {
		t.Fatalf("expected cursor to skip group header and land on b1, got %+v", row)
	}

	// Responsive widths: wide (>=80), medium (56..79), ultra-narrow (<56).
	m.wWidth = 100
	logW, sideW := m.zoomedPaneWidths()
	if sideW != 30 || logW != 70 {
		t.Fatalf("w=100: logW=%d sideW=%d, want 70/30", logW, sideW)
	}
	m.wWidth = 64
	logW, sideW = m.zoomedPaneWidths()
	if sideW != 22 || logW != 42 {
		t.Fatalf("w=64: logW=%d sideW=%d, want 42/22", logW, sideW)
	}
	m.wWidth = 48
	m.activePane = paneLogSidebar
	logW, sideW = m.zoomedPaneWidths()
	if logW != 0 || sideW != 48 {
		t.Fatalf("w=48 sidebar focused: logW=%d sideW=%d, want 0/48", logW, sideW)
	}
	m.activePane = paneLog
	logW, sideW = m.zoomedPaneWidths()
	if logW != 48 || sideW != 0 {
		t.Fatalf("w=48 log focused: logW=%d sideW=%d, want 48/0", logW, sideW)
	}
}
