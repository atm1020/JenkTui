package job

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func makeInsightRun(id, status string, durMs int64, stages []gojenkins.PipelineNode) gojenkins.PipelineRun {
	base := int64(1_700_000_000_000)
	end := base + durMs
	if status == "IN_PROGRESS" {
		end = 0
	}
	return gojenkins.PipelineRun{
		ID:        id,
		Name:      "#" + id,
		Status:    status,
		StartTime: base,
		EndTime:   end,
		Duration:  durMs,
		Stages:    stages,
	}
}

func TestComputeJobInsightsMetricsAndStageAnalytics(t *testing.T) {
	runs := []*gojenkins.PipelineRun{
		// Active build at head should not break the streak or skew terminal pass rate.
		ptrRun(makeInsightRun("21", "IN_PROGRESS", 5_000, []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1000, Duration: 2_000, ExecNode: "agent-a"},
			{ID: "2", Name: "Tests", Status: "IN_PROGRESS", StartTime: 3000, Duration: 3_000, ExecNode: "agent-a"},
		})),
		ptrRun(makeInsightRun("20", "SUCCESS", 50_000, []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1000, Duration: 10_000, ExecNode: "agent-a"},
			{ID: "2", Name: "Parallel Tests", Status: "SUCCESS", StartTime: 11000, Duration: 200},
			{ID: "3", Name: "Unit", Status: "SUCCESS", StartTime: 11200, Duration: 15_000, ExecNode: "agent-a"},
			{ID: "4", Name: "Integration", Status: "SUCCESS", StartTime: 11210, Duration: 30_000, ExecNode: "agent-b"},
		})),
		ptrRun(makeInsightRun("19", "SUCCESS", 40_000, []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1000, Duration: 8_000, ExecNode: "agent-a"},
			{ID: "4", Name: "Integration", Status: "SUCCESS", StartTime: 9000, Duration: 20_000, ExecNode: "agent-b"},
		})),
		ptrRun(makeInsightRun("18", "FAILED", 30_000, []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1000, Duration: 6_000, ExecNode: ""},
			{ID: "4", Name: "Integration", Status: "FAILED", StartTime: 7000, Duration: 24_000, ExecNode: "agent-b"},
			{ID: "5", Name: "Deploy", Status: "NOT_EXECUTED", StartTime: 0, Duration: 0},
		})),
	}

	job := &gojenkins.Job{
		Raw: &gojenkins.JobResponse{
			Name: "complex-parallel-pipeline",
			Property: []struct {
				ParameterDefinitions []gojenkins.ParameterDefinition `json:"parameterDefinitions"`
			}{
				{
					ParameterDefinitions: []gojenkins.ParameterDefinition{
						{
							Name: "BRANCH",
							Type: "StringParameterDefinition",
							DefaultParameterValue: struct {
								Name  string      `json:"name"`
								Value interface{} `json:"value"`
							}{Name: "BRANCH", Value: "main"},
						},
						{
							Name: "API_TOKEN",
							Type: "PasswordParameterDefinition",
							DefaultParameterValue: struct {
								Name  string      `json:"name"`
								Value interface{} `json:"value"`
							}{Name: "API_TOKEN", Value: "super-secret-value"},
						},
						{
							Name:    "ENV",
							Type:    "ChoiceParameterDefinition",
							Choices: []string{"staging", "prod"},
						},
					},
				},
			},
		},
	}

	ins := computeJobInsights(runs, runs[3], job, runParamsState{})

	if ins.totalRuns != 4 || ins.completedRuns != 3 || ins.activeCount != 1 {
		t.Fatalf("counts = (total=%d completed=%d active=%d), want (4, 3, 1)", ins.totalRuns, ins.completedRuns, ins.activeCount)
	}
	if !ins.hasPassRate || ins.passRate != 66 {
		t.Fatalf("passRate = (%d, %v), want (66, true)", ins.passRate, ins.hasPassRate)
	}
	if ins.streakCount != 2 || ins.streakOutcome != buildstatus.OutcomeSuccess {
		t.Fatalf("streak = (%d, %v), want (2, OutcomeSuccess)", ins.streakCount, ins.streakOutcome)
	}
	if ins.avgDurMs != 40_000 || ins.minDurMs != 30_000 || ins.maxDurMs != 50_000 {
		t.Fatalf("duration stats = (avg=%d min=%d max=%d), want (40000, 30000, 50000)", ins.avgDurMs, ins.minDurMs, ins.maxDurMs)
	}
	// Sparkline points must be oldest -> newest: #18 (30s), #19 (40s), #20 (50s), #21 (5s).
	if len(ins.sparkPoints) != 4 || ins.sparkPoints[0].durationMs != 30_000 || ins.sparkPoints[3].durationMs != 5_000 {
		t.Fatalf("sparkPoints = %+v, want oldest-first [30s, 40s, 50s, 5s]", ins.sparkPoints)
	}
	if len(ins.failingStages) != 1 || ins.failingStages[0].name != "Integration" ||
		ins.failingStages[0].failCount != 1 || ins.failingStages[0].runCount != 3 {
		t.Fatalf("failingStages = %+v, want [{Integration 1/3}]", ins.failingStages)
	}
	// Slowest stage should be Integration (avg 24666ms) and must NOT include wrapper "Parallel Tests".
	if len(ins.slowestStages) == 0 || ins.slowestStages[0].name != "Integration" {
		t.Fatalf("slowestStages = %+v, want Integration first", ins.slowestStages)
	}
	for _, st := range ins.slowestStages {
		if st.name == "Parallel Tests" {
			t.Fatalf("wrapper stage %q should not appear in slowestStages: %+v", st.name, ins.slowestStages)
		}
	}

	if ins.selected == nil {
		t.Fatal("expected selected build insight")
	}
	if ins.selected.highlightKind != highlightFailed || ins.selected.highlightValue != "Integration" {
		t.Fatalf("selected highlight = (%v, %q), want (highlightFailed, Integration)", ins.selected.highlightKind, ins.selected.highlightValue)
	}
	if !ins.selected.hasAvgDelta || ins.selected.avgDeltaMs != -10_000 {
		t.Fatalf("selected avgDelta = (%d, %v), want (-10000, true)", ins.selected.avgDeltaMs, ins.selected.hasAvgDelta)
	}
	if got := strings.Join(ins.selected.nodes, ","); got != "built-in,agent-b" {
		t.Fatalf("selected nodes = %q, want built-in,agent-b", got)
	}

	if len(ins.params) != 3 {
		t.Fatalf("params count = %d, want 3", len(ins.params))
	}
	if ins.params[0].name != "BRANCH" || ins.params[0].defaultValue != "main" {
		t.Fatalf("param[0] = %+v, want BRANCH=main", ins.params[0])
	}
	if !ins.params[1].isSecret || ins.params[1].defaultValue != "••••" || strings.Contains(ins.params[1].defaultValue, "super-secret") {
		t.Fatalf("secret param must be masked: %+v", ins.params[1])
	}
	if ins.params[2].name != "ENV" || ins.params[2].defaultValue != "staging" {
		t.Fatalf("param[2] = %+v, want ENV=staging (first choice fallback)", ins.params[2])
	}
}

func TestInsightsPanelRendersUpdatesOnSelectionAndCollapsesOnShortTerminal(t *testing.T) {
	runs := make([]gojenkins.PipelineRun, 0, 10)
	for i := 20; i >= 11; i-- {
		status := "SUCCESS"
		branchStatus := [3]string{"SUCCESS", "SUCCESS", "SUCCESS"}
		dur := int64(48_000)
		switch i {
		case 17:
			status = "UNSTABLE"
			branchStatus = [3]string{"SUCCESS", "UNSTABLE", "SUCCESS"}
			dur = 71_000
		case 16, 15, 13:
			status = "FAILED"
			branchStatus = [3]string{"SUCCESS", "FAILED", "SUCCESS"}
			dur = 32_000
		case 11:
			dur = 132_000
		}
		run := parallelWebappRun(fmt.Sprint(i), status, branchStatus)
		run.Duration = dur
		run.EndTime = run.StartTime + dur
		runs = append(runs, run)
	}

	m := newLoadedTestJobModel(t, 140, 50, runs)
	defer func() { _ = m.CleanUp() }()
	m.job.Raw.Property = []struct {
		ParameterDefinitions []gojenkins.ParameterDefinition `json:"parameterDefinitions"`
	}{
		{
			ParameterDefinitions: []gojenkins.ParameterDefinition{
				{
					Name:    "ENV",
					Type:    "ChoiceParameterDefinition",
					Choices: []string{"staging", "prod"},
				},
			},
		},
	}
	m.sections.invalidate()

	plain := ansi.Strip(m.View())
	for _, want := range []string{
		"insights",
		"last 10",
		"Pass rate",
		"60%",
		"Streak",
		"Duration",
		"Selected #20",
		"Top failing stages",
		"Integration",
		"Slowest stages (avg)",
		"Parameters (1)",
		"ENV",
		"staging",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("tall job page missing %q in insights panel:\n%s", want, plain)
		}
	}

	// Verify exact frame height and zero horizontal overflow.
	viewLines := strings.Split(plain, "\n")
	if len(viewLines) != 50 {
		t.Fatalf("view height = %d lines, want 50", len(viewLines))
	}
	for i, line := range viewLines {
		if w := ansi.StringWidth(line); w > 140 {
			t.Fatalf("line %d width = %d, exceeds viewport width 140: %q", i, w, line)
		}
	}

	// Move down to failed build #16 (index 4).
	for range 4 {
		_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	afterSelect := ansi.Strip(m.View())
	if !strings.Contains(afterSelect, "Selected #16") || !strings.Contains(afterSelect, "Failed at") || !strings.Contains(afterSelect, "vs avg)") {
		t.Fatalf("moving selection did not update insights card to #16 failure with vs avg delta:\n%s", afterSelect)
	}

	// Filtering keeps window pass rate (60%) anchored to all runs while updating Selected.
	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "nomatchxyz" {
		_, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	noMatchView := ansi.Strip(m.View())
	if !strings.Contains(noMatchView, "60%") || strings.Contains(noMatchView, "Selected #") {
		t.Fatalf("empty filter should keep job stats and hide Selected section:\n%s", noMatchView)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Short terminal auto-collapses the insights panel so builds retains full height.
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 16})
	shortView := ansi.Strip(m.View())
	if strings.Contains(shortView, "insights") {
		t.Fatalf("short terminal (height 16) should collapse insights panel:\n%s", shortView)
	}

	// Ensure no BgBase painting across themes.
	_, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 50})
	styles.SwitchTheme(styles.Github)
	if strings.Contains(m.View(), "48;2;13;17;23m") {
		t.Fatal("insights panel painted BgBase directly")
	}
}

func TestComputeJobInsightsIgnoresCascadingDownstreamFailures(t *testing.T) {
	runs := []*gojenkins.PipelineRun{
		ptrRun(makeInsightRun("14", "SUCCESS", 40_000, []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1000, Duration: 2_000},
			{ID: "2", Name: "Tests", Status: "SUCCESS", StartTime: 3000, Duration: 200},
			{ID: "3", Name: "Unit", Status: "SUCCESS", StartTime: 3200, Duration: 10_000},
			{ID: "4", Name: "Integration", Status: "SUCCESS", StartTime: 3210, Duration: 15_000},
			{ID: "5", Name: "Finalize", Status: "SUCCESS", StartTime: 19000, Duration: 5_000},
		})),
		ptrRun(makeInsightRun("13", "FAILED", 20_000, []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1000, Duration: 2_000},
			{ID: "2", Name: "Tests", Status: "SUCCESS", StartTime: 3000, Duration: 200},
			{ID: "3", Name: "Unit", Status: "SUCCESS", StartTime: 3200, Duration: 10_000},
			{ID: "4", Name: "Integration", Status: "FAILED", StartTime: 3210, Duration: 12_000},
			// Downstream stage marked FAILED by Jenkins Declarative cascade (80ms).
			{ID: "5", Name: "Finalize", Status: "FAILED", StartTime: 16000, Duration: 80},
		})),
	}

	ins := computeJobInsights(runs, runs[1], nil, runParamsState{})
	if len(ins.failingStages) != 1 || ins.failingStages[0].name != "Integration" ||
		ins.failingStages[0].failCount != 1 || ins.failingStages[0].runCount != 2 {
		t.Fatalf("failingStages = %+v, want only root-cause [{Integration 1/2}]", ins.failingStages)
	}
	for _, st := range ins.slowestStages {
		if st.name == "Finalize" && st.avgDurationMs != 5_000 {
			t.Fatalf("Finalize avgDurationMs = %d, want 5000 (cascaded 80ms run should be excluded)", st.avgDurationMs)
		}
	}
}

func TestPerRunParametersSwitchLiveAcrossBuildsAndCache(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	var batchHits atomic.Int32
	var singleHits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		tree := r.URL.Query().Get("tree")
		switch {
		case r.URL.Path == "/job/complex/api/json" && tree == recentBuildParamsTree:
			batchHits.Add(1)
			_, _ = w.Write([]byte(`{
				"builds": [
					{
						"number": 20,
						"actions": [{
							"parameters": [
								{"_class": "hudson.model.StringParameterValue", "name": "SCENARIO", "value": "success"},
								{"_class": "hudson.model.StringParameterValue", "name": "SPEED", "value": "fast"},
								{"_class": "hudson.model.PasswordParameterValue", "name": "TOKEN", "value": "leaked-secret"}
							]
						}]
					},
					{
						"number": 13,
						"actions": [{
							"parameters": [
								{"_class": "hudson.model.StringParameterValue", "name": "SCENARIO", "value": "fail-parallel"},
								{"_class": "hudson.model.StringParameterValue", "name": "SPEED", "value": "slow"},
								{"_class": "hudson.model.PasswordParameterValue", "name": "TOKEN", "value": "another-secret"}
							]
						}]
					}
				]
			}`))
		case r.URL.Path == "/job/complex/21/api/json" && tree == singleBuildParamsTree:
			singleHits.Add(1)
			_, _ = w.Write([]byte(`{
				"number": 21,
				"actions": [{
					"parameters": [
						{"_class": "hudson.model.StringParameterValue", "name": "SCENARIO", "value": "unstable"},
						{"_class": "hudson.model.StringParameterValue", "name": "SPEED", "value": "normal"}
					]
				}]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	j := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/complex",
		Raw: &gojenkins.JobResponse{
			Name:  "complex",
			URL:   server.URL + "/job/complex/",
			Color: "blue",
			Property: []struct {
				ParameterDefinitions []gojenkins.ParameterDefinition `json:"parameterDefinitions"`
			}{
				{
					ParameterDefinitions: []gojenkins.ParameterDefinition{
						{Name: "SCENARIO", Type: "ChoiceParameterDefinition", Choices: []string{"success", "fail-parallel", "unstable"}},
						{Name: "SPEED", Type: "ChoiceParameterDefinition", Choices: []string{"fast", "slow"}},
						{Name: "TOKEN", Type: "PasswordParameterDefinition"},
					},
				},
			},
		},
	}

	runs := []gojenkins.PipelineRun{
		parallelWebappRun("20", "SUCCESS", [3]string{"SUCCESS", "SUCCESS", "SUCCESS"}),
		parallelWebappRun("13", "FAILED", [3]string{"SUCCESS", "FAILED", "SUCCESS"}),
	}
	for i := range runs {
		runs[i].Job = j
		runs[i].Base = j.Base + "/" + runs[i].ID
	}

	m := NewModel(&context.ProgramContext{Config: config.GetDefaultConfig(), Jenkins: jenkins}, 140, 50, j)
	defer func() { _ = m.CleanUp() }()
	m.entered = true

	_, cmd := m.Update(JobLoadedMsg{Job: j, PipelineRuns: runs})
	// Loading placeholder appears before batch fetch settles.
	loadingView := ansi.Strip(m.View())
	if !strings.Contains(loadingView, "Parameters (#20)") || !strings.Contains(loadingView, "Loading…") {
		t.Fatalf("expected per-run loading indicator while batch params fetch is in flight:\n%s", loadingView)
	}

	// Execute the batch fetch command and deliver RunParamsLoadedMsg.
	msg := extractRunParamsLoadedMsg(cmd)
	if msg == nil {
		t.Fatal("JobLoadedMsg did not return a RunParamsLoadedMsg command for parameterized job")
	}
	_, _ = m.Update(*msg)

	view20 := ansi.Strip(m.View())
	if !strings.Contains(view20, "Parameters (#20)") || !strings.Contains(view20, "success") {
		t.Fatalf("view for #20 missing actual run parameters:\n%s", view20)
	}
	if strings.Contains(view20, "leaked-secret") {
		t.Fatalf("secret parameter leaked in view:\n%s", view20)
	}

	// Switching to #13 must update parameters immediately from cache with zero extra requests.
	_, navCmd := m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if extractRunParamsLoadedMsg(navCmd) != nil {
		t.Fatal("cached run #13 unexpectedly triggered another parameter fetch")
	}
	view13 := ansi.Strip(m.View())
	if !strings.Contains(view13, "Parameters (#13)") || !strings.Contains(view13, "fail-parallel") || !strings.Contains(view13, "slow") {
		t.Fatalf("switching to #13 did not update parameters to #13 values:\n%s", view13)
	}
	if strings.Contains(view13, "another-secret") {
		t.Fatalf("secret parameter leaked for #13:\n%s", view13)
	}
	// Verify modified detection against job defaults ("success" -> "fail-parallel").
	ins13 := computeJobInsights(m.buildsPane.allRuns, m.buildsPane.allRuns[1], m.job, m.insightsRunParamsState())
	if len(ins13.params) < 2 || !ins13.params[0].isModified || !ins13.params[1].isModified {
		t.Fatalf("#13 non-default params should be marked isModified: %+v", ins13.params)
	}

	// A newly observed run #21 not in the initial batch fetches single-run params once.
	run21 := parallelWebappRun("21", "UNSTABLE", [3]string{"SUCCESS", "UNSTABLE", "SUCCESS"})
	run21.Job = j
	run21.Base = j.Base + "/21"
	m.applySnapshotData([]gojenkins.PipelineRun{run21, runs[0], runs[1]}, false)
	// Move up to #21.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	_, navCmd = m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	singleMsg := extractRunParamsLoadedMsg(navCmd)
	if singleMsg == nil {
		t.Fatal("selecting uncached new run #21 did not trigger single-run params fetch")
	}
	_, _ = m.Update(*singleMsg)

	view21 := ansi.Strip(m.View())
	if !strings.Contains(view21, "Parameters (#21)") || !strings.Contains(view21, "unstable") || !strings.Contains(view21, "normal") {
		t.Fatalf("view for #21 missing fetched single-run parameters:\n%s", view21)
	}
	if batchHits.Load() != 1 || singleHits.Load() != 1 {
		t.Fatalf("HTTP hits = (batch=%d single=%d), want (1, 1)", batchHits.Load(), singleHits.Load())
	}
}

func extractRunParamsLoadedMsg(cmd tea.Cmd) *RunParamsLoadedMsg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch msg := msg.(type) {
	case RunParamsLoadedMsg:
		return &msg
	case tea.BatchMsg:
		for _, child := range msg {
			if found := extractRunParamsLoadedMsg(child); found != nil {
				return found
			}
		}
	}
	return nil
}

func ptrRun(r gojenkins.PipelineRun) *gojenkins.PipelineRun {
	return &r
}
