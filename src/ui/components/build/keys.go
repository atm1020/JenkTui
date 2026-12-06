package build

import (
	"fmt"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
)

// KeyMap defines the keybindings for the build component (stages, steps, and inline log as one screen).
type KeyMap struct {
	util.GlobalKeyMap
	// Pane focus & drill-down
	FocusStages key.Binding
	FocusSteps  key.Binding
	FocusLog    key.Binding
	NextPane    key.Binding
	PrevPane    key.Binding
	Up          key.Binding
	Down        key.Binding
	Select      key.Binding
	BackPane    key.Binding
	// Quick stage navigation from any pane
	NextStage key.Binding
	PrevStage key.Binding
	// Inline log controls
	CycleLogScope    key.Binding
	PrevLogScope     key.Binding
	ZoomLog          key.Binding
	ToggleLogSidebar key.Binding
	OpenFullLog      key.Binding
	RetryLog         key.Binding
	FollowLog        key.Binding
	// Build actions
	DownloadArtifacts    key.Binding
	DownloadAllArtifacts key.Binding
	CopyNode             key.Binding
	OpenJob              key.Binding
	Replay               key.Binding
	ShowParams           key.Binding
	OpenBuildBrowser     key.Binding
	OpenJobBrowser       key.Binding
	TriggerBuild         key.Binding
	CancelBuild          key.Binding
}

func (k *KeyMap) ShortHelp() []key.Binding {
	return []key.Binding{
		k.Up, k.Down, k.Select, k.FocusStages, k.FocusSteps, k.FocusLog,
		k.NextPane, k.CycleLogScope, k.FollowLog, k.ZoomLog, k.OpenFullLog,
		k.DownloadArtifacts, k.DownloadAllArtifacts, k.CopyNode,
		k.OpenJob, k.Replay, k.ShowParams, k.OpenBuildBrowser, k.OpenJobBrowser,
		k.TriggerBuild, k.CancelBuild,
	}
}

func (k *KeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{
		{k.FocusStages, k.FocusSteps, k.FocusLog, k.NextPane, k.PrevPane},
		{k.Up, k.Down, k.Select, k.BackPane, k.PrevStage, k.NextStage},
		{k.CycleLogScope, k.PrevLogScope, k.FollowLog, k.OpenFullLog, k.ZoomLog, k.ToggleLogSidebar, k.RetryLog},
		{k.DownloadArtifacts, k.DownloadAllArtifacts, k.CopyNode},
		{k.OpenJob, k.Replay, k.ShowParams},
		{k.TriggerBuild, k.CancelBuild},
		{k.OpenBuildBrowser, k.OpenJobBrowser},
	}
}

// UserKeyMap creates a KeyMap from user configuration.
func UserKeyMap(conf context.BuildKeyMapConfig) *KeyMap {
	return &KeyMap{
		FocusStages: key.NewBinding(
			key.WithKeys(conf.FocusStages...),
			key.WithHelp(conf.FocusStages.HelpText(), "stages pane"),
		),
		FocusSteps: key.NewBinding(
			key.WithKeys(conf.FocusSteps...),
			key.WithHelp(conf.FocusSteps.HelpText(), "steps pane"),
		),
		FocusLog: key.NewBinding(
			key.WithKeys(conf.FocusLog...),
			key.WithHelp(conf.FocusLog.HelpText(), "log pane"),
		),
		NextPane: key.NewBinding(
			key.WithKeys(conf.NextPane...),
			key.WithHelp(conf.NextPane.HelpText(), "next pane"),
		),
		PrevPane: key.NewBinding(
			key.WithKeys(conf.PrevPane...),
			key.WithHelp(conf.PrevPane.HelpText(), "prev pane"),
		),
		Up: key.NewBinding(
			key.WithKeys(conf.Up...),
			key.WithHelp(conf.Up.HelpText(), "up"),
		),
		Down: key.NewBinding(
			key.WithKeys(conf.Down...),
			key.WithHelp(conf.Down.HelpText(), "down"),
		),
		Select: key.NewBinding(
			key.WithKeys(conf.Select...),
			key.WithHelp(conf.Select.HelpText(), "select"),
		),
		BackPane: key.NewBinding(
			key.WithKeys(conf.BackPane...),
			key.WithHelp(conf.BackPane.HelpText(), "back pane"),
		),
		NextStage: key.NewBinding(
			key.WithKeys(conf.NextStage...),
			key.WithHelp(conf.NextStage.HelpText(), "next stage"),
		),
		PrevStage: key.NewBinding(
			key.WithKeys(conf.PrevStage...),
			key.WithHelp(conf.PrevStage.HelpText(), "prev stage"),
		),
		CycleLogScope: key.NewBinding(
			key.WithKeys(conf.CycleLogScope...),
			key.WithHelp(conf.CycleLogScope.HelpText(), "log scope"),
		),
		PrevLogScope: key.NewBinding(
			key.WithKeys(conf.PrevLogScope...),
			key.WithHelp(conf.PrevLogScope.HelpText(), "prev log scope"),
		),
		ZoomLog: key.NewBinding(
			key.WithKeys(conf.ZoomLog...),
			key.WithHelp(conf.ZoomLog.HelpText(), "zoom log"),
		),
		ToggleLogSidebar: key.NewBinding(
			key.WithKeys(conf.ToggleLogSidebar...),
			key.WithHelp(conf.ToggleLogSidebar.HelpText(), "stages panel"),
		),
		OpenFullLog: key.NewBinding(
			key.WithKeys(conf.OpenFullLog...),
			key.WithHelp(conf.OpenFullLog.HelpText(), "toggle full log"),
		),
		RetryLog: key.NewBinding(
			key.WithKeys(conf.RetryLog...),
			key.WithHelp(conf.RetryLog.HelpText(), "retry log"),
		),
		FollowLog: key.NewBinding(
			key.WithKeys(conf.FollowLog...),
			key.WithHelp(conf.FollowLog.HelpText(), "follow live log"),
		),
		DownloadArtifacts: key.NewBinding(
			key.WithKeys(conf.DownloadArtifacts...),
			key.WithHelp(conf.DownloadArtifacts.HelpText(), "choose artifacts"),
		),
		DownloadAllArtifacts: key.NewBinding(
			key.WithKeys(conf.DownloadAllArtifacts...),
			key.WithHelp(conf.DownloadAllArtifacts.HelpText(), "download all artifacts"),
		),
		CopyNode: key.NewBinding(
			key.WithKeys(conf.CopyNode...),
			key.WithHelp(conf.CopyNode.HelpText(), "copy node"),
		),
		OpenJob: key.NewBinding(
			key.WithKeys(conf.OpenJob...),
			key.WithHelp(conf.OpenJob.HelpText(), "open job"),
		),
		Replay: key.NewBinding(
			key.WithKeys(conf.Replay...),
			key.WithHelp(conf.Replay.HelpText(), "replay job"),
		),
		ShowParams: key.NewBinding(
			key.WithKeys(conf.ShowParams...),
			key.WithHelp(conf.ShowParams.HelpText(), "show params"),
		),
		OpenBuildBrowser: key.NewBinding(
			key.WithKeys(conf.OpenBuildBrowser...),
			key.WithHelp(conf.OpenBuildBrowser.HelpText(), "open build in browser"),
		),
		OpenJobBrowser: key.NewBinding(
			key.WithKeys(conf.OpenJobBrowser...),
			key.WithHelp(conf.OpenJobBrowser.HelpText(), "open job in browser"),
		),
		TriggerBuild: key.NewBinding(
			key.WithKeys(conf.TriggerBuild...),
			key.WithHelp(conf.TriggerBuild.HelpText(), "trigger build"),
		),
		CancelBuild: key.NewBinding(
			key.WithKeys(conf.CancelBuild...),
			key.WithHelp(conf.CancelBuild.HelpText(), "cancel build"),
		),
	}
}

// paneKeyMap tailors the footer help descriptions to the currently focused
// non-log pane (stages or steps) so the visible hints match what Enter/Esc/z do.
type paneKeyMap struct {
	km     *KeyMap
	pane   buildPane
	zoomed bool
}

func (p *paneKeyMap) ShortHelp() []key.Binding {
	if p.km == nil {
		return nil
	}
	selectDesc := "open steps"
	zoomDesc := "zoom stages"
	switch {
	case p.pane == paneSteps:
		selectDesc = "focus step log"
	case p.zoomed:
		selectDesc = "focus log"
		zoomDesc = "unzoom"
	}
	selectBinding := withHelpDesc(p.km.Select, selectDesc)
	panesBinding := combinedPanesHelp(p.km)

	out := []key.Binding{p.km.Up, p.km.Down, selectBinding}
	switch {
	case p.pane == paneSteps:
		out = append(out, withHelpDesc(p.km.BackPane, "stages"))
	case p.zoomed:
		out = append(out, withHelpDesc(p.km.BackPane, "unzoom"))
	}
	out = append(out,
		panesBinding,
		p.km.NextPane,
		p.km.CycleLogScope,
		p.km.FollowLog,
	)
	if p.pane != paneSteps {
		out = append(out, withHelpDesc(p.km.ZoomLog, zoomDesc))
	}
	out = append(out,
		p.km.OpenFullLog,
		p.km.ShowParams,
		p.km.CopyNode,
		p.km.DownloadArtifacts,
		p.km.OpenJob,
		p.km.Replay,
		p.km.TriggerBuild,
		p.km.CancelBuild,
	)
	return out
}

func (p *paneKeyMap) FullHelp() [][]key.Binding {
	if p.km == nil {
		return nil
	}
	selectDesc := "open steps"
	zoomDesc := "zoom stages"
	switch {
	case p.pane == paneSteps:
		selectDesc = "focus step log"
	case p.zoomed:
		selectDesc = "focus log"
		zoomDesc = "unzoom"
	}
	selectBinding := withHelpDesc(p.km.Select, selectDesc)
	navGroup := []key.Binding{p.km.Up, p.km.Down, selectBinding}
	switch {
	case p.pane == paneSteps:
		navGroup = append(navGroup, withHelpDesc(p.km.BackPane, "stages"))
	case p.zoomed:
		navGroup = append(navGroup, withHelpDesc(p.km.BackPane, "unzoom"))
	}
	navGroup = append(navGroup, p.km.PrevStage, p.km.NextStage)

	logGroup := []key.Binding{p.km.CycleLogScope, p.km.PrevLogScope, p.km.FollowLog, p.km.OpenFullLog}
	if p.pane != paneSteps {
		logGroup = append(logGroup, withHelpDesc(p.km.ZoomLog, zoomDesc))
	}
	logGroup = append(logGroup, p.km.RetryLog)

	return [][]key.Binding{
		{p.km.FocusStages, p.km.FocusSteps, p.km.FocusLog, p.km.NextPane, p.km.PrevPane},
		navGroup,
		logGroup,
		{p.km.DownloadArtifacts, p.km.DownloadAllArtifacts, p.km.CopyNode},
		{p.km.OpenJob, p.km.Replay, p.km.ShowParams},
		{p.km.TriggerBuild, p.km.CancelBuild},
		{p.km.OpenBuildBrowser, p.km.OpenJobBrowser},
	}
}

type logFocusedKeyMap struct {
	build       *KeyMap
	log         help.KeyMap
	zoomed      bool
	sidebarOpen bool
}

func (k *logFocusedKeyMap) ShortHelp() []key.Binding {
	var out []key.Binding
	if k.log != nil {
		out = append(out, k.log.ShortHelp()...)
	}
	if k.build != nil {
		backDesc := "back pane"
		if k.zoomed {
			if k.sidebarOpen {
				backDesc = "close panel"
			} else {
				backDesc = "unzoom"
			}
		}
		if k.zoomed {
			out = append(out, k.build.ToggleLogSidebar)
		}
		out = append(out,
			combinedPanesHelp(k.build),
			k.build.NextPane,
			withHelpDesc(k.build.BackPane, backDesc),
			k.build.CycleLogScope,
			k.build.FollowLog,
			k.build.ZoomLog,
			k.build.OpenFullLog,
		)
	}
	return out
}

func (k *logFocusedKeyMap) FullHelp() [][]key.Binding {
	var groups [][]key.Binding
	if k.log != nil {
		groups = append(groups, k.log.FullHelp()...)
	}
	if k.build != nil {
		backDesc := "back pane"
		if k.zoomed {
			if k.sidebarOpen {
				backDesc = "close panel"
			} else {
				backDesc = "unzoom"
			}
		}
		logControls := []key.Binding{k.build.CycleLogScope, k.build.PrevLogScope, k.build.FollowLog, k.build.OpenFullLog, k.build.ZoomLog}
		if k.zoomed {
			logControls = append(logControls, k.build.ToggleLogSidebar)
		}
		logControls = append(logControls, k.build.RetryLog, k.build.PrevStage, k.build.NextStage)
		groups = append(groups,
			[]key.Binding{k.build.FocusStages, k.build.FocusSteps, k.build.FocusLog, k.build.NextPane, k.build.PrevPane, withHelpDesc(k.build.BackPane, backDesc)},
			logControls,
			[]key.Binding{k.build.DownloadArtifacts, k.build.DownloadAllArtifacts, k.build.OpenJob, k.build.Replay, k.build.TriggerBuild, k.build.CancelBuild},
		)
	}
	return groups
}

// sidebarKeyMap describes keybindings when the zoomed log's right-hand
// Stages/Steps side panel is focused.
type sidebarKeyMap struct {
	build *KeyMap
}

func (k *sidebarKeyMap) ShortHelp() []key.Binding {
	if k.build == nil {
		return nil
	}
	expand := key.NewBinding(key.WithKeys(" ", "l", "right"), key.WithHelp("space/l", "expand"))
	collapse := key.NewBinding(key.WithKeys("h", "left"), key.WithHelp("h", "collapse"))
	return []key.Binding{
		k.build.Up,
		k.build.Down,
		expand,
		collapse,
		withHelpDesc(k.build.Select, "focus log"),
		withHelpDesc(k.build.NextPane, "log pane"),
		withHelpDesc(k.build.ToggleLogSidebar, "close panel"),
		withHelpDesc(k.build.BackPane, "close panel"),
		withHelpDesc(k.build.ZoomLog, "unzoom"),
		k.build.CycleLogScope,
		k.build.FollowLog,
	}
}

func (k *sidebarKeyMap) FullHelp() [][]key.Binding {
	if k.build == nil {
		return nil
	}
	expand := key.NewBinding(key.WithKeys(" ", "l", "right"), key.WithHelp("space/l/→", "expand/toggle"))
	collapse := key.NewBinding(key.WithKeys("h", "left"), key.WithHelp("h/←", "collapse/parent"))
	return [][]key.Binding{
		{k.build.Up, k.build.Down, expand, collapse, withHelpDesc(k.build.Select, "focus log")},
		{withHelpDesc(k.build.NextPane, "log pane"), withHelpDesc(k.build.ToggleLogSidebar, "close panel"), withHelpDesc(k.build.BackPane, "close panel"), withHelpDesc(k.build.ZoomLog, "unzoom")},
		{k.build.CycleLogScope, k.build.PrevLogScope, k.build.FollowLog, k.build.OpenFullLog, k.build.PrevStage, k.build.NextStage},
		{k.build.FocusStages, k.build.FocusSteps, k.build.FocusLog},
	}
}

func withHelpDesc(b key.Binding, desc string) key.Binding {
	return key.NewBinding(
		key.WithKeys(b.Keys()...),
		key.WithHelp(b.Help().Key, desc),
	)
}

func combinedPanesHelp(km *KeyMap) key.Binding {
	k1 := firstKey(km.FocusStages, "1")
	k2 := firstKey(km.FocusSteps, "2")
	k3 := firstKey(km.FocusLog, "3")
	return key.NewBinding(
		key.WithKeys(k1, k2, k3),
		key.WithHelp(fmt.Sprintf("%s/%s/%s", k1, k2, k3), "panes"),
	)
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
