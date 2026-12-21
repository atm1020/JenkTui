package home

import (
	"github.com/atm1020/jenktui/src/constants"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/atm1020/jenktui/src/version"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

const connectingText = "Connecting..."

// InitFinishedMsg notifies the Home view that the app shell's Jenkins client
// initialization completed (whether it succeeded or failed), stopping the
// version loader if it is still running.
type InitFinishedMsg struct{}

type Model struct {
	ctx      *context.ProgramContext
	wWidth   int
	wHeight  int
	keyMap   KeyMap
	spinner  spinner.Model
	spinning bool
}

func NewModel(ctx *context.ProgramContext) *Model {
	var keyMapCfg context.KeyMapConfig
	if ctx != nil && ctx.Config != nil {
		keyMapCfg = ctx.Config.KeyMapConfig
	}
	return &Model{
		ctx:     ctx,
		keyMap:  UserKeyMap(util.UserKeyMap(keyMapCfg)),
		spinner: newSpinner(),
	}
}

func (m *Model) Init() tea.Cmd {
	if !m.isLoadingVersion() {
		m.stopVersionLoader()
		return nil
	}
	m.spinning = true
	m.spinner = newSpinner()
	return m.spinner.Tick
}

func (m *Model) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.wWidth, m.wHeight = msg.Width, msg.Height
	case InitFinishedMsg:
		m.stopVersionLoader()
	case spinner.TickMsg:
		return m, m.handleSpinnerTick(msg)
	}
	return m, nil
}

func (m *Model) View() string {
	t := styles.GetTheme()
	content := t.S().Base.Render(constants.ASCII) + "\n"

	base := t.S().Base
	labelStyle := base.Foreground(t.SubtleText)
	valueStyle := base.Foreground(t.Secondary)

	var infoLines []string

	if m.hasServerURL() {
		serverIcon := base.Foreground(t.Success).Render(styles.ConnectedServerIcon)
		infoLines = append(infoLines, lipgloss.JoinHorizontal(lipgloss.Left,
			serverIcon,
			labelStyle.Render("Server    "),
			valueStyle.Render(m.ctx.ServerConfig.JenkinsURL),
		))
	}

	if m.hasJenkinsVersion() {
		jenkinsIcon := base.Foreground(t.Primary).Render(styles.JenkinsIcon)
		infoLines = append(infoLines, lipgloss.JoinHorizontal(lipgloss.Left,
			jenkinsIcon,
			labelStyle.Render("Jenkins   "),
			valueStyle.Render(m.ctx.Jenkins.Version),
		))
	} else if m.isLoadingVersion() {
		jenkinsIcon := base.Foreground(t.Primary).Render(styles.JenkinsIcon)
		loader := t.S().Spinner.Render(m.spinner.View()) + " " + labelStyle.Render(connectingText)
		infoLines = append(infoLines, lipgloss.JoinHorizontal(lipgloss.Left,
			jenkinsIcon,
			labelStyle.Render("Jenkins   "),
			loader,
		))
	}

	terminalIcon := base.Foreground(t.Warning).Render(styles.TerminalIcon)
	infoLines = append(infoLines, lipgloss.JoinHorizontal(lipgloss.Left,
		terminalIcon,
		labelStyle.Render("JenkTui   "),
		valueStyle.Render(version.Version),
	))

	body, _ := util.JoinDialogParts(infoLines...)

	infoBox := base.
		Border(lipgloss.RoundedBorder()).
		BorderForeground(t.SubtleText).
		Padding(0, 2).
		Render(body)

	content += infoBox

	return lipgloss.Place(m.wWidth,
		m.wHeight,
		lipgloss.Center,
		lipgloss.Center,
		content,
	)
}

func (m *Model) ID() string {
	return "home"
}

func (m *Model) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("Home")
}

func (m *Model) CleanUp() tea.Cmd {
	m.stopVersionLoader()
	return nil
}

func (m *Model) KeyMap() help.KeyMap {
	return m.keyMap
}

func newSpinner() spinner.Model {
	return spinner.New(spinner.WithSpinner(spinner.Dot))
}

func (m *Model) hasServerURL() bool {
	return m.ctx != nil && m.ctx.ServerConfig != nil && m.ctx.ServerConfig.JenkinsURL != ""
}

func (m *Model) hasJenkinsVersion() bool {
	return m.ctx != nil && m.ctx.Jenkins != nil && m.ctx.Jenkins.Version != ""
}

func (m *Model) isLoadingVersion() bool {
	return m.ctx != nil && m.ctx.JenkinsInitPending && m.hasServerURL() && !m.hasJenkinsVersion()
}

func (m *Model) stopVersionLoader() {
	m.spinning = false
	m.spinner = newSpinner()
}

func (m *Model) handleSpinnerTick(msg spinner.TickMsg) tea.Cmd {
	if !m.spinning || !m.isLoadingVersion() {
		m.stopVersionLoader()
		return nil
	}
	var cmd tea.Cmd
	m.spinner, cmd = m.spinner.Update(msg)
	return cmd
}
