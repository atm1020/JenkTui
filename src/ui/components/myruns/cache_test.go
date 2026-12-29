package myruns

import (
	"fmt"
	"testing"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
)

// cacheRuns lists n runs, every third one still in progress.
func cacheRuns(done buildstatus.PipelineStatus, n int) []store.RunRecord {
	runs := make([]store.RunRecord, n)
	for i := range runs {
		status, end := done, int64(1_765_000_060_000)
		if i%3 == 0 {
			status, end = buildstatus.StatusInProgress, 0
		}
		runs[i] = store.RunRecord{
			ID: fmt.Sprintf("job#%d", i), JobName: fmt.Sprintf("team > service-%02d", i),
			JobURL: "http://jenkins/job/team/", BuildID: fmt.Sprint(i), Status: status,
			StartTime: 1_765_000_000_000, EndTime: end, Duration: 60_000,
		}
	}
	return runs
}

// TestCachedViewMatchesFreshRender drives one page through every change that
// can affect a row, rendering after each, and compares it with a page that
// reaches the same state without ever having rendered before.
func TestCachedViewMatchesFreshRender(t *testing.T) {
	themeType := styles.GetCurrentThemeType()
	t.Cleanup(func() {
		styles.SwitchTheme(themeType)
		styles.SetFocusDimmed(false)
	})

	press := func(m *Model, code rune) { m.Update(tea.KeyPressMsg{Code: code, Text: string(code)}) }
	// A tick that names no spinner advances whichever one receives it.
	tick := func(m *Model) { m.Update(spinner.TickMsg{}) }
	reload := func(runs []store.RunRecord) func(*Model) {
		return func(m *Model) {
			m.Update(RunsQueriedMsg{Runs: runs, ReqID: m.loadReqID, PreserveSelection: true})
		}
	}
	steps := []struct {
		name  string
		page  func(*Model) // replayed on the fresh page
		world func()       // process-wide, so applied once
	}{
		{name: "cursor", page: func(m *Model) { press(m, 'j') }},
		{name: "spinner", page: tick},
		{name: "scroll", page: func(m *Model) { press(m, 'G') }},
		{name: "back to top", page: func(m *Model) { press(m, 'g') }},
		{name: "trigger", page: func(m *Model) { press(m, 'j'); m.triggeringID = "job#1" }},
		{name: "trigger spinner", page: tick},
		{name: "trigger answered", page: func(m *Model) { m.finishTriggerWait() }},
		{name: "snapshot", page: reload(cacheRuns(buildstatus.StatusFailed, 40))},
		{name: "filtered rows", page: reload(cacheRuns(buildstatus.StatusFailed, 40)[10:14])},
		{name: "all finished", page: reload(cacheRuns(buildstatus.StatusSuccess, 40)[1:3])},
		{name: "live again", page: reload(cacheRuns(buildstatus.StatusSuccess, 40))},
		{name: "width", page: func(m *Model) { m.Update(tea.WindowSizeMsg{Width: 70, Height: 30}) }},
		{name: "height", page: func(m *Model) { m.Update(tea.WindowSizeMsg{Width: 70, Height: 18}) }},
		{name: "focus", page: func(m *Model) { m.table.SetFocused(false) }},
		{name: "dialog dims focus", page: func(m *Model) { m.table.SetFocused(true) }, world: func() { styles.SetFocusDimmed(true) }},
		{name: "dialog closed", world: func() { styles.SetFocusDimmed(false) }},
		{name: "theme", world: func() { styles.SwitchTheme(styles.Nord) }},
	}

	newPage := func() *Model {
		m := NewModel(&context.ProgramContext{Config: config.GetDefaultConfig()}, 160, 30)
		m.Update(RunsLoadedMsg{Runs: cacheRuns(buildstatus.StatusSuccess, 40)})
		return m
	}

	cached := newPage()
	before := cached.View()
	for i, step := range steps {
		if step.world != nil {
			step.world()
		}
		if step.page != nil {
			step.page(cached)
		}
		fresh := newPage()
		for _, s := range steps[:i+1] {
			if s.page != nil {
				s.page(fresh)
			}
		}
		// The summary's spinner keeps the colour it was built with, on any
		// page that outlives a theme switch.
		fresh.spinnerModel.Style = cached.spinnerModel.Style
		got := cached.View()
		if want := fresh.View(); got != want {
			t.Fatalf("%s: stale view:\n%s\nwant:\n%s", step.name, got, want)
		}
		if got == before {
			t.Fatalf("%s: view did not change", step.name)
		}
		before = got
	}
}
