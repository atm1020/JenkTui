package footer

import (
	"fmt"
	"image/color"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/context"
	colortheme "github.com/atm1020/jenktui/src/theme"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func testContext(serverName string, helpKeys ...string) *context.ProgramContext {
	if len(helpKeys) == 0 {
		helpKeys = []string{"?"}
	}
	var srv *context.ServerConfig
	if serverName != "" {
		srv = &context.ServerConfig{ID: "local", Name: serverName, JenkinsURL: "http://127.0.0.1:8080"}
	}
	return &context.ProgramContext{
		ServerConfig: srv,
		Config: &context.Config{
			KeyMapConfig: context.KeyMapConfig{
				Global: context.GlobalKeyMapConfig{
					HelpToggle: context.KeyBinding(helpKeys),
				},
			},
		},
	}
}

func bgRGBSeq(c color.Color) string {
	rgba := color.RGBAModel.Convert(c).(color.RGBA)
	return fmt.Sprintf("48;2;%d;%d;%d", rgba.R, rgba.G, rgba.B)
}

func TestUpdateWindowSizeMutatesModel(t *testing.T) {
	m := NewModel(&context.ProgramContext{}, "jenkins-user")

	updated, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	if cmd != nil {
		t.Fatalf("expected no command, got %T", cmd)
	}
	if updated != m {
		t.Fatalf("expected Update to return the same model pointer")
	}
	if m.wWith != 120 {
		t.Fatalf("expected width 120, got %d", m.wWith)
	}
}

func TestViewColorsNotificationByType(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })
	theme := styles.GetTheme()

	m := NewModel(testContext("Local", "?"), "jenkins-user")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 1})

	tests := []struct {
		name string
		typ  util.NotiType
		bg   color.Color
	}{
		{"info", util.NotiInfo, theme.Info},
		{"success", util.NotiSuccess, theme.Success},
		{"warning", util.NotiWarning, theme.Warning},
		{"error", util.NotiError, theme.Error},
		{"skipped", util.NotiSkipped, theme.Grey},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m.Update(util.FooterNotiMsg{Message: "Build #42 completed", Type: tt.typ})
			view := m.View()
			wantSeq := bgRGBSeq(tt.bg)
			if !strings.Contains(view, wantSeq) {
				t.Errorf("type %v view missing background %s\n%q", tt.typ, wantSeq, view)
			}
			if !strings.Contains(ansi.Strip(view), "Build #42 completed") {
				t.Errorf("type %v view missing notification text: %q", tt.typ, ansi.Strip(view))
			}
		})
	}
}

func TestStaleCleanDoesNotDismissNewerNotification(t *testing.T) {
	m := NewModel(&context.ProgramContext{}, "jenkins-user")
	m.Update(util.FooterNotiMsg{Message: "first", Type: util.NotiInfo})
	firstGen := m.notiGen

	m.Update(util.FooterNotiMsg{Message: "Copied node: linux-1", Type: util.NotiSuccess})
	m.Update(FooterCleanProcessMsg{Generation: firstGen})
	if m.currentMsg != "Copied node: linux-1" {
		t.Fatalf("stale timer cleared newer notification: got %q", m.currentMsg)
	}

	m.Update(FooterCleanProcessMsg{Generation: m.notiGen})
	if m.currentMsg != "" {
		t.Fatalf("matching timer did not clear notification: got %q", m.currentMsg)
	}

	// Generation 0 and legacy time.Time still clear unconditionally.
	m.Update(util.FooterNotiMsg{Message: "legacy", Type: util.NotiWarning})
	m.Update(FooterCleanProcessMsg{Generation: 0})
	if m.currentMsg != "" {
		t.Fatalf("generation 0 did not clear notification: got %q", m.currentMsg)
	}

	m.Update(util.FooterNotiMsg{Message: "tick", Type: util.NotiInfo})
	m.Update(time.Now())
	if m.currentMsg != "" {
		t.Fatalf("time.Time did not clear notification: got %q", m.currentMsg)
	}
}

func TestViewRendersUserServerRouteAndConfiguredHelpKey(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	m := NewModel(testContext("Local", "?"), "admin")
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 1})
	m.Update(util.FooterUrlMsg{Url: "DevTeam  Frontend  mobile-app"})

	plain := ansi.Strip(m.View())
	for _, want := range []string{"admin", "Local", "DevTeam  Frontend  mobile-app", "? help"} {
		if !strings.Contains(plain, want) {
			t.Errorf("footer missing %q in %q", want, plain)
		}
	}
	if strings.Contains(plain, "[?] help") {
		t.Errorf("help hint still uses Go slice brackets: %q", plain)
	}

	// Custom multi-key help toggle renders cleanly without brackets.
	mCustom := NewModel(testContext("Prod", "F1", "?"), "ada")
	mCustom.Update(tea.WindowSizeMsg{Width: 120, Height: 1})
	plainCustom := ansi.Strip(mCustom.View())
	if !strings.Contains(plainCustom, "F1,? help") {
		t.Errorf("custom help toggle missing from %q", plainCustom)
	}

	// Nil context and missing server/user do not panic.
	mNil := NewModel(nil, "")
	mNil.Update(tea.WindowSizeMsg{Width: 80, Height: 1})
	if got := lipgloss.Width(mNil.View()); got != 80 {
		t.Errorf("nil-ctx footer width = %d, want 80", got)
	}

	// Natural width before WindowSizeMsg stays single-line.
	mUnmeasured := NewModel(testContext("Local", "?"), "admin")
	if v := mUnmeasured.View(); strings.Contains(v, "\n") || !strings.Contains(ansi.Strip(v), "admin") {
		t.Errorf("unmeasured footer should be single line with user: %q", v)
	}
}

func TestViewUsesThemeTokensAcrossDarkAndLightThemes(t *testing.T) {
	t.Cleanup(func() {
		styles.SetThemeDefinitions(colortheme.LoadAll(""))
		styles.SwitchTheme(styles.Github)
	})

	lightDef := colortheme.Definition{
		ID:       "custom-light",
		Name:     "Custom Light",
		BG:       "#EFF1F5",
		Accent:   "#1E66F5",
		BrightFG: "#4C4F69",
		FG:       "#6C6F85",
		Green:    "#40A02B",
		Yellow:   "#DF8E1D",
		Red:      "#D20F39",
	}
	defs := append(colortheme.LoadAll(""), lightDef)
	styles.SetThemeDefinitions(defs)

	m := NewModel(testContext("Local", "?"), "admin")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 1})
	m.Update(util.FooterUrlMsg{Url: "DevTeam  mobile-app"})
	m.Update(util.FooterNotiMsg{Message: "Build triggered", Type: util.NotiInfo})

	// Basic ANSI black/white SGR sequences that old lipgloss.Black/White emitted.
	hardcoded := []string{"\x1b[30m", "\x1b[37m", "\x1b[40m", "\x1b[47m", ";47m", ";30;47m"}

	var darkView, lightView string
	for _, themeType := range styles.AvailableThemeTypes() {
		styles.SwitchTheme(themeType)
		theme := styles.GetTheme()
		view := m.View()

		for _, bad := range hardcoded {
			if strings.Contains(view, bad) {
				t.Errorf("theme %q emitted hardcoded ANSI sequence %q in %q", themeType, bad, view)
			}
		}
		for _, want := range []string{
			bgRGBSeq(theme.FooterBackground),
			bgRGBSeq(theme.SelectedBackground),
			bgRGBSeq(theme.Info),
		} {
			if !strings.Contains(view, want) {
				t.Errorf("theme %q footer missing theme background %s", themeType, want)
			}
		}

		if themeType == styles.Github {
			darkView = view
		}
		if themeType == styles.ThemeType("Custom Light") {
			if theme.IsDark() {
				t.Fatal("Custom Light theme should report IsDark() == false")
			}
			lightView = view
		}
	}

	if darkView == "" || lightView == "" {
		t.Fatalf("expected both dark and light views to be rendered")
	}
	if darkView == lightView {
		t.Fatal("dark and light themes rendered identical ANSI footer output")
	}
}

func TestViewStaysSingleLineAndExactWidthAcrossTerminalWidths(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	widths := []int{1, 2, 3, 5, 8, 12, 16, 20, 24, 30, 40, 60, 80, 120, 160}
	scenarios := []struct {
		name    string
		user    string
		server  string
		page    string
		msg     string
		msgType util.NotiType
		helpKey []string
	}{
		{
			name:    "idle_home",
			user:    "admin",
			server:  "Local",
			page:    "home",
			helpKey: []string{"?"},
		},
		{
			name:    "long_breadcrumb_and_long_toast",
			user:    "deployment-operator-service-account",
			server:  "Production US-East Cluster",
			page:    "Org  DevTeam  Frontend  very-long-mobile-application-pipeline  12345  console",
			msg:     "Build triggered, polling started: Org  DevTeam  Frontend  very-long-mobile-application-pipeline",
			msgType: util.NotiSuccess,
			helpKey: []string{"ctrl+h", "?"},
		},
		{
			name:    "multiline_and_ansi_sanitized",
			user:    "admin\x1b[31m\nnext",
			server:  "Local\tServer",
			page:    "DevTeam  \x1b[32mmobile-app\r\nconsole",
			msg:     "Error:\nconnection refused\x1b[31m!",
			msgType: util.NotiError,
			helpKey: []string{"?"},
		},
		{
			name:    "wide_unicode",
			user:    "管理者",
			server:  "本番サーバー",
			page:    "組織  フロントエンド  アプリビルド",
			msg:     "ビルド #42 が完了しました",
			msgType: util.NotiWarning,
			helpKey: []string{"?"},
		},
		{
			name:    "server_only_no_user",
			user:    "",
			server:  "CI-Primary",
			page:    "My Runs",
			msg:     "Skipped build #9",
			msgType: util.NotiSkipped,
			helpKey: []string{"?"},
		},
	}

	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			m := NewModel(testContext(sc.server, sc.helpKey...), sc.user)
			m.SetCurrentPage(sc.page)
			if sc.msg != "" {
				m.Update(util.FooterNotiMsg{Message: sc.msg, Type: sc.msgType})
			}

			for _, w := range widths {
				m.Update(tea.WindowSizeMsg{Width: w, Height: 1})
				view := m.View()
				if strings.Contains(view, "\n") {
					t.Fatalf("width=%d wrapped onto multiple lines:\n%q", w, view)
				}
				if got := lipgloss.Width(view); got != w {
					t.Fatalf("width=%d rendered width=%d (plain=%q)", w, got, ansi.Strip(view))
				}
			}
		})
	}
}

func TestViewTruncatesLongBreadcrumbPreservingLeaf(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	m := NewModel(testContext("Local", "?"), "admin")
	m.Update(tea.WindowSizeMsg{Width: 64, Height: 1})
	m.Update(util.FooterUrlMsg{
		Url: "Organization  PlatformEngineering  Frontend  mobile-app  557  console",
	})

	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "…") {
		t.Fatalf("expected truncated breadcrumb with ellipsis, got %q", plain)
	}
	if !strings.Contains(plain, "console") {
		t.Fatalf("expected truncated breadcrumb to preserve leaf segment 'console', got %q", plain)
	}
}

func TestViewTruncatesLongNotificationAndPreservesRouteContext(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	m := NewModel(testContext("Local", "?"), "admin")
	m.Update(tea.WindowSizeMsg{Width: 72, Height: 1})
	m.Update(util.FooterUrlMsg{Url: "DevTeam  mobile-app"})
	m.Update(util.FooterNotiMsg{
		Message: "Build triggered, polling started for a very deeply nested Jenkins pipeline job name",
		Type:    util.NotiInfo,
	})

	view := m.View()
	plain := ansi.Strip(view)
	if strings.Contains(view, "\n") || lipgloss.Width(view) != 72 {
		t.Fatalf("expected single line of width 72, got width=%d view=%q", lipgloss.Width(view), view)
	}
	if !strings.Contains(plain, "mobile-app") {
		t.Errorf("expected route leaf to remain visible alongside long toast: %q", plain)
	}
	if !strings.Contains(plain, "Build triggered") || !strings.Contains(plain, "…") {
		t.Errorf("expected long toast to be truncated cleanly with ellipsis: %q", plain)
	}
}

func TestViewRenderCacheInvalidatesOnStateAndThemeChanges(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	ctx := testContext("Local", "?")
	m := NewModel(ctx, "admin")
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 1})

	v1 := m.View()
	v2 := m.View()
	if v1 != v2 {
		t.Fatalf("repeated View() differed without state change")
	}

	m.SetCurrentPage("My Runs")
	v3 := m.View()
	if v3 == v2 || !strings.Contains(ansi.Strip(v3), "My Runs") {
		t.Fatalf("cache did not invalidate on route change: %q", ansi.Strip(v3))
	}

	styles.SwitchTheme(styles.Gruvbox)
	v4 := m.View()
	if v4 == v3 {
		t.Fatal("cache did not invalidate on theme switch")
	}

	ctx.ServerConfig.Name = "Staging"
	v5 := m.View()
	if v5 == v4 || !strings.Contains(ansi.Strip(v5), "Staging") {
		t.Fatalf("cache did not invalidate on server name change: %q", ansi.Strip(v5))
	}
}
