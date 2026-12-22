package serversetup

import (
	"context"
	"fmt"
	"image/color"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	appcontext "github.com/atm1020/jenktui/src/context"
	setup "github.com/atm1020/jenktui/src/serversetup"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
	"github.com/google/uuid"
)

const (
	// preferredOuterWidth keeps form fields compact and readable well short of
	// the shared dialog ceiling while leaving room for primary footer hints.
	preferredOuterWidth = 72
	fieldIndent         = "  "
	fieldIndentWidth    = 2
	tokenFieldIndex     = 3
)

var fieldLabels = [5]string{
	"Name",
	"URL",
	"Username",
	"API token",
	"CA certificate (PEM)",
}

// Settings is deliberately credential-free. The form cannot load a stored token.
type Settings struct{ ID, Name, URL, Username, CAPath string }

type SavedMsg struct {
	Dialog *Dialog
	ID     string
}
type (
	CancelMsg   struct{ Dialog *Dialog }
	verifiedMsg struct {
		owner    *Dialog
		verified *setup.Verified
		err      error
	}
)

type savedMsg struct {
	owner *Dialog
	err   error
}

type Dialog struct {
	dir, id                 string
	editing                 bool
	inputs                  []textinput.Model
	focus                   int
	advanced                bool
	width                   int
	height                  int
	keys                    KeyMap
	testing, saving, closed bool
	cancel                  context.CancelFunc
	errorText               string
}

func New(dir string, settings Settings, width int, conf appcontext.ServerSetupDialogKeyMapConfig) *Dialog {
	d := &Dialog{
		dir:     dir,
		id:      settings.ID,
		editing: settings.ID != "",
		width:   width,
		keys:    UserKeyMap(conf),
	}
	if d.id == "" {
		d.id = uuid.NewString()
	}
	values := []string{settings.Name, settings.URL, settings.Username, "", settings.CAPath}
	placeholders := []string{"My Jenkins", "https://jenkins.example.com", "Username", "API token", "Optional PEM certificate path"}
	for i := range values {
		input := textinput.New()
		input.SetVirtualCursor(true)
		input.Prompt = "> "
		input.Placeholder = placeholders[i]
		input.SetValue(values[i])
		if i == tokenFieldIndex {
			input.EchoMode = textinput.EchoPassword
			input.EchoCharacter = '*'
			if d.editing {
				input.Placeholder = "**.."
			}
		}
		d.inputs = append(d.inputs, input)
	}
	d.resize(width, 0)
	return d
}

// SetWindowHeight supplies the terminal height to a dialog opened outside the
// resize flow so its first render clamps and windows fields cleanly.
func (d *Dialog) SetWindowHeight(height int) {
	d.resize(d.width, height)
}

func (d *Dialog) Init() tea.Cmd { return d.inputs[d.focus].Focus() }

func (d *Dialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return d, d.handleKey(msg)
	case tea.WindowSizeMsg:
		d.resize(msg.Width, msg.Height)
	case verifiedMsg:
		return d, d.handleVerified(msg)
	case savedMsg:
		return d, d.handleSaved(msg)
	default:
		if !d.testing && !d.saving && !d.closed {
			var cmd tea.Cmd
			d.inputs[d.focus], cmd = d.inputs[d.focus].Update(msg)
			return d, cmd
		}
	}
	return d, nil
}

func (d *Dialog) View() string {
	t := styles.GetTheme()
	accent := t.StageFocusedBorder
	if accent == nil {
		accent = t.Primary
	}

	outerW := d.outerWidth()
	contentW := dialogshell.ContentWidth(outerW)

	title := "Set up Jenkins server"
	if d.editing {
		title = "Edit Jenkins server"
	}
	subtitle := ""
	if d.advanced {
		subtitle = "advanced"
	}

	statusBody := d.renderStatus(t, contentW)
	statusLines := 0
	if statusBody != "" {
		statusLines = strings.Count(statusBody, "\n") + 1
	}

	footerHints := d.footerHints()
	bodyBudget := d.fieldBodyBudget(statusLines, len(footerHints) > 0)

	blocks := d.buildFieldBlocks(t, accent, contentW)
	formBody, bottomRight := assembleFieldBlocks(blocks, d.focus, bodyBudget)

	sections := make([]dialogshell.Section, 0, 2)
	sections = append(sections, dialogshell.Section{Body: formBody})
	if statusBody != "" {
		sections = append(sections, dialogshell.Section{
			Body:   statusBody,
			Pinned: true,
		})
	}

	return dialogshell.Render(dialogshell.Options{
		Title:              title,
		Subtitle:           subtitle,
		BottomRight:        bottomRight,
		Width:              outerW,
		WindowHeight:       d.height,
		TransparentSurface: true,
		FooterHints:        footerHints,
	}, sections...)
}

func (d *Dialog) UpdateFooter() tea.Cmd { return util.CmdFooterUrl("Server Setup") }

func (d *Dialog) CleanUp() tea.Cmd {
	d.closed = true
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	if d.focus >= 0 && d.focus < len(d.inputs) {
		d.inputs[d.focus].Blur()
	}
	d.inputs[tokenFieldIndex].SetValue("")
	return nil
}

func (d *Dialog) Dimensions() (int, int) {
	view := d.View()
	return lipgloss.Width(view), lipgloss.Height(view)
}

func (d *Dialog) KeyMap() help.KeyMap { return d.keys }

func (d *Dialog) outerWidth() int {
	return dialogshell.ClampWidth(preferredOuterWidth, d.width)
}

func (d *Dialog) resize(width, height int) {
	d.width = width
	d.height = height
	contentW := dialogshell.ContentWidth(d.outerWidth())
	for i := range d.inputs {
		promptW := lipgloss.Width(d.inputs[i].Prompt)
		d.inputs[i].SetWidth(max(1, contentW-fieldIndentWidth-promptW-1))
	}
}

func (d *Dialog) fieldCount() int {
	if d.advanced {
		return 5
	}
	return 4
}

func (d *Dialog) buildFieldBlocks(t *styles.Theme, accent color.Color, contentW int) [][]string {
	base := t.S().Base
	activeLabelStyle := base.Foreground(accent).Bold(true)
	inactiveLabelStyle := base.Foreground(t.SubtleText)
	guidanceStyle := base.Foreground(t.SubtleText).Italic(true)

	labelMaxW := max(1, contentW-fieldIndentWidth)
	inputMaxW := max(1, contentW-fieldIndentWidth)

	count := d.fieldCount()
	blocks := make([][]string, 0, count)
	locked := d.testing || d.saving

	for i := range count {
		focused := i == d.focus && !locked
		labelText := ansi.Truncate(fieldLabels[i], labelMaxW, "…")
		var labelLine string
		if focused {
			labelLine = activeLabelStyle.Render("▸ " + labelText)
		} else {
			labelLine = inactiveLabelStyle.Render(fieldIndent + labelText)
		}

		inputLine := fieldIndent + renderFieldInput(d.inputs[i], focused, t, accent, inputMaxW)
		lines := []string{labelLine, inputLine}

		if i == tokenFieldIndex && d.editing {
			wrapped := dialogshell.WrapText("Leave token unchanged to keep the stored credential.", inputMaxW)
			for _, gLine := range strings.Split(wrapped, "\n") {
				lines = append(lines, fieldIndent+guidanceStyle.Render(gLine))
			}
		}
		blocks = append(blocks, lines)
	}
	return blocks
}

func renderFieldInput(in textinput.Model, focused bool, t *styles.Theme, accent color.Color, maxW int) string {
	base := t.S().Base
	st := in.Styles()
	if focused {
		st.Focused.Prompt = base.Foreground(accent).Bold(true)
		st.Focused.Text = base.Foreground(t.FgBase)
		st.Focused.Placeholder = base.Foreground(t.SubtleText)
	} else {
		st.Focused.Prompt = base.Foreground(t.FaintBorder)
		st.Focused.Text = base.Foreground(t.SubtleText)
		st.Focused.Placeholder = base.Foreground(t.SubtleText)
	}
	st.Blurred.Prompt = base.Foreground(t.FaintBorder)
	st.Blurred.Text = base.Foreground(t.FgBase)
	st.Blurred.Placeholder = base.Foreground(t.SubtleText)
	in.SetStyles(st)
	return ansi.Truncate(in.View(), maxW, "…")
}

func (d *Dialog) renderStatus(t *styles.Theme, contentW int) string {
	switch {
	case d.testing:
		return renderStatusBanner("●", "Testing connection… (five-second timeout)", t.Info, t, contentW)
	case d.saving:
		return renderStatusBanner("●", "Saving server…", t.Success, t, contentW)
	case d.errorText != "":
		return renderStatusBanner("×", d.errorText, t.Error, t, contentW)
	default:
		return ""
	}
}

func renderStatusBanner(icon, message string, fg color.Color, t *styles.Theme, contentW int) string {
	base := t.S().Base
	iconStyle := base.Foreground(fg).Bold(true)
	textStyle := base.Foreground(fg)

	prefixW := ansi.StringWidth(icon) + 1
	wrapW := max(1, contentW-prefixW)
	lines := strings.Split(dialogshell.WrapText(message, wrapW), "\n")

	indent := strings.Repeat(" ", prefixW)
	out := make([]string, len(lines))
	for i, line := range lines {
		if i == 0 {
			out[i] = iconStyle.Render(icon) + " " + textStyle.Render(line)
		} else {
			out[i] = indent + textStyle.Render(line)
		}
	}
	return strings.Join(out, "\n")
}

func (d *Dialog) footerHints() []dialogshell.Hint {
	if d.saving {
		return nil
	}
	if d.testing {
		return dialogshell.HintsFromBindings([]key.Binding{d.keys.Close})
	}
	return dialogshell.HintsFromBindings([]key.Binding{
		d.keys.Submit,
		d.keys.Next,
		d.keys.Advanced,
		d.keys.Close,
		d.keys.Previous,
	})
}

func (d *Dialog) fieldBodyBudget(statusLines int, hasFooter bool) int {
	if d.height <= 0 {
		return 0
	}
	maxInnerH := max(1, dialogshell.MaxOverlayHeight(d.height)-dialogshell.VerticalFrame)
	reserved := 0
	if hasFooter {
		if maxInnerH >= 4 {
			reserved += 2 // footer divider + hint line
		} else if maxInnerH == 3 {
			reserved++
		}
	}
	if statusLines > 0 {
		reserved += statusLines + 1 // divider + status lines
	}
	// Reserve top/bottom breathing padding when the viewport is roomy enough.
	if maxInnerH-reserved >= 6 {
		reserved += 2
	}
	return max(1, maxInnerH-reserved)
}

func assembleFieldBlocks(blocks [][]string, focus, budget int) (string, string) {
	if len(blocks) == 0 {
		return "", ""
	}
	compactTotal := 0
	for _, b := range blocks {
		compactTotal += len(b)
	}
	spacedTotal := compactTotal + max(0, len(blocks)-1)

	if budget == 0 || spacedTotal <= budget {
		var out []string
		for i, b := range blocks {
			if i > 0 {
				out = append(out, "")
			}
			out = append(out, b...)
		}
		return strings.Join(out, "\n"), ""
	}

	if compactTotal <= budget {
		var out []string
		for _, b := range blocks {
			out = append(out, b...)
		}
		return strings.Join(out, "\n"), ""
	}

	// Short terminal: keep the focused field visible and expand to neighboring
	// fields that fit within budget.
	focusIdx := min(max(0, focus), len(blocks)-1)
	start, end := focusIdx, focusIdx+1
	used := len(blocks[focusIdx])

	for {
		expanded := false
		if end < len(blocks) && used+len(blocks[end]) <= budget {
			used += len(blocks[end])
			end++
			expanded = true
		}
		if start > 0 && used+len(blocks[start-1]) <= budget {
			start--
			used += len(blocks[start])
			expanded = true
		}
		if !expanded {
			break
		}
	}

	var out []string
	for i := start; i < end; i++ {
		out = append(out, blocks[i]...)
	}
	if len(out) > budget {
		out = out[:budget]
	}
	bottomRight := fmt.Sprintf("%d-%d/%d", start+1, end, len(blocks))
	return strings.Join(out, "\n"), bottomRight
}

func (d *Dialog) handleKey(msg tea.KeyPressMsg) tea.Cmd {
	if d.closed || d.saving {
		return nil
	}
	if key.Matches(msg, d.keys.Close) {
		_ = d.CleanUp()
		return util.CmdHandler(CancelMsg{Dialog: d})
	}
	if d.testing {
		return nil
	}
	switch {
	case key.Matches(msg, d.keys.Next):
		return d.move(1)
	case key.Matches(msg, d.keys.Previous):
		return d.move(-1)
	case key.Matches(msg, d.keys.Advanced):
		d.advanced = !d.advanced
		if d.focus >= d.fieldCount() {
			return d.move(-1)
		}
		return nil
	case key.Matches(msg, d.keys.Submit):
		return d.test()
	default:
		var cmd tea.Cmd
		d.inputs[d.focus], cmd = d.inputs[d.focus].Update(msg)
		return cmd
	}
}

func (d *Dialog) move(delta int) tea.Cmd {
	d.inputs[d.focus].Blur()
	d.focus = (d.focus + delta + d.fieldCount()) % d.fieldCount()
	return d.inputs[d.focus].Focus()
}

func (d *Dialog) test() tea.Cmd {
	d.testing = true
	d.errorText = ""
	draft := setup.Draft{
		ID:               d.id,
		Name:             d.inputs[0].Value(),
		URL:              d.inputs[1].Value(),
		Username:         d.inputs[2].Value(),
		ReplacementToken: d.inputs[tokenFieldIndex].Value(),
		CAPath:           d.inputs[4].Value(),
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel = cancel
	dir := d.dir
	return func() tea.Msg {
		verified, err := setup.Verify(ctx, dir, draft)
		return verifiedMsg{owner: d, verified: verified, err: err}
	}
}

func (d *Dialog) handleVerified(msg verifiedMsg) tea.Cmd {
	if msg.owner != d || d.closed || !d.testing {
		return nil
	}
	d.testing = false
	if d.cancel != nil {
		d.cancel()
		d.cancel = nil
	}
	if msg.err != nil {
		d.errorText = msg.err.Error()
		return nil
	}
	d.saving = true
	dir := d.dir
	return func() tea.Msg { return savedMsg{owner: d, err: msg.verified.Save(dir)} }
}

func (d *Dialog) handleSaved(msg savedMsg) tea.Cmd {
	if msg.owner != d || d.closed || !d.saving {
		return nil
	}
	if msg.err != nil {
		d.saving = false
		d.errorText = msg.err.Error()
		return nil
	}
	d.inputs[tokenFieldIndex].SetValue("")
	return util.CmdHandler(SavedMsg{Dialog: d, ID: d.id})
}
