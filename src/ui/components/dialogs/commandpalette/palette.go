package commandpalette

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
)

const (
	preferredOuterWidth = 60
	shortcutGap         = 2
)

type Action int

const (
	SearchJenkins Action = iota + 1
	Favorites
	MyRuns
	SwitchServer
	ChangeTheme
	Help
	NotificationStyle
	NotificationsOff
	NotificationsSilent
	NotificationsBell
	CopyNode
)

type Entry struct {
	Action                   Action
	Title, Aliases, Shortcut string
}

type SelectedMsg struct {
	Dialog *Dialog
	Action Action
}

type Dialog struct {
	title            string
	input            textinput.Model
	keys             keyMap
	entries          []Entry
	targets          []string
	matches          []int
	cursor           int
	windowHeight     int
	layout           dialogshell.RowLayout
	rowLimit         int
	showInput        bool
	showInputDivider bool
}

func New(entries []Entry, width, height int, conf context.CommandPaletteDialogKeyMapConfig) *Dialog {
	input := textinput.New()
	input.Placeholder = "Type to filter commands"
	input.CharLimit = 128
	d := &Dialog{title: "Command Palette", input: input, keys: newKeyMap(conf), entries: entries}
	for _, entry := range entries {
		d.targets = append(d.targets, entry.Title+" "+entry.Aliases)
	}
	d.resize(width, height)
	d.filter()
	return d
}

func (d *Dialog) Init() tea.Cmd { return d.input.Focus() }

func (d *Dialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		d.resize(size.Width, size.Height)
		return d, nil
	}
	if press, ok := msg.(tea.KeyPressMsg); ok {
		return d, d.handleKey(press)
	}
	return d, d.updateInput(msg)
}

func (d *Dialog) View() string {
	rowsView, bottomRight := d.rows()
	sections := make([]dialogshell.Section, 0, 2)
	if d.showInput {
		sections = append(sections, dialogshell.Section{
			Body:   d.renderInput(),
			Pinned: true,
		})
	}
	sections = append(sections, dialogshell.Section{
		Body:        rowsView,
		FullWidth:   true,
		Pinned:      true,
		OmitDivider: !d.showInputDivider,
	})

	return dialogshell.Render(dialogshell.Options{
		Title:        d.title,
		BottomRight:  bottomRight,
		Width:        d.layout.OuterW,
		WindowHeight: d.windowHeight,
		FooterHints:  dialogshell.HintsFromBindings(d.keys.ShortHelp()),
	}, sections...)
}

func (d *Dialog) UpdateFooter() tea.Cmd { return nil }

func (d *Dialog) CleanUp() tea.Cmd {
	d.input.Blur()
	return nil
}

func (d *Dialog) Dimensions() (int, int) { return lipgloss.Size(d.View()) }

func (d *Dialog) KeyMap() help.KeyMap { return d.keys }

func (d *Dialog) resize(width, height int) {
	d.windowHeight = height
	d.layout = dialogshell.NewRowLayout(dialogshell.ClampWidth(preferredOuterWidth, width))
	d.input.SetWidth(max(1, d.layout.ContentW-lipgloss.Width(d.input.Prompt)-1))
	d.showInput, d.showInputDivider, d.rowLimit = dialogshell.InputListBudget(height, len(d.entries))
}

func (d *Dialog) filter() {
	d.matches = d.matches[:0]
	d.cursor = 0
	if query := strings.TrimSpace(d.input.Value()); query != "" {
		for _, rank := range list.DefaultFilter(query, d.targets) {
			d.matches = append(d.matches, rank.Index)
		}
		return
	}
	for i := range d.entries {
		d.matches = append(d.matches, i)
	}
}

func (d *Dialog) renderInput() string {
	t := styles.GetTheme()
	base := t.S().Base
	in := d.input
	st := in.Styles()
	st.Focused.Prompt = base.Foreground(t.Primary)
	st.Focused.Text = base.Foreground(t.FgBase)
	st.Focused.Placeholder = base.Foreground(t.SubtleText)
	st.Blurred.Prompt = base.Foreground(t.SubtleText)
	st.Blurred.Text = base.Foreground(t.FgBase)
	st.Blurred.Placeholder = base.Foreground(t.SubtleText)
	in.SetStyles(st)
	return ansi.Truncate(in.View(), d.layout.ContentW, "…")
}

func (d *Dialog) rows() (string, string) {
	t := styles.GetTheme()
	if len(d.matches) == 0 {
		pad := strings.Repeat(" ", d.layout.PadX)
		return pad + t.S().Base.Foreground(t.SubtleText).Render(ansi.Truncate("No matching commands", d.layout.ContentW, "…")), ""
	}
	start := max(0, d.cursor-d.rowLimit+1)
	end := min(len(d.matches), start+d.rowLimit)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		entry := d.entries[d.matches[i]]
		rows = append(rows, renderEntryRow(entry, i == d.cursor, d.layout, t))
	}
	var bottomRight string
	if len(d.matches) > d.rowLimit {
		bottomRight = fmt.Sprintf("%d-%d/%d", start+1, end, len(d.matches))
	}
	return strings.Join(rows, "\n"), bottomRight
}

func renderEntryRow(entry Entry, selected bool, m dialogshell.RowLayout, t *styles.Theme) string {
	rowBase := t.S().Base
	titleStyle := rowBase.Foreground(t.FgBase)
	if selected {
		rowBase = rowBase.Background(t.SelectedBackground)
		titleStyle = rowBase.Foreground(t.FgBase).Bold(true)
	}
	shortcutStyle := rowBase.Foreground(t.SubtleText)

	titleW := ansi.StringWidth(entry.Title)
	shortcutW := ansi.StringWidth(entry.Shortcut)

	var body string
	if entry.Shortcut != "" && titleW+shortcutGap+shortcutW <= m.ContentW {
		gap := m.ContentW - titleW - shortcutW
		body = titleStyle.Render(entry.Title) +
			rowBase.Render(strings.Repeat(" ", gap)) +
			shortcutStyle.Render(entry.Shortcut)
	} else {
		truncated := ansi.Truncate(entry.Title, m.ContentW, "…")
		trail := max(0, m.ContentW-ansi.StringWidth(truncated))
		body = titleStyle.Render(truncated) + rowBase.Render(strings.Repeat(" ", trail))
	}

	return m.PadRow(body, rowBase)
}

func (d *Dialog) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, d.keys.close):
		return util.CmdHandler(util.CloseDialogMsg{Dialog: d})
	case key.Matches(msg, d.keys.up):
		d.cursor = max(0, d.cursor-1)
	case key.Matches(msg, d.keys.down):
		d.cursor = min(d.cursor+1, max(0, len(d.matches)-1))
	case key.Matches(msg, d.keys.selectItem):
		if len(d.matches) > 0 {
			return util.CmdHandler(SelectedMsg{Dialog: d, Action: d.entries[d.matches[d.cursor]].Action})
		}
	default:
		return d.updateInput(msg)
	}
	return nil
}

func (d *Dialog) updateInput(msg tea.Msg) tea.Cmd {
	previous := d.input.Value()
	var cmd tea.Cmd
	d.input, cmd = d.input.Update(msg)
	if previous != d.input.Value() {
		d.filter()
	}
	return cmd
}
