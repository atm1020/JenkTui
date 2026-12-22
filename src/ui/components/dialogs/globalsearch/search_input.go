package globalsearch

import (
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
)

const (
	CharLimitGlobalSearch   = 128
	GlobalSearchDialogWidth = 36
	queryInputPrompt        = "> "
)

type SearchInputModel struct {
	textInput textinput.Model
	keyMap    SearchInputKeyMap
}

func NewSearchInputModel(keymapConf context.GlobalsearchDialogKeyMapConfig) *SearchInputModel {
	return &SearchInputModel{
		textInput: buildTextInputModel(),
		keyMap:    UserSearchInputKeyMap(keymapConf),
	}
}

func (m *SearchInputModel) Init() tea.Cmd {
	return textinput.Blink
}

func (m *SearchInputModel) Update(msg tea.Msg) (*SearchInputModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m, m.handleKeyPressMsg(msg)
	}
	var cmd tea.Cmd
	m.textInput, cmd = m.textInput.Update(msg)
	return m, cmd
}

func (m *SearchInputModel) View() string {
	applyDialogInputStyles(&m.textInput, queryInputPrompt)
	return m.textInput.View()
}

func (m *SearchInputModel) SetWidth(width int) {
	m.textInput.SetWidth(max(4, width))
}

func (m *SearchInputModel) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	log.Debug("SearchInputModel received", "msg", msg)
	if key.Matches(msg, m.keyMap.ClearInput) {
		m.textInput.SetValue("")
		m.textInput.Focus()
	}

	var cmd tea.Cmd
	m.textInput, cmd = m.textInput.Update(msg)
	return cmd
}

func buildTextInputModel() textinput.Model {
	ti := textinput.New()
	ti.Placeholder = "Global Search..."
	ti.CharLimit = CharLimitGlobalSearch
	ti.SetWidth(GlobalSearchDialogWidth)
	ti.Prompt = queryInputPrompt
	ti.Focus()
	applyDialogInputStyles(&ti, queryInputPrompt)
	return ti
}

// applyDialogInputStyles keeps the textinput on the transparent OSC 11 canvas
// (no per-cell background fill) while dimming the prompt and query text when
// focus moves to the results list.
func applyDialogInputStyles(ti *textinput.Model, prompt string) {
	t := styles.GetTheme()
	base := t.S().Base
	s := ti.Styles()
	s.Focused = textinput.StyleState{
		Text:        base.Foreground(t.FgBase),
		Placeholder: base.Foreground(t.SubtleText),
		Suggestion:  base.Foreground(t.SubtleText),
		Prompt:      base.Foreground(t.StageFocusedBorder).Bold(true),
	}
	s.Blurred = textinput.StyleState{
		Text:        base.Foreground(t.SubtleText),
		Placeholder: base.Foreground(t.SubtleText),
		Suggestion:  base.Foreground(t.SubtleText),
		Prompt:      base.Foreground(t.SubtleText),
	}
	s.Cursor.Color = t.Primary
	ti.SetStyles(s)
	ti.Prompt = prompt
}
