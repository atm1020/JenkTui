package folder

import (
	"fmt"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/styles"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

func cacheChildren(color string, n int) []gojenkins.DetailedInnerJob {
	children := make([]gojenkins.DetailedInnerJob, n)
	for i := range children {
		children[i] = gojenkins.DetailedInnerJob{
			Class:     "org.jenkinsci.plugins.workflow.job.WorkflowJob",
			Name:      fmt.Sprintf("service-%02d", i),
			Url:       fmt.Sprintf("http://jenkins/job/team/job/%d/", i),
			Color:     color,
			LastBuild: &gojenkins.BuildRef{Number: 3, Duration: 61_000},
			LastSuccessfulBuild: &gojenkins.BuildRef{
				Number: 3, Timestamp: 1_765_000_000_000,
			},
		}
	}
	return children
}

func pressKeys(m *Model, keys ...string) {
	for _, k := range keys {
		msg := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		switch k {
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "pgdown":
			msg = tea.KeyPressMsg{Code: tea.KeyPgDown}
		}
		m.handleKeyMsg(msg)
	}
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

	steps := []struct {
		name  string
		page  func(*Model) // replayed on the fresh page
		world func()       // process-wide, so applied once
	}{
		{name: "cursor", page: func(m *Model) { pressKeys(m, "j") }},
		{name: "scroll", page: func(m *Model) { pressKeys(m, "pgdown") }},
		{name: "back to top", page: func(m *Model) { pressKeys(m, "g") }},
		{name: "data reload", page: func(m *Model) { m.setChildren(cacheChildren("red", 40)) }},
		{name: "favorite", page: func(m *Model) {
			m.handleFavoriteToggled(FavoriteToggledMsg{URL: "http://jenkins/job/team/job/1/", Favorited: true})
		}},
		{name: "unfavorite", page: func(m *Model) {
			m.handleFavoriteToggled(FavoriteToggledMsg{URL: "http://jenkins/job/team/job/1/"})
		}},
		{name: "filter", page: func(m *Model) { pressKeys(m, "/", "1", "enter") }},
		{name: "clear filter", page: func(m *Model) { pressKeys(m, "esc") }},
		{name: "width", page: func(m *Model) { m.setSize(90, 30) }},
		{name: "height", page: func(m *Model) { m.setSize(90, 18) }},
		{name: "focus", page: func(m *Model) { m.table.SetFocused(false) }},
		{name: "dialog dims focus", page: func(m *Model) { m.table.SetFocused(true) }, world: func() { styles.SetFocusDimmed(true) }},
		{name: "dialog closed", world: func() { styles.SetFocusDimmed(false) }},
		{name: "theme", world: func() { styles.SwitchTheme(styles.Nord) }},
	}

	newPage := func() *Model {
		ctx := &context.ProgramContext{Config: config.GetDefaultConfig()}
		target := jobref.Target{URL: "http://jenkins/job/team/", Name: "team", Kind: jobref.KindFolder}
		m := NewModel(ctx, 160, 30, target, nil)
		m.setChildren(cacheChildren("blue", 40))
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
