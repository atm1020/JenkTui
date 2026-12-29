package scriptview

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// cacheTestScript has more lines than the page is tall, lines wider than it,
// multi-line tokens, wide characters and tabs.
const cacheTestScript = `pipeline {
    /* a block comment
       spanning lines */
    agent any
    environment { GREETING = """multi
line string that is long enough to need horizontal scrolling in a narrow frame""" }
	stages {
		stage('tabs') { steps { sh	'echo a	b	c	d	e	f	g	h	i	j	k' } }
        stage('界面') { steps { echo '界界界界界界界界界界界界界界界界界界界界界界界界' } }
        stage('mixed') { steps { echo 'a界b界c界d界e界f界g界h界i界j界k界l界m界n界o界p界' } }
    }
}
`

func loadScript(t *testing.T, m *Model, content string) {
	t.Helper()
	_ = m.handleScriptFetched(ScriptFetchedMsg{Generation: m.requestGeneration, Content: content})
}

// requireFreshRender fails unless the page's frame, drawn from whatever it has
// cached, is byte-identical to the frame drawn with nothing cached.
func requireFreshRender(t *testing.T, m *Model, step string) string {
	t.Helper()
	got := m.View()
	cold := *m
	cold.fitted, cold.chromeKey = nil, chromeKey{}
	if want := cold.View(); got != want {
		t.Fatalf("%s: cached frame differs from a fresh render\ngot:\n%s\nwant:\n%s", step, ansi.Strip(got), ansi.Strip(want))
	}
	w, h := m.outerSize()
	assertExactFrameDimensions(t, got, w, h)
	return got
}

func TestCachedFrameMatchesFreshRender(t *testing.T) {
	m := newTestModel(t, 48, 8, nil)
	loadScript(t, m, cacheTestScript)

	press := func(code rune, times int, step string) {
		t.Helper()
		for range times {
			_, _ = m.Update(tea.KeyPressMsg{Code: code, Text: string(code)})
			requireFreshRender(t, m, step)
		}
	}
	scrollAll := func(step string) {
		t.Helper()
		press('j', 8, step+": down")
		press('l', 14, step+": right")
		press('k', 8, step+": up")
		press('h', 14, step+": left")
	}

	requireFreshRender(t, m, "loaded")
	scrollAll("loaded")

	_, _ = m.Update(EditScriptMsg{Content: cacheTestScript + "// edited\n"})
	if view := requireFreshRender(t, m, "edited"); !strings.Contains(ansi.Strip(view), "edited · 14 lines") {
		t.Fatalf("edit not shown:\n%s", ansi.Strip(view))
	}
	press('l', 2, "edited: right")
	// Same line count and offsets, different text.
	_, _ = m.Update(EditScriptMsg{Content: strings.Replace(cacheTestScript, "pipeline", "PIPELINE", 1) + "// edited\n"})
	if view := requireFreshRender(t, m, "re-edited"); !strings.Contains(ansi.Strip(view), "NE {") {
		t.Fatalf("re-edit not shown:\n%s", ansi.Strip(view))
	}

	for _, size := range []tea.WindowSizeMsg{{Width: 30, Height: 12}, {Width: 120, Height: 6}, {Width: 1, Height: 1}, {Width: 48, Height: 8}} {
		_, _ = m.Update(size)
		requireFreshRender(t, m, "resized")
		scrollAll("resized")
	}

	before := requireFreshRender(t, m, "focused")
	styles.SetFocusDimmed(true)
	t.Cleanup(func() { styles.SetFocusDimmed(false) })
	if requireFreshRender(t, m, "dimmed") == before {
		t.Fatal("dimming focus did not redraw the frame")
	}
	styles.SetFocusDimmed(false)
	if requireFreshRender(t, m, "focused again") != before {
		t.Fatal("restoring focus did not restore the frame")
	}

	styles.SwitchTheme(styles.Gruvbox)
	_, _ = m.Update(util.ThemeChangedMsg{})
	if requireFreshRender(t, m, "theme switched") == before {
		t.Fatal("theme switch did not redraw the frame")
	}
	scrollAll("theme switched")
}

// TestFrameMatchesViewportRender compares against the viewport's own lipgloss
// render, which wraps instead of truncating when a wide rune straddles an
// edge, so only rows without wide runes are comparable at any offset.
func TestFrameMatchesViewportRender(t *testing.T) {
	m := newTestModel(t, 48, 8, nil)
	loadScript(t, m, strings.ReplaceAll(cacheTestScript, "界", "x"))
	for y := range 6 {
		for x := range 10 {
			m.viewport.SetYOffset(y)
			m.viewport.SetXOffset(x * horizontalScrollStep)
			want := block.RenderFrame(m.frameOpts(), m.viewport.View())
			if got := m.View(); got != want {
				t.Fatalf("y=%d x=%d:\ngot  %q\nwant %q", y, x*horizontalScrollStep, got, want)
			}
		}
	}
}

func TestTabsExpandAndScrollHorizontally(t *testing.T) {
	m := newTestModel(t, 40, 6, nil)
	loadScript(t, m, "\tif (a) {\n\t\techo\t'"+strings.Repeat("y", 40)+"END'\n\t}")
	view := ansi.Strip(requireFreshRender(t, m, "loaded"))
	if strings.Contains(view, "\t") || !strings.Contains(view, "        echo    'y") {
		t.Fatalf("tabs not expanded:\n%q", view)
	}
	for range 10 {
		_, _ = m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	}
	if view := ansi.Strip(requireFreshRender(t, m, "scrolled")); !strings.Contains(view, "END'") {
		t.Fatalf("end of a tabbed line is unreachable:\n%s", view)
	}
}
