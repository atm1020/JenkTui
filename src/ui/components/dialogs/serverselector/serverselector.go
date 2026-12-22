package serverselector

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
	preferredMinOuterWidth = 64
	pointerWidth           = 2
	columnGap              = 2
	minNameColumnWidth     = 8
	minURLColumnWidth      = 10
	currentLabel           = "current"
)

// SelectedMsg requests that the application connect to Server.
type SelectedMsg struct{ Server context.ServerConfig }

// SetupMsg carries only identity, never the stored credential.
type SetupMsg struct{ ID string }

// DeleteMsg requests confirmation to delete the selected server. It carries
// only identity, display name, and cursor position, never the stored credential.
type DeleteMsg struct {
	ID     string
	Name   string
	Cursor int
}

type Dialog struct {
	servers        []context.ServerConfig
	activeServerID string
	cursor         int
	scrollOffset   int
	wWidth         int
	wHeight        int
	keys           KeyMap
	layout         dialogshell.RowLayout
	rowLimit       int
}

func New(servers []context.ServerConfig, width, height int, conf context.ServerSelectorDialogKeyMapConfig) *Dialog {
	d := &Dialog{
		servers: servers,
		keys:    UserKeyMap(conf),
	}
	d.resize(width, height)
	return d
}

// SetActiveServerID marks the currently connected server with a subtle
// "current" badge when the selector is reopened to switch servers. The initial
// cursor remains on the first row.
func (d *Dialog) SetActiveServerID(id string) {
	d.activeServerID = id
	d.resize(d.wWidth, d.wHeight)
}

// SetCursor moves the selection cursor and clamps both cursor and scroll offset
// to the current server list bounds.
func (d *Dialog) SetCursor(cursor int) {
	d.cursor = cursor
	d.clampScroll()
}

func (d *Dialog) Init() tea.Cmd { return nil }

func (d *Dialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return d, d.handleKeyPress(msg)
	case tea.WindowSizeMsg:
		d.resize(msg.Width, msg.Height)
	}
	return d, nil
}

func (d *Dialog) View() string {
	rowsView, bottomRight := d.rows()
	return dialogshell.Render(dialogshell.Options{
		Title:        "Select Jenkins server",
		Subtitle:     serverCountLabel(len(d.servers)),
		BottomRight:  bottomRight,
		Width:        d.layout.OuterW,
		WindowHeight: d.wHeight,
		FooterHints:  dialogshell.HintsFromBindings(d.keys.ShortHelp()),
	}, dialogshell.Section{
		Body:      rowsView,
		FullWidth: true,
		Pinned:    true,
	})
}

func (d *Dialog) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("Server Selector")
}

func (d *Dialog) CleanUp() tea.Cmd {
	return nil
}

func (d *Dialog) Dimensions() (int, int) {
	return lipgloss.Size(d.View())
}

func (d *Dialog) KeyMap() help.KeyMap { return d.keys }

func (d *Dialog) resize(width, height int) {
	d.wWidth, d.wHeight = width, height
	d.layout = dialogshell.NewRowLayout(dialogshell.ClampWidth(d.naturalOuterWidth(), width))

	if height <= 0 {
		d.rowLimit = max(1, len(d.servers))
	} else {
		d.rowLimit = dialogshell.BodyHeightBudget(height, 0, true)
	}
	d.clampScroll()
}

func (d *Dialog) naturalOuterWidth() int {
	maxNameW, maxURLW, hasActive := d.measureServers()
	contentW := pointerWidth + maxNameW
	if maxURLW > 0 {
		contentW += columnGap + maxURLW
	}
	if hasActive {
		contentW += columnGap + ansi.StringWidth(currentLabel)
	}
	return max(preferredMinOuterWidth, contentW+dialogshell.HorizontalFrame)
}

func (d *Dialog) measureServers() (maxNameW, maxURLW int, hasActive bool) {
	for _, s := range d.servers {
		if w := ansi.StringWidth(s.Name); w > maxNameW {
			maxNameW = w
		}
		if w := ansi.StringWidth(s.JenkinsURL); w > maxURLW {
			maxURLW = w
		}
		if d.activeServerID != "" && s.ID == d.activeServerID {
			hasActive = true
		}
	}
	return maxNameW, maxURLW, hasActive
}

func (d *Dialog) clampScroll() {
	d.cursor, d.scrollOffset = dialogshell.ClampScroll(d.cursor, d.scrollOffset, len(d.servers), d.rowLimit)
}

func (d *Dialog) rows() (string, string) {
	t := styles.GetTheme()
	if len(d.servers) == 0 {
		pad := strings.Repeat(" ", d.layout.PadX)
		empty := ansi.Truncate("No Jenkins servers configured", d.layout.ContentW, "…")
		return pad + t.S().Base.Foreground(t.SubtleText).Render(empty), ""
	}

	nameColW, showURL := d.columnLayout()
	start := d.scrollOffset
	end := min(len(d.servers), start+d.rowLimit)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		s := d.servers[i]
		isCurrent := d.activeServerID != "" && s.ID == d.activeServerID
		rows = append(rows, renderServerRow(s, i == d.cursor, isCurrent, nameColW, showURL, d.layout, t))
	}

	var bottomRight string
	if len(d.servers) > d.rowLimit {
		bottomRight = fmt.Sprintf("%d-%d/%d", start+1, end, len(d.servers))
	}
	return strings.Join(rows, "\n"), bottomRight
}

func (d *Dialog) columnLayout() (nameColW int, showURL bool) {
	availW := max(1, d.layout.ContentW-pointerWidth)
	maxNameW, maxURLW, _ := d.measureServers()
	if maxURLW == 0 || availW < minNameColumnWidth+columnGap+minURLColumnWidth {
		return availW, false
	}
	maxNameW = max(1, maxNameW)
	if maxNameW+columnGap+maxURLW <= availW {
		return maxNameW, true
	}
	nameCap := max(minNameColumnWidth, availW*2/5)
	return min(maxNameW, nameCap), true
}

func renderServerRow(
	server context.ServerConfig,
	selected, isCurrent bool,
	nameColW int,
	showURL bool,
	m dialogshell.RowLayout,
	t *styles.Theme,
) string {
	rowBase := t.S().Base
	nameStyle := rowBase.Foreground(t.FgBase)
	pointer := rowBase.Render("  ")
	if selected {
		rowBase = rowBase.Background(t.SelectedBackground)
		nameStyle = rowBase.Foreground(t.FgBase).Bold(true)
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
	}
	urlStyle := rowBase.Foreground(t.SubtleText)
	currentStyle := rowBase.Foreground(t.Success)

	if m.ContentW <= pointerWidth {
		truncName := ansi.Truncate(server.Name, m.ContentW, "…")
		trail := max(0, m.ContentW-ansi.StringWidth(truncName))
		return m.PadRow(nameStyle.Render(truncName)+rowBase.Render(strings.Repeat(" ", trail)), rowBase)
	}

	availW := m.ContentW - pointerWidth
	truncName := ansi.Truncate(server.Name, nameColW, "…")
	nameW := ansi.StringWidth(truncName)
	if !showURL {
		trail := max(0, availW-nameW)
		return m.PadRow(pointer+nameStyle.Render(truncName)+rowBase.Render(strings.Repeat(" ", trail)), rowBase)
	}

	namePad := max(0, nameColW-nameW)
	urlSpace := max(0, availW-nameColW-columnGap)

	tagW := ansi.StringWidth(currentLabel)
	showTag := isCurrent && urlSpace >= minURLColumnWidth+columnGap+tagW
	urlBudget := urlSpace
	if showTag {
		urlBudget = urlSpace - columnGap - tagW
	}

	truncURL := ansi.Truncate(server.JenkinsURL, urlBudget, "…")
	urlW := ansi.StringWidth(truncURL)
	prefix := pointer +
		nameStyle.Render(truncName) +
		rowBase.Render(strings.Repeat(" ", namePad+columnGap)) +
		urlStyle.Render(truncURL)

	if showTag {
		gapAfterURL := max(columnGap, urlSpace-urlW-tagW)
		return m.PadRow(prefix+rowBase.Render(strings.Repeat(" ", gapAfterURL))+currentStyle.Render(currentLabel), rowBase)
	}
	trail := max(0, urlSpace-urlW)
	return m.PadRow(prefix+rowBase.Render(strings.Repeat(" ", trail)), rowBase)
}

func serverCountLabel(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 server"
	default:
		return fmt.Sprintf("%d servers", n)
	}
}

func (d *Dialog) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, d.keys.Add) {
		return util.CmdHandler(SetupMsg{})
	}
	if key.Matches(msg, d.keys.Edit) && len(d.servers) > 0 {
		return util.CmdHandler(SetupMsg{ID: d.servers[d.cursor].ID})
	}
	if key.Matches(msg, d.keys.Delete) && len(d.servers) > 0 {
		server := d.servers[d.cursor]
		return util.CmdHandler(DeleteMsg{ID: server.ID, Name: server.Name, Cursor: d.cursor})
	}
	if key.Matches(msg, d.keys.Up) && d.cursor > 0 {
		d.cursor--
		d.clampScroll()
	}
	if key.Matches(msg, d.keys.Down) && d.cursor < len(d.servers)-1 {
		d.cursor++
		d.clampScroll()
	}
	if key.Matches(msg, d.keys.Select) && len(d.servers) > 0 {
		server := d.servers[d.cursor]
		return func() tea.Msg { return SelectedMsg{Server: server} }
	}
	if key.Matches(msg, d.keys.Close) {
		return util.CmdHandler(util.CloseDialogMsg{})
	}
	return nil
}
