package job

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/styles"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
)

func renderDirectJobPage(m *Model) string {
	m.syncPaneSizes()
	headerSpinner := m.spinnerModel.View()
	loadingSpinner := m.loadingSpinner.View()
	top := m.renderJobHeader(headerSpinner)

	renderLeft := func() string {
		builds := m.buildsPane.render(headerSpinner, m.loading, loadingSpinner)
		if m.insightsPane == nil || m.insightsPane.wHeight <= 0 {
			return builds
		}
		var runs []*gojenkins.PipelineRun
		var selected *gojenkins.PipelineRun
		if m.buildsPane != nil {
			runs = m.buildsPane.allRuns
			selected, _ = m.buildsPane.selectedRun()
		}
		return lipgloss.JoinVertical(lipgloss.Left, builds, m.insightsPane.render(runs, m.runsRev, selected, m.job, m.insightsRunParamsState()))
	}

	buildsW, stagesW := m.splitPaneWidths()
	var bottom string
	switch {
	case buildsW > 0 && stagesW > 0:
		bottom = lipgloss.JoinHorizontal(
			lipgloss.Top,
			renderLeft(),
			m.stagesPane.render(m.loading, loadingSpinner),
		)
	case buildsW > 0:
		bottom = renderLeft()
	case stagesW > 0:
		bottom = m.stagesPane.render(m.loading, loadingSpinner)
	}
	page := lipgloss.JoinVertical(lipgloss.Left, top, bottom)
	return lipgloss.Place(m.wWidth, m.wHeight, lipgloss.Left, lipgloss.Top, page)
}

func assertCachedMatchesDirect(t *testing.T, m *Model) {
	t.Helper()
	got := m.View()
	want := renderDirectJobPage(m)
	if got != want {
		t.Fatalf("cached view diverged from direct render at %dx%d (active=%v loading=%v)\n--- got ---\n%s\n--- want ---\n%s",
			m.wWidth, m.wHeight, m.activeView, m.loading, got, want)
	}
}

func TestCachedSectionsMatchDirectRenderAcrossStates(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	w := newAnimationWorkload(t)
	assertCachedMatchesDirect(t, w.page)
	for range 3 {
		w.advance()
		assertCachedMatchesDirect(t, w.page)
	}

	_, _ = w.page.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	assertCachedMatchesDirect(t, w.page)
	_, _ = w.page.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	assertCachedMatchesDirect(t, w.page)
	_, _ = w.page.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	assertCachedMatchesDirect(t, w.page)
	_, _ = w.page.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	assertCachedMatchesDirect(t, w.page)

	for _, size := range [][2]int{{120, 36}, {80, 24}, {50, 24}} {
		_, _ = w.page.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertCachedMatchesDirect(t, w.page)
	}
	_, _ = w.page.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	assertCachedMatchesDirect(t, w.page)

	_, _ = w.page.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	styles.SwitchTheme(styles.Dracula)
	assertCachedMatchesDirect(t, w.page)

	w.page.isFavorite = true
	assertCachedMatchesDirect(t, w.page)
	w.page.loading = true
	assertCachedMatchesDirect(t, w.page)
	w.page.loading = false
	assertCachedMatchesDirect(t, w.page)

	w.page.applySnapshotData(finishedAnimationRuns(w.page), false)
	assertCachedMatchesDirect(t, w.page)
}

func TestAnimationReusesStaticRowsAndConvergesMemoCache(t *testing.T) {
	w := newAnimationWorkload(t)
	// First frame warms the cache.
	_ = w.page.View()
	if len(w.page.sections.builds.rows) < 2 {
		t.Fatalf("expected cached build rows, got %d", len(w.page.sections.builds.rows))
	}

	staticRowRenders := w.page.sections.builds.rows[1].Renders()
	insightsRendersAfterWarmup := w.page.sections.insights.Renders()
	headerRendersAfterWarmup := 0
	buildsRendersAfterWarmup := 0
	stagesRendersAfterWarmup := 0

	// Advance through one full cycle of spinner (10) and pulse (26) frames.
	cycle := max(len(w.page.spinnerModel.Spinner.Frames), w.page.stagesPane.pulseBar().Frames())
	for range cycle {
		w.advance()
		_ = w.page.View()
	}

	if got := w.page.sections.builds.rows[1].Renders(); got != staticRowRenders {
		t.Fatalf("static completed build row re-rendered during animation: %d -> %d", staticRowRenders, got)
	}
	if got := w.page.sections.insights.Renders(); got != insightsRendersAfterWarmup {
		t.Fatalf("static insights pane re-rendered during animation: %d -> %d", insightsRendersAfterWarmup, got)
	}

	headerRendersAfterWarmup = w.page.sections.header.Renders()
	buildsRendersAfterWarmup = w.page.sections.builds.pane.Renders()
	stagesRendersAfterWarmup = w.page.sections.stages.Renders()

	// After one cycle, subsequent animation frames must be 100% cache hits.
	for range 15 {
		w.advance()
		_ = w.page.View()
	}
	if got := w.page.sections.header.Renders(); got != headerRendersAfterWarmup {
		t.Fatalf("header missed memo cache after warmup: %d -> %d", headerRendersAfterWarmup, got)
	}
	if got := w.page.sections.builds.pane.Renders(); got != buildsRendersAfterWarmup {
		t.Fatalf("builds pane missed memo cache after warmup: %d -> %d", buildsRendersAfterWarmup, got)
	}
	if got := w.page.sections.stages.Renders(); got != stagesRendersAfterWarmup {
		t.Fatalf("stages pane missed memo cache after warmup: %d -> %d", stagesRendersAfterWarmup, got)
	}
}

func TestJobPageDoesNotPaintBgBase(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	w := newAnimationWorkload(t)
	view := w.page.View()
	// GitHub Dark BgBase is #0D1117 (13;17;23); OSC 11 owns the canvas background.
	if strings.Contains(view, "48;2;13;17;23m") {
		t.Fatal("job page painted BgBase directly instead of relying on OSC 11 transparency")
	}
}
