package buildparams

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const (
	pickerMinOuterWidth     = 32
	pickerDefaultMaxWidth   = 56
	pickerDefaultMaxHeight  = 16
	pickerPointerWidth      = 2
	pickerPickedMarkerWidth = 2
)

type pickerMetrics struct {
	outerW   int
	innerW   int
	padX     int
	contentW int
}

type choiceItem struct {
	index  int
	choice gojenkins.Choice
	picked bool
}

func (i choiceItem) safeLabel() string {
	return util.SanitizeDisplayText(singleLineReplacer.Replace(i.choice.Label))
}

type choicePicker struct {
	fieldIndex    int
	parameterName string
	items         []choiceItem
	matches       []int
	cursor        int
	scrollOffset  int
	rowLimit      int
	multiple      bool
	// toggled records a space toggle in a multi-select. Until then enter picks
	// the highlighted choice, as it does in a single-select.
	toggled bool

	filtering        bool
	filterInput      textinput.Model
	showInput        bool
	showInputDivider bool

	keymap    KeyMap
	maxWidth  int
	maxHeight int
	layout    pickerMetrics
}

func newChoicePicker(
	fieldIndex int,
	parameterName string,
	field *choiceField,
	maxWidth, maxHeight int,
	startsFiltering bool,
	keymap KeyMap,
) *choicePicker {
	items := make([]choiceItem, len(field.choices))
	for i, choice := range field.choices {
		items[i] = choiceItem{index: i, choice: choice, picked: field.selected[i]}
	}

	ti := textinput.New()
	ti.SetVirtualCursor(true)
	ti.Prompt = "/ "
	ti.Placeholder = "Filter choices..."

	p := &choicePicker{
		fieldIndex:    fieldIndex,
		parameterName: parameterName,
		items:         items,
		multiple:      field.multiple,
		filtering:     startsFiltering,
		filterInput:   ti,
		keymap:        keymap,
	}
	if startsFiltering {
		_ = p.filterInput.Focus()
	} else {
		p.filterInput.Blur()
	}
	p.recomputeMatches()
	p.resize(maxWidth, maxHeight)
	return p
}

func (p *choicePicker) filterValue() string {
	return p.filterInput.Value()
}

func (p *choicePicker) isFiltered() bool {
	return p.filterValue() != ""
}

func (p *choicePicker) filterVisible() bool {
	return p.filtering || p.isFiltered()
}

func (p *choicePicker) inputActive() bool {
	return p.filtering && p.showInput
}

// noMatch reports a filter that matches none of the choices.
func (p *choicePicker) noMatch() bool {
	return p.isFiltered() && len(p.matches) == 0
}

func (p *choicePicker) selectedItem() (choiceItem, bool) {
	if p.cursor < 0 || p.cursor >= len(p.matches) {
		return choiceItem{}, false
	}
	return p.items[p.matches[p.cursor]], true
}

func (p *choicePicker) resize(maxWidth, maxHeight int) {
	if maxWidth <= 0 {
		maxWidth = pickerDefaultMaxWidth
	}
	if maxHeight <= 0 {
		maxHeight = pickerDefaultMaxHeight
	}
	p.maxWidth = max(dialogshell.MinWidth, maxWidth)
	p.maxHeight = max(3, maxHeight)

	outerW := min(p.maxWidth, max(pickerMinOuterWidth, p.naturalOuterWidth()))
	outerW = max(dialogshell.MinWidth, outerW)
	innerW := dialogshell.InnerWidth(outerW)
	padX := dialogshell.EffectivePadX(innerW)
	p.layout = pickerMetrics{
		outerW:   outerW,
		innerW:   innerW,
		padX:     padX,
		contentW: max(1, innerW-padX*2),
	}
	p.filterInput.SetWidth(max(1, p.layout.contentW-ansi.StringWidth(p.filterInput.Prompt)-1))

	maxInnerH := max(1, p.maxHeight-dialogshell.VerticalFrame)
	hasFooter := len(p.footerHints()) > 0
	footerCost := 0
	if hasFooter {
		switch {
		case maxInnerH >= 4:
			footerCost = 2
		case maxInnerH == 3:
			footerCost = 1
		}
	}

	if !p.filterVisible() {
		p.showInput = false
		p.showInputDivider = false
		avail := maxInnerH - footerCost
		if avail >= 6 {
			avail -= 2 // top/bottom breathing rows
		}
		p.rowLimit = max(1, avail)
		p.clampScroll()
		return
	}

	avail := maxInnerH - footerCost
	switch {
	case avail >= 5:
		p.showInput = true
		p.showInputDivider = true
		rem := avail - 2 // input row + divider
		if rem >= 6 {
			rem -= 2
		}
		p.rowLimit = max(1, rem)
	case avail >= 2:
		p.showInput = true
		p.showInputDivider = false
		p.rowLimit = max(1, avail-1)
	default:
		p.showInput = false
		p.showInputDivider = false
		p.rowLimit = 1
	}
	p.clampScroll()
}

func (p *choicePicker) naturalOuterWidth() int {
	maxContentW := ansi.StringWidth(safeSingleLine(p.parameterName)) + 14
	for _, item := range p.items {
		w := pickerPointerWidth + pickerPickedMarkerWidth + ansi.StringWidth(item.safeLabel())
		if w > maxContentW {
			maxContentW = w
		}
	}
	hintsLine := ansi.Strip(dialogshell.FormatHints(p.footerHints(), pickerDefaultMaxWidth))
	if w := ansi.StringWidth(hintsLine); w > maxContentW {
		maxContentW = w
	}
	return maxContentW + dialogshell.HorizontalFrame
}

func (p *choicePicker) recomputeMatches() {
	term := strings.ToLower(p.filterValue())
	p.matches = p.matches[:0]
	for i, item := range p.items {
		if term == "" || strings.Contains(strings.ToLower(item.choice.Label), term) {
			p.matches = append(p.matches, i)
		}
	}
	p.cursor = 0
	p.scrollOffset = 0
	p.clampScroll()
}

func (p *choicePicker) resetFilter() {
	p.filtering = false
	p.filterInput.Blur()
	p.filterInput.SetValue("")
	p.recomputeMatches()
	p.resize(p.maxWidth, p.maxHeight)
}

func (p *choicePicker) startFiltering() tea.Cmd {
	p.filtering = true
	cmd := p.filterInput.Focus()
	p.resize(p.maxWidth, p.maxHeight)
	return cmd
}

func (p *choicePicker) clampScroll() {
	if len(p.matches) == 0 {
		p.cursor = 0
		p.scrollOffset = 0
		return
	}
	p.cursor = min(max(0, p.cursor), len(p.matches)-1)
	if p.rowLimit <= 0 {
		p.rowLimit = 1
	}
	if p.cursor < p.scrollOffset {
		p.scrollOffset = p.cursor
	}
	if p.cursor >= p.scrollOffset+p.rowLimit {
		p.scrollOffset = p.cursor - p.rowLimit + 1
	}
	maxOffset := max(0, len(p.matches)-p.rowLimit)
	p.scrollOffset = min(max(0, p.scrollOffset), maxOffset)
}

func (p *choicePicker) cursorUp() {
	if p.cursor > 0 {
		p.cursor--
		p.clampScroll()
	}
}

func (p *choicePicker) cursorDown() {
	if p.cursor < len(p.matches)-1 {
		p.cursor++
		p.clampScroll()
	}
}

func (p *choicePicker) nextPage() {
	if len(p.matches) == 0 {
		return
	}
	step := max(1, p.rowLimit)
	p.cursor = min(len(p.matches)-1, p.cursor+step)
	p.clampScroll()
}

func (p *choicePicker) prevPage() {
	if len(p.matches) == 0 {
		return
	}
	step := max(1, p.rowLimit)
	p.cursor = max(0, p.cursor-step)
	p.clampScroll()
}

func (p *choicePicker) goToStart() {
	p.cursor = 0
	p.clampScroll()
}

func (p *choicePicker) goToEnd() {
	if len(p.matches) > 0 {
		p.cursor = len(p.matches) - 1
		p.clampScroll()
	}
}

func (p *choicePicker) View() string {
	t := styles.GetTheme()
	rowsView, bottomRight := p.renderRows(t)

	sections := make([]dialogshell.Section, 0, 2)
	if p.showInput {
		sections = append(sections, dialogshell.Section{
			Body:   p.renderFilterInput(t),
			Pinned: true,
		})
	}
	sections = append(sections, dialogshell.Section{
		Body:        rowsView,
		FullWidth:   true,
		OmitDivider: p.showInput && !p.showInputDivider,
		Pinned:      true,
	})

	return dialogshell.Render(dialogshell.Options{
		Title:       safeSingleLine(p.parameterName),
		Subtitle:    p.subtitle(),
		BottomRight: bottomRight,
		Width:       p.layout.outerW,
		MaxHeight:   p.maxHeight,
		FooterHints: p.footerHints(),
	}, sections...)
}

func (p *choicePicker) subtitle() string {
	total := len(p.items)
	if total == 0 {
		return ""
	}
	if p.isFiltered() {
		return fmt.Sprintf("%d/%d choices", len(p.matches), total)
	}
	if total == 1 {
		return "1 choice"
	}
	return fmt.Sprintf("%d choices", total)
}

func (p *choicePicker) renderFilterInput(t *styles.Theme) string {
	surface := dialogshell.Surface()
	in := p.filterInput
	st := in.Styles()
	st.Focused.Prompt = surface.Foreground(t.StageFocusedBorder).Bold(true)
	st.Focused.Text = surface.Foreground(t.FgBase)
	st.Focused.Placeholder = surface.Foreground(t.SubtleText)
	st.Blurred.Prompt = surface.Foreground(t.SubtleText)
	st.Blurred.Text = surface.Foreground(t.FgBase)
	st.Blurred.Placeholder = surface.Foreground(t.SubtleText)
	in.SetStyles(st)
	return ansi.Truncate(in.View(), p.layout.contentW, "…")
}

func (p *choicePicker) renderRows(t *styles.Theme) (string, string) {
	if len(p.matches) == 0 {
		pad := strings.Repeat(" ", p.layout.padX)
		emptyText := "no choices"
		if p.noMatch() {
			emptyText = "no match"
		}
		return pad + dialogshell.Muted().Italic(true).Render(ansi.Truncate(emptyText, p.layout.contentW, "…")), ""
	}

	start := p.scrollOffset
	end := min(len(p.matches), start+p.rowLimit)
	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		item := p.items[p.matches[i]]
		rows = append(rows, renderChoiceRow(item, i == p.cursor, p.layout, t))
	}

	var bottomRight string
	if len(p.matches) > p.rowLimit {
		bottomRight = fmt.Sprintf("%d-%d/%d", start+1, end, len(p.matches))
	}
	return strings.Join(rows, "\n"), bottomRight
}

func renderChoiceRow(item choiceItem, active bool, m pickerMetrics, t *styles.Theme) string {
	rowBase := dialogshell.Surface()
	pointer := rowBase.Render("  ")
	labelStyle := rowBase.Foreground(t.FgBase)
	if item.choice.Disabled {
		labelStyle = rowBase.Foreground(t.SubtleText)
	}
	if active {
		rowBase = t.S().Base.Background(t.SelectedBackground)
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
		if item.choice.Disabled {
			labelStyle = rowBase.Foreground(t.SubtleText)
		} else {
			labelStyle = rowBase.Foreground(t.FgBase).Bold(true)
		}
	}

	marker := rowBase.Render("  ")
	if item.picked {
		marker = rowBase.Foreground(t.Success).Bold(true).Render("✓ ")
	}

	label := item.safeLabel()
	var body string
	switch {
	case m.contentW > pickerPointerWidth+pickerPickedMarkerWidth:
		availW := m.contentW - pickerPointerWidth - pickerPickedMarkerWidth
		body = pointer + marker + labelStyle.Render(ansi.Truncate(label, availW, "…"))
	case m.contentW > pickerPickedMarkerWidth:
		availW := m.contentW - pickerPickedMarkerWidth
		body = marker + labelStyle.Render(ansi.Truncate(label, availW, "…"))
	default:
		body = labelStyle.Render(ansi.Truncate(label, m.contentW, "…"))
	}

	left := rowBase.Render(strings.Repeat(" ", m.padX))
	rightW := max(0, m.innerW-m.padX-ansi.StringWidth(body))
	return left + body + rowBase.Render(strings.Repeat(" ", rightW))
}

func (p *choicePicker) footerHints() []dialogshell.Hint {
	return pickerHints(p.multiple, p.keymap)
}

// pickerHints lists the picker's configured actions as dialogshell hints; an
// unbound action is omitted rather than advertised under a key that would not
// work.
func pickerHints(multiple bool, k KeyMap) []dialogshell.Hint {
	var hints []dialogshell.Hint
	add := func(binding key.Binding, desc string) {
		if keys := strings.TrimSpace(binding.Help().Key); keys != "" {
			hints = append(hints, dialogshell.Hint{Key: keys, Desc: desc})
		}
	}
	if multiple {
		add(k.ToggleChoice, "toggle")
	}
	add(k.OpenPicker, "select")
	add(k.Close, "close")
	add(k.Filter, "filter")
	return hints
}

func (d *BuildParamsDialog) handlePickerKey(msg tea.KeyPressMsg) tea.Cmd {
	picker := d.picker
	field, ok := d.params[picker.fieldIndex].field.(*choiceField)
	if !ok {
		d.picker = nil
		return nil
	}
	if picker.filtering {
		return d.handleFilteringKey(msg, field)
	}
	if key.Matches(msg, d.keymap.Close) && picker.isFiltered() {
		picker.resetFilter()
		return nil
	}
	switch {
	case key.Matches(msg, d.keymap.Close):
		d.picker = nil
	case key.Matches(msg, d.keymap.Filter):
		return picker.startFiltering()
	case key.Matches(msg, d.keymap.Up):
		picker.cursorUp()
	case key.Matches(msg, d.keymap.Down):
		picker.cursorDown()
	case key.Matches(msg, d.keymap.NextPage):
		picker.nextPage()
	case key.Matches(msg, d.keymap.PrevPage):
		picker.prevPage()
	case key.Matches(msg, d.keymap.GoToStart):
		picker.goToStart()
	case key.Matches(msg, d.keymap.GoToEnd):
		picker.goToEnd()
	case key.Matches(msg, d.keymap.ToggleChoice) && field.multiple:
		picker.toggled = true
		return d.applyPickerChoice(field, false, false)
	case key.Matches(msg, d.keymap.Confirm, d.keymap.OpenPicker):
		if picker.toggled {
			d.picker = nil
			return nil
		}
		return d.applyPickerChoice(field, true, true)
	}
	return nil
}

// handleFilteringKey routes a key while the filter input is focused. Printable
// keys are filter text even when bound (j, k, space), so only non-text keys
// navigate, clear, or select.
func (d *BuildParamsDialog) handleFilteringKey(msg tea.KeyPressMsg, field *choiceField) tea.Cmd {
	picker := d.picker
	switch {
	case isCommandKey(msg, d.keymap.Close):
		picker.resetFilter()
		return nil
	case isCommandKey(msg, d.keymap.Up):
		picker.cursorUp()
		return nil
	case isCommandKey(msg, d.keymap.Down):
		picker.cursorDown()
		return nil
	case isCommandKey(msg, d.keymap.Confirm, d.keymap.OpenPicker):
		if !field.multiple {
			return d.applyPickerChoice(field, true, true)
		}
		picker.filtering = false
		picker.filterInput.Blur()
		if len(picker.matches) == 0 {
			picker.resetFilter()
		} else {
			picker.resize(picker.maxWidth, picker.maxHeight)
		}
		return nil
	default:
		if !picker.inputActive() {
			return nil
		}
		prev := picker.filterValue()
		var cmd tea.Cmd
		picker.filterInput, cmd = picker.filterInput.Update(msg)
		if picker.filterValue() != prev {
			picker.recomputeMatches()
		}
		return cmd
	}
}

// isCommandKey matches a binding only for keys that type no text.
func isCommandKey(msg tea.KeyPressMsg, bindings ...key.Binding) bool {
	return msg.Text == "" && key.Matches(msg, bindings...)
}

func (d *BuildParamsDialog) updatePicker(msg tea.Msg) tea.Cmd {
	if d.picker == nil || !d.picker.inputActive() {
		return nil
	}
	prev := d.picker.filterValue()
	var cmd tea.Cmd
	d.picker.filterInput, cmd = d.picker.filterInput.Update(msg)
	if d.picker.filterValue() != prev {
		d.picker.recomputeMatches()
	}
	return cmd
}

// applyPickerChoice selects the highlighted choice. replace makes it the only
// selection; otherwise a multi-select toggles it alongside the others.
func (d *BuildParamsDialog) applyPickerChoice(field *choiceField, replace, closePicker bool) tea.Cmd {
	parameterName := d.params[d.picker.fieldIndex].name()
	item, ok := d.picker.selectedItem()
	if !ok || item.choice.Disabled {
		return nil
	}
	old := field.Value()
	if field.multiple && !replace {
		field.selected[item.index] = !field.selected[item.index]
	} else {
		clear(field.selected)
		field.selected[item.index] = true
	}
	for i := range d.picker.items {
		d.picker.items[i].picked = field.selected[d.picker.items[i].index]
	}
	if closePicker {
		d.picker = nil
	}
	if old != field.Value() {
		field.warnAmbiguousCommas(parameterName)
		return d.propagateChange(parameterName)
	}
	return nil
}

func (d *BuildParamsDialog) pickerView() string {
	if d.picker == nil {
		return ""
	}
	return d.picker.View()
}
