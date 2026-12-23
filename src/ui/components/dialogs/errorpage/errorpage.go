package errorpage

import (
	"errors"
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
)

type Model struct {
	message      string
	title        string
	body         string
	truncated    bool
	copied       bool
	scrollOffset int
	keys         errorKeyMap

	dialogWidth  int
	windowHeight int
}

type htmlResponse interface {
	HTMLResponseBody() (body string, truncated bool)
}

func NewModel(err error, title string, width, height int, conf context.ErrorDialogKeyMapConfig) *Model {
	message := ""
	if err != nil {
		message = err.Error()
	}

	m := &Model{
		message:      message,
		title:        title,
		dialogWidth:  getDialogWidth(width),
		windowHeight: height,
		keys: errorKeyMap{
			Close:    key.NewBinding(key.WithKeys(conf.Close...), key.WithHelp(conf.Close.HelpText(), "close")),
			CopyHTML: key.NewBinding(key.WithKeys(conf.CopyHTML...), key.WithHelp(conf.CopyHTML.HelpText(), "copy HTML")),
		},
	}
	var response htmlResponse
	if errors.As(err, &response) {
		m.body, m.truncated = response.HTMLResponseBody()
	}
	m.keys.CopyHTML.SetEnabled(m.body != "")
	return m
}

func (m *Model) Init() tea.Cmd {
	return nil
}

func (m *Model) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m, m.handleKeyPress(msg)
	case tea.WindowSizeMsg:
		m.dialogWidth = getDialogWidth(msg.Width)
		m.windowHeight = msg.Height
		m.clampScrollOffset()
	}
	return m, nil
}

func (m *Model) View() string {
	t := styles.GetTheme()
	contentWidth := dialogshell.ContentWidth(m.dialogWidth)

	title := strings.TrimSpace(m.title)
	if title == "" {
		title = "Error"
	}
	subtitle := "error"
	if strings.EqualFold(title, "error") {
		subtitle = ""
	}

	var (
		warnBody  string
		warnLines int
	)
	if m.body != "" {
		warnBody = m.renderHTMLWarning(t, contentWidth)
		warnLines = strings.Count(warnBody, "\n") + 1
	}

	msgLines := strings.Split(dialogshell.WrapText(m.message, contentWidth), "\n")
	hints := dialogshell.HintsFromBindings(m.keys.ShortHelp())
	budget := m.messageBudget(warnLines, len(hints) > 0)

	var (
		msgBody     string
		bottomRight string
	)
	switch {
	case budget > 0 && len(msgLines) > budget:
		maxOff := len(msgLines) - budget
		off := min(max(0, m.scrollOffset), maxOff)
		msgBody = strings.Join(msgLines[off:off+budget], "\n")
		bottomRight = fmt.Sprintf("%d-%d/%d", off+1, off+budget, len(msgLines))
		hints = append(hints, dialogshell.Hint{Key: "↑/↓", Desc: "scroll"})
	case budget == 0 || len(msgLines)+2 <= budget:
		msgBody = "\n" + strings.Join(msgLines, "\n") + "\n"
	default:
		msgBody = strings.Join(msgLines, "\n")
	}

	sections := make([]dialogshell.Section, 0, 2)
	if budget > 0 || m.windowHeight <= 0 || warnLines == 0 {
		sections = append(sections, dialogshell.Section{Body: msgBody})
	}
	if warnLines > 0 {
		sections = append(sections, dialogshell.Section{
			Body:   warnBody,
			Pinned: true,
		})
	}

	return dialogshell.Render(dialogshell.Options{
		Title:        title,
		Subtitle:     subtitle,
		BottomRight:  bottomRight,
		Width:        m.dialogWidth,
		WindowHeight: m.windowHeight,
		AccentColor:  t.Error,
		FooterHints:  hints,
	}, sections...)
}

func (m *Model) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("Error")
}

func (m *Model) CleanUp() tea.Cmd {
	m.body = ""
	m.keys.CopyHTML.SetEnabled(false)
	return nil
}

func (m *Model) Dimensions() (int, int) {
	view := m.View()
	return lipgloss.Width(view), lipgloss.Height(view)
}

func (m *Model) KeyMap() help.KeyMap {
	return m.keys
}

func (m *Model) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, m.keys.Close):
		return util.CmdHandler(util.CloseDialogMsg{})
	case key.Matches(msg, m.keys.CopyHTML):
		m.copied = true
		return tea.SetClipboard(m.body)
	default:
		m.handleScrollKey(msg)
	}
	return nil
}

func (m *Model) handleScrollKey(msg tea.KeyPressMsg) {
	maxOff, page := m.scrollBounds()
	m.scrollOffset = dialogshell.ApplyScrollKey(m.scrollOffset, maxOff, page, msg.String())
}

func (m *Model) clampScrollOffset() {
	maxOff, _ := m.scrollBounds()
	m.scrollOffset = min(max(0, m.scrollOffset), maxOff)
}

func (m *Model) scrollBounds() (maxOff, page int) {
	contentWidth := dialogshell.ContentWidth(m.dialogWidth)
	warnLines := 0
	if m.body != "" {
		warnText, copiedText := m.htmlWarningParts(contentWidth)
		warnLines = strings.Count(warnText, "\n") + 1
		if copiedText != "" {
			warnLines += strings.Count(copiedText, "\n") + 1
		}
	}
	budget := m.messageBudget(warnLines, len(m.keys.ShortHelp()) > 0)
	if budget <= 0 {
		return 0, 1
	}
	msgLines := strings.Split(dialogshell.WrapText(m.message, contentWidth), "\n")
	return max(0, len(msgLines)-budget), budget
}

// messageBudget returns how many interior rows are available for the error
// message after reserving space for the pinned HTML warning (when present) and
// footer hints. Returns 0 when height is unbounded (windowHeight <= 0) or when
// the terminal is too short to show any message row alongside the pinned warning.
func (m *Model) messageBudget(warnLines int, hasFooter bool) int {
	if m.windowHeight <= 0 {
		return 0
	}
	maxInnerH := max(1, dialogshell.MaxOverlayHeight(m.windowHeight)-dialogshell.VerticalFrame)
	footerCost := 0
	if hasFooter {
		footerCost = 2
	}
	if warnLines == 0 {
		if hasFooter && maxInnerH <= 2 {
			return max(1, maxInnerH-1)
		}
		return max(1, maxInnerH-footerCost)
	}

	// Reserve pinned HTML warning + its divider + footer so the warning is
	// never pushed out of view by a long error message.
	reserved := warnLines + 1 + footerCost
	if maxInnerH > reserved {
		return maxInnerH - reserved
	}
	// If tight, allow dropping the footer divider before hiding message lines.
	if hasFooter && maxInnerH > warnLines+1+1 {
		return maxInnerH - (warnLines + 2)
	}
	return 0
}

func (m *Model) htmlWarningParts(contentWidth int) (warning, copied string) {
	text := "HTML may contain sensitive data. Review before sharing."
	if m.truncated {
		text += " Response is truncated."
	}
	warning = dialogshell.WrapText(text, contentWidth)
	if m.copied {
		copied = dialogshell.WrapText("HTML sent to clipboard.", contentWidth)
	}
	return warning, copied
}

func (m *Model) renderHTMLWarning(t *styles.Theme, contentWidth int) string {
	warning, copied := m.htmlWarningParts(contentWidth)
	out := styleWrappedLines(warning, dialogshell.Surface().Foreground(t.Warning))
	if copied != "" {
		out += "\n" + styleWrappedLines(copied, dialogshell.Surface().Foreground(t.Success))
	}
	return out
}

func styleWrappedLines(text string, style lipgloss.Style) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = style.Render(line)
	}
	return strings.Join(lines, "\n")
}

type errorKeyMap struct {
	Close    key.Binding
	CopyHTML key.Binding
}

func (k errorKeyMap) ShortHelp() []key.Binding {
	bindings := []key.Binding{k.Close}
	if k.CopyHTML.Enabled() {
		bindings = append(bindings, k.CopyHTML)
	}
	return bindings
}

func (k errorKeyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{k.ShortHelp()}
}

// Dialog size - about 1/3 of screen width, clamped to the shared dialog
// floor/ceiling so it reads as the same size system as the other popups.
func getDialogWidth(width int) int {
	return dialogshell.ClampWidth(width/3, width)
}
