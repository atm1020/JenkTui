package job

import (
	"reflect"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/nodeselector"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func parallelWebappRun(id string, status string, branchStatuses [3]string) gojenkins.PipelineRun {
	base := int64(1_700_000_000_000)
	end := base + 12_900
	if status == "IN_PROGRESS" {
		end = 0
	}
	return gojenkins.PipelineRun{
		ID:        id,
		Name:      "#" + id,
		Status:    status,
		StartTime: base,
		EndTime:   end,
		Duration:  12_900,
		Stages: []gojenkins.PipelineNode{
			{ID: "6", Name: "Install", Status: "SUCCESS", StartTime: base + 100, Duration: 2100},
			{ID: "11", Name: "Parallel Tests", Status: "SUCCESS", StartTime: base + 2250, Duration: 350},
			{ID: "15", Name: "Unit", Status: branchStatuses[0], StartTime: base + 2600, Duration: 4200},
			{ID: "16", Name: "Integration", Status: branchStatuses[1], StartTime: base + 2615, Duration: 6200},
			{ID: "17", Name: "Lint", Status: branchStatuses[2], StartTime: base + 2620, Duration: 3200},
			{ID: "30", Name: "Bundle", Status: "SUCCESS", StartTime: base + 8900, Duration: 3100},
		},
	}
}

func newLoadedTestJobModel(t *testing.T, width, height int, runs []gojenkins.PipelineRun) *Model {
	t.Helper()
	styles.SwitchTheme(styles.Github)
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins.invalid")
	j := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/DevTeam/job/Frontend/job/webapp-build",
		Raw: &gojenkins.JobResponse{
			Name:  "webapp-build",
			URL:   "http://jenkins.invalid/job/DevTeam/job/Frontend/job/webapp-build/",
			Color: "blue",
			HealthReport: []struct {
				Description   string `json:"description"`
				IconClassName string `json:"iconClassName"`
				IconUrl       string `json:"iconUrl"`
				Score         int64  `json:"score"`
			}{{Score: 100, Description: "Build stability: No recent builds failed."}},
		},
	}
	for i := range runs {
		runs[i].Job = j
		runs[i].Base = j.Base + "/" + runs[i].ID
	}
	m := NewModel(&context.ProgramContext{Config: config.GetDefaultConfig(), Jenkins: jenkins}, width, height, j)
	m.entered = true
	_, _ = m.Update(JobLoadedMsg{Job: j, PipelineRuns: runs, HasInProgressBuild: m.hasInProgressRun(runs)})
	return m
}

func TestMasterDetailSyncsSelectedBuildToParallelStagesTimeline(t *testing.T) {
	run16 := parallelWebappRun("16", "FAILED", [3]string{"SUCCESS", "FAILED", "SUCCESS"})
	run15 := gojenkins.PipelineRun{
		ID: "15", Name: "#15", Status: "SUCCESS",
		StartTime: 1_700_000_000_000, EndTime: 1_700_000_005_000, Duration: 5000,
		Stages: []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS", StartTime: 1_700_000_000_000, Duration: 2000},
			{ID: "2", Name: "Deploy", Status: "SUCCESS", StartTime: 1_700_000_002_000, Duration: 3000},
		},
	}

	m := newLoadedTestJobModel(t, 140, 32, []gojenkins.PipelineRun{run16, run15})
	defer func() { _ = m.CleanUp() }()

	plain := ansi.Strip(m.View())
	for _, want := range []string{
		"job", "DevTeam", "Frontend", "webapp-build", "Health Score: 100%",
		"[1] builds", "[2] stages", "#16", "#15",
		"STAGE", "DUR", "Install", "Parallel Tests", "├─", "└─", "Unit", "Integration", "Lint", "Bundle",
	} {
		if !strings.Contains(plain, want) {
			t.Fatalf("initial master-detail view missing %q:\n%s", want, plain)
		}
	}

	// Moving down in [1] builds immediately previews #15's stages on the right.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	afterMove := ansi.Strip(m.View())
	if !strings.Contains(afterMove, "Checkout") || !strings.Contains(afterMove, "Deploy") {
		t.Fatalf("stages timeline did not update to #15 after j:\n%s", afterMove)
	}
	if strings.Contains(afterMove, "Parallel Tests") {
		t.Fatalf("stages timeline still shows #16 stages after selecting #15:\n%s", afterMove)
	}
}

func TestJobHeaderRendersHealthScoreAndSpinnerOnce(t *testing.T) {
	run := parallelWebappRun("16", "IN_PROGRESS", [3]string{"SUCCESS", "IN_PROGRESS", "SUCCESS"})
	m := newLoadedTestJobModel(t, 140, 32, []gojenkins.PipelineRun{run})
	defer func() { _ = m.CleanUp() }()

	spinnerView := m.spinnerModel.View()
	rawHeader := m.renderJobHeader(spinnerView)
	theme := styles.GetTheme()
	wantHealth := theme.S().Base.Foreground(theme.SubtleText).Render("Health Score:") + " " + theme.S().Base.Foreground(theme.Success).Render("100%")
	if !strings.Contains(rawHeader, wantHealth) {
		t.Fatalf("job header missing distinct Health Score key/value colors %q:\n%q", wantHealth, rawHeader)
	}
	header := ansi.Strip(rawHeader)
	if got := strings.Count(header, "100%"); got != 1 {
		t.Fatalf("job header rendered health score %d times, want 1:\n%s", got, header)
	}
	if !strings.Contains(header, "Health Score: 100%") {
		t.Fatalf("job header missing Health Score label:\n%s", header)
	}
	sunny := strings.TrimSpace(ansi.Strip(styles.GetTheme().S().StyledIcons.Sunny))
	if sunny != "" {
		if got := strings.Count(header, sunny); got != 1 {
			t.Fatalf("job header rendered health icon %d times, want 1:\n%s", got, header)
		}
	}
	spinnerGlyph := strings.TrimSpace(ansi.Strip(spinnerView))
	if spinnerGlyph == "" {
		t.Fatal("expected non-empty spinner glyph")
	}
	if got := strings.Count(header, spinnerGlyph); got != 1 {
		t.Fatalf("job header rendered spinner %q %d times, want 1:\n%s", spinnerGlyph, got, header)
	}
}

func TestPaneFocusKeysAndStageDrillInEmitsInitialStageID(t *testing.T) {
	run16 := parallelWebappRun("16", "FAILED", [3]string{"SUCCESS", "FAILED", "SUCCESS"})
	m := newLoadedTestJobModel(t, 140, 32, []gojenkins.PipelineRun{run16})
	defer func() { _ = m.CleanUp() }()

	if m.activeView != JobListView {
		t.Fatalf("initial activeView = %v, want JobListView", m.activeView)
	}

	// Tab focuses [2] stages; smart auto-focus should land on failed Integration (ID "16").
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.activeView != StageView {
		t.Fatal("Tab did not focus [2] stages")
	}
	stage, ok := m.stagesPane.focusedStage()
	if !ok || stage.ID != "16" || stage.Name != "Integration" {
		t.Fatalf("auto-focused stage = (%+v, %v), want failed Integration (16)", stage, ok)
	}

	// j moves down to Lint (ID "17"), skipping the empty Parallel Tests wrapper.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	stage, ok = m.stagesPane.focusedStage()
	if !ok || stage.ID != "17" || stage.Name != "Lint" {
		t.Fatalf("stage after j = (%+v, %v), want Lint (17)", stage, ok)
	}

	// Enter from [2] stages opens the Build page targeting Lint (ID "17").
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("Enter from [2] stages returned no command")
	}
	openMsg := extractOpenBuildMsg(cmd)
	if openMsg == nil {
		t.Fatal("Enter from [2] stages did not emit build.OpenBuildMsg")
	}
	if openMsg.PipelineRun.ID != "16" || openMsg.InitialStageID != "17" {
		t.Fatalf("OpenBuildMsg = (run=%q, stage=%q), want (run=16, stage=17)", openMsg.PipelineRun.ID, openMsg.InitialStageID)
	}

	// Esc backs out to [1] builds.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.activeView != JobListView {
		t.Fatal("Esc from [2] stages did not return to [1] builds")
	}

	// Enter from [1] builds opens the Build page without overriding smart auto-focus.
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	openMsg = extractOpenBuildMsg(cmd)
	if openMsg == nil || openMsg.PipelineRun.ID != "16" || openMsg.InitialStageID != "" {
		t.Fatalf("Enter from [1] builds = %+v, want run=16 with empty InitialStageID", openMsg)
	}

	// 2 / 1 / S / B / Shift+Tab all switch panes consistently.
	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	if m.activeView != StageView {
		t.Fatal("2 did not focus stages")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	if m.activeView != JobListView {
		t.Fatal("1 did not focus builds")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	if m.activeView != StageView {
		t.Fatal("S did not focus stages")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'B', Text: "B"})
	if m.activeView != JobListView {
		t.Fatal("B did not focus builds")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	if m.activeView != StageView {
		t.Fatal("Shift+Tab did not toggle to stages")
	}
}

func TestBuildsFilterMatchesIDStatusAndStageAndEscClears(t *testing.T) {
	run16 := parallelWebappRun("16", "FAILED", [3]string{"SUCCESS", "FAILED", "SUCCESS"})
	run15 := gojenkins.PipelineRun{
		ID: "15", Name: "#15", Status: "SUCCESS",
		StartTime: 1_700_000_000_000, EndTime: 1_700_000_005_000, Duration: 5000,
		Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Deploy", Status: "SUCCESS"}},
	}
	m := newLoadedTestJobModel(t, 120, 30, []gojenkins.PipelineRun{run16, run15})
	defer func() { _ = m.CleanUp() }()

	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.IsCapturingInput() {
		t.Fatal("pressing / did not enter filter capture mode")
	}
	for _, r := range "deploy" {
		_, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if len(m.buildsPane.filtered) != 1 || m.buildsPane.filtered[0].ID != "15" {
		t.Fatalf("stage-name filter = %+v, want only #15", m.buildsPane.filtered)
	}
	if m.stagesPane.run == nil || m.stagesPane.run.ID != "15" {
		t.Fatalf("stages preview did not sync to filtered run #15: %+v", m.stagesPane.run)
	}

	// Enter commits the filter and leaves capture mode.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.IsCapturingInput() || !m.buildsPane.hasActiveFilter() {
		t.Fatal("Enter did not commit filter")
	}

	// Esc clears the committed filter.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.buildsPane.hasActiveFilter() || len(m.buildsPane.filtered) != 2 {
		t.Fatalf("Esc did not clear filter: active=%v count=%d", m.buildsPane.hasActiveFilter(), len(m.buildsPane.filtered))
	}

	// Build ID query matches #16.
	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "16" {
		_, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if len(m.buildsPane.filtered) != 1 || m.buildsPane.filtered[0].ID != "16" {
		t.Fatalf("ID filter '16' = %+v, want only #16", m.buildsPane.filtered)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})

	// Status query matches failed run #16.
	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "failed" {
		_, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if len(m.buildsPane.filtered) != 1 || m.buildsPane.filtered[0].ID != "16" {
		t.Fatalf("status filter 'failed' = %+v, want only #16", m.buildsPane.filtered)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
}

func TestNarrowTerminalShowsOnlyActivePane(t *testing.T) {
	run := parallelWebappRun("16", "SUCCESS", [3]string{"SUCCESS", "SUCCESS", "SUCCESS"})
	m := newLoadedTestJobModel(t, 48, 24, []gojenkins.PipelineRun{run})
	defer func() { _ = m.CleanUp() }()

	buildsOnly := ansi.Strip(m.View())
	if !strings.Contains(buildsOnly, "[1] builds") || strings.Contains(buildsOnly, "[2] stages") {
		t.Fatalf("narrow view in builds mode should show only [1] builds:\n%s", buildsOnly)
	}

	_, _ = m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	stagesOnly := ansi.Strip(m.View())
	if !strings.Contains(stagesOnly, "[2] stages") || strings.Contains(stagesOnly, "[1] builds") {
		t.Fatalf("narrow view in stages mode should show only [2] stages:\n%s", stagesOnly)
	}
}

func TestZeroStageRunsRenderQueuedAndNoStagePlaceholders(t *testing.T) {
	runs := []gojenkins.PipelineRun{
		{ID: "20", Status: "IN_PROGRESS", EndTime: 0},
		{ID: "19", Status: "FAILED", EndTime: 1000},
	}
	m := newLoadedTestJobModel(t, 120, 30, runs)
	defer func() { _ = m.CleanUp() }()

	if view := ansi.Strip(m.View()); !strings.Contains(view, "Build in queue...") {
		t.Fatalf("queued run missing placeholder:\n%s", view)
	}

	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if view := ansi.Strip(m.View()); !strings.Contains(view, "No stage data") {
		t.Fatalf("terminal zero-stage run missing placeholder:\n%s", view)
	}
}

func TestJobPageShowsNodeReadoutAndCopiesNode(t *testing.T) {
	base := int64(1_700_000_000_000)
	singlePod := "jenkins-agent-go-1-24-worker-x7k9p"
	runs := []gojenkins.PipelineRun{
		{
			ID: "20", Name: "#20", Status: "SUCCESS", StartTime: base, EndTime: base + 5_000, Duration: 5_000,
			Stages: []gojenkins.PipelineNode{
				{ID: "6", Name: "Build", Status: "SUCCESS", StartTime: base, Duration: 5_000, ExecNode: singlePod},
			},
		},
		{
			ID: "19", Name: "#19", Status: "SUCCESS", StartTime: base - 10_000, EndTime: base - 5_000, Duration: 5_000,
			Stages: []gojenkins.PipelineNode{
				{ID: "1", Name: "Build", Status: "SUCCESS", StartTime: base - 10_000, Duration: 2_000, ExecNode: "linux-1"},
				{ID: "2", Name: "Test", Status: "SUCCESS", StartTime: base - 8_000, Duration: 3_000, ExecNode: "mac-1"},
			},
		},
	}

	m := newLoadedTestJobModel(t, 150, 32, runs)
	defer func() { _ = m.CleanUp() }()

	// Even with [1] builds focused, [2] stages shows the selected build's node and [n] hint.
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "[n] node: "+singlePod) {
		t.Fatalf("job view missing bottom-border node readout for selected build:\n%s", plain)
	}

	// Pressing 'n' copies the single node immediately.
	_, cmd := m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if cmd == nil {
		t.Fatal("copy node key returned nil command")
	}
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("copy node returned %T, want two-command BatchMsg", cmd())
	}
	if got, want := batch[0](), tea.SetClipboard(singlePod)(); !reflect.DeepEqual(got, want) {
		t.Fatalf("clipboard message = %#v, want %#v", got, want)
	}

	// Moving to #19 (two distinct nodes) updates the readout to multiple (2) and opens node selector on 'n'.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	multiPlain := ansi.Strip(m.View())
	if !strings.Contains(multiPlain, "[n] node: multiple (2)") {
		t.Fatalf("job view missing multiple (2) readout for multi-node build:\n%s", multiPlain)
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if cmd == nil {
		t.Fatal("copy node on multi-node build returned nil command")
	}
	openMsg, ok := cmd().(util.OpenDialogMsg)
	if !ok {
		t.Fatalf("copy node on multi-node build returned %T, want OpenDialogMsg", cmd())
	}
	if _, ok := openMsg.Dialog.(*nodeselector.Dialog); !ok {
		t.Fatalf("dialog = %T, want *nodeselector.Dialog", openMsg.Dialog)
	}
}

func extractOpenBuildMsg(cmd tea.Cmd) *build.OpenBuildMsg {
	if cmd == nil {
		return nil
	}
	msg := cmd()
	switch msg := msg.(type) {
	case build.OpenBuildMsg:
		return &msg
	case tea.BatchMsg:
		for _, child := range msg {
			if found := extractOpenBuildMsg(child); found != nil {
				return found
			}
		}
	}
	return nil
}
