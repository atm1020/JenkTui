package home

import (
	"regexp"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/version"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func newTestContext() *context.ProgramContext {
	cfg := config.GetDefaultConfig()
	return &context.ProgramContext{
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
}

func TestUpdateWindowSizeMutatesModel(t *testing.T) {
	m := NewModel(&context.ProgramContext{Config: &context.Config{}})

	updated, cmd := m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})

	if cmd != nil {
		t.Fatalf("expected no command, got %T", cmd)
	}
	if updated != m {
		t.Fatalf("expected Update to return the same model pointer")
	}
	if m.wWidth != 120 || m.wHeight != 40 {
		t.Fatalf("expected window size 120x40, got %dx%d", m.wWidth, m.wHeight)
	}
}

func TestViewRendersRoundedSummaryBox(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	m := NewModel(newTestContext())
	_, _ = m.Update(tea.WindowSizeMsg{Width: 120, Height: 35})

	plain := ansi.Strip(m.View())

	for _, want := range []string{
		"╭─",
		"Server    http://127.0.0.1:8080",
		"Jenkins   2.504.1",
		"JenkTui   " + version.Version,
		"╰",
		"╯",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("expected Home view to contain %q, got:\n%s", want, plain)
		}
	}

	// Keep dev/jt's readiness handle intact.
	readyRe := regexp.MustCompile(`Jenkins +[0-9]+\.[0-9]+`)
	if !readyRe.MatchString(plain) {
		t.Errorf("Home view no longer matches jt readiness pattern %q:\n%s", readyRe.String(), plain)
	}
}

func TestViewOmitsMissingServerAndJenkinsRowsWithoutBlankGaps(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	tests := []struct {
		name          string
		ctx           *context.ProgramContext
		wantRowCount  int
		wantRows      []string
		forbiddenRows []string
	}{
		{
			name:          "nil context",
			ctx:           nil,
			wantRowCount:  1,
			wantRows:      []string{"JenkTui"},
			forbiddenRows: []string{"Server", "Jenkins   "},
		},
		{
			name: "missing server and jenkins",
			ctx: &context.ProgramContext{
				Config: config.GetDefaultConfig(),
			},
			wantRowCount:  1,
			wantRows:      []string{"JenkTui"},
			forbiddenRows: []string{"Server", "Jenkins   "},
		},
		{
			name: "server present but jenkins not populated yet",
			ctx: &context.ProgramContext{
				Config: config.GetDefaultConfig(),
				ServerConfig: &context.ServerConfig{
					Name:       "Staging",
					JenkinsURL: "https://staging.jenkins.local",
				},
			},
			wantRowCount:  2,
			wantRows:      []string{"Server", "JenkTui"},
			forbiddenRows: []string{"Jenkins   "},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewModel(tt.ctx)
			_, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

			plain := ansi.Strip(m.View())

			var boxInterior []string
			for line := range strings.SplitSeq(plain, "\n") {
				trimmed := strings.TrimSpace(line)
				if strings.HasPrefix(trimmed, "│") && strings.HasSuffix(trimmed, "│") {
					inner := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "│"), "│"))
					boxInterior = append(boxInterior, inner)
				}
			}
			if len(boxInterior) != tt.wantRowCount {
				t.Fatalf("expected %d interior rows, got %d:\n%s", tt.wantRowCount, len(boxInterior), plain)
			}
			for i, inner := range boxInterior {
				if inner == "" {
					t.Errorf("found blank gap inside box at row %d:\n%s", i, plain)
				}
			}

			joined := strings.Join(boxInterior, "\n")
			for _, want := range tt.wantRows {
				if !strings.Contains(joined, want) {
					t.Errorf("expected summary row %q, got:\n%s", want, joined)
				}
			}
			for _, forbidden := range tt.forbiddenRows {
				if strings.Contains(joined, forbidden) {
					t.Errorf("did not expect missing row %q, got:\n%s", forbidden, joined)
				}
			}
		})
	}
}

func TestViewPreservesTransparentCanvasAcrossThemesAndResizes(t *testing.T) {
	t.Cleanup(func() {
		styles.SwitchTheme(styles.Github)
	})

	m := NewModel(newTestContext())
	sizes := []struct {
		w, h int
	}{
		{80, 24},
		{120, 36},
		{160, 45},
	}

	themes := styles.AvailableThemeTypes()
	if len(themes) < 2 {
		t.Fatalf("expected at least 2 built-in themes, got %d", len(themes))
	}

	var firstANSI string
	sawDifferentPalette := false

	for _, themeType := range themes {
		styles.SwitchTheme(themeType)
		for _, sz := range sizes {
			_, _ = m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
			rendered := m.View()

			if strings.Contains(rendered, "[48;") {
				t.Fatalf("theme %q at %dx%d leaked background SGR escape:\n%q", themeType, sz.w, sz.h, rendered)
			}

			if sz.w == 80 && sz.h == 24 {
				if firstANSI == "" {
					firstANSI = rendered
				} else if rendered != firstANSI {
					sawDifferentPalette = true
				}
			}
		}
	}

	if !sawDifferentPalette {
		t.Fatal("switching themes did not change Home view ANSI output")
	}
}

func TestVersionLoaderLifecycle(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	t.Run("shows spinner while connecting then replaces with version", func(t *testing.T) {
		ctx := &context.ProgramContext{
			Config:             config.GetDefaultConfig(),
			JenkinsInitPending: true,
			ServerConfig: &context.ServerConfig{
				ID:         "local",
				Name:       "Local",
				JenkinsURL: "http://127.0.0.1:8080",
			},
			Jenkins: &gojenkins.Jenkins{},
		}
		m := NewModel(ctx)
		_, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

		initCmd := m.Init()
		if initCmd == nil {
			t.Fatal("expected Init to start spinner when init is pending and Jenkins version is empty")
		}

		rendered := m.View()
		if strings.Contains(rendered, "[48;") {
			t.Fatalf("loading Home view leaked background SGR escape: %q", rendered)
		}
		plain := ansi.Strip(rendered)
		if !strings.Contains(plain, "Jenkins   ") || !strings.Contains(plain, connectingText) {
			t.Fatalf("expected Jenkins connecting loader row, got:\n%s", plain)
		}
		readyRe := regexp.MustCompile(`Jenkins +[0-9]+\.[0-9]+`)
		if readyRe.MatchString(plain) {
			t.Fatalf("connecting state must not match jt readiness pattern:\n%s", plain)
		}

		tickMsg, ok := initCmd().(spinner.TickMsg)
		if !ok {
			t.Fatalf("expected Init command to emit spinner.TickMsg, got %T", initCmd())
		}
		_, nextCmd := m.Update(tickMsg)
		if nextCmd == nil {
			t.Fatal("expected spinner tick to schedule next tick while still loading")
		}

		// Populate version as Jenkins.Init does, mark init finished, then deliver InitFinishedMsg.
		ctx.Jenkins.Version = "2.504.1"
		ctx.JenkinsInitPending = false
		_, _ = m.Update(InitFinishedMsg{})

		loadedPlain := ansi.Strip(m.View())
		if strings.Contains(loadedPlain, connectingText) {
			t.Fatalf("expected loader text to clear once version is loaded:\n%s", loadedPlain)
		}
		if !strings.Contains(loadedPlain, "Jenkins   2.504.1") {
			t.Fatalf("expected loaded Jenkins version, got:\n%s", loadedPlain)
		}
		if _, afterCmd := m.Update(tickMsg); afterCmd != nil {
			t.Fatal("expected stale spinner tick after load completion to return nil")
		}
	})

	t.Run("stops loader on error and does not restart when Home is re-entered", func(t *testing.T) {
		ctx := &context.ProgramContext{
			Config:             config.GetDefaultConfig(),
			JenkinsInitPending: true,
			ServerConfig: &context.ServerConfig{
				Name:       "Local",
				JenkinsURL: "http://127.0.0.1:8080",
			},
			Jenkins: &gojenkins.Jenkins{},
		}
		m := NewModel(ctx)
		_, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

		initCmd := m.Init()
		if initCmd == nil {
			t.Fatal("expected Init to start spinner while init is pending")
		}
		tickMsg := initCmd().(spinner.TickMsg)

		// Init fails leaving Version empty.
		ctx.JenkinsInitPending = false
		_, _ = m.Update(InitFinishedMsg{})
		plain := ansi.Strip(m.View())
		if strings.Contains(plain, connectingText) || strings.Contains(plain, "Jenkins   ") {
			t.Fatalf("expected Jenkins row to be omitted after failed init:\n%s", plain)
		}
		if _, afterCmd := m.Update(tickMsg); afterCmd != nil {
			t.Fatal("expected spinner tick after InitFinishedMsg to return nil")
		}

		// Simulate navigating away and returning to Home via Router.Back().
		_ = m.CleanUp()
		if reenterCmd := m.Init(); reenterCmd != nil {
			t.Fatal("expected re-entering Home after failed init not to schedule spinner ticks")
		}
		reenterPlain := ansi.Strip(m.View())
		if strings.Contains(reenterPlain, connectingText) || strings.Contains(reenterPlain, "Jenkins   ") {
			t.Fatalf("expected Home not to restart Connecting... after failed init:\n%s", reenterPlain)
		}
	})

	t.Run("does not restart loader when init failed while Home was offscreen", func(t *testing.T) {
		ctx := &context.ProgramContext{
			Config:             config.GetDefaultConfig(),
			JenkinsInitPending: true,
			ServerConfig: &context.ServerConfig{
				Name:       "Local",
				JenkinsURL: "http://127.0.0.1:8080",
			},
			Jenkins: &gojenkins.Jenkins{},
		}
		m := NewModel(ctx)
		_, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

		if cmd := m.Init(); cmd == nil {
			t.Fatal("expected Init to start spinner while init is pending")
		}

		// User leaves Home; init fails while Home is offscreen (InitFinishedMsg never delivered to Home).
		_ = m.CleanUp()
		ctx.JenkinsInitPending = false

		// User returns to Home via Router.Back().
		if reenterCmd := m.Init(); reenterCmd != nil {
			t.Fatal("expected re-entering Home after offscreen init failure not to schedule spinner ticks")
		}
		plain := ansi.Strip(m.View())
		if strings.Contains(plain, connectingText) || strings.Contains(plain, "Jenkins   ") {
			t.Fatalf("expected Home not to show Connecting... after offscreen init failure:\n%s", plain)
		}
	})

	t.Run("resumes loader when re-entering Home while init is still pending", func(t *testing.T) {
		ctx := &context.ProgramContext{
			Config:             config.GetDefaultConfig(),
			JenkinsInitPending: true,
			ServerConfig: &context.ServerConfig{
				Name:       "Local",
				JenkinsURL: "http://127.0.0.1:8080",
			},
			Jenkins: &gojenkins.Jenkins{},
		}
		m := NewModel(ctx)
		_, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

		firstTick := m.Init()().(spinner.TickMsg)
		_ = m.CleanUp()
		if _, staleCmd := m.Update(firstTick); staleCmd != nil {
			t.Fatal("expected stale tick while offscreen to return nil")
		}

		reenterCmd := m.Init()
		if reenterCmd == nil {
			t.Fatal("expected re-entering Home while init is still pending to resume spinner")
		}
		if !strings.Contains(ansi.Strip(m.View()), connectingText) {
			t.Fatalf("expected Connecting... while init is still pending:\n%s", ansi.Strip(m.View()))
		}
	})

	t.Run("cleanup stops spinner and no-ops when not pending, already loaded, or unconfigured", func(t *testing.T) {
		loaded := NewModel(newTestContext())
		if cmd := loaded.Init(); cmd != nil {
			t.Fatal("expected no spinner when Jenkins version is already populated")
		}

		notPending := NewModel(&context.ProgramContext{
			Config: config.GetDefaultConfig(),
			ServerConfig: &context.ServerConfig{
				JenkinsURL: "http://127.0.0.1:8080",
			},
			Jenkins: &gojenkins.Jenkins{},
		})
		if cmd := notPending.Init(); cmd != nil {
			t.Fatal("expected no spinner when no Jenkins init is pending")
		}

		unconfigured := NewModel(&context.ProgramContext{Config: config.GetDefaultConfig(), JenkinsInitPending: true})
		if cmd := unconfigured.Init(); cmd != nil {
			t.Fatal("expected no spinner when no server is configured")
		}

		ctx := &context.ProgramContext{
			Config:             config.GetDefaultConfig(),
			JenkinsInitPending: true,
			ServerConfig: &context.ServerConfig{
				JenkinsURL: "http://127.0.0.1:8080",
			},
			Jenkins: &gojenkins.Jenkins{},
		}
		pending := NewModel(ctx)
		tickMsg := pending.Init()().(spinner.TickMsg)
		_ = pending.CleanUp()
		if _, cmd := pending.Update(tickMsg); cmd != nil {
			t.Fatal("expected CleanUp to stop spinner ticks")
		}
	})
}
