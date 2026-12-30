package myruns

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/components/scriptview"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/cursor"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

type requestRecordingTransport struct {
	requests int
}

func (t *requestRecordingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.requests++
	return nil, fmt.Errorf("unexpected Jenkins request before navigation")
}

// Spinner ticks and poll-driven reloads must not corrupt the table's item
// count or lose the current selection.
func TestSpinnerTickAndPollRebuildPreserveItemsAndSelection(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setRuns([]store.RunRecord{
		{ID: "a#1", JobName: "alpha-job", BuildID: "1", Status: "IN_PROGRESS"},
		{ID: "b#2", JobName: "beta-job", BuildID: "2", Status: "SUCCESS"},
	}, true)
	m.hasInProgress = true
	m.table.SelectIndex(1)

	_, cmd := m.Update(spinner.TickMsg{})
	drainCmds(t, m, cmd)
	if got := len(m.table.Items()); got != 2 {
		t.Errorf("after spinner tick: len(items) = %d, want 2", got)
	}
	if rec, ok := m.table.Selected(); !ok || rec.ID != "b#2" {
		t.Errorf("spinner tick moved selection: got %+v, want b#2 still selected", rec)
	}

	// Poll snapshots refresh rows in place; selection must follow the same ID.
	m.setRuns([]store.RunRecord{
		{ID: "a#1", JobName: "alpha-job", BuildID: "1", Status: "SUCCESS"},
		{ID: "b#2", JobName: "beta-job", BuildID: "2", Status: "SUCCESS"},
	}, true)
	if rec, ok := m.table.Selected(); !ok || rec.ID != "b#2" {
		t.Errorf("poll rebuild moved selection: got %+v, want b#2 still selected", rec)
	}
	if got := m.table.Items()[0].Status; got != "SUCCESS" {
		t.Errorf("row not refreshed after poll rebuild: got %q", got)
	}
}

// TestView_FillsTheWindowExactly checks that the framed summary, optional
// filter panel, and framed runs table always add up to exact window dimensions.
func TestView_FillsTheWindowExactly(t *testing.T) {
	runs := make([]store.RunRecord, 30)
	for i := range runs {
		runs[i] = store.RunRecord{
			ID:        fmt.Sprintf("job#%d", i),
			JobName:   fmt.Sprintf("Ops > Monitoring > a-very-long-pipeline-name-%d", i),
			BuildID:   fmt.Sprintf("%d", i+100),
			Status:    "SUCCESS",
			StartTime: 1_750_000_000_000,
			Duration:  (12*60 + 34) * 1000,
		}
	}
	runs[0].Status = "IN_PROGRESS"

	sizes := [][2]int{
		{200, 40},
		{120, 30},
		{80, 24},
		{40, 12},
		{10, 12},
		{6, 12},
		{4, 12},
		{40, 10},
		{40, 9},
		{40, 8},
		{40, 7},
		{40, 6},
		{40, 4},
		{40, 3},
		{10, 6},
		{4, 4},
		{3, 2},
	}
	for _, size := range sizes {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := modelForFiltering(t, store.New(t.TempDir()))
			m.setSize(size[0], size[1])

			// Loading state before runs arrive.
			m.loaded = false
			assertExactDimensions(t, m.View(), size[0], size[1], "loading")

			m.setRuns(runs, true)
			m.hasInProgress = true
			m.table.SelectIndex(2)
			assertExactDimensions(t, m.View(), size[0], size[1], "default")

			// With inline filter open on each field.
			_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
			assertExactDimensions(t, m.View(), size[0], size[1], "filtering-name")

			_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			assertExactDimensions(t, m.View(), size[0], size[1], "filtering-build")

			_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			assertExactDimensions(t, m.View(), size[0], size[1], "filtering-status")

			_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
			assertExactDimensions(t, m.View(), size[0], size[1], "filtering-runner")

			// Exit filtering with an active filter applied (non-empty and empty).
			m.query.JobName = "ops"
			_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			assertExactDimensions(t, m.View(), size[0], size[1], "filtered-active")

			m.setRuns(nil, true)
			assertExactDimensions(t, m.View(), size[0], size[1], "filtered-empty")
		})
	}
}

func assertExactDimensions(t *testing.T, view string, wantW, wantH int, label string) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != wantH {
		t.Errorf("%s: view has %d lines, want %d:\n%s", label, len(lines), wantH, ansi.Strip(view))
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w != wantW {
			t.Errorf("%s: line %d is %d cells wide, want %d: %q", label, i, w, wantW, ansi.Strip(line))
		}
	}
}

func TestView_SmallPanePrioritizesActiveContent(t *testing.T) {
	runs := []store.RunRecord{
		{ID: "a#1", JobName: "alpha", BuildID: "1", Status: "SUCCESS"},
		{ID: "b#2", JobName: "beta", BuildID: "2", Status: "FAILED"},
	}

	m := modelForFiltering(t, store.New(t.TempDir()))
	m.setSize(40, 6)
	m.setRuns(runs, true)

	// At 40x6 without filtering, summary drops so the runs table fits cleanly.
	normal := ansi.Strip(m.View())
	if !strings.Contains(normal, "runs") || !strings.Contains(normal, "alpha") {
		t.Errorf("40x6 normal view missing runs table:\n%s", normal)
	}

	// At 40x6 while filtering, the filter editor takes the pane (and shows
	// status options when Status is focused).
	_, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	filteringName := ansi.Strip(m.View())
	if !strings.Contains(filteringName, "filter") || !strings.Contains(filteringName, "Name:") {
		t.Errorf("40x6 filter view missing editor controls:\n%s", filteringName)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	filteringStatus := ansi.Strip(m.View())
	if !strings.Contains(filteringStatus, "All") {
		t.Errorf("40x6 status filter view missing status dropdown options:\n%s", filteringStatus)
	}

	// At 40x7 while filtering, summary drops so both filter and table stay visible.
	m.setSize(40, 7)
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab}) // Runner
	both := ansi.Strip(m.View())
	if !strings.Contains(both, "Runner: All") || !strings.Contains(both, "runs") {
		t.Errorf("40x7 filter view should show both filter and runs:\n%s", both)
	}
}

func TestView_SeparatesRunRowsWithHorizontalRules(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setSize(80, 20)
	m.setRuns([]store.RunRecord{
		{ID: "a#1", JobName: "alpha", BuildID: "1", Status: "SUCCESS"},
		{ID: "b#2", JobName: "beta", BuildID: "2", Status: "FAILED"},
		{ID: "c#3", JobName: "gamma", BuildID: "3", Status: "IN_PROGRESS"},
	}, true)

	lines := strings.Split(ansi.Strip(m.View()), "\n")
	rule := "│" + strings.Repeat("─", 78) + "│"
	divCount := 0
	for _, l := range lines {
		if l == rule {
			divCount++
		}
	}
	// 1 header divider + 2 row separators between 3 runs.
	if divCount != 3 {
		t.Fatalf("myruns view has %d horizontal dividers, want 3 (1 header + 2 between rows):\n%s",
			divCount, strings.Join(lines, "\n"))
	}
}

func TestView_SummaryShowsBreakdownAndCount(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setRuns([]store.RunRecord{
		{ID: "a#1", JobName: "alpha", BuildID: "1", Status: "IN_PROGRESS"},
		{ID: "b#2", JobName: "beta", BuildID: "2", Status: "SUCCESS"},
		{ID: "c#3", JobName: "gamma", BuildID: "3", Status: "FAILED"},
	}, true)

	view := ansi.Strip(m.View())
	for _, want := range []string{"My Runs", "3 runs", "1 in progress", "1 passed", "1 failed", "1/3"} {
		if !strings.Contains(view, want) {
			t.Errorf("view missing %q:\n%s", want, view)
		}
	}
}

func TestTableNavigation_JumpAndMoveKeys(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	runs := make([]store.RunRecord, 10)
	for i := range runs {
		runs[i] = store.RunRecord{ID: fmt.Sprintf("a#%d", i), JobName: "job", BuildID: fmt.Sprintf("%d", i), Status: "SUCCESS"}
	}
	m.setRuns(runs, true)

	_, _ = m.Update(tea.KeyPressMsg{Code: 'G', Text: "G"})
	if rec, ok := m.table.Selected(); !ok || rec.ID != "a#9" {
		t.Fatalf("G selected %+v, want a#9", rec)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	if rec, ok := m.table.Selected(); !ok || rec.ID != "a#0" {
		t.Fatalf("g selected %+v, want a#0", rec)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if rec, ok := m.table.Selected(); !ok || rec.ID != "a#1" {
		t.Fatalf("down selected %+v, want a#1", rec)
	}
}

func TestOpenRunNavigatesWithoutJenkinsRequests(t *testing.T) {
	transport := &requestRecordingTransport{}
	jenkins := gojenkins.CreateJenkins(&http.Client{Transport: transport}, "http://jenkins")
	model := &Model{ctx: &context.ProgramContext{Jenkins: jenkins}}
	record := store.RunRecord{JobURL: "http://jenkins/job/demo/", BuildID: "42"}

	msg, ok := model.openRun(record)().(build.OpenBuildMsg)
	if !ok || msg.JobURL != record.JobURL || msg.BuildID != record.BuildID {
		t.Fatalf("navigation = %#v, want stored build reference", msg)
	}
	if transport.requests != 0 {
		t.Fatalf("Jenkins requests before navigation = %d, want 0", transport.requests)
	}
}

func TestLogsKeyNavigatesWithoutJenkinsRequests(t *testing.T) {
	transport := &requestRecordingTransport{}
	jenkins := gojenkins.CreateJenkins(&http.Client{Transport: transport}, "http://jenkins")
	cfg := config.GetDefaultConfig()
	record := store.RunRecord{
		ID: "http://jenkins/job/demo/#42", JobURL: "http://jenkins/job/demo/", BuildID: "42",
	}
	model := NewModel(&context.ProgramContext{Config: cfg, Jenkins: jenkins}, 120, 40)
	model.setRuns([]store.RunRecord{record}, true)

	_, cmd := model.Update(tea.KeyPressMsg{Code: 'L', Text: "L"})
	if cmd == nil {
		t.Fatal("Logs key returned no navigation command")
	}
	msg, ok := cmd().(buildaction.OpenLogMsg)
	if !ok || msg.JobURL != record.JobURL || msg.BuildID != record.BuildID {
		t.Fatalf("navigation = %#v, want stored log reference", msg)
	}
	if transport.requests != 0 {
		t.Fatalf("Jenkins requests before navigation = %d, want 0", transport.requests)
	}
}

func TestMyRunsOpenActionsUseSharedDefaultKeys(t *testing.T) {
	cfg := config.GetDefaultConfig()
	record := store.RunRecord{
		ID: "http://jenkins/job/demo/#42", JobName: "demo",
		JobURL: "http://jenkins/job/demo/", BuildID: "42",
	}
	model := NewModel(&context.ProgramContext{Config: cfg}, 120, 40)
	model.setRuns([]store.RunRecord{record}, true)

	tests := []struct {
		name string
		key  tea.KeyPressMsg
		want any
	}{
		{name: "open job", key: tea.KeyPressMsg{Code: 'j', Mod: tea.ModCtrl}, want: util.OpenJobTargetMsg{}},
		{name: "open log", key: tea.KeyPressMsg{Code: 'L', Text: "L"}, want: buildaction.OpenLogMsg{}},
		{name: "open build in browser", key: tea.KeyPressMsg{Code: 'o', Text: "o"}, want: util.BrowserOpenMsg{Url: "http://jenkins/job/demo/42"}},
		{name: "open job in browser", key: tea.KeyPressMsg{Code: 'O', Text: "O"}, want: util.BrowserOpenMsg{Url: record.JobURL}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, cmd := model.Update(tt.key)
			if cmd == nil {
				t.Fatal("key returned no action")
			}
			got := cmd()
			switch want := tt.want.(type) {
			case util.OpenJobTargetMsg:
				msg, ok := got.(util.OpenJobTargetMsg)
				if !ok || msg.Target.URL != record.JobURL {
					t.Fatalf("action = %#v, want job navigation", got)
				}
			case buildaction.OpenLogMsg:
				msg, ok := got.(buildaction.OpenLogMsg)
				if !ok || msg.JobURL != record.JobURL || msg.BuildID != record.BuildID {
					t.Fatalf("action = %#v, want log navigation", got)
				}
			case util.BrowserOpenMsg:
				msg, ok := got.(util.BrowserOpenMsg)
				if !ok || msg.Url != want.Url {
					t.Fatalf("action = %#v, want browser URL %q", got, want.Url)
				}
			}
		})
	}
}

func newTestModel(t *testing.T, runStore *store.Store) *Model {
	t.Helper()
	cfg := config.GetDefaultConfig()
	return NewModel(&context.ProgramContext{RunStore: runStore, Config: cfg}, 120, 40)
}

func TestMyRunsViewUsesFriendlyStatusLabels(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setRuns([]store.RunRecord{{ID: "a#1", JobName: "job", BuildID: "1", Status: "IN_PROGRESS"}}, true)

	view := ansi.Strip(m.View())
	if !strings.Contains(view, "In progress") {
		t.Errorf("view does not contain friendly status label:\n%s", view)
	}
	if strings.Contains(view, "IN_PROGRESS") {
		t.Errorf("view leaks raw Jenkins status:\n%s", view)
	}
}

func modelForFiltering(t *testing.T, runStore *store.Store) *Model {
	t.Helper()
	cfg := config.GetDefaultConfig()
	cfg.KeyMapConfig.MyRuns = context.MyRunsKeyMapConfig{
		Down:        context.KeyBinding{"down", "j"},
		Up:          context.KeyBinding{"up", "k"},
		Filter:      context.KeyBinding{"/"},
		NextField:   context.KeyBinding{"tab"},
		Cancel:      context.KeyBinding{"esc"},
		Enter:       context.KeyBinding{"enter"},
		SortCycle:   context.KeyBinding{"s"},
		Direction:   context.KeyBinding{"S"},
		StatusCycle: context.KeyBinding{"t"},
		ResetFilter: context.KeyBinding{"R"},
	}
	m := NewModel(&context.ProgramContext{RunStore: runStore, Config: cfg}, 120, 40)
	m.setRuns(nil, true)
	return m
}

func TestFilterKey_EntersInlineEditor(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))

	_, cmd := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if !m.filtering {
		t.Fatal("pressing Filter did not enter filtering mode")
	}
	if cmd == nil {
		t.Error("entering filtering returned a nil command, want Focus+Blink")
	}
	if !m.nameInput.Focused() {
		t.Error("name input should be focused when entering filtering")
	}
}

func TestTypingName_DebouncedGenAppliesFilteredRows(t *testing.T) {
	runStore := store.New(t.TempDir())
	must(t, runStore.AddRun(store.RunRecord{ID: "a#1", JobName: "deploy-prod", JobURL: "http://a/", BuildID: "1", Status: "SUCCESS"}))
	must(t, runStore.AddRun(store.RunRecord{ID: "a#2", JobName: "build-app", JobURL: "http://a/", BuildID: "2", Status: "SUCCESS"}))

	m := modelForFiltering(t, runStore)
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "deploy" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if m.query.JobName != "deploy" {
		t.Fatalf("m.query.JobName = %q after typing, want %q (updates synchronously, ahead of the debounce)", m.query.JobName, "deploy")
	}

	// Only the tick matching the latest keystroke's generation should reload.
	_, cmd := m.Update(FilterDebounceMsg{Gen: m.filterGen})
	drainCmds(t, m, cmd)

	if len(m.runs) != 1 || m.runs[0].ID != "a#1" {
		t.Errorf("m.runs = %+v, want only a#1 (matches JobName filter)", m.runs)
	}
}

func TestFilterDebounce_StaleGenIsIgnored(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	m.setRuns([]store.RunRecord{{ID: "a#1", JobName: "job", Status: "SUCCESS"}}, true)
	m.filterGen = 5

	_, cmd := m.Update(FilterDebounceMsg{Gen: 3})
	if cmd != nil {
		t.Errorf("stale debounce tick returned a command, want nil (a newer keystroke superseded it)")
	}
}

func TestEnter_CommitsTypedFilterImmediately(t *testing.T) {
	runStore := store.New(t.TempDir())
	must(t, runStore.AddRun(store.RunRecord{ID: "a#1", JobName: "deploy-prod", JobURL: "http://a/", BuildID: "1", Status: "SUCCESS"}))
	must(t, runStore.AddRun(store.RunRecord{ID: "a#2", JobName: "build-app", JobURL: "http://a/", BuildID: "2", Status: "SUCCESS"}))

	m := modelForFiltering(t, runStore)
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "deploy" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	// Enter commits without waiting for the debounce tick to fire.
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.filtering {
		t.Error("filtering should be closed after Enter")
	}
	drainCmds(t, m, cmd)

	if len(m.runs) != 1 || m.runs[0].ID != "a#1" {
		t.Errorf("m.runs = %+v, want only a#1 committed immediately on Enter", m.runs)
	}
}

func TestEsc_CancelRevertsToPreEditQuery(t *testing.T) {
	runStore := store.New(t.TempDir())
	must(t, runStore.AddRun(store.RunRecord{ID: "a#1", JobName: "deploy-prod", JobURL: "http://a/", BuildID: "1", Status: "SUCCESS"}))
	must(t, runStore.AddRun(store.RunRecord{ID: "a#2", JobName: "build-app", JobURL: "http://a/", BuildID: "2", Status: "SUCCESS"}))

	m := modelForFiltering(t, runStore)
	m.query.JobName = "deploy"

	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "xyz" {
		m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if m.query.JobName != "deployxyz" {
		t.Fatalf("precondition: m.query.JobName = %q, want %q", m.query.JobName, "deployxyz")
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.filtering {
		t.Error("filtering should be closed after Esc")
	}
	if m.query.JobName != "deploy" {
		t.Errorf("m.query.JobName = %q after cancel, want reverted to %q", m.query.JobName, "deploy")
	}
	drainCmds(t, m, cmd)
	if len(m.runs) != 1 || m.runs[0].ID != "a#1" {
		t.Errorf("m.runs = %+v, want the pre-edit filter reapplied", m.runs)
	}
}

func TestNextField_CyclesThroughAllFilterFields(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	if m.filterFocus != filterFieldName {
		t.Fatalf("initial focus = %d, want filterFieldName", m.filterFocus)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.filterFocus != filterFieldBuild || !m.buildInput.Focused() {
		t.Errorf("after tab: focus = %d, buildInput.Focused() = %v, want filterFieldBuild focused", m.filterFocus, m.buildInput.Focused())
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.filterFocus != filterFieldStatus {
		t.Errorf("after second tab: focus = %d, want filterFieldStatus", m.filterFocus)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.filterFocus != filterFieldActor || m.nameInput.Focused() || m.buildInput.Focused() {
		t.Errorf("after third tab: focus = %d, want Runner with both text inputs blurred", m.filterFocus)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.filterFocus != filterFieldName || !m.nameInput.Focused() {
		t.Errorf("after fourth tab: focus = %d, nameInput.Focused() = %v, want filterFieldName focused", m.filterFocus, m.nameInput.Focused())
	}
}

func TestSortCycle_StepsThroughFieldsAndReloads(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	if m.query.SortBy != store.RunSortDate {
		t.Fatalf("initial SortBy = %q, want %q", m.query.SortBy, store.RunSortDate)
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainCmds(t, m, cmd)
	if m.query.SortBy != store.RunSortDuration {
		t.Errorf("SortBy after one cycle = %q, want %q", m.query.SortBy, store.RunSortDuration)
	}

	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainCmds(t, m, cmd)
	if m.query.SortBy != store.RunSortStatus {
		t.Errorf("SortBy after two cycles = %q, want %q", m.query.SortBy, store.RunSortStatus)
	}

	_, cmd = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	drainCmds(t, m, cmd)
	if m.query.SortBy != store.RunSortDate {
		t.Errorf("SortBy after three cycles = %q, want wrap back to %q", m.query.SortBy, store.RunSortDate)
	}
}

func TestDirection_TogglesAscDesc(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	if m.query.Direction != store.SortDescending {
		t.Fatalf("initial Direction = %q, want %q", m.query.Direction, store.SortDescending)
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	drainCmds(t, m, cmd)
	if m.query.Direction != store.SortAscending {
		t.Errorf("Direction after toggle = %q, want %q", m.query.Direction, store.SortAscending)
	}

	_, cmd = m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	drainCmds(t, m, cmd)
	if m.query.Direction != store.SortDescending {
		t.Errorf("Direction after second toggle = %q, want %q", m.query.Direction, store.SortDescending)
	}
}

// Reversing direction mirrors the whole list: the run selected before the
// toggle can land at the opposite end after it. Direction must not chase
// that run's ID to its new position — the cursor's numeric position should
// stay put instead.
func TestDirection_DoesNotChaseSelectionAcrossReversal(t *testing.T) {
	runStore := store.New(t.TempDir())
	for i := range 5 {
		rec := store.RunRecord{
			ID:        fmt.Sprintf("a#%d", i),
			JobName:   "job",
			JobURL:    "http://a/",
			BuildID:   fmt.Sprintf("%d", i),
			Status:    "SUCCESS",
			StartTime: int64((i + 1) * 1000),
			CreatedAt: int64((i + 1) * 1000),
		}
		must(t, runStore.AddRun(rec))
	}

	m := modelForFiltering(t, runStore)
	runs, err := runStore.QueryRuns(m.query)
	must(t, err)
	m.setRuns(runs, true)

	// Default order is date-descending, so index 0 is "a#4" (latest start time).
	if rec, ok := m.table.Selected(); !ok || rec.ID != "a#4" {
		t.Fatalf("precondition: selected = %+v, want a#4 (newest first)", rec)
	}

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	drainCmds(t, m, cmd)

	if got := m.table.Cursor(); got != 0 {
		t.Errorf("cursor index after direction toggle = %d, want 0 (unchanged, not chased to a#4's new position)", got)
	}
	if rec, ok := m.table.Selected(); !ok || rec.ID != "a#0" {
		t.Errorf("selected run after direction toggle = %+v, want a#0 (oldest, now first under ascending order)", rec)
	}
}

func TestFilterEditor_StatusDropdownAppliesSelection(t *testing.T) {
	runStore := store.New(t.TempDir())
	must(t, runStore.AddRun(store.RunRecord{ID: "a#1", JobName: "job", BuildID: "1", Status: "SUCCESS"}))
	must(t, runStore.AddRun(store.RunRecord{ID: "a#2", JobName: "job", BuildID: "2", Status: "FAILED"}))
	m := modelForFiltering(t, runStore)

	_, cmd := m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	drainCmds(t, m, cmd)
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.filterFocus != filterFieldStatus {
		t.Fatal("Status is not the third field in the shared filter editor")
	}
	wantOptions := append([]buildstatus.PipelineStatus{""}, buildstatus.RunStatuses()...)
	if got := m.statusOptions; !slices.Equal(got, wantOptions) {
		t.Fatalf("status options = %v, want %v", got, wantOptions)
	}
	view := m.View()
	for _, want := range []string{"Name:", "Build:", "Status:", "All", "Failed"} {
		if !strings.Contains(view, want) {
			t.Errorf("filter editor does not show %q:\n%s", want, view)
		}
	}

	// Step from "All" down to "FAILED"; selection filters live, Enter closes editor.
	failedIndex := slices.Index(m.statusOptions, "FAILED")
	for range failedIndex {
		_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		drainCmds(t, m, cmd)
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	drainCmds(t, m, cmd)
	if m.filtering {
		t.Error("filter editor should close after Enter")
	}
	if m.query.Status != "FAILED" || len(m.runs) != 1 || m.runs[0].Status != "FAILED" {
		t.Errorf("status filter not applied: query=%+v runs=%+v", m.query, m.runs)
	}
}

func TestFilterEditor_RunnerDropdownAppliesAndRestoresSelection(t *testing.T) {
	runStore := store.New(t.TempDir())
	t.Cleanup(func() { _ = runStore.Close() })
	must(t, runStore.AddRun(store.RunRecord{ID: "agent#1", BuildID: "1", Status: "SUCCESS", Actor: store.ActorAgent}))
	must(t, runStore.AddRun(store.RunRecord{ID: "human#2", BuildID: "2", Status: "SUCCESS", Actor: store.ActorHuman}))
	m := modelForFiltering(t, runStore)
	drainCmds(t, m, m.Init())

	press := func(k tea.KeyPressMsg) {
		_, cmd := m.Update(k)
		drainCmds(t, m, cmd)
	}
	openRunner := func() {
		press(tea.KeyPressMsg{Code: '/', Text: "/"})
		for range 3 {
			press(tea.KeyPressMsg{Code: tea.KeyTab})
		}
	}
	assertRows := func(want ...string) {
		t.Helper()
		got := make([]string, 0, len(m.runs))
		for _, run := range m.runs {
			got = append(got, run.ID)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("query %+v shows %v, want %v", m.query, got, want)
		}
	}

	openRunner()
	view := ansi.Strip(m.View())
	for _, want := range []string{"▸ Runner: All", "▸ All", "Manual", "Agent"} {
		if !strings.Contains(view, want) {
			t.Errorf("Runner editor missing %q", want)
		}
	}
	press(tea.KeyPressMsg{Code: tea.KeyDown})
	assertRows("human#2")
	press(tea.KeyPressMsg{Code: 'j', Text: "j"})
	assertRows("agent#1")
	press(tea.KeyPressMsg{Code: tea.KeyDown})
	assertRows("agent#1", "human#2")
	if m.hasActiveFilter() {
		t.Error("Runner: All should not count as an active filter")
	}
	press(tea.KeyPressMsg{Code: tea.KeyUp})
	assertRows("agent#1")
	press(tea.KeyPressMsg{Code: 'k', Text: "k"})
	assertRows("human#2")
	press(tea.KeyPressMsg{Code: tea.KeyEnter})
	if view := ansi.Strip(m.View()); m.filtering || !strings.Contains(view, "Runner: Manual") || !strings.Contains(view, "R resets") {
		t.Errorf("applying Manual should close the editor and display the active filter:\n%s", view)
	}
	before := m.query

	openRunner()
	if view := ansi.Strip(m.View()); !strings.Contains(view, "▸ Manual") {
		t.Error("reopened Runner dropdown should select the active Manual filter")
	}
	press(tea.KeyPressMsg{Code: tea.KeyDown})
	assertRows("agent#1")
	press(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.filtering || m.query != before || m.query != m.preFilterQuery {
		t.Errorf("Escape should close the editor and restore %+v; got %+v", before, m.query)
	}
	assertRows("human#2")

	press(tea.KeyPressMsg{Code: 'R', Text: "R"})
	assertRows("agent#1", "human#2")
	if view := ansi.Strip(m.View()); m.query.Actor != "" || strings.Contains(view, "Runner:") || strings.Contains(view, "R resets") {
		t.Errorf("reset should restore All and remove the active filter summary:\n%s", view)
	}
}

func TestStatusShortcut_FocusesStatusInSharedEditor(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	_, cmd := m.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	drainCmds(t, m, cmd)
	if !m.filtering || m.filterFocus != filterFieldStatus {
		t.Errorf("status shortcut: filtering=%v focus=%d, want shared editor with Status focused", m.filtering, m.filterFocus)
	}
}

func TestResetFilter_RestoresDefaults(t *testing.T) {
	m := modelForFiltering(t, store.New(t.TempDir()))
	m.query = store.RunQuery{JobName: "deploy", Status: "FAILED", SortBy: store.RunSortDuration, Direction: store.SortAscending}

	_, cmd := m.Update(tea.KeyPressMsg{Code: 'R', Text: "R"})
	drainCmds(t, m, cmd)

	if m.query != defaultRunQuery() {
		t.Errorf("m.query = %+v, want default %+v", m.query, defaultRunQuery())
	}
}

func TestRunsQueried_ErrorPreservesExistingRows(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setRuns([]store.RunRecord{{ID: "a#1", JobName: "job", Status: "SUCCESS"}}, true)
	m.loadReqID = 1

	cmd := m.handleRunsQueried(RunsQueriedMsg{Error: errQueryFailed, ReqID: 1})
	if cmd == nil {
		t.Fatal("want a footer notification command on query error, got nil")
	}
	if len(m.runs) != 1 || m.runs[0].ID != "a#1" {
		t.Errorf("m.runs = %+v, want the pre-existing row preserved on error", m.runs)
	}
}

func TestRunsQueried_StaleResultIsDropped(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setRuns([]store.RunRecord{{ID: "a#1", JobName: "job", Status: "SUCCESS"}}, true)
	m.loadReqID = 2 // a newer reload has already been issued

	cmd := m.handleRunsQueried(RunsQueriedMsg{
		Runs:  []store.RunRecord{{ID: "b#1", JobName: "other", Status: "SUCCESS"}},
		ReqID: 1, // stale
	})
	if cmd != nil {
		t.Errorf("stale result returned a command, want nil (dropped)")
	}
	if len(m.runs) != 1 || m.runs[0].ID != "a#1" {
		t.Errorf("m.runs = %+v, want unchanged (stale result must not apply)", m.runs)
	}
}

func TestFilterSummary_EmptyWhenDefaultQuery(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	if got := m.renderFilterSummary(styles.GetTheme(), 80); got != "" {
		t.Errorf("renderFilterSummary with default query = %q, want empty", got)
	}
}

func TestFilterSummary_ShowsActiveFilterAndOrder(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.query = store.RunQuery{Status: "FAILED", Actor: store.ActorAgent, SortBy: store.RunSortDuration, Direction: store.SortDescending}

	got := m.renderFilterSummary(styles.GetTheme(), 80)
	for _, want := range []string{"Status: Failed", "Runner: Agent", "Order: Duration"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary = %q, want it to contain %q", got, want)
		}
	}
}

func TestEmptyFilteredResult_ShowsClearMessage(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.query = store.RunQuery{JobName: "no-such-job", SortBy: store.RunSortDate, Direction: store.SortDescending}
	m.setRuns(nil, true)

	view := m.View()
	if !strings.Contains(view, "No runs match the current filter") {
		t.Errorf("view does not contain the empty-filter message:\n%s", view)
	}
}

// A committed observation that moves a run out of the active filter must
// disappear when the app routes RunsChanged to this query-only projection.
func TestPollRunsChangedReloadsActiveFilter(t *testing.T) {
	runStore := store.New(t.TempDir())
	jobURL := "http://jenkins/job/a/"
	must(t, runStore.AddRun(store.RunRecord{ID: jobURL + "#1", JobName: "a", JobURL: jobURL, BuildID: "1", Status: "IN_PROGRESS"}))

	m := newTestModel(t, runStore)
	m.query = store.RunQuery{Status: "IN_PROGRESS", SortBy: store.RunSortDate, Direction: store.SortDescending}
	m.setRuns([]store.RunRecord{{ID: jobURL + "#1", JobName: "a", JobURL: jobURL, BuildID: "1", Status: "IN_PROGRESS"}}, true)
	must(t, runStore.UpdateRun(jobURL+"#1", "SUCCESS", 1000, 500, 500))

	drainCmds(t, m, m.PollRunsChanged())

	if len(m.runs) != 0 {
		t.Errorf("m.runs = %+v, want empty after committed run left the filter", m.runs)
	}
}

func TestPollRunsChangedPreservesActorFilter(t *testing.T) {
	runStore := store.New(t.TempDir())
	t.Cleanup(func() { _ = runStore.Close() })
	must(t, runStore.AddRun(store.RunRecord{ID: "agent#1", BuildID: "1", Status: "SUCCESS", Actor: store.ActorAgent}))
	m := newTestModel(t, runStore)
	m.query.Actor = store.ActorAgent
	drainCmds(t, m, m.Init())
	must(t, runStore.AddRun(store.RunRecord{ID: "human#2", BuildID: "2", Status: "SUCCESS"}))
	must(t, runStore.AddRun(store.RunRecord{ID: "agent#3", BuildID: "3", Status: "SUCCESS", Actor: store.ActorAgent, StartTime: 3000}))

	drainCmds(t, m, m.PollRunsChanged())

	if m.query.Actor != store.ActorAgent || len(m.runs) != 2 || m.runs[0].ID != "agent#3" || m.runs[1].ID != "agent#1" {
		t.Errorf("poll reload for %+v returned %+v, want both agents and no human runs", m.query, m.runs)
	}
	if rec, ok := m.table.Selected(); !ok || rec.ID != "agent#1" {
		t.Errorf("selected run after poll reload = %+v, want agent#1", rec)
	}
}

var errQueryFailed = fmt.Errorf("query failed")

// drainCmds runs the returned commands like the Bubble Tea runtime would,
// feeding resulting messages back into the model. Spinner ticks are not
// re-queued so the tick loop terminates.
func drainCmds(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 100 {
			t.Fatal("drainCmds: command loop did not terminate")
		}
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil, cursor.BlinkMsg, spinner.TickMsg:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			_, next := m.Update(msg)
			queue = append(queue, next)
		}
	}
}

func TestNewModelWithQuery_StartsWithGivenQuery(t *testing.T) {
	ctx := &context.ProgramContext{RunStore: store.New(t.TempDir()), Config: config.GetDefaultConfig()}
	query := store.RunQuery{JobName: "my-job", SortBy: store.RunSortDate, Direction: store.SortDescending}

	m := NewModelWithQuery(ctx, 120, 40, query)

	if m.query != query {
		t.Errorf("m.query = %+v, want %+v", m.query, query)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}

// Replay navigates immediately with the stored job URL and build ID without
// blocking on Jenkins requests; the script view fetches its script from Init.
func TestReplayRunOpensScriptView(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		t.Errorf("unexpected network request before scriptview navigation: %s %s", request.Method, request.URL.Path)
		http.NotFound(w, request)
	}))
	defer server.Close()

	m := newTestModel(t, store.New(t.TempDir()))
	m.ctx.Jenkins = gojenkins.CreateJenkins(nil, server.URL)

	jobURL := server.URL + "/job/demo/"
	msg := m.replayRun(store.RunRecord{JobURL: jobURL, BuildID: "42"})()

	replay, ok := msg.(build.ReplayMsg)
	if !ok {
		t.Fatalf("replay result = %#v, want build.ReplayMsg", msg)
	}
	if replay.Job != nil {
		t.Fatalf("replay job = %#v, want nil (resolved after navigation)", replay.Job)
	}
	if replay.JobURL != jobURL || replay.BuildID != "42" {
		t.Fatalf("replay = %#v, want JobURL=%q BuildID=%q", replay, jobURL, "42")
	}
}

// Replaying a stored My Runs row whose Jenkins build was deleted while the job
// still exists must fail loudly instead of showing an empty replay script with
// Run and Edit enabled.
func TestReplayRunDeletedBuildReportsFailureInsteadOfEmptyScript(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
				"name":            "demo",
				"url":             "http://" + r.Host + "/job/demo/",
				"lastBuild":       map[string]any{"number": 45},
				"nextBuildNumber": 46,
			})
		case "/job/demo/42/replay/":
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>Not Found - Jenkins</title></head><body>404</body></html>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	m := newTestModel(t, store.New(t.TempDir()))
	m.ctx.Jenkins = gojenkins.CreateJenkins(nil, server.URL)
	m.ctx.CacheDir = t.TempDir()

	jobURL := server.URL + "/job/demo/"
	msg := m.replayRun(store.RunRecord{JobURL: jobURL, BuildID: "42"})()
	replay, ok := msg.(build.ReplayMsg)
	if !ok {
		t.Fatalf("replay result = %#v, want build.ReplayMsg", msg)
	}

	sv := scriptview.NewModelFromURL(m.ctx, 100, 14, replay.JobURL, replay.BuildID)
	initCmd := sv.Init()
	var fetched scriptview.ScriptFetchedMsg
	var found bool
	var collect func(tea.Cmd)
	collect = func(cmd tea.Cmd) {
		if cmd == nil || found {
			return
		}
		switch out := cmd().(type) {
		case tea.BatchMsg:
			for _, child := range out {
				collect(child)
			}
		case scriptview.ScriptFetchedMsg:
			fetched = out
			found = true
		}
	}
	collect(initCmd)
	if !found {
		t.Fatal("scriptview Init did not emit ScriptFetchedMsg")
	}
	if fetched.Error == nil {
		t.Fatalf("expected error for deleted build replay, got %#v", fetched)
	}

	_, errCmd := sv.Update(fetched)
	if errCmd == nil {
		t.Fatal("deleted build replay did not emit util.ErrorMsg")
	}
	if _, ok := errCmd().(util.ErrorMsg); !ok {
		t.Fatalf("deleted build replay emitted %T, want util.ErrorMsg", errCmd())
	}

	plain := ansi.Strip(sv.View())
	if strings.Contains(plain, "Replay script is empty") {
		t.Fatalf("deleted build falsely rendered empty replay script:\n%s", plain)
	}
	if !strings.Contains(plain, "Failed to fetch replay script.") {
		t.Fatalf("deleted build view missing failure message:\n%s", plain)
	}
	if _, runCmd := sv.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); runCmd != nil {
		t.Fatal("Run key was enabled for a deleted build")
	}
	if _, editCmd := sv.Update(tea.KeyPressMsg{Code: 'e', Text: "e"}); editCmd != nil {
		t.Fatal("Edit key was enabled for a deleted build")
	}
}

// lastParamsMsg runs a command tree and returns the parameter result in it,
// skipping the spinner tick that starts the row animation.
func lastParamsMsg(t *testing.T, cmd tea.Cmd) buildaction.ParamsFetchedMsg {
	t.Helper()
	msg := cmd()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, child := range batch {
			if child == nil {
				continue
			}
			if params, ok := child().(buildaction.ParamsFetchedMsg); ok {
				return params
			}
		}
		t.Fatal("no parameter result in the trigger command")
	}
	params, ok := msg.(buildaction.ParamsFetchedMsg)
	if !ok {
		t.Fatalf("trigger result = %T, want a parameter result", msg)
	}
	return params
}

// My Runs stores a job URL only, so triggering has to resolve the job before
// the parameter dialog can be opened. The wait shows on the row meanwhile.
func TestTriggerBuildForRunFetchesParamsByURL(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/job/demo/api/json" {
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "demo", "url": "http://" + request.Host + "/job/demo/"})
			return
		}
		http.NotFound(w, request)
	}))
	defer server.Close()

	m := newTestModel(t, store.New(t.TempDir()))
	m.ctx.Jenkins = gojenkins.CreateJenkins(nil, server.URL)

	record := store.RunRecord{ID: server.URL + "/job/demo/#42", JobURL: server.URL + "/job/demo/", BuildID: "42"}
	cmd := m.triggerBuildForRun(record)
	if m.triggeringID != record.ID {
		t.Fatalf("triggering row = %q, want %q", m.triggeringID, record.ID)
	}
	if !m.shouldAnimate() {
		t.Fatal("the trigger wait did not start the row animation")
	}

	msg := lastParamsMsg(t, cmd)
	if msg.Error != nil {
		t.Fatalf("params fetch error = %v, want nil", msg.Error)
	}
	m.Update(msg)
	if m.triggeringID != "" || m.shouldAnimate() {
		t.Fatal("the row kept animating after the parameters arrived")
	}
	if msg.Job == nil || msg.Job.GetName() != "demo" {
		t.Fatalf("resolved job = %#v, want demo", msg.Job)
	}
}

// Row actions must be no-ops on an empty list rather than panicking on a
// missing selection.
func TestRowActionsIgnoreEmptyList(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	m.setRuns(nil, true)

	if cmd := m.withSelectedRecord(func(store.RunRecord) tea.Cmd {
		t.Fatal("row action ran without a selected run")
		return nil
	}); cmd != nil {
		t.Fatal("row action on an empty list returned a command")
	}
}

func TestCleanupInvalidatesTriggerParamsRequest(t *testing.T) {
	m := newTestModel(t, store.New(t.TempDir()))
	fetch := m.paramsRequest.Fetch(nil)

	_ = m.CleanUp()
	_, cmd := m.Update(fetch())
	if cmd != nil {
		t.Fatal("parameter result survived page cleanup")
	}
}

// My Runs is mostly history, so aborting a finished row must not send a doomed
// stop request to Jenkins; a live row still goes through the confirmation.
func TestAbortRunGuardsFinishedRuns(t *testing.T) {
	for _, tt := range []struct {
		name   string
		record store.RunRecord
		want   string
	}{
		{
			name:   "running run asks for confirmation",
			record: store.RunRecord{BuildID: "42", JobURL: "http://jenkins/job/demo/", Status: "IN_PROGRESS"},
			want:   "confirm",
		},
		{
			name:   "finished run warns instead",
			record: store.RunRecord{BuildID: "42", JobURL: "http://jenkins/job/demo/", Status: "SUCCESS"},
			want:   "warn",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestModel(t, store.New(t.TempDir()))

			cmd := m.abortRun(tt.record)
			if cmd == nil {
				t.Fatal("abort returned no command")
			}

			switch msg := cmd().(type) {
			case util.OpenDialogMsg:
				if tt.want != "confirm" {
					t.Fatalf("opened a confirmation for a %s run, want a warning", tt.record.Status)
				}
			case util.FooterNotiMsg:
				if tt.want != "warn" {
					t.Fatalf("warned instead of confirming for a %s run", tt.record.Status)
				}
				if msg.Type != util.NotiWarning || !strings.Contains(msg.Message, "#42") {
					t.Fatalf("warning = %#v, want a warning naming build #42", msg)
				}
			default:
				t.Fatalf("abort produced %T, want a dialog or a footer warning", msg)
			}
		})
	}
}
