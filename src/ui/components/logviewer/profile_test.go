package logviewer

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
)

// The logviewer-highlight-v1 workload: a 160×50 log viewer with an active
// search, appending one chunk of matching lines every 50 ms and drawing the
// frame. AppendLines highlights that fixed batch, then caps the in-memory
// window, so a step costs the same however long the run continues. It uses
// only Model methods and fields that predate the highlight change, so the
// same file measures either version via git commit-tree on the base ref.
const (
	profileWidth    = 160
	profileHeight   = 50
	profilePattern  = "error"
	profileInterval = 50 * time.Millisecond
)

type (
	highlightProfilePage struct {
		*Model
		nextLine int
	}
	highlightTick struct{}
)

func (p *highlightProfilePage) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	if _, ok := msg.(highlightTick); ok {
		p.advance()
		return p, highlightCommand()
	}
	_, cmd := p.Model.Update(msg)
	// A resize changes how many lines the cap holds. Refill before the next
	// measured tick so that tick does not grow the window.
	if _, ok := msg.(tea.WindowSizeMsg); ok {
		p.fillWindow()
	}
	return p, cmd
}

func (p *highlightProfilePage) ID() string            { return "logviewer-highlight-profile" }
func (p *highlightProfilePage) UpdateFooter() tea.Cmd { return nil }

func highlightCommand() tea.Cmd {
	return tea.Tick(profileInterval, func(time.Time) tea.Msg { return highlightTick{} })
}

func (p *highlightProfilePage) advance() {
	p.appendBatch(PageSize)
}

// fillWindow appends until AppendLines stops growing the capped window.
// VisibleLineCount is 0 until the viewport has been drawn, so the cap grows
// once after the first View; filling again reaches the steady size.
func (p *highlightProfilePage) fillWindow() {
	for range 8 {
		before := len(p.bufferedViewport.rawLines)
		p.appendBatch(PageSize)
		if len(p.bufferedViewport.rawLines) == before {
			return
		}
	}
}

func (p *highlightProfilePage) appendBatch(n int) {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("[ERROR] line %06d: process failed with error code", p.nextLine)
		p.nextLine++
	}
	// follow keeps the tail on screen and trims the capped window. Highlight
	// still runs when follow is false; follow is what makes each step visible.
	_ = p.AppendLines(lines, true)
}

func newHighlightProfilePage() *highlightProfilePage {
	styles.SwitchTheme(styles.Github)
	m := NewModel(testContext(), profileWidth, profileHeight, "profile.log")
	// NewModel starts loading. AppendLines skips highlighting until that clears.
	m.loading = false
	m.searchInput.SetValue(profilePattern)
	p := &highlightProfilePage{Model: m}
	p.fillWindow()
	_ = p.View()
	p.fillWindow()
	return p
}

func highlightDrawn(view string) bool {
	styled := styles.GetTheme().S().TextMatchStyle.Render(profilePattern)
	// The search box shows the query as plain text. Only a drawn match carries
	// TextMatchStyle, and a colorless render would make this check vacuous.
	return styled != profilePattern && strings.Contains(view, styled)
}

func TestLogViewerHighlightProfile(t *testing.T) {
	perfprofile.Run(t, func() perfprofile.Scenario {
		return perfprofile.Scenario{
			Page: newHighlightProfilePage(), Start: highlightCommand(), Width: profileWidth, Height: profileHeight,
			Metrics: map[string]any{
				"scenario": "logviewer-highlight-v1", "replay_benchmark": "BenchmarkLogViewerHighlightFrame", "replay_views_per_op": 1,
				"batch_lines": PageSize, "input_interval_ms": profileInterval.Milliseconds(),
			},
		}
	})
}

// TestLogViewerHighlightProfileChangesVisibleFrame keeps the workload honest:
// a step that does not change the screen, or that drops the search highlight,
// would not measure drawing with highlights. The capped window must also stay
// the same length, or later steps would cost more than earlier ones.
func TestLogViewerHighlightProfileChangesVisibleFrame(t *testing.T) {
	p := newHighlightProfilePage()
	t.Cleanup(func() { _ = p.CleanUp() })
	window := len(p.bufferedViewport.rawLines)
	if window == 0 {
		t.Fatal("setup must fill the log window")
	}
	before := p.View()
	if !highlightDrawn(before) {
		t.Fatal("setup frame must draw highlighted matches")
	}
	for range 5 {
		prev := p.View()
		p.advance()
		after := p.View()
		if prev == after {
			t.Fatal("a highlight step must change the visible frame")
		}
		if !highlightDrawn(after) {
			t.Fatal("a highlight step must draw highlighted matches")
		}
		if got := len(p.bufferedViewport.rawLines); got != window {
			t.Fatalf("window length changed from %d to %d; step cost must stay flat", window, got)
		}
	}
}

func BenchmarkLogViewerHighlightFrame(b *testing.B) {
	p := newHighlightProfilePage()
	b.Cleanup(func() { _ = p.CleanUp() })
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		p.advance()
		_ = p.View()
	}
	b.ReportMetric(1, "updates/op")
	b.ReportMetric(1, "views/op")
}
