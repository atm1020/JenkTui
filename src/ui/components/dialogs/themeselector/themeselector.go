package themeselector

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const preferredMinOuterWidth = 64

type ThemeSelectorDialog struct {
	wWidth, wHeight  int
	themes           []ThemeItem
	targets          []string
	matches          []int
	cursor           int
	scrollOffset     int
	keyMap           ThemeSelectorKeyMap
	currentTheme     styles.ThemeType
	filterInput      textinput.Model
	filtering        bool
	layout           rowMetrics
	rowLimit         int
	showInput        bool
	showInputDivider bool
}

func NewThemeSelectorDialog(ctx *context.ProgramContext, width, height int, currentTheme styles.ThemeType) *ThemeSelectorDialog {
	keymapConf := ctx.Config.KeyMapConfig.Dialog.ThemeSelector
	keymap := UserKeyMap(keymapConf)

	input := textinput.New()
	input.Prompt = "/ "
	input.Placeholder = "Filter themes"
	input.CharLimit = 128

	themes, targets, currentIndex := buildThemeItems(currentTheme)
	matches := make([]int, len(themes))
	for i := range themes {
		matches[i] = i
	}

	m := &ThemeSelectorDialog{
		themes:       themes,
		targets:      targets,
		matches:      matches,
		cursor:       currentIndex,
		keyMap:       keymap,
		currentTheme: currentTheme,
		filterInput:  input,
	}
	m.resize(width, height)
	return m
}

func buildThemeItems(currentTheme styles.ThemeType) ([]ThemeItem, []string, int) {
	available := styles.AvailableThemeTypes()
	items := make([]ThemeItem, len(available))
	targets := make([]string, len(available))
	currentIndex := 0
	for i, themeType := range available {
		isCurrent := themeType == currentTheme
		items[i] = NewThemeItem(themeType, isCurrent)
		targets[i] = items[i].name
		if isCurrent {
			currentIndex = i
		}
	}
	return items, targets, currentIndex
}

func (m *ThemeSelectorDialog) Init() tea.Cmd {
	return nil
}

func (m *ThemeSelectorDialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m, m.handleKeyPress(msg)
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
		return m, nil
	}
	if m.inputActive() {
		return m, m.updateFilterInput(msg)
	}
	return m, nil
}

func (m *ThemeSelectorDialog) View() string {
	rowsView, bottomRight := m.rows()
	sections := make([]dialogshell.Section, 0, 2)
	if m.showInput {
		sections = append(sections, dialogshell.Section{
			Body:   m.renderInput(),
			Pinned: true,
		})
	}
	sections = append(sections, dialogshell.Section{
		Body:        rowsView,
		FullWidth:   true,
		Pinned:      true,
		OmitDivider: !m.showInputDivider,
	})

	return dialogshell.Render(dialogshell.Options{
		Title:        "Select Theme",
		Subtitle:     m.subtitleLabel(),
		BottomRight:  bottomRight,
		Width:        m.layout.outerW,
		WindowHeight: m.wHeight,
		FooterHints:  m.footerHints(),
	}, sections...)
}

// UpdateFooter updates the footer (required by JenkTuiDialogModel interface).
func (m *ThemeSelectorDialog) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("Theme Selector")
}

func (m *ThemeSelectorDialog) CleanUp() tea.Cmd {
	m.filterInput.Blur()
	return nil
}

// Dimensions returns the rendered dialog dimensions.
func (m *ThemeSelectorDialog) Dimensions() (int, int) {
	return lipgloss.Size(m.View())
}

func (m *ThemeSelectorDialog) KeyMap() help.KeyMap {
	return m.keyMap
}

func (m *ThemeSelectorDialog) hasFilterQuery() bool {
	return strings.TrimSpace(m.filterInput.Value()) != ""
}

func (m *ThemeSelectorDialog) filterVisible() bool {
	return m.filtering || m.hasFilterQuery()
}

func (m *ThemeSelectorDialog) inputActive() bool {
	return m.filtering && m.showInput
}

func (m *ThemeSelectorDialog) resize(width, height int) {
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
	m.filterInput.SetWidth(max(1, m.layout.contentW-lipgloss.Width(m.filterInput.Prompt)-1))

	if !m.filterVisible() {
		m.showInput = false
		m.showInputDivider = false
		if height <= 0 {
			m.rowLimit = max(1, len(m.themes))
		} else {
			m.rowLimit = dialogshell.BodyHeightBudget(height, 0, true)
		}
		m.clampScroll()
		return
	}

	if height <= 0 {
		m.showInput = true
		m.showInputDivider = true
		m.rowLimit = max(1, len(m.themes))
		m.clampScroll()
		return
	}

	maxInnerH := max(1, dialogshell.MaxOverlayHeight(height)-dialogshell.VerticalFrame)
	switch {
	case maxInnerH >= 5:
		m.showInput = true
		m.showInputDivider = true
		m.rowLimit = dialogshell.BodyHeightBudget(height, 2, true)
	case maxInnerH >= 2:
		m.showInput = true
		m.showInputDivider = false
		m.rowLimit = 1
	default:
		m.showInput = false
		m.showInputDivider = false
		m.rowLimit = 1
	}
	m.clampScroll()
}

func (m *ThemeSelectorDialog) naturalOuterWidth() int {
	maxNameW := 0
	for _, item := range m.themes {
		if w := ansi.StringWidth(item.name); w > maxNameW {
			maxNameW = w
		}
	}
	contentW := pointerWidth + markerWidth + maxNameW + currentTagGap + ansi.StringWidth(currentLabel)
	return max(preferredMinOuterWidth, contentW+dialogshell.HorizontalFrame)
}

func (m *ThemeSelectorDialog) clampScroll() {
	if len(m.matches) == 0 {
		m.cursor = 0
		m.scrollOffset = 0
		return
	}
	m.cursor = min(max(0, m.cursor), len(m.matches)-1)
	if m.rowLimit <= 0 {
		m.rowLimit = 1
	}
	if m.cursor < m.scrollOffset {
		m.scrollOffset = m.cursor
	}
	if m.cursor >= m.scrollOffset+m.rowLimit {
		m.scrollOffset = m.cursor - m.rowLimit + 1
	}
	maxOffset := max(0, len(m.matches)-m.rowLimit)
	m.scrollOffset = min(max(0, m.scrollOffset), maxOffset)
}

func (m *ThemeSelectorDialog) subtitleLabel() string {
	total := len(m.themes)
	if total == 0 {
		return ""
	}
	if m.hasFilterQuery() {
		return fmt.Sprintf("%d/%d themes", len(m.matches), total)
	}
	if total == 1 {
		return "1 theme"
	}
	return fmt.Sprintf("%d themes", total)
}

func (m *ThemeSelectorDialog) footerHints() []dialogshell.Hint {
	if m.inputActive() {
		return dialogshell.HintsFromBindings([]key.Binding{
			filterApplyBinding,
			filterClearBinding,
			m.keyMap.Close,
		})
	}
	filterHintBinding := m.keyMap.Filter
	if m.hasFilterQuery() {
		filterHintBinding = filterClearBinding
	}
	short := m.keyMap.ShortHelp()
	if len(short) >= 1 {
		out := make([]key.Binding, 0, len(short)+1)
		out = append(out, short[0], filterHintBinding)
		out = append(out, short[1:]...)
		return dialogshell.HintsFromBindings(out)
	}
	return dialogshell.HintsFromBindings(append(short, filterHintBinding))
}

func (m *ThemeSelectorDialog) renderInput() string {
	t := styles.GetTheme()
	base := t.S().Base
	in := m.filterInput
	st := in.Styles()
	st.Focused.Prompt = base.Foreground(t.Primary)
	st.Focused.Text = base.Foreground(t.FgBase)
	st.Focused.Placeholder = base.Foreground(t.SubtleText)
	st.Blurred.Prompt = base.Foreground(t.SubtleText)
	st.Blurred.Text = base.Foreground(t.FgBase)
	st.Blurred.Placeholder = base.Foreground(t.SubtleText)
	in.SetStyles(st)
	return ansi.Truncate(in.View(), m.layout.contentW, "…")
}

func (m *ThemeSelectorDialog) rows() (string, string) {
	t := styles.GetTheme()
	if len(m.matches) == 0 {
		pad := strings.Repeat(" ", m.layout.padX)
		emptyMsg := "No themes available"
		if m.hasFilterQuery() {
			emptyMsg = "No matching themes"
		}
		return pad + t.S().Base.Foreground(t.SubtleText).Render(ansi.Truncate(emptyMsg, m.layout.contentW, "…")), ""
	}

	start := m.scrollOffset
	end := min(len(m.matches), start+m.rowLimit)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		item := m.themes[m.matches[i]]
		rows = append(rows, renderThemeRow(item, i == m.cursor, m.layout, t))
	}

	var bottomRight string
	if len(m.matches) > m.rowLimit {
		bottomRight = fmt.Sprintf("%d-%d/%d", start+1, end, len(m.matches))
	}
	return strings.Join(rows, "\n"), bottomRight
}

func (m *ThemeSelectorDialog) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.Close) {
		m.filterInput.Blur()
		styles.SwitchTheme(m.currentTheme)
		return util.CmdHandler(util.CloseDialogMsg{})
	}
	if m.inputActive() {
		return m.handleFilteringKeyPress(msg)
	}
	return m.handleBrowseKeyPress(msg)
}

func (m *ThemeSelectorDialog) handleFilteringKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, filterClearBinding):
		return m.clearFilter()
	case key.Matches(msg, filterApplyBinding):
		if !m.hasFilterQuery() {
			return m.clearFilter()
		}
		m.filtering = false
		m.filterInput.Blur()
		return nil
	case msg.Code == tea.KeyUp:
		return m.moveCursor(-1)
	case msg.Code == tea.KeyDown:
		return m.moveCursor(1)
	}
	return m.updateFilterInput(msg)
}

func (m *ThemeSelectorDialog) handleBrowseKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, filterClearBinding) && m.hasFilterQuery() {
		return m.clearFilter()
	}
	if key.Matches(msg, m.keyMap.Filter) {
		m.filtering = true
		m.resize(m.wWidth, m.wHeight)
		if !m.showInput {
			m.filtering = false
			m.filterInput.Blur()
			return nil
		}
		return m.filterInput.Focus()
	}
	if key.Matches(msg, m.keyMap.Up) {
		return m.moveCursor(-1)
	}
	if key.Matches(msg, m.keyMap.Down) {
		return m.moveCursor(1)
	}
	if key.Matches(msg, m.keyMap.Select) {
		selected, ok := m.selectedItem()
		if !ok {
			return nil
		}
		return util.CmdHandler(util.ThemeChangedMsg{ThemeType: selected.themeType})
	}
	return nil
}

func (m *ThemeSelectorDialog) moveCursor(delta int) tea.Cmd {
	if len(m.matches) == 0 {
		return nil
	}
	next := min(max(0, m.cursor+delta), len(m.matches)-1)
	if next == m.cursor {
		return nil
	}
	m.cursor = next
	m.clampScroll()
	return m.previewSelected()
}

func (m *ThemeSelectorDialog) updateFilterInput(msg tea.Msg) tea.Cmd {
	previous := m.filterInput.Value()
	var cmd tea.Cmd
	m.filterInput, cmd = m.filterInput.Update(msg)
	if previous == m.filterInput.Value() {
		return cmd
	}
	m.applyFilter()
	previewCmd := m.previewSelected()
	if previewCmd == nil {
		return cmd
	}
	return tea.Batch(cmd, previewCmd)
}

func (m *ThemeSelectorDialog) applyFilter() {
	m.matches = m.matches[:0]
	m.cursor = 0
	if query := strings.TrimSpace(m.filterInput.Value()); query != "" {
		for _, rank := range list.DefaultFilter(query, m.targets) {
			m.matches = append(m.matches, rank.Index)
		}
	} else {
		for i := range m.themes {
			m.matches = append(m.matches, i)
		}
	}
	m.clampScroll()
}

func (m *ThemeSelectorDialog) clearFilter() tea.Cmd {
	selected, hasSelected := m.selectedItem()
	m.filtering = false
	m.filterInput.SetValue("")
	m.filterInput.Blur()
	m.applyFilter()

	target := m.currentTheme
	if hasSelected {
		target = selected.themeType
	}
	for i, idx := range m.matches {
		if m.themes[idx].themeType == target {
			m.cursor = i
			break
		}
	}
	m.resize(m.wWidth, m.wHeight)
	return m.previewSelected()
}

func (m *ThemeSelectorDialog) selectedItem() (ThemeItem, bool) {
	if len(m.matches) == 0 || m.cursor < 0 || m.cursor >= len(m.matches) {
		return ThemeItem{}, false
	}
	return m.themes[m.matches[m.cursor]], true
}

func (m *ThemeSelectorDialog) previewSelected() tea.Cmd {
	selected, ok := m.selectedItem()
	if !ok {
		return nil
	}
	styles.SwitchTheme(selected.themeType)
	return util.CmdHandler(util.ThemePreviewMsg{})
}
