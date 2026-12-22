package paramsview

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
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const (
	preferredMinOuterWidth = 56
	columnGap              = 2
	minStackedThreshold    = 24
	minNameColWidth        = 8
	minValueColWidth       = 12
	emptyParamsText        = "No parameters used for this build"
)

var singleLineReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

type keyMap struct {
	Close key.Binding
}

func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.Close}
}

func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{{k.Close}}
}

type ParamsDialog struct {
	params       []gojenkins.BuildParameter
	width        int
	height       int
	scrollOffset int
	keymap       keyMap
}

var _ util.JenkTuiDialogModel = (*ParamsDialog)(nil)

func NewParamsDialog(params []gojenkins.BuildParameter, windowWidth int, keymapConf context.ParamsViewDialogKeyMapConfig) *ParamsDialog {
	return &ParamsDialog{
		params: append([]gojenkins.BuildParameter(nil), params...),
		width:  windowWidth,
		keymap: keyMap{
			Close: key.NewBinding(
				key.WithKeys(keymapConf.Close...),
				key.WithHelp(keymapConf.Close.HelpText(), "close"),
			),
		},
	}
}

// SetWindowHeight supplies the terminal height to a dialog built outside the
// resize flow so its first render clamps and scrolls cleanly.
func (d *ParamsDialog) SetWindowHeight(height int) {
	d.height = height
	d.clampScrollOffset()
}

func (d *ParamsDialog) Init() tea.Cmd {
	return nil
}

func (d *ParamsDialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		d.width = msg.Width
		d.height = msg.Height
		d.clampScrollOffset()
	case tea.KeyPressMsg:
		return d, d.handleKeyPress(msg)
	}
	return d, nil
}

func (d *ParamsDialog) View() string {
	t := styles.GetTheme()
	outerW := d.outerWidth()
	contentW := dialogshell.ContentWidth(outerW)

	baseHints := dialogshell.HintsFromBindings(d.keymap.ShortHelp())
	hints := baseHints

	var (
		body        string
		bottomRight string
	)
	if len(d.params) == 0 {
		body = dialogshell.Muted().Italic(true).Render(
			dialogshell.WrapText(emptyParamsText, contentW),
		)
	} else {
		lines := d.renderParamLines(contentW, t)
		budget := dialogshell.BodyHeightBudget(d.height, 0, len(baseHints) > 0)
		if budget > 0 && len(lines) > budget {
			maxOff := len(lines) - budget
			off := min(max(0, d.scrollOffset), maxOff)
			body = strings.Join(lines[off:off+budget], "\n")
			bottomRight = fmt.Sprintf("%d-%d/%d", off+1, off+budget, len(lines))
			hints = append(append([]dialogshell.Hint(nil), baseHints...), dialogshell.Hint{Key: "↑/↓", Desc: "scroll"})
		} else {
			body = strings.Join(lines, "\n")
		}
	}

	return dialogshell.Render(dialogshell.Options{
		Title:        "Build Parameters",
		Subtitle:     paramCountLabel(len(d.params)),
		BottomRight:  bottomRight,
		Width:        outerW,
		WindowHeight: d.height,
		FooterHints:  hints,
	}, dialogshell.Section{Body: body})
}

func (d *ParamsDialog) UpdateFooter() tea.Cmd {
	return nil
}

func (d *ParamsDialog) CleanUp() tea.Cmd {
	return nil
}

func (d *ParamsDialog) Dimensions() (int, int) {
	return lipgloss.Size(d.View())
}

func (d *ParamsDialog) KeyMap() help.KeyMap {
	return d.keymap
}

func (d *ParamsDialog) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, d.keymap.Close) {
		return util.CmdHandler(util.CloseDialogMsg{})
	}
	d.handleScrollKey(msg)
	return nil
}

func (d *ParamsDialog) handleScrollKey(msg tea.KeyPressMsg) {
	maxOff, page := d.scrollBounds()
	if maxOff <= 0 {
		return
	}
	switch msg.String() {
	case "down", "j":
		d.scrollOffset = min(maxOff, d.scrollOffset+1)
	case "up", "k":
		d.scrollOffset = max(0, d.scrollOffset-1)
	case "pgdown":
		d.scrollOffset = min(maxOff, d.scrollOffset+page)
	case "pgup":
		d.scrollOffset = max(0, d.scrollOffset-page)
	case "home", "g":
		d.scrollOffset = 0
	case "end", "G":
		d.scrollOffset = maxOff
	}
}

func (d *ParamsDialog) clampScrollOffset() {
	maxOff, _ := d.scrollBounds()
	d.scrollOffset = min(max(0, d.scrollOffset), maxOff)
}

func (d *ParamsDialog) scrollBounds() (maxOff, page int) {
	if len(d.params) == 0 || d.height <= 0 {
		return 0, 1
	}
	contentW := dialogshell.ContentWidth(d.outerWidth())
	budget := dialogshell.BodyHeightBudget(d.height, 0, len(d.keymap.ShortHelp()) > 0)
	if budget <= 0 {
		return 0, 1
	}
	totalLines := d.measureParamLineCount(contentW)
	return max(0, totalLines-budget), budget
}

func (d *ParamsDialog) outerWidth() int {
	return dialogshell.ClampWidth(d.naturalOuterWidth(), d.width)
}

func (d *ParamsDialog) naturalOuterWidth() int {
	if len(d.params) == 0 {
		return max(preferredMinOuterWidth, ansi.StringWidth(emptyParamsText)+dialogshell.HorizontalFrame)
	}
	maxNameW, maxValW := d.measureColumns()
	contentW := maxNameW + columnGap + maxValW
	return max(preferredMinOuterWidth, contentW+dialogshell.HorizontalFrame)
}

func (d *ParamsDialog) measureColumns() (maxNameW, maxValW int) {
	for _, p := range d.params {
		if w := ansi.StringWidth(safeParamName(p.Name)); w > maxNameW {
			maxNameW = w
		}
		for _, line := range strings.Split(safeParamValue(p.Value), "\n") {
			if w := ansi.StringWidth(line); w > maxValW {
				maxValW = w
			}
		}
	}
	if maxValW == 0 {
		maxValW = 1
	}
	return maxNameW, maxValW
}

func (d *ParamsDialog) columnWidths(contentW int) (stacked bool, nameColW, valColW int) {
	if contentW < minStackedThreshold {
		return true, contentW, contentW
	}
	maxNameW, _ := d.measureColumns()
	maxAllowedName := max(minNameColWidth, contentW-columnGap-minValueColWidth)
	maxAllowedName = min(maxAllowedName, max(minNameColWidth, contentW*2/5))
	nameColW = max(1, min(maxNameW, maxAllowedName))
	valColW = max(1, contentW-nameColW-columnGap)
	return false, nameColW, valColW
}

func (d *ParamsDialog) measureParamLineCount(contentW int) int {
	stacked, _, valColW := d.columnWidths(contentW)
	total := 0
	for i, p := range d.params {
		if i > 0 {
			total++ // subtle separator row
		}
		valLines := wrapValueLines(safeParamValue(p.Value), valColW)
		if stacked {
			total += 1 + len(valLines)
		} else {
			total += len(valLines)
		}
	}
	return total
}

func (d *ParamsDialog) renderParamLines(contentW int, t *styles.Theme) []string {
	surface := dialogshell.Surface()
	nameStyle := surface.Foreground(t.FgBase).Bold(true)
	valueStyle := surface.Foreground(t.FgBase)
	emptyValStyle := dialogshell.Muted()
	sep := dialogshell.Divider(contentW)

	stacked, nameColW, valColW := d.columnWidths(contentW)
	lines := make([]string, 0, len(d.params)*2)

	for i, p := range d.params {
		if i > 0 {
			lines = append(lines, sep)
		}

		safeName := safeParamName(p.Name)
		safeVal := safeParamValue(p.Value)
		isEmptyVal := safeVal == ""

		valLines := wrapValueLines(safeVal, valColW)
		renderVal := func(v string) string {
			if isEmptyVal {
				return emptyValStyle.Render(v)
			}
			return valueStyle.Render(v)
		}

		if stacked {
			lines = append(lines, nameStyle.Render(ansi.Truncate(safeName, contentW, "…")))
			for _, vl := range valLines {
				lines = append(lines, renderVal(vl))
			}
			continue
		}

		truncName := ansi.Truncate(safeName, nameColW, "…")
		namePad := strings.Repeat(" ", max(0, nameColW-ansi.StringWidth(truncName)))
		gap := strings.Repeat(" ", columnGap)
		indent := strings.Repeat(" ", nameColW+columnGap)

		lines = append(lines, nameStyle.Render(truncName)+surface.Render(namePad+gap)+renderVal(valLines[0]))
		for _, vl := range valLines[1:] {
			lines = append(lines, surface.Render(indent)+renderVal(vl))
		}
	}
	return lines
}

func wrapValueLines(safeVal string, width int) []string {
	if safeVal == "" {
		return []string{"—"}
	}
	return strings.Split(dialogshell.WrapText(safeVal, width), "\n")
}

func safeParamName(name string) string {
	return util.SanitizeDisplayText(singleLineReplacer.Replace(name))
}

func safeParamValue(value string) string {
	normalized := strings.ReplaceAll(value, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	rawLines := strings.Split(normalized, "\n")
	for i, line := range rawLines {
		rawLines[i] = util.SanitizeDisplayText(line)
	}
	return strings.Join(rawLines, "\n")
}

func paramCountLabel(n int) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 param"
	default:
		return fmt.Sprintf("%d params", n)
	}
}
