package job

import (
	"fmt"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
)

type CommonKeyMap struct {
	util.GlobalKeyMap
	FocusBuilds        key.Binding
	FocusStages        key.Binding
	NextPane           key.Binding
	PrevPane           key.Binding
	BackPane           key.Binding
	Up                 key.Binding
	Down               key.Binding
	BuildsView         key.Binding
	StagesView         key.Binding
	Search             key.Binding
	Replay             key.Binding
	Logs               key.Binding
	OpenBuildBrowser   key.Binding
	OpenJobBrowser     key.Binding
	DownloadAttachment key.Binding
	OpenBuildView      key.Binding
	CancelBuild        key.Binding
	TriggerBuild       key.Binding
	Favorite           key.Binding
	CopyNode           key.Binding
}

func UserCommonKeyMap(conf context.JobKeyMapConfig) *CommonKeyMap {
	return &CommonKeyMap{
		FocusBuilds: key.NewBinding(
			key.WithKeys(conf.FocusBuilds...),
			key.WithHelp(conf.FocusBuilds.HelpText(), "builds pane"),
		),
		FocusStages: key.NewBinding(
			key.WithKeys(conf.FocusStages...),
			key.WithHelp(conf.FocusStages.HelpText(), "stages pane"),
		),
		NextPane: key.NewBinding(
			key.WithKeys(conf.NextPane...),
			key.WithHelp(conf.NextPane.HelpText(), "next pane"),
		),
		PrevPane: key.NewBinding(
			key.WithKeys(conf.PrevPane...),
			key.WithHelp(conf.PrevPane.HelpText(), "prev pane"),
		),
		BackPane: key.NewBinding(
			key.WithKeys(conf.BackPane...),
			key.WithHelp(conf.BackPane.HelpText(), "back pane"),
		),
		Up: key.NewBinding(
			key.WithKeys(conf.Up...),
			key.WithHelp(conf.Up.HelpText(), "up"),
		),
		Down: key.NewBinding(
			key.WithKeys(conf.Down...),
			key.WithHelp(conf.Down.HelpText(), "down"),
		),
		BuildsView: key.NewBinding(
			key.WithKeys(conf.BuildsView...),
			key.WithHelp(conf.BuildsView.HelpText(), "builds"),
		),
		StagesView: key.NewBinding(
			key.WithKeys(conf.StagesView...),
			key.WithHelp(conf.StagesView.HelpText(), "stages"),
		),
		Search: key.NewBinding(
			key.WithKeys(conf.Search...),
			key.WithHelp(conf.Search.HelpText(), "filter builds"),
		),
		Replay: key.NewBinding(
			key.WithKeys(conf.Replay...),
			key.WithHelp(conf.Replay.HelpText(), "replay job"),
		),
		Logs: key.NewBinding(
			key.WithKeys(conf.Logs...),
			key.WithHelp(conf.Logs.HelpText(), "view logs"),
		),
		OpenBuildBrowser: key.NewBinding(
			key.WithKeys(conf.OpenBuildBrowser...),
			key.WithHelp(conf.OpenBuildBrowser.HelpText(), "open build in browser"),
		),
		OpenJobBrowser: key.NewBinding(
			key.WithKeys(conf.OpenJobBrowser...),
			key.WithHelp(conf.OpenJobBrowser.HelpText(), "open job in browser"),
		),
		DownloadAttachment: key.NewBinding(
			key.WithKeys(conf.DownloadAttachment...),
			key.WithHelp(conf.DownloadAttachment.HelpText(), "download attachment"),
		),
		OpenBuildView: key.NewBinding(
			key.WithKeys(conf.OpenBuildView...),
			key.WithHelp(conf.OpenBuildView.HelpText(), "open build"),
		),
		CancelBuild: key.NewBinding(
			key.WithKeys(conf.CancelBuild...),
			key.WithHelp(conf.CancelBuild.HelpText(), "cancel build"),
		),
		TriggerBuild: key.NewBinding(
			key.WithKeys(conf.TriggerBuild...),
			key.WithHelp(conf.TriggerBuild.HelpText(), "trigger build"),
		),
		Favorite: key.NewBinding(
			key.WithKeys(conf.Favorite...),
			key.WithHelp(conf.Favorite.HelpText(), "toggle favorite"),
		),
		CopyNode: key.NewBinding(
			key.WithKeys(conf.CopyNode...),
			key.WithHelp(conf.CopyNode.HelpText(), "copy node"),
		),
	}
}

// paneKeyMap tailors the footer help descriptions to the currently focused
// pane ([1] builds or [2] stages), matching the Build page's paneKeyMap.
type paneKeyMap struct {
	km     *CommonKeyMap
	pane   ActiveView
	filter bool
}

var _ help.KeyMap = (*paneKeyMap)(nil)

func (p *paneKeyMap) ShortHelp() []key.Binding {
	if p.km == nil {
		return nil
	}
	selectDesc := "open build"
	if p.pane == StageView {
		selectDesc = "open stage"
	}
	out := []key.Binding{
		p.km.Up,
		p.km.Down,
		withHelpDesc(p.km.OpenBuildView, selectDesc),
	}
	if p.pane == StageView {
		out = append(out, withHelpDesc(p.km.BackPane, "builds"))
	} else if p.filter {
		out = append(out, withHelpDesc(p.km.BackPane, "clear filter"))
	}
	if panes, ok := combinedPanesHelp(p.km); ok {
		out = append(out, panes)
	}
	out = append(out,
		p.km.NextPane,
		p.km.Search,
		p.km.Logs,
		p.km.Replay,
		p.km.TriggerBuild,
		p.km.CancelBuild,
		p.km.CopyNode,
		p.km.Favorite,
	)
	return out
}

func (p *paneKeyMap) FullHelp() [][]key.Binding {
	if p.km == nil {
		return nil
	}
	selectDesc := "open build"
	if p.pane == StageView {
		selectDesc = "open stage"
	}
	navGroup := []key.Binding{p.km.Up, p.km.Down, withHelpDesc(p.km.OpenBuildView, selectDesc)}
	if p.pane == StageView {
		navGroup = append(navGroup, withHelpDesc(p.km.BackPane, "builds"))
	} else if p.filter {
		navGroup = append(navGroup, withHelpDesc(p.km.BackPane, "clear filter"))
	}
	return [][]key.Binding{
		{p.km.FocusBuilds, p.km.FocusStages, p.km.NextPane, p.km.PrevPane, p.km.BuildsView, p.km.StagesView},
		navGroup,
		{p.km.Search, p.km.Logs, p.km.Replay, p.km.TriggerBuild, p.km.CancelBuild},
		{p.km.CopyNode, p.km.Favorite, p.km.OpenBuildBrowser, p.km.OpenJobBrowser},
	}
}

func withHelpDesc(b key.Binding, desc string) key.Binding {
	return key.NewBinding(
		key.WithKeys(b.Keys()...),
		key.WithHelp(b.Help().Key, desc),
	)
}

func combinedPanesHelp(km *CommonKeyMap) (key.Binding, bool) {
	k1 := firstKey(km.FocusBuilds, "")
	k2 := firstKey(km.FocusStages, "")
	switch {
	case k1 != "" && k2 != "":
		return key.NewBinding(
			key.WithKeys(k1, k2),
			key.WithHelp(fmt.Sprintf("%s/%s", k1, k2), "panes"),
		), true
	case k1 != "":
		return key.NewBinding(
			key.WithKeys(k1),
			key.WithHelp(k1, "builds pane"),
		), true
	case k2 != "":
		return key.NewBinding(
			key.WithKeys(k2),
			key.WithHelp(k2, "stages pane"),
		), true
	default:
		return key.Binding{}, false
	}
}

func firstKey(b key.Binding, fallback string) string {
	if keys := b.Keys(); len(keys) > 0 && keys[0] != "" {
		return keys[0]
	}
	return fallback
}

func paneTitle(b key.Binding, name string) string {
	if keys := b.Keys(); len(keys) > 0 && keys[0] != "" {
		return fmt.Sprintf("[%s] %s", keys[0], name)
	}
	return name
}
