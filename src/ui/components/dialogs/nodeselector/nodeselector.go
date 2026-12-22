package nodeselector

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	preferredMinOuterWidth = 56
	maxCopiedNodeNotiWidth = 48
)

// Dialog lets the user choose which build executor name to copy.
type Dialog struct {
	nodes        []NodeItem
	cursor       int
	scrollOffset int
	wWidth       int
	wHeight      int
	keyMap       NodeSelectorKeyMap
	layout       rowMetrics
	itemLimit    int
	compactRows  bool
}

func New(ctx *context.ProgramContext, nodes []NodeItem, width, height int) *Dialog {
	copied := make([]NodeItem, len(nodes))
	for i := range nodes {
		copied[i] = NewNodeItem(nodes[i].Name, nodes[i].Stages)
	}

	keyMap := UserKeyMap(ctx.Config.KeyMapConfig.Dialog.NodeSelector)
	dialog := &Dialog{
		nodes:  copied,
		keyMap: keyMap,
	}
	dialog.resize(width, height)
	return dialog
}

func (m *Dialog) Init() tea.Cmd {
	return nil
}

func (m *Dialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m, m.handleKeyPress(msg)
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
	}
	return m, nil
}

func (m *Dialog) View() string {
	rowsView, bottomRight := m.rows()
	return dialogshell.Render(dialogshell.Options{
		Title:        "Select node to copy",
		Subtitle:     nodeCountLabel(len(m.nodes)),
		BottomRight:  bottomRight,
		Width:        m.layout.outerW,
		WindowHeight: m.wHeight,
		FooterHints:  dialogshell.HintsFromBindings(m.keyMap.ShortHelp()),
	}, dialogshell.Section{
		Body:      rowsView,
		FullWidth: true,
		Pinned:    true,
	})
}

func (m *Dialog) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("Node Selector")
}

func (m *Dialog) CleanUp() tea.Cmd {
	return nil
}

func (m *Dialog) Dimensions() (int, int) {
	return lipgloss.Size(m.View())
}

func (m *Dialog) KeyMap() help.KeyMap {
	return m.keyMap
}

func (m *Dialog) resize(width, height int) {
	m.wWidth, m.wHeight = width, height

	outerW := dialogshell.ClampWidth(m.naturalOuterWidth(), width)
	innerW := dialogshell.InnerWidth(outerW)
	padX := dialogshell.EffectivePadX(innerW)
	m.layout = rowMetrics{
		outerW:   outerW,
		innerW:   innerW,
		padX:     padX,
		contentW: max(1, innerW-padX*2),
	}

	if height <= 0 {
		m.compactRows = false
		m.itemLimit = max(1, len(m.nodes))
	} else {
		bodyBudget := dialogshell.BodyHeightBudget(height, 0, true)
		if bodyBudget < 2 {
			m.compactRows = true
			m.itemLimit = 1
		} else {
			m.compactRows = false
			m.itemLimit = max(1, bodyBudget/2)
		}
	}
	m.clampScroll()
}

func (m *Dialog) naturalOuterWidth() int {
	maxContentW := 0
	for _, node := range m.nodes {
		nameW := pointerWidth + ansi.StringWidth(node.safeDisplayName())
		stagesW := len(stageIndent) + ansi.StringWidth(node.stagesLineText())
		maxContentW = max(maxContentW, nameW, stagesW)
	}
	return max(preferredMinOuterWidth, maxContentW+dialogshell.HorizontalFrame)
}

func (m *Dialog) clampScroll() {
	if len(m.nodes) == 0 {
		m.cursor = 0
		m.scrollOffset = 0
		return
	}
	m.cursor = min(max(0, m.cursor), len(m.nodes)-1)
	if m.itemLimit <= 0 {
		m.itemLimit = 1
	}
	if m.cursor < m.scrollOffset {
		m.scrollOffset = m.cursor
	}
	if m.cursor >= m.scrollOffset+m.itemLimit {
		m.scrollOffset = m.cursor - m.itemLimit + 1
	}
	maxOffset := max(0, len(m.nodes)-m.itemLimit)
	m.scrollOffset = min(max(0, m.scrollOffset), maxOffset)
}

func (m *Dialog) rows() (string, string) {
	t := styles.GetTheme()
	if len(m.nodes) == 0 {
		pad := strings.Repeat(" ", m.layout.padX)
		empty := ansi.Truncate("No nodes available", m.layout.contentW, "…")
		return pad + t.S().Base.Foreground(t.SubtleText).Render(empty), ""
	}

	start := m.scrollOffset
	end := min(len(m.nodes), start+m.itemLimit)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		rows = append(rows, renderNodeRow(m.nodes[i], i == m.cursor, m.compactRows, m.layout, t))
	}

	var bottomRight string
	if len(m.nodes) > m.itemLimit {
		bottomRight = fmt.Sprintf("%d-%d/%d", start+1, end, len(m.nodes))
	}
	return strings.Join(rows, "\n"), bottomRight
}

func (m *Dialog) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.Close) {
		return util.CmdHandler(util.CloseDialogMsg{})
	}
	if key.Matches(msg, m.keyMap.Up) && m.cursor > 0 {
		m.cursor--
		m.clampScroll()
		return nil
	}
	if key.Matches(msg, m.keyMap.Down) && m.cursor < len(m.nodes)-1 {
		m.cursor++
		m.clampScroll()
		return nil
	}
	if !key.Matches(msg, m.keyMap.Select) || len(m.nodes) == 0 {
		return nil
	}

	selected := m.nodes[m.cursor]
	return tea.Batch(
		tea.SetClipboard(selected.Name),
		util.CmdHandler(CopyNotification(selected.Name)),
		util.CmdHandler(util.CloseDialogMsg{}),
	)
}

// CopyNotification builds the success footer notification shown after copying a
// stage/build executor name to the clipboard.
func CopyNotification(name string) util.FooterNotiMsg {
	if name == "" {
		return util.FooterNotiMsg{
			Message: "Copied node: built-in (empty)",
			Type:    util.NotiSuccess,
		}
	}
	safe := util.SanitizeDisplayText(name)
	if safe == "" {
		return util.FooterNotiMsg{
			Message: "Copied node",
			Type:    util.NotiSuccess,
		}
	}
	return util.FooterNotiMsg{
		Message: fmt.Sprintf("Copied node: %s", truncateMiddle(safe, maxCopiedNodeNotiWidth)),
		Type:    util.NotiSuccess,
	}
}

func nodeCountLabel(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 node"
	default:
		return fmt.Sprintf("%d nodes", n)
	}
}
