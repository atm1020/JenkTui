package globalsearch

import (
	"fmt"
	"testing"
	"time"

	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
)

type (
	profilePage struct {
		*GlobalSearchDialogCmp
		step int
		down bool
	}
	scrollStepMsg struct{}
)

const profileItemCount = 100

func (p *profilePage) ID() string { return "globalsearch-profile" }

func newProfileDialog() *profilePage {
	styles.SwitchTheme(styles.Github)
	ctx := &appcontext.ProgramContext{Config: &appcontext.Config{}}
	ctx.Config.KeyMapConfig.Dialog.Globalsearch = appcontext.GlobalsearchDialogKeyMapConfig{
		ToggleScope: appcontext.KeyBinding{"S"},
		Help:        appcontext.KeyBinding{"ctrl+g"},
		Quit:        appcontext.KeyBinding{"ctrl+c"},
		ToggleFocus: appcontext.KeyBinding{"tab"},
		FocusUp:     appcontext.KeyBinding{"ctrl+k"},
		FocusDown:   appcontext.KeyBinding{"ctrl+j"},
		Search:      appcontext.KeyBinding{"enter"},
		ClearInput:  appcontext.KeyBinding{"ctrl+r"},
		Down:        appcontext.KeyBinding{"j"},
		Up:          appcontext.KeyBinding{"k"},
		NextPage:    appcontext.KeyBinding{"l"},
		PrevPage:    appcontext.KeyBinding{"h"},
		Select:      appcontext.KeyBinding{"enter"},
		Filter:      appcontext.KeyBinding{"/"},
	}
	ctx.Config.KeyMapConfig.Favorites.Delete = appcontext.KeyBinding{"d"}
	ctx.Config.KeyMapConfig.Favorites.OpenRuns = appcontext.KeyBinding{"r"}

	d := NewFavoritesDialog(ctx, 160, 45)
	records := make([]store.FavoriteRecord, profileItemCount)
	kinds := []string{"job", "folder", "multibranch"}
	for i := range records {
		kind := kinds[i%len(kinds)]
		records[i] = store.FavoriteRecord{
			Name: fmt.Sprintf("service-%03d", i+1),
			URL:  fmt.Sprintf("http://jenkins/job/DevTeam/job/Platform/job/service-%03d/", i+1),
			Kind: kind,
		}
	}
	d.Update(favoritesLoadedMsg{owner: d, records: records})
	// Focus results so cursor steps move through the list.
	d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	return &profilePage{GlobalSearchDialogCmp: d, down: true}
}

func (p *profilePage) advance() {
	const sweep = 24
	if p.down {
		_, _ = p.GlobalSearchDialogCmp.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		p.step++
		if p.step >= sweep {
			p.down = false
		}
		return
	}
	_, _ = p.GlobalSearchDialogCmp.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	p.step--
	if p.step <= 0 {
		p.down = true
	}
}

func (p *profilePage) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	if _, ok := msg.(scrollStepMsg); ok {
		p.advance()
		return p, scrollStepCmd()
	}
	_, cmd := p.GlobalSearchDialogCmp.Update(msg)
	return p, cmd
}

func scrollStepCmd() tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg { return scrollStepMsg{} })
}

func TestGlobalSearchScrollProfileChangesVisibleFrame(t *testing.T) {
	p := newProfileDialog()
	t.Cleanup(func() { _ = p.CleanUp() })

	before := p.View()
	p.advance()
	after := p.View()
	if before == after {
		t.Fatal("stepping cursor did not change rendered frame")
	}
}

func TestGlobalSearchScrollProfile(t *testing.T) {
	perfprofile.Run(t, func() perfprofile.Scenario {
		p := newProfileDialog()
		return perfprofile.Scenario{
			Page:   p,
			Start:  scrollStepCmd(),
			Width:  160,
			Height: 45,
			Metrics: map[string]any{
				"scenario":            "globalsearch-scroll-v1",
				"replay_benchmark":    "BenchmarkGlobalSearchScrollFrame",
				"replay_views_per_op": 1,
				"input_interval_ms":   50,
				"item_count":          profileItemCount,
			},
		}
	})
}

func BenchmarkGlobalSearchScrollFrame(b *testing.B) {
	p := newProfileDialog()
	_ = p.Init()
	b.Cleanup(func() { _ = p.CleanUp() })
	b.ReportAllocs()
	for b.Loop() {
		p.advance()
		_ = p.View()
	}
	b.ReportMetric(1, "updates/op")
	b.ReportMetric(1, "views/op")
}
