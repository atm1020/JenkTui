package footer

import (
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
)

// The footer-chrome-v1 workload: a Footer cycling across wide/narrow terminal
// widths, themes (GitHub Dark, Gruvbox, Nord), breadcrumbs, and transient
// notifications every 50 ms. It only uses the component's public API
// (NewModel, Update, WindowSizeMsg, FooterUrlMsg, FooterNotiMsg,
// FooterCleanProcessMsg, SwitchTheme, View), so the same file measures any
// version of the Footer component.
const (
	profileWideWidth    = 160
	profileMediumWidth  = 120
	profileNarrowWidth  = 80
	profileHeight       = 1
	profileTickInterval = 50 * time.Millisecond
)

type (
	footerProfilePage struct {
		*Model
		step int
	}
	footerProfileTick struct{}
)

func (p *footerProfilePage) ID() string            { return "footer-chrome-profile" }
func (p *footerProfilePage) UpdateFooter() tea.Cmd { return nil }
func (p *footerProfilePage) CleanUp() tea.Cmd      { return nil }
func (p *footerProfilePage) KeyMap() help.KeyMap   { return nil }

func footerTickCommand() tea.Cmd {
	return tea.Tick(profileTickInterval, func(time.Time) tea.Msg { return footerProfileTick{} })
}

func (p *footerProfilePage) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	if _, ok := msg.(footerProfileTick); ok {
		p.advance()
		return p, footerTickCommand()
	}
	_, cmd := p.Model.Update(msg)
	return p, cmd
}

func (p *footerProfilePage) advance() {
	p.step++
	switch p.step % 4 {
	case 0:
		styles.SwitchTheme(styles.Github)
		_, _ = p.Model.Update(tea.WindowSizeMsg{Width: profileWideWidth, Height: profileHeight})
		_, _ = p.Model.Update(util.FooterUrlMsg{Url: "DevTeam  Frontend  mobile-app"})
		_, _ = p.Model.Update(FooterCleanProcessMsg{Generation: 0})
	case 1:
		styles.SwitchTheme(styles.Github)
		_, _ = p.Model.Update(tea.WindowSizeMsg{Width: profileWideWidth, Height: profileHeight})
		_, _ = p.Model.Update(util.FooterUrlMsg{Url: "DevTeam  Frontend  mobile-app  557  console"})
		_, _ = p.Model.Update(util.FooterNotiMsg{Message: "Build #557 completed: Success", Type: util.NotiSuccess})
	case 2:
		styles.SwitchTheme(styles.Gruvbox)
		_, _ = p.Model.Update(tea.WindowSizeMsg{Width: profileNarrowWidth, Height: profileHeight})
		_, _ = p.Model.Update(util.FooterUrlMsg{Url: "Organization  Platform  Frontend  mobile-app  557  console"})
		_, _ = p.Model.Update(util.FooterNotiMsg{
			Message: "Build triggered, polling started: DevTeam  Frontend  mobile-app",
			Type:    util.NotiInfo,
		})
	case 3:
		styles.SwitchTheme(styles.Nord)
		_, _ = p.Model.Update(tea.WindowSizeMsg{Width: profileMediumWidth, Height: profileHeight})
		_, _ = p.Model.Update(util.FooterUrlMsg{Url: "My Runs"})
		_, _ = p.Model.Update(FooterCleanProcessMsg{Generation: 0})
	}
}

func newFooterProfilePage() *footerProfilePage {
	styles.SwitchTheme(styles.Github)
	cfg := config.GetDefaultConfig()
	ctx := &context.ProgramContext{
		Config: cfg,
		ServerConfig: &context.ServerConfig{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: "http://127.0.0.1:8080",
		},
	}
	m := NewModel(ctx, "admin")
	_, _ = m.Update(tea.WindowSizeMsg{Width: profileWideWidth, Height: profileHeight})
	_, _ = m.Update(util.FooterUrlMsg{Url: "DevTeam  Frontend  mobile-app"})
	return &footerProfilePage{Model: m}
}

func TestFooterChromeProfile(t *testing.T) {
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })
	perfprofile.Run(t, func() perfprofile.Scenario {
		return perfprofile.Scenario{
			Page: newFooterProfilePage(), Start: footerTickCommand(), Width: profileWideWidth, Height: profileHeight,
			Metrics: map[string]any{
				"scenario": "footer-chrome-v1", "replay_benchmark": "BenchmarkFooterChromeFrame", "replay_views_per_op": 1,
				"input_interval_ms": profileTickInterval.Milliseconds(),
			},
		}
	})
}

// TestFooterChromeProfileChangesVisibleFrame keeps the workload honest: a step
// that does not change the screen would measure nothing.
func TestFooterChromeProfileChangesVisibleFrame(t *testing.T) {
	p := newFooterProfilePage()
	t.Cleanup(func() {
		_ = p.CleanUp()
		styles.SwitchTheme(styles.Github)
	})
	before := p.View()
	p.advance()
	if before == p.View() {
		t.Fatal("a footer chrome step must change the visible frame")
	}
}

func BenchmarkFooterChromeFrame(b *testing.B) {
	p := newFooterProfilePage()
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
