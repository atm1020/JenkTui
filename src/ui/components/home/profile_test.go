package home

import (
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// The home-resize-theme-v1 workload: a Home page alternating between two
// terminal sizes (160×50 and 120×36) and two themes (GitHub Dark and Gruvbox)
// every 50 ms. It only uses the page's public API (NewModel, WindowSizeMsg,
// SwitchTheme, View), so the same file measures any version of the Home page.
const (
	profileWideWidth    = 160
	profileWideHeight   = 50
	profileNarrowWidth  = 120
	profileNarrowHeight = 36
	profileInterval     = 50 * time.Millisecond
)

type (
	resizeProfilePage struct {
		*Model
		step int
	}
	resizeTick struct{}
)

func (p *resizeProfilePage) ID() string { return "home-resize-profile" }

func resizeCommand() tea.Cmd {
	return tea.Tick(profileInterval, func(time.Time) tea.Msg { return resizeTick{} })
}

func (p *resizeProfilePage) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	if _, ok := msg.(resizeTick); ok {
		p.advance()
		return p, resizeCommand()
	}
	_, cmd := p.Model.Update(msg)
	return p, cmd
}

func (p *resizeProfilePage) advance() {
	p.step++
	if p.step%2 == 1 {
		styles.SwitchTheme(styles.Gruvbox)
		_, _ = p.Model.Update(tea.WindowSizeMsg{Width: profileNarrowWidth, Height: profileNarrowHeight})
		return
	}
	styles.SwitchTheme(styles.Github)
	_, _ = p.Model.Update(tea.WindowSizeMsg{Width: profileWideWidth, Height: profileWideHeight})
}

func newResizeProfilePage() *resizeProfilePage {
	styles.SwitchTheme(styles.Github)
	cfg := config.GetDefaultConfig()
	ctx := &context.ProgramContext{
		Config: cfg,
		ServerConfig: &context.ServerConfig{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: "http://127.0.0.1:8080",
		},
		Jenkins: &gojenkins.Jenkins{
			Version: "2.504.1",
		},
	}
	m := NewModel(ctx)
	_, _ = m.Update(tea.WindowSizeMsg{Width: profileWideWidth, Height: profileWideHeight})
	return &resizeProfilePage{Model: m}
}

func TestHomeResizeProfile(t *testing.T) {
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })
	perfprofile.Run(t, func() perfprofile.Scenario {
		return perfprofile.Scenario{
			Page: newResizeProfilePage(), Start: resizeCommand(), Width: profileWideWidth, Height: profileWideHeight,
			Metrics: map[string]any{
				"scenario": "home-resize-theme-v1", "replay_benchmark": "BenchmarkHomeResizeFrame", "replay_views_per_op": 1,
				"input_interval_ms": profileInterval.Milliseconds(),
			},
		}
	})
}

// TestHomeResizeProfileChangesVisibleFrame keeps the workload honest: a step
// that does not change the screen would measure nothing.
func TestHomeResizeProfileChangesVisibleFrame(t *testing.T) {
	p := newResizeProfilePage()
	t.Cleanup(func() {
		_ = p.CleanUp()
		styles.SwitchTheme(styles.Github)
	})
	before := p.View()
	p.advance()
	if before == p.View() {
		t.Fatal("a resize/theme step must change the visible frame")
	}
}

func BenchmarkHomeResizeFrame(b *testing.B) {
	p := newResizeProfilePage()
	b.Cleanup(func() {
		_ = p.CleanUp()
		styles.SwitchTheme(styles.Github)
	})
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		p.advance()
		_ = p.View()
	}
	b.ReportMetric(1, "updates/op")
	b.ReportMetric(1, "views/op")
}
