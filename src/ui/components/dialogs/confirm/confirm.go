package confirm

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
)

// ConfirmDialog represents a confirmation dialog for yes/no questions.
type ConfirmDialog struct {
	width        int
	height       int
	scrollOffset int

	question   string  // The question to ask the user
	selectedNo bool    // true if "No" button is selected
	onConfirm  tea.Cmd // Command to execute on "Yes"
	onCancel   tea.Cmd // Command to execute on "No"
	keymap     KeyMap
}

// NewConfirmDialog creates a new confirmation dialog.
// question: The question to display
// onConfirm: Command to execute when user selects "Yes"
// onCancel: Optional command to execute when user selects "No" (can be nil)
// keymapConf: Keymap configuration from user config
func NewConfirmDialog(question string, onConfirm tea.Cmd, onCancel tea.Cmd, keymapConf context.ConfirmDialogKeyMapConfig) *ConfirmDialog {
	return &ConfirmDialog{
		question:   question,
		selectedNo: true, // Default to "No" for safety
		onConfirm:  onConfirm,
		onCancel:   onCancel,
		keymap:     UserKeyMap(keymapConf),
	}
}

// SetWindowWidth supplies the terminal width to a dialog built outside the
// resize flow, so its first render clamps like one that has seen a resize.
func (c *ConfirmDialog) SetWindowWidth(windowWidth int) {
	c.width = windowWidth
}

func (c *ConfirmDialog) Init() tea.Cmd {
	return nil
}

// Update handles keyboard input for the confirmation dialog.
func (c *ConfirmDialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		c.width = msg.Width
		c.height = msg.Height
		c.clampScrollOffset()
	case tea.KeyPressMsg:
		return c, c.handleKeyPress(msg)
	}
	return c, nil
}

// View renders the confirmation dialog inside the shared framed dialog shell.
func (c *ConfirmDialog) View() string {
	buttonRow := c.renderButtonRow()
	buttonRowWidth := lipgloss.Width(buttonRow)
	outerWidth := c.outerWidth(buttonRowWidth)
	contentWidth := dialogshell.ContentWidth(outerWidth)

	questionLines := strings.Split(dialogshell.WrapText(c.question, contentWidth), "\n")
	baseHints := c.footerHints(false)
	budget := c.questionBudget(len(baseHints) > 0)

	var (
		questionBody string
		bottomRight  string
		hints        = baseHints
	)
	switch {
	case budget > 0 && len(questionLines) > budget:
		maxOff := len(questionLines) - budget
		off := min(max(0, c.scrollOffset), maxOff)
		questionBody = strings.Join(questionLines[off:off+budget], "\n")
		bottomRight = fmt.Sprintf("%d-%d/%d", off+1, off+budget, len(questionLines))
		hints = c.footerHints(true)
	case budget == 0 || len(questionLines)+2 <= budget:
		questionBody = "\n" + strings.Join(questionLines, "\n") + "\n"
	case len(questionLines)+1 <= budget:
		questionBody = strings.Join(questionLines, "\n") + "\n"
	default:
		questionBody = strings.Join(questionLines, "\n")
	}

	alignedButtons := strings.Repeat(" ", max(0, contentWidth-buttonRowWidth)) + buttonRow

	return dialogshell.Render(dialogshell.Options{
		Title:        "Confirm",
		BottomRight:  bottomRight,
		Width:        outerWidth,
		WindowHeight: c.height,
		FooterHints:  hints,
	},
		dialogshell.Section{Body: questionBody},
		dialogshell.Section{Body: alignedButtons, Pinned: true, OmitDivider: true},
	)
}

// UpdateFooter updates the footer with keybindings.
func (c *ConfirmDialog) UpdateFooter() tea.Cmd {
	return nil
}

func (c *ConfirmDialog) CleanUp() tea.Cmd {
	return nil
}

// Dimensions returns the width and height of the dialog.
// The dialog will be centered horizontally and positioned at the top of the window.
func (c *ConfirmDialog) Dimensions() (int, int) {
	dialogView := c.View()
	dialogWidth := lipgloss.Width(dialogView)
	dialogHeight := lipgloss.Height(dialogView)

	return dialogWidth, dialogHeight
}

func (c *ConfirmDialog) KeyMap() help.KeyMap {
	return c.keymap
}

func (c *ConfirmDialog) renderButtonRow() string {
	t := styles.GetTheme()
	yesStyle := t.S().Text
	noStyle := yesStyle

	if c.selectedNo {
		noStyle = noStyle.Foreground(t.HighlightForeground).Background(t.Primary).Bold(true)
		yesStyle = yesStyle.Foreground(t.FgBase).Background(t.SelectedBackground)
	} else {
		yesStyle = yesStyle.Foreground(t.HighlightForeground).Background(t.Primary).Bold(true)
		noStyle = noStyle.Foreground(t.FgBase).Background(t.SelectedBackground)
	}

	const horizontalPadding = 3
	yesButton := yesStyle.PaddingLeft(horizontalPadding).Underline(true).Render("Y") +
		yesStyle.PaddingRight(horizontalPadding).Render("es")
	noButton := noStyle.PaddingLeft(horizontalPadding).Underline(true).Render("N") +
		noStyle.PaddingRight(horizontalPadding).Render("o")

	return yesButton + "  " + noButton
}

func (c *ConfirmDialog) outerWidth(buttonRowWidth int) int {
	// Size the dialog from its question and button row so short prompts stay
	// compact while long ones wrap cleanly inside the shared modal bounds.
	naturalContentW := max(lipgloss.Width(c.question), buttonRowWidth)
	return dialogshell.ClampWidth(naturalContentW+dialogshell.HorizontalFrame, c.width)
}

func (c *ConfirmDialog) questionBudget(hasFooter bool) int {
	if c.height <= 0 {
		return 0
	}
	maxInnerH := max(1, dialogshell.MaxOverlayHeight(c.height)-dialogshell.VerticalFrame)
	reserved := 1 // pinned Yes/No button row
	if hasFooter {
		if maxInnerH >= 4 {
			reserved += 2 // footer divider + hints
		} else if maxInnerH == 3 {
			reserved++ // footer hints without divider
		}
	}
	return max(0, maxInnerH-reserved)
}

func (c *ConfirmDialog) maxScrollOffset() int {
	budget := c.questionBudget(len(c.footerHints(false)) > 0)
	if budget <= 0 {
		return 0
	}
	outerW := c.outerWidth(lipgloss.Width(c.renderButtonRow()))
	lines := strings.Split(dialogshell.WrapText(c.question, dialogshell.ContentWidth(outerW)), "\n")
	return max(0, len(lines)-budget)
}

func (c *ConfirmDialog) clampScrollOffset() {
	c.scrollOffset = min(max(0, c.scrollOffset), c.maxScrollOffset())
}

func (c *ConfirmDialog) footerHints(scrollable bool) []dialogshell.Hint {
	entries := []struct {
		binding key.Binding
		desc    string
	}{
		{c.keymap.Yes, "yes"},
		{c.keymap.No, "no"},
		{c.keymap.EnterSpace, "confirm"},
		{c.keymap.Close, "cancel"},
		{c.keymap.LeftRight, "switch"},
	}
	hints := make([]dialogshell.Hint, 0, len(entries)+1)
	for _, entry := range entries {
		if !entry.binding.Enabled() {
			continue
		}
		k := strings.TrimSpace(entry.binding.Help().Key)
		if k == "" {
			continue
		}
		hints = append(hints, dialogshell.Hint{Key: k, Desc: entry.desc})
	}
	if scrollable {
		hints = append(hints, dialogshell.Hint{Key: "↑/↓", Desc: "scroll"})
	}
	return hints
}

func (c *ConfirmDialog) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, c.keymap.LeftRight, c.keymap.Tab):
		c.selectedNo = !c.selectedNo
	case key.Matches(msg, c.keymap.EnterSpace):
		return c.submit(!c.selectedNo)
	case key.Matches(msg, c.keymap.Yes):
		return c.submit(true)
	case key.Matches(msg, c.keymap.No, c.keymap.Close):
		return c.submit(false)
	default:
		c.handleScrollKey(msg)
	}
	return nil
}

func (c *ConfirmDialog) handleScrollKey(msg tea.KeyPressMsg) {
	maxOff := c.maxScrollOffset()
	if maxOff <= 0 {
		return
	}
	page := max(1, c.questionBudget(len(c.footerHints(false)) > 0))
	switch msg.String() {
	case "down", "j":
		c.scrollOffset = min(maxOff, c.scrollOffset+1)
	case "up", "k":
		c.scrollOffset = max(0, c.scrollOffset-1)
	case "pgdown":
		c.scrollOffset = min(maxOff, c.scrollOffset+page)
	case "pgup":
		c.scrollOffset = max(0, c.scrollOffset-page)
	case "home", "g":
		c.scrollOffset = 0
	case "end", "G":
		c.scrollOffset = maxOff
	}
}

func (c *ConfirmDialog) submit(confirm bool) tea.Cmd {
	cmds := []tea.Cmd{util.CmdHandler(util.CloseDialogMsg{Dialog: c})}
	// onConfirm / onCancel are already tea.Cmds (func() tea.Msg), built when the
	// dialog was opened. Returning them here is what fires them; Bubble Tea runs
	// them after Update. Do not call onConfirm() / onCancel().
	if confirm && c.onConfirm != nil {
		cmds = append(cmds, c.onConfirm)
	}
	if !confirm && c.onCancel != nil {
		cmds = append(cmds, c.onCancel)
	}
	return tea.Batch(cmds...)
}
