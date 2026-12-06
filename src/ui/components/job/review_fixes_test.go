package job

import (
	cc "context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func makeNumberedRuns(n int) []gojenkins.PipelineRun {
	runs := make([]gojenkins.PipelineRun, n)
	for i := range n {
		id := fmt.Sprintf("%d", n-i)
		runs[i] = gojenkins.PipelineRun{
			ID:        id,
			Name:      "#" + id,
			Status:    "SUCCESS",
			StartTime: 1_700_000_000_000 + int64(n-i)*60_000,
			EndTime:   1_700_000_005_000 + int64(n-i)*60_000,
			Duration:  5000,
			Stages: []gojenkins.PipelineNode{
				{ID: "1", Name: "Build", Status: "SUCCESS", ExecNode: "linux-1", Duration: 2000},
			},
		}
	}
	return runs
}

func TestBuildsFilterAcceptsPasteAndFuzzyIDAndArrowCommit(t *testing.T) {
	runs := []gojenkins.PipelineRun{
		{ID: "1234", Name: "#1234", Status: "SUCCESS", EndTime: 1000, Duration: 1000},
		{ID: "5678", Name: "#5678", Status: "SUCCESS", EndTime: 1000, Duration: 1000},
	}
	m := newLoadedTestJobModel(t, 120, 30, runs)
	defer func() { _ = m.CleanUp() }()

	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.IsCapturingInput() {
		t.Fatal("expected filter capture mode")
	}

	// Bracketed paste delivers tea.PasteMsg; fuzzy "#14" matches "#1234".
	_, _ = m.Update(tea.PasteMsg{Content: "#14"})
	if len(m.buildsPane.filtered) != 1 || m.buildsPane.filtered[0].ID != "1234" {
		t.Fatalf("pasted fuzzy filter '#14' = %+v, want only #1234", m.buildsPane.filtered)
	}

	// Arrow Down commits a matching filter (F49).
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if m.IsCapturingInput() || !m.buildsPane.hasActiveFilter() {
		t.Fatalf("Down did not commit filter: capturing=%v active=%v", m.IsCapturingInput(), m.buildsPane.hasActiveFilter())
	}
}

func TestBuildsFilterDisabledOnEmptyHistory(t *testing.T) {
	m := newLoadedTestJobModel(t, 120, 30, nil)
	defer func() { _ = m.CleanUp() }()

	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if m.IsCapturingInput() {
		t.Fatal("pressing / on empty build history must not capture input")
	}
}

func TestBuildsFilterHeaderStaysVisibleWhenScrolledAndPageKeysWork(t *testing.T) {
	runs := makeNumberedRuns(25)
	m := newLoadedTestJobModel(t, 120, 18, runs)
	defer func() { _ = m.CleanUp() }()

	// End jumps to the oldest build (#1).
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	if got := m.buildsPane.selectedRunID(); got != "1" {
		t.Fatalf("End selected %q, want 1", got)
	}
	if !strings.Contains(ansi.Strip(m.View()), "#1 ") {
		t.Fatalf("selected oldest build #1 not visible after End")
	}

	// Pressing / while scrolled to the bottom still displays the filter bar.
	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, " / ") {
		t.Fatalf("filter bar missing when scrolled down:\n%s", plain)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Home jumps back to newest (#25), PageDown moves down a page.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyHome})
	if got := m.buildsPane.selectedRunID(); got != "25" {
		t.Fatalf("Home selected %q, want 25", got)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	if m.buildsPane.selectedIdx == 0 {
		t.Fatal("PageDown did not advance selection")
	}

	// Vim-style aliases G/g/l/h also navigate builds.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	if got := m.buildsPane.selectedRunID(); got != "1" {
		t.Fatalf("G selected %q, want 1", got)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	if got := m.buildsPane.selectedRunID(); got != "25" {
		t.Fatalf("g selected %q, want 25", got)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.buildsPane.selectedIdx == 0 {
		t.Fatal("l did not advance a page")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"})
	if m.buildsPane.selectedIdx != 0 {
		t.Fatalf("h returned to index %d, want 0", m.buildsPane.selectedIdx)
	}
}

func TestBuildsRowCacheInvalidatesWhenFilterChangesColumns(t *testing.T) {
	run120 := gojenkins.PipelineRun{
		ID: "120", Name: "#120", Status: "SUCCESS",
		StartTime: 1_700_000_000_000, EndTime: 1_700_000_005_000, Duration: 5000,
		Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Deploy", Status: "SUCCESS", Duration: 1000}},
	}
	run119 := gojenkins.PipelineRun{
		ID: "119", Name: "#119", Status: "SUCCESS",
		StartTime: 1_700_000_000_000, EndTime: 1_700_000_005_000, Duration: 5000,
		URLs:   map[string]map[string]string{"artifacts": {"href": "/artifacts"}},
		Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: "SUCCESS", Duration: 1000}},
	}
	m := newLoadedTestJobModel(t, 114, 24, []gojenkins.PipelineRun{run120, run119})
	defer func() { _ = m.CleanUp() }()

	// Render unfiltered first to populate row cache for #120 (without STARTED col).
	before := ansi.Strip(m.View())
	if strings.Contains(before, "STARTED") {
		t.Fatalf("expected unfiltered view at width 114 to omit STARTED column:\n%s", before)
	}

	// Filter to "deploy": only #120 remains (no artifact icon), so STARTED appears.
	m.buildsPane.setFilterText("deploy")
	m.sections.invalidateBuilds()
	after := ansi.Strip(m.View())
	if !strings.Contains(after, formatCompactStartTime(run120.StartTime)) {
		t.Fatalf("cached row #120 missed start time after columns changed:\n%s", after)
	}
}

func TestBuildsSelectionRemainsVisibleAfterClearFilterAndPrepend(t *testing.T) {
	runs := makeNumberedRuns(20)
	runs[len(runs)-1].Stages = []gojenkins.PipelineNode{
		{ID: "1", Name: "unique-oldest", Status: "SUCCESS", ExecNode: "linux-1", Duration: 2000},
	}
	m := newLoadedTestJobModel(t, 120, 16, runs)
	defer func() { _ = m.CleanUp() }()

	// Filter to oldest run (#1), render, then clear filter: #1 must stay visible.
	m.buildsPane.setFilterText("unique-oldest")
	if got := m.buildsPane.selectedRunID(); got != "1" {
		t.Fatalf("expected #1 selected when filtered, got %q", got)
	}
	_ = m.View()
	m.buildsPane.cancelFilter()
	m.sections.invalidate()
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "▸") || !strings.Contains(plain, "#1 ") {
		t.Fatalf("selected build #1 not visible after clearing filter:\n%s", plain)
	}

	// Prepending a new build #21 while #1 is selected keeps #1 visible.
	newer := append([]gojenkins.PipelineRun{{
		ID: "21", Name: "#21", Status: "SUCCESS", EndTime: 2_000_000_000_000, Duration: 3000,
	}}, runs...)
	m.setRuns(newer)
	m.sections.invalidate()
	plain = ansi.Strip(m.View())
	if !strings.Contains(plain, "#1 ") {
		t.Fatalf("selected build #1 pushed offscreen after prepend:\n%s", plain)
	}
}

func TestStagesManualPageScrollSurvivesRenderAndSameBuildRefresh(t *testing.T) {
	stages := make([]gojenkins.PipelineNode, 20)
	for i := range stages {
		stages[i] = gojenkins.PipelineNode{
			ID:       fmt.Sprintf("%d", i+1),
			Name:     fmt.Sprintf("Stage-%02d", i+1),
			Status:   "SUCCESS",
			Duration: 1000,
		}
	}
	run := gojenkins.PipelineRun{
		ID: "10", Name: "#10", Status: "SUCCESS", EndTime: 20_000, Duration: 20_000, Stages: stages,
	}
	m := newLoadedTestJobModel(t, 120, 16, []gojenkins.PipelineRun{run})
	defer func() { _ = m.CleanUp() }()

	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	_ = m.View()
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyPgDown})
	offsetAfterPgDown := m.stagesPane.pane.YOffset()
	if offsetAfterPgDown == 0 {
		t.Fatal("PgDown did not scroll stages viewport")
	}

	// Repeated renders must not snap back to the focused stage.
	_ = m.View()
	if got := m.stagesPane.pane.YOffset(); got != offsetAfterPgDown {
		t.Fatalf("View() snapped stages offset from %d to %d", offsetAfterPgDown, got)
	}

	// Same-build refresh with unchanged stages must preserve manual scroll.
	m.setRuns([]gojenkins.PipelineRun{run})
	_ = m.View()
	if got := m.stagesPane.pane.YOffset(); got != offsetAfterPgDown {
		t.Fatalf("same-build refresh snapped stages offset from %d to %d", offsetAfterPgDown, got)
	}
}

func TestStagesSwitchShortToLongRevealsFailedStageAndMissingManualStageResets(t *testing.T) {
	shortRun := gojenkins.PipelineRun{
		ID: "2", Name: "#2", Status: "SUCCESS", EndTime: 5000, Duration: 5000,
		Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Short", Status: "SUCCESS", Duration: 1000}},
	}
	longStages := make([]gojenkins.PipelineNode, 18)
	for i := range longStages {
		st := "SUCCESS"
		if i == 15 {
			st = "FAILED"
		}
		longStages[i] = gojenkins.PipelineNode{
			ID: fmt.Sprintf("%d", i+1), Name: fmt.Sprintf("Step-%02d", i+1), Status: st, Duration: 1000,
		}
	}
	longRun := gojenkins.PipelineRun{
		ID: "1", Name: "#1", Status: "FAILED", EndTime: 20_000, Duration: 20_000, Stages: longStages,
	}

	m := newLoadedTestJobModel(t, 120, 16, []gojenkins.PipelineRun{shortRun, longRun})
	defer func() { _ = m.CleanUp() }()

	// Render short run first so viewport has short content.
	_ = m.View()

	// Switch to long run; its first failed stage (Step-16) must be visible on the first render.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "Step-16") {
		t.Fatalf("failed stage Step-16 hidden after switching from short to long run:\n%s", plain)
	}

	// Manually select Step-01, then refresh without Step-01: focus falls back to Step-16.
	m.stagesPane.userSelectedStage = true
	m.stagesPane.focusedStageIdx = 0
	trimmed := longRun
	trimmed.Stages = longStages[1:]
	m.stagesPane.setRun(&trimmed)
	if m.stagesPane.userSelectedStage {
		t.Fatal("userSelectedStage should clear when manually selected stage disappears")
	}
	if st, ok := m.stagesPane.focusedStage(); !ok || st.Name != "Step-16" {
		t.Fatalf("expected fallback to failed stage Step-16, got %+v (ok=%v)", st, ok)
	}
}

func TestRunParamsScopedByRequestIDAndFallbackOnBulkErrorAndRetryTransient(t *testing.T) {
	var singleCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/job/demo/api/json"):
			w.WriteHeader(http.StatusServiceUnavailable)
		case strings.HasSuffix(r.URL.Path, "/job/demo/10/api/json"):
			singleCalls++
			if singleCalls == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"number":10,"actions":[{"parameters":[{"_class":"hudson.model.StringParameterValue","name":"ENV","value":"prod"}]}]}`))
		case strings.HasSuffix(r.URL.Path, "/job/demo/9/api/json"):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	cfg := config.GetDefaultConfig()
	ctx := &context.ProgramContext{
		Config:  cfg,
		Jenkins: gojenkins.CreateJenkins(srv.Client(), srv.URL),
	}
	jobObj := &gojenkins.Job{
		Base: "/job/demo",
		Raw: &gojenkins.JobResponse{
			Name: "demo",
			URL:  srv.URL + "/job/demo/",
			Property: []struct {
				ParameterDefinitions []gojenkins.ParameterDefinition `json:"parameterDefinitions"`
			}{{
				ParameterDefinitions: []gojenkins.ParameterDefinition{{
					Name: "ENV", Type: "StringParameterDefinition",
					DefaultParameterValue: struct {
						Name  string      `json:"name"`
						Value interface{} `json:"value"`
					}{Name: "ENV", Value: "staging"},
				}},
			}},
		},
	}

	m := NewModel(ctx, 120, 30, jobObj)
	m.entered = true
	m.loading = false
	m.jobLoaded = true
	m.runsLoaded = true
	m.setRuns([]gojenkins.PipelineRun{
		{ID: "10", Name: "#10", Status: "SUCCESS", EndTime: 2000, Duration: 1000},
		{ID: "9", Name: "#9", Status: "SUCCESS", EndTime: 1000, Duration: 1000},
	})
	defer func() { _ = m.CleanUp() }()

	// Start bulk fetch.
	bulkCmd := m.ensureRunParamsCmd()
	if bulkCmd == nil {
		t.Fatal("expected bulk param fetch command")
	}

	// A stale message with a different RequestID must be ignored (F4/F40).
	otherReqID := runParamsRequestSeq.Add(1)
	_, _ = m.Update(RunParamsLoadedMsg{
		RequestID: otherReqID,
		Params:    map[string][]jobParamInsight{"10": {{name: "ENV", defaultValue: "wrong"}}},
	})
	if len(m.runParams) != 0 || !m.runParamsLoading {
		t.Fatal("stale RequestID mutated active model state")
	}

	// Bulk 503 fails and immediately triggers single-run fallback for #10 (F12/F54).
	_, fallbackCmd := m.Update(bulkCmd())
	if fallbackCmd == nil {
		t.Fatal("expected immediate single-run fallback after bulk lookup failure")
	}

	// First single-run attempt returns 503 (transient) — must not permanently fail (F31/F38).
	_, _ = m.Update(fallbackCmd())
	if m.runParamsPermanentFailed["10"] {
		t.Fatal("transient 503 should not mark run permanently failed")
	}

	// Moving away to #9 (404 -> permanent) and back to #10 retries immediately and succeeds.
	_, cmd9 := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if cmd9 == nil {
		t.Fatal("expected single-run fetch for #9")
	}
	_, _ = m.Update(cmd9())
	if !m.runParamsPermanentFailed["9"] {
		t.Fatal("404 should mark #9 permanently failed")
	}

	_, retryCmd10 := m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	if retryCmd10 == nil {
		t.Fatal("reselecting #10 after transient error should retry")
	}
	_, _ = m.Update(retryCmd10())
	if params := m.runParams["10"]; len(params) != 1 || params[0].defaultValue != "prod" {
		t.Fatalf("expected #10 params loaded on retry, got %+v", params)
	}
}

func TestFetchSingleRunParamsValidatesBuildNumber(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/job/demo/10/api/json"):
			// Empty 200 body
		case strings.HasSuffix(r.URL.Path, "/job/demo/11/api/json"):
			_, _ = w.Write([]byte(`{"number":99,"actions":[]}`))
		}
	}))
	defer srv.Close()

	j := gojenkins.CreateJenkins(srv.Client(), srv.URL)
	if _, err := fetchSingleRunParams(cc.Background(), j, "/job/demo", "10"); err == nil {
		t.Fatal("expected error for empty HTTP 200 response")
	}
	if _, err := fetchSingleRunParams(cc.Background(), j, "/job/demo", "11"); err == nil {
		t.Fatal("expected error for mismatched build number")
	}
}

func TestInsightsAnalyticsParamDiffSanitizationAndBudget(t *testing.T) {
	// F8: unstable before failure on same-named parallel stage must report failed (not unstable).
	// F27: in-progress stage duration must be excluded from slowest-stage averages.
	// F9: NOT_EXECUTED stage with empty ExecNode must not add built-in.
	runs := []*gojenkins.PipelineRun{
		{
			ID: "2", Status: "IN_PROGRESS", StartTime: 1000, Duration: 1000,
			Stages: []gojenkins.PipelineNode{
				{ID: "1", Name: "Build", Status: "IN_PROGRESS", Duration: 500, ExecNode: "linux-1"},
				{ID: "2", Name: "Skipped", Status: "NOT_EXECUTED", ExecNode: ""},
			},
		},
		{
			ID: "1", Status: "FAILED", StartTime: 100, EndTime: 6100, Duration: 6000,
			Stages: []gojenkins.PipelineNode{
				{ID: "1", Name: "Build", Status: "SUCCESS", Duration: 6000, ExecNode: "linux-1"},
				{ID: "2", Name: "Test", Status: "UNSTABLE", Duration: 2000, ExecNode: "linux-1"},
				{ID: "3", Name: "Test", Status: "FAILED", Duration: 2000, ExecNode: "linux-1"},
			},
		},
	}

	ins := computeJobInsights(runs, runs[0], nil, runParamsState{})
	if len(ins.failingStages) != 1 || ins.failingStages[0].name != "Test" || ins.failingStages[0].unstable {
		t.Fatalf("expected Test failing stage with unstable=false, got %+v", ins.failingStages)
	}
	foundBuild := false
	for _, st := range ins.slowestStages {
		if st.name == "Build" {
			foundBuild = true
			if st.avgDurationMs != 6000 {
				t.Fatalf("Build avgDurationMs = %d, want 6000 (in-progress 500ms must be excluded)", st.avgDurationMs)
			}
		}
	}
	if !foundBuild {
		t.Fatalf("expected Build entry in slowestStages, got %+v", ins.slowestStages)
	}
	if ins.selected == nil || len(ins.selected.nodes) != 1 || ins.selected.nodes[0] != "linux-1" {
		t.Fatalf("selected nodes = %+v, want [linux-1] without built-in", ins.selected)
	}

	// F10 & F11: raw parameter comparison detects newline/edge-whitespace diff and cleared value.
	defaults := extractJobParams(&gojenkins.JobResponse{
		Property: []struct {
			ParameterDefinitions []gojenkins.ParameterDefinition `json:"parameterDefinitions"`
		}{{
			ParameterDefinitions: []gojenkins.ParameterDefinition{
				{
					Name: "NOTES", Type: "TextParameterDefinition",
					DefaultParameterValue: struct {
						Name  string      `json:"name"`
						Value interface{} `json:"value"`
					}{Name: "NOTES", Value: "a\nb"},
				},
				{
					Name: "TAG", Type: "StringParameterDefinition",
					DefaultParameterValue: struct {
						Name  string      `json:"name"`
						Value interface{} `json:"value"`
					}{Name: "TAG", Value: "v1"},
				},
			},
		}},
	})
	runParams := parseBuildActionParams([]buildActionPayload{{
		Parameters: []buildParamPayload{
			{Class: "hudson.model.TextParameterValue", Name: "NOTES", Value: "a b"},
			{Class: "hudson.model.StringParameterValue", Name: "TAG", Value: ""},
		},
	}})
	annotated := annotateRunParams(runParams, defaults)
	if !annotated[0].isModified {
		t.Fatal("expected NOTES 'a b' vs 'a\\nb' to be marked modified")
	}
	if !annotated[1].isModified {
		t.Fatal("expected cleared TAG '' vs 'v1' to be marked modified")
	}
	theme := styles.GetTheme()
	if line := ansi.Strip(renderParamLine(annotated[1], 40, theme)); !strings.Contains(line, `TAG = ""`) {
		t.Fatalf("cleared param line = %q, want explicit empty value", line)
	}

	// F29: control sequences stripped in parameter, stage, and node renderers.
	dirtyParam := jobParamInsight{name: "P\x1b[31m1", defaultValue: "v\x1b]52;c;abc\x07al"}
	if got := renderParamLine(dirtyParam, 40, theme); strings.Contains(got, "]52;") || strings.Contains(got, "\x07") {
		t.Fatalf("renderParamLine leaked control sequence: %q", got)
	}

	// F50: packed params last row with long first param still shows +N overflow count.
	packed := renderPackedParamsLines([]jobParamInsight{
		{name: "VERY_LONG_PARAMETER_NAME", defaultValue: "very-long-parameter-value"},
		{name: "SECOND", defaultValue: "2"},
		{name: "THIRD", defaultValue: "3"},
	}, 28, 1, theme)
	if len(packed) != 1 || !strings.Contains(ansi.Strip(packed[0]), "+2") {
		t.Fatalf("packed params = %q, want +2 overflow count", packed)
	}

	// F28: with 9 rows left after overview (total height 11) and all 3 trailing sections, Parameters must fit.
	budgetIns := jobInsights{
		totalRuns:     5,
		completedRuns: 5,
		passedCount:   2,
		hasPassRate:   true,
		passRate:      40,
		failingStages: []stageFailureStat{
			{name: "A", failCount: 3, runCount: 5},
			{name: "B", failCount: 2, runCount: 5},
			{name: "C", failCount: 1, runCount: 5},
		},
		slowestStages: []stageDurationStat{
			{name: "A", avgDurationMs: 5000, samples: 5},
			{name: "B", avgDurationMs: 4000, samples: 5},
		},
		params:       []jobParamInsight{{name: "ENV", defaultValue: "prod"}},
		paramsSource: paramsSourceDefaults,
	}
	lines := renderInsightsLines(budgetIns, 40, 11, theme)
	joined := ansi.Strip(strings.Join(lines, "\n"))
	if !strings.Contains(joined, "Parameters") {
		t.Fatalf("Parameters section starved when all 3 trailing sections fit:\n%s", joined)
	}
}

func TestHelpGuardsEmptyFilterAndUnboundPanes(t *testing.T) {
	km := &CommonKeyMap{
		Up:            key.NewBinding(key.WithKeys("k"), key.WithHelp("k", "up")),
		Down:          key.NewBinding(key.WithKeys("j"), key.WithHelp("j", "down")),
		OpenBuildView: key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "open")),
		BackPane:      key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "back")),
	}
	pkm := &paneKeyMap{km: km, pane: JobListView, filter: false}

	// F51: FullHelp omits "clear filter" when no filter is active.
	for _, group := range pkm.FullHelp() {
		for _, b := range group {
			if b.Help().Desc == "clear filter" {
				t.Fatal("FullHelp advertised 'clear filter' with no active filter")
			}
		}
	}

	// F55: ShortHelp omits pane hint when FocusBuilds and FocusStages are unbound.
	for _, b := range pkm.ShortHelp() {
		if b.Help().Desc == "panes" {
			t.Fatalf("ShortHelp advertised unbound pane keys: %+v", b.Help())
		}
	}
}

func TestFetchSingleRunParamsPreservesHTML404Status(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<html><body>Not Found</body></html>"))
	}))
	defer srv.Close()

	j := gojenkins.CreateJenkins(srv.Client(), srv.URL)
	_, err := fetchSingleRunParams(cc.Background(), j, "/job/demo", "10")
	if err == nil {
		t.Fatal("expected error for HTML 404 response")
	}
	if !isPermanentParamFetchErr(err) {
		t.Fatalf("expected HTML 404 to be classified as permanent error, got %v", err)
	}
}

func TestSelectedRunBackfillsJobAndBaseForRetainedBuild(t *testing.T) {
	run := gojenkins.PipelineRun{ID: "1", Name: "#1", Status: "SUCCESS"}
	m := newLoadedTestJobModel(t, 120, 24, []gojenkins.PipelineRun{run})
	defer func() { _ = m.CleanUp() }()

	// Simulate a retained run that arrived before m.job was bound.
	m.buildsPane.allRuns[0].Job = nil
	m.buildsPane.allRuns[0].Base = ""

	got, ok := m.selectedRun()
	if !ok {
		t.Fatal("expected selectedRun to succeed")
	}
	if got.Job == nil {
		t.Fatal("expected selectedRun to backfill Job from m.job")
	}
	if got.Base == "" {
		t.Fatal("expected selectedRun to backfill Base from m.job.Base")
	}
}

func TestShortViewportDoesNotOverflowBuildsPaneFrame(t *testing.T) {
	runs := makeNumberedRuns(5)
	m := newLoadedTestJobModel(t, 120, 8, runs)
	defer func() { _ = m.CleanUp() }()

	lines := strings.Split(m.View(), "\n")
	if len(lines) > 8 {
		t.Fatalf("View() height = %d lines, want <= 8", len(lines))
	}
}

func TestStagesFocusStaysVisibleWhenParallelWrapperInsertedAbove(t *testing.T) {
	// Start with 4 sequential stages; focus stage 4 on a short pane so it sits at bottom visible row.
	initial := gojenkins.PipelineRun{
		ID: "10", Name: "#10", Status: "IN_PROGRESS", StartTime: 1000,
		Stages: []gojenkins.PipelineNode{
			{ID: "1", Name: "S1", Status: "SUCCESS", StartTime: 1000, Duration: 1000},
			{ID: "2", Name: "S2", Status: "SUCCESS", StartTime: 2000, Duration: 1000},
			{ID: "3", Name: "S3", Status: "SUCCESS", StartTime: 3000, Duration: 1000},
			{ID: "4", Name: "Branch-A", Status: "IN_PROGRESS", StartTime: 4000, Duration: 1000},
		},
	}
	m := newLoadedTestJobModel(t, 120, 12, []gojenkins.PipelineRun{initial})
	defer func() { _ = m.CleanUp() }()

	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	_ = m.View()

	// A parallel sibling Branch-B appears with the same start time, inserting a group wrapper above Branch-A.
	updated := initial
	updated.Stages = append(append([]gojenkins.PipelineNode(nil), initial.Stages...),
		gojenkins.PipelineNode{ID: "5", Name: "Branch-B", Status: "IN_PROGRESS", StartTime: 4000, Duration: 1000},
	)
	m.stagesPane.setRun(&updated)
	plain := ansi.Strip(m.stagesPane.render(false, ""))
	if !strings.Contains(plain, "Branch-A") {
		t.Fatalf("focused stage Branch-A pushed offscreen after parallel wrapper insertion:\n%s", plain)
	}
}

func TestCopyNodeMatchesFocusedStageInStagesPane(t *testing.T) {
	run := gojenkins.PipelineRun{
		ID: "10", Name: "#10", Status: "SUCCESS", EndTime: 5000, Duration: 5000,
		Stages: []gojenkins.PipelineNode{
			{ID: "1", Name: "Build", Status: "SUCCESS", ExecNode: "linux-1", Duration: 2000},
			{ID: "2", Name: "Test", Status: "SUCCESS", ExecNode: "mac-1", Duration: 3000},
		},
	}
	m := newLoadedTestJobModel(t, 120, 24, []gojenkins.PipelineRun{run})
	defer func() { _ = m.CleanUp() }()

	// Focus [2] stages and move to "Test" (mac-1).
	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})

	cmd := m.CopyNode()
	if cmd == nil {
		t.Fatal("expected CopyNode cmd")
	}
	msg := cmd()
	batch, ok := msg.(tea.BatchMsg)
	if !ok {
		t.Fatalf("expected direct single-node copy batch when stage focused, got %T", msg)
	}
	foundCopy := false
	for _, sub := range batch {
		if sub == nil {
			continue
		}
		if s := fmt.Sprintf("%+v", sub()); strings.Contains(s, "Copied node: mac-1") {
			foundCopy = true
		}
	}
	if !foundCopy {
		t.Fatal("expected CopyNode in Stages pane to copy focused stage node 'mac-1'")
	}
}

func TestCopyNodeResolvesSummaryOnlyExecutorsAndCaches(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/job/demo/10/execution/node/6/wfapi/describe/api/json":
			hits++
			_, _ = w.Write([]byte(`{"id":"6","name":"Build","status":"SUCCESS","execNode":"linux-1"}`))
		case "/job/demo/11/execution/node/7/wfapi/describe/api/json":
			hits++
			_, _ = w.Write([]byte(`{"id":"7","name":"BuiltIn","status":"SUCCESS","execNode":""}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(srv.Client(), srv.URL)
	ctx := &context.ProgramContext{Config: cfg, Jenkins: jenkins}
	jobObj := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/demo",
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: srv.URL + "/job/demo/"},
	}

	m := NewModel(ctx, 120, 24, jobObj)
	m.entered = true
	m.loading = false
	m.jobLoaded = true
	m.runsLoaded = true
	m.setRuns([]gojenkins.PipelineRun{
		{
			ID: "10", Name: "#10", Base: "/job/demo/10", Job: jobObj, Status: "SUCCESS", EndTime: 5000, Duration: 5000,
			Stages: []gojenkins.PipelineNode{{ID: "6", Name: "Build", Status: "SUCCESS", ExecNode: ""}},
		},
		{
			ID: "11", Name: "#11", Base: "/job/demo/11", Job: jobObj, Status: "SUCCESS", EndTime: 4000, Duration: 4000,
			Stages: []gojenkins.PipelineNode{{ID: "7", Name: "BuiltIn", Status: "SUCCESS", ExecNode: ""}},
		},
	})
	defer func() { _ = m.CleanUp() }()

	// First CopyNode resolves summary-only ExecNode via stage-detail endpoint.
	cmd := m.CopyNode()
	if cmd == nil {
		t.Fatal("expected async resolution cmd")
	}
	resolvedMsg := cmd()
	_, copyCmd := m.Update(resolvedMsg)
	if copyCmd == nil {
		t.Fatal("expected copy cmd after resolution")
	}
	assertCopyBatchContains := func(c tea.Cmd, want string) {
		t.Helper()
		batch, ok := c().(tea.BatchMsg)
		if !ok {
			t.Fatalf("expected tea.BatchMsg, got %T", c())
		}
		for _, sub := range batch {
			if sub != nil && strings.Contains(fmt.Sprintf("%+v", sub()), want) {
				return
			}
		}
		t.Fatalf("copy batch did not contain %q", want)
	}
	assertCopyBatchContains(copyCmd, "Copied node: linux-1")
	if hits != 1 {
		t.Fatalf("expected 1 stage-detail fetch, got %d", hits)
	}

	// Second CopyNode on the same run hits cache without another HTTP request.
	assertCopyBatchContains(m.CopyNode(), "Copied node: linux-1")
	if hits != 1 {
		t.Fatalf("expected cached copy to make 0 extra fetches, got %d total", hits)
	}

	// Switch to #11 where the stage genuinely ran on built-in (empty ExecNode).
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	cmd2 := m.CopyNode()
	_, copyCmd2 := m.Update(cmd2())
	assertCopyBatchContains(copyCmd2, "Copied node: built-in (empty)")
	if hits != 2 {
		t.Fatalf("expected 2 total fetches, got %d", hits)
	}
	// Cached empty built-in does not re-fetch.
	assertCopyBatchContains(m.CopyNode(), "Copied node: built-in (empty)")
	if hits != 2 {
		t.Fatalf("expected cached built-in to make 0 extra fetches, got %d total", hits)
	}
}
