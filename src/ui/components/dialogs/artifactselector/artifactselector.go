package artifactselector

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
	preferredMinOuterWidth = 64
	pointerWidth           = 2
	checkboxWidth          = 4
	selectionRequiredText  = "Select at least one artifact"
	emptyArtifactsText     = "No artifacts available"
)

// Dialog lets the user choose a subset of a build's artifacts to download.
type Dialog struct {
	artifacts []gojenkins.Artifact
	selected  []bool
	cursor    int
	offset    int

	width, height     int
	layout            dialogshell.RowLayout
	keymap            KeyMap
	onDownload        func([]gojenkins.Artifact) tea.Cmd
	selectionRequired bool
}

var _ util.JenkTuiDialogModel = (*Dialog)(nil)

// New creates an artifact selector. Artifacts start unchecked so opening the
// dialog never opts the user into downloading files they do not need.
func New(
	artifacts []gojenkins.Artifact,
	width, height int,
	onDownload func([]gojenkins.Artifact) tea.Cmd,
	keymapConf context.ArtifactSelectorDialogKeyMapConfig,
) *Dialog {
	d := &Dialog{
		artifacts:  append([]gojenkins.Artifact(nil), artifacts...),
		selected:   make([]bool, len(artifacts)),
		keymap:     UserKeyMap(keymapConf),
		onDownload: onDownload,
	}
	d.setSize(width, height)
	return d
}

func (d *Dialog) Init() tea.Cmd {
	return nil
}

func (d *Dialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return d, d.handleWindowSizeMsg(msg)
	case tea.KeyPressMsg:
		return d, d.handleKeyPressMsg(msg)
	}
	return d, nil
}

func (d *Dialog) View() string {
	t := styles.GetTheme()

	sections := make([]dialogshell.Section, 0, 2)
	var bottomRight string

	if len(d.artifacts) == 0 {
		empty := dialogshell.Muted().Italic(true).Render(
			dialogshell.WrapText(emptyArtifactsText, d.layout.ContentW),
		)
		sections = append(sections, dialogshell.Section{Body: empty})
	} else {
		rowsView, rangeLabel := d.renderRows(t)
		bottomRight = rangeLabel
		sections = append(sections, dialogshell.Section{
			Body:      rowsView,
			FullWidth: true,
			Pinned:    !d.selectionRequired,
		})
	}

	if d.selectionRequired {
		warning := dialogshell.Surface().
			Foreground(t.Warning).
			Render(dialogshell.WrapText(selectionRequiredText, d.layout.ContentW))
		sections = append(sections, dialogshell.Section{
			Body:   warning,
			Pinned: true,
		})
	}

	return dialogshell.Render(dialogshell.Options{
		Title:        "Download artifacts",
		Subtitle:     d.subtitle(t),
		BottomRight:  bottomRight,
		Width:        d.layout.OuterW,
		WindowHeight: d.height,
		FooterHints:  d.footerHints(),
	}, sections...)
}

func (d *Dialog) UpdateFooter() tea.Cmd {
	return nil
}

func (d *Dialog) CleanUp() tea.Cmd {
	return nil
}

func (d *Dialog) Dimensions() (int, int) {
	return lipgloss.Size(d.View())
}

func (d *Dialog) KeyMap() help.KeyMap {
	return d.keymap
}

func (d *Dialog) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, d.keymap.Close):
		return util.CmdHandler(util.CloseDialogMsg{})
	case key.Matches(msg, d.keymap.Up):
		if d.cursor > 0 {
			d.cursor--
			d.ensureCursorVisible()
		}
	case key.Matches(msg, d.keymap.Down):
		if d.cursor < len(d.artifacts)-1 {
			d.cursor++
			d.ensureCursorVisible()
		}
	case key.Matches(msg, d.keymap.Toggle):
		if len(d.artifacts) > 0 {
			d.selected[d.cursor] = !d.selected[d.cursor]
			d.selectionRequired = false
			d.ensureCursorVisible()
		}
	case key.Matches(msg, d.keymap.DownloadAll):
		if len(d.artifacts) > 0 {
			return d.submit(d.artifacts)
		}
	case key.Matches(msg, d.keymap.Download):
		return d.handleDownloadMsg()
	}
	return nil
}

func (d *Dialog) handleWindowSizeMsg(msg tea.WindowSizeMsg) tea.Cmd {
	d.setSize(msg.Width, msg.Height)
	d.ensureCursorVisible()
	return nil
}

func (d *Dialog) handleDownloadMsg() tea.Cmd {
	selected := d.selectedArtifacts()
	if len(selected) == 0 {
		d.selectionRequired = true
		d.ensureCursorVisible()
		return util.CmdHandler(util.FooterNotiMsg{
			Message: selectionRequiredText,
			Type:    util.NotiWarning,
		})
	}
	return d.submit(selected)
}

func (d *Dialog) submit(artifacts []gojenkins.Artifact) tea.Cmd {
	cmds := []tea.Cmd{util.CmdHandler(util.CloseDialogMsg{})}
	if d.onDownload != nil {
		artifacts = append([]gojenkins.Artifact(nil), artifacts...)
		if cmd := d.onDownload(artifacts); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	// Close the chooser before starting I/O. A Batch would allow a fast
	// download result to replace this dialog and then be closed by the stale
	// CloseDialogMsg.
	return tea.Sequence(cmds...)
}

func (d *Dialog) selectedArtifacts() []gojenkins.Artifact {
	artifacts := make([]gojenkins.Artifact, 0, d.selectedCount())
	for i, selected := range d.selected {
		if selected {
			artifacts = append(artifacts, d.artifacts[i])
		}
	}
	return artifacts
}

func (d *Dialog) selectedCount() int {
	count := 0
	for _, selected := range d.selected {
		if selected {
			count++
		}
	}
	return count
}

func (d *Dialog) setSize(width, height int) {
	d.width = width
	d.height = height
	d.layout = dialogshell.NewRowLayout(dialogshell.ClampWidth(d.naturalOuterWidth(), width))
}

func (d *Dialog) naturalOuterWidth() int {
	maxContentW := ansi.StringWidth(emptyArtifactsText)
	if w := ansi.StringWidth(selectionRequiredText); w > maxContentW {
		maxContentW = w
	}
	for _, art := range d.artifacts {
		w := pointerWidth + checkboxWidth + ansi.StringWidth(util.SanitizeSingleLine(art.FileName))
		if w > maxContentW {
			maxContentW = w
		}
	}
	return max(preferredMinOuterWidth, maxContentW+dialogshell.HorizontalFrame)
}

func (d *Dialog) subtitle(t *styles.Theme) string {
	if len(d.artifacts) == 0 {
		return ""
	}
	count := d.selectedCount()
	label := fmt.Sprintf("%d of %d selected", count, len(d.artifacts))
	if count > 0 {
		return dialogshell.Surface().Foreground(t.Success).Render(label)
	}
	return label
}

func (d *Dialog) footerHints() []dialogshell.Hint {
	if len(d.artifacts) == 0 {
		return dialogshell.HintsFromBindings([]key.Binding{d.keymap.Close})
	}
	return dialogshell.HintsFromBindings(d.keymap.ShortHelp())
}

func (d *Dialog) renderRows(t *styles.Theme) (string, string) {
	rowCount := d.visibleRowCount()
	start, end := d.visibleRange(rowCount)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		rows = append(rows, renderArtifactRow(
			util.SanitizeSingleLine(d.artifacts[i].FileName),
			d.selected[i],
			i == d.cursor,
			d.layout,
			t,
		))
	}

	var bottomRight string
	if len(d.artifacts) > end-start {
		bottomRight = fmt.Sprintf("%d-%d/%d", start+1, end, len(d.artifacts))
	}
	return strings.Join(rows, "\n"), bottomRight
}

func renderArtifactRow(name string, checked, active bool, m dialogshell.RowLayout, t *styles.Theme) string {
	rowBase := dialogshell.Surface()
	pointer := rowBase.Render("  ")
	nameStyle := rowBase.Foreground(t.FgBase)
	if checked {
		nameStyle = rowBase.Foreground(t.Success)
	}
	if active {
		rowBase = t.S().Base.Background(t.SelectedBackground)
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
		nameStyle = rowBase.Foreground(t.FgBase).Bold(true)
	}

	checkboxStyle := rowBase.Foreground(t.SubtleText)
	rawCheckbox := "[ ] "
	if checked {
		checkboxStyle = rowBase.Foreground(t.Success).Bold(true)
		rawCheckbox = "[x] "
	}

	var body string
	switch {
	case m.ContentW > pointerWidth+checkboxWidth:
		availW := m.ContentW - pointerWidth - checkboxWidth
		truncName := util.TruncateMiddle(name, availW)
		body = pointer + checkboxStyle.Render(rawCheckbox) + nameStyle.Render(truncName)
	case m.ContentW > checkboxWidth:
		availW := m.ContentW - checkboxWidth
		truncName := util.TruncateMiddle(name, availW)
		body = checkboxStyle.Render(rawCheckbox) + nameStyle.Render(truncName)
	default:
		body = nameStyle.Render(ansi.Truncate(rawCheckbox+name, m.ContentW, "…"))
	}

	return m.PadRow(body, rowBase)
}

func (d *Dialog) visibleRowCount() int {
	if len(d.artifacts) == 0 {
		return 0
	}
	if d.height <= 0 {
		return len(d.artifacts)
	}
	reserved := 0
	if d.selectionRequired {
		warningLines := strings.Count(dialogshell.WrapText(selectionRequiredText, d.layout.ContentW), "\n") + 1
		reserved = warningLines + 1 // warning rows + divider
	}
	budget := dialogshell.BodyHeightBudget(d.height, reserved, len(d.footerHints()) > 0)
	return min(len(d.artifacts), max(1, budget))
}

func (d *Dialog) visibleRange(rowCount int) (int, int) {
	if rowCount <= 0 || len(d.artifacts) == 0 {
		return 0, 0
	}
	maxOffset := max(0, len(d.artifacts)-rowCount)
	start := min(max(d.offset, 0), maxOffset)
	return start, min(start+rowCount, len(d.artifacts))
}

func (d *Dialog) ensureCursorVisible() {
	if len(d.artifacts) == 0 {
		d.cursor = 0
		d.offset = 0
		return
	}
	d.cursor = min(max(d.cursor, 0), len(d.artifacts)-1)
	rowCount := d.visibleRowCount()
	if d.cursor < d.offset {
		d.offset = d.cursor
	}
	if d.cursor >= d.offset+rowCount {
		d.offset = d.cursor - rowCount + 1
	}
	d.offset = min(max(d.offset, 0), max(0, len(d.artifacts)-rowCount))
}
