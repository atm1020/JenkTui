package buildparams

import (
	stdctx "context"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

var dialogSequence atomic.Uint64

const (
	fieldIndent       = "  "
	fieldIndentWidth  = 2
	textareaHeight    = 4
	textareaMaxHeight = 6
)

var singleLineReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

// Jenkins parameter classes, as ParameterDefinition.Type and
// FormParameter.Type report them. Active Choices classes carry no
// ParameterDefinition suffix.
const (
	classBoolean          = "BooleanParameterDefinition"
	classText             = "TextParameterDefinition"
	classPassword         = "PasswordParameterDefinition"
	classChoice           = "ChoiceParameterDefinition"
	classActiveChoice     = "ChoiceParameter"
	classCascadeChoice    = "CascadeChoiceParameter"
	classDynamicReference = "DynamicReferenceParameter"
)

func NewBuildParamsDialog(
	program *context.ProgramContext,
	job *gojenkins.Job,
	jobName string,
	defs []gojenkins.ParameterDefinition,
	windowWidth int,
	onBuild func(params map[string]string) tea.Cmd,
	onCancel tea.Cmd,
	keymapConf context.BuildParamsDialogKeyMapConfig,
) *BuildParamsDialog {
	var loader func(stdctx.Context) (formResolver, error)
	if job != nil {
		loader = func(ctx stdctx.Context) (formResolver, error) {
			form, err := job.GetBuildForm(ctx)
			if err != nil {
				return nil, err
			}
			return buildFormResolver{form}, nil
		}
	}
	return newDialog(program, loader, jobName, defs, windowWidth, onBuild, onCancel, keymapConf)
}

// newDialog builds the dialog around an injectable form loader. With no
// loader, dynamic parameters degrade to text inputs straight away.
func newDialog(
	program *context.ProgramContext,
	formLoader func(stdctx.Context) (formResolver, error),
	jobName string,
	defs []gojenkins.ParameterDefinition,
	windowWidth int,
	onBuild func(params map[string]string) tea.Cmd,
	onCancel tea.Cmd,
	keymapConf context.BuildParamsDialogKeyMapConfig,
) *BuildParamsDialog {
	inputW := max(1, dialogshell.ContentWidth(dialogWidth(windowWidth))-fieldIndentWidth)
	params := make([]*paramState, len(defs))
	hasDynamic := false
	for i, def := range defs {
		p := &paramState{def: def}
		switch {
		case def.Type == classChoice:
			p.field = newStaticChoiceField(def)
			p.status = resolveDone
		case isActiveChoiceParam(def.Type):
			hasDynamic = true
			field := newChoiceField(nil, false)
			field.loading = true
			p.field = field
			p.status = resolveLoading
		case def.Type == classText:
			p.field = newTextAreaField(def, inputW)
		default:
			p.field = newTextInputField(def, inputW)
		}
		if def.Type == classBoolean {
			p.boolValue = fmt.Sprintf("%v", def.DefaultParameterValue.Value) == "true"
			p.field.SetValue(fmt.Sprintf("%v", p.boolValue))
		}
		if i == 0 {
			p.field.Focus()
		}
		params[i] = p
	}

	dialog := &BuildParamsDialog{
		width:            windowWidth,
		id:               dialogSequence.Add(1),
		program:          program,
		params:           params,
		focused:          0,
		keymap:           UserKeyMap(keymapConf),
		onBuild:          onBuild,
		onCancel:         onCancel,
		jobName:          jobName,
		hasDynamicParams: hasDynamic,
		formLoader:       formLoader,
		spinner: spinner.New(
			spinner.WithSpinner(spinner.Dot),
			spinner.WithStyle(styles.GetTheme().S().Spinner),
		),
	}
	if hasDynamic && formLoader == nil {
		dialog.degradeDynamicParams()
	}
	return dialog
}

// SetWindowHeight supplies the terminal height to a dialog opened outside the
// resize flow so its first render clamps and windows fields cleanly.
func (d *BuildParamsDialog) SetWindowHeight(height int) {
	d.height = height
	d.resizePicker()
}

func (d *BuildParamsDialog) Init() tea.Cmd {
	if d.hasDynamicParams && d.formLoader != nil {
		return tea.Batch(textinput.Blink, d.loadForm(), d.startSpinner())
	}
	return textinput.Blink
}

func (d *BuildParamsDialog) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		d.resize(msg.Width, msg.Height)
	case tea.KeyPressMsg:
		return d, d.handleKeyPress(msg)
	case FormLoadedMsg:
		return d, d.handleFormLoaded(msg)
	case ChoicesLoadedMsg:
		return d, d.handleChoicesLoaded(msg)
	case spinner.TickMsg:
		return d, d.handleSpinnerTick(msg)
	}
	if d.picker != nil {
		return d, d.updatePicker(msg)
	}
	return d, d.updateFocusedField(msg)
}

func (d *BuildParamsDialog) View() string {
	var baseView string
	if d.picker != nil {
		prevDimmed := styles.GetTheme().FocusDimmed
		styles.SetFocusDimmed(true)
		baseView = d.renderFormView()
		styles.SetFocusDimmed(prevDimmed)
	} else {
		baseView = d.renderFormView()
	}

	if d.picker == nil {
		return baseView
	}

	picker := d.pickerView()
	baseW, baseH := lipgloss.Size(baseView)
	pickerW, pickerH := lipgloss.Size(picker)
	col := max(0, (baseW-pickerW)/2)
	row := 2
	if maxRow := max(0, baseH-pickerH); row > maxRow {
		row = maxRow
	}
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(baseView),
		lipgloss.NewLayer(picker).X(col).Y(row),
	).Render()
}

func (d *BuildParamsDialog) renderFormView() string {
	t := styles.GetTheme()
	outerW := dialogWidth(d.width)
	contentW := dialogshell.ContentWidth(outerW)

	bannerBody := d.renderUnsupportedBanner(t, contentW)
	helpBody := ""
	if d.showFullHelp {
		helpBody = d.renderFullHelp(contentW)
	}

	reserved := 0
	if bannerBody != "" {
		reserved += strings.Count(bannerBody, "\n") + 2 // lines + divider
	}
	if helpBody != "" {
		reserved += strings.Count(helpBody, "\n") + 2 // lines + divider
	}

	footerHints := d.footerHints()
	budget := dialogshell.BodyHeightBudget(d.height, reserved, len(footerHints) > 0)

	blocks := d.buildParamBlocks(t, contentW)
	divider := dialogshell.Divider(contentW)
	formBody, bottomRight := assembleParamBlocks(blocks, d.focused, budget, divider)

	sections := make([]dialogshell.Section, 0, 3)
	sections = append(sections, dialogshell.Section{Body: formBody})
	if bannerBody != "" {
		sections = append(sections, dialogshell.Section{
			Body:   bannerBody,
			Pinned: true,
		})
	}
	if helpBody != "" {
		sections = append(sections, dialogshell.Section{
			Body:   helpBody,
			Pinned: true,
		})
	}

	return dialogshell.Render(dialogshell.Options{
		Title:        fmt.Sprintf("Build %s", safeSingleLine(d.jobName)),
		Subtitle:     paramCountLabel(len(d.params)),
		BottomRight:  bottomRight,
		Width:        outerW,
		WindowHeight: d.height,
		FooterHints:  footerHints,
	}, sections...)
}

func (d *BuildParamsDialog) UpdateFooter() tea.Cmd {
	return nil
}

// CleanUp releases the session-bound form when the dialog is dismissed.
func (d *BuildParamsDialog) CleanUp() tea.Cmd {
	d.form = nil
	d.picker = nil
	return nil
}

func (d *BuildParamsDialog) Dimensions() (int, int) {
	return lipgloss.Size(d.View())
}

func (d *BuildParamsDialog) KeyMap() help.KeyMap {
	return d.keymap
}

func (d *BuildParamsDialog) resize(width, height int) {
	d.width = width
	d.height = height
	inputW := d.inputWidth()
	for _, p := range d.params {
		p.field.SetWidth(inputW)
	}
	d.resizePicker()
}

func (d *BuildParamsDialog) resizePicker() {
	if d.picker == nil {
		return
	}
	d.picker.resize(d.pickerMaxWidth(), d.pickerMaxHeight())
}

func (d *BuildParamsDialog) pickerMaxWidth() int {
	return max(dialogshell.MinWidth, dialogWidth(d.width)-4)
}

func (d *BuildParamsDialog) pickerMaxHeight() int {
	if d.height <= 0 {
		return pickerDefaultMaxHeight
	}
	return max(5, dialogshell.MaxOverlayHeight(d.height)-2)
}

func (d *BuildParamsDialog) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if d.picker != nil {
		return d.handlePickerKey(msg)
	}
	if len(d.params) == 0 {
		if key.Matches(msg, d.keymap.Close) {
			return d.handleClose()
		}
		return nil
	}
	focused := d.params[d.focused]
	switch {
	case key.Matches(msg, d.keymap.HelpToggle):
		d.showFullHelp = !d.showFullHelp
	case key.Matches(msg, d.keymap.Close):
		return d.handleClose()
	case key.Matches(msg, d.keymap.Confirm):
		return d.handleConfirm()
	case key.Matches(msg, d.keymap.OpenPicker):
		d.handleOpenPicker()
	case key.Matches(msg, d.keymap.Reload) && d.hasDynamicParams && d.formLoader != nil:
		return d.handleReload()
	case key.Matches(msg, d.keymap.Down, d.keymap.Tab):
		return d.focusNext()
	case key.Matches(msg, d.keymap.Up):
		return d.focusPrev()
	case focused.def.Type == classBoolean && key.Matches(msg, d.keymap.Toggle):
		focused.boolValue = !focused.boolValue
		focused.field.SetValue(fmt.Sprintf("%v", focused.boolValue))
	case focused.def.Type == classBoolean:
		// Block typing for boolean parameters.
	default:
		return d.updateFocusedField(msg)
	}
	return nil
}

func (d *BuildParamsDialog) handleClose() tea.Cmd {
	cmds := []tea.Cmd{util.CmdHandler(util.CloseDialogMsg{})}
	if d.onCancel != nil {
		// onCancel is a tea.Cmd (func() tea.Msg). Returning it here is what
		// fires it; Bubble Tea runs it after Update. Do not call onCancel().
		cmds = append(cmds, d.onCancel)
	}
	return tea.Batch(cmds...)
}

func (d *BuildParamsDialog) handleConfirm() tea.Cmd {
	if d.hasPendingResolution() {
		return nil
	}
	values := make(map[string]string, len(d.params))
	for _, p := range d.params {
		if p.omitValue {
			continue
		}
		values[p.name()] = p.field.Value()
		if field, ok := p.field.(*choiceField); ok {
			field.warnAmbiguousCommas(p.name())
		}
	}
	// onBuild is the only callback invoked with (); it returns the trigger
	// tea.Cmd, which the runtime then executes (same as onCancel above).
	return tea.Batch(
		util.CmdHandler(util.CloseDialogMsg{}),
		d.onBuild(values),
	)
}

func (d *BuildParamsDialog) handleOpenPicker() {
	p := d.params[d.focused]
	field, ok := p.field.(*choiceField)
	if !ok || field.loading {
		return
	}
	d.picker = newChoicePicker(
		d.focused,
		p.name(),
		field,
		d.pickerMaxWidth(),
		d.pickerMaxHeight(),
		p.filterable,
		d.keymap,
	)
}

// handleReload renders the form again. Bumping every dynamic parameter's gen
// drops any choices still in flight from the previous form.
func (d *BuildParamsDialog) handleReload() tea.Cmd {
	for _, p := range d.params {
		if !isActiveChoiceParam(p.def.Type) {
			continue
		}
		p.gen++
		p.status = resolveLoading
		if field, ok := p.field.(*choiceField); ok {
			field.loading = true
		}
	}
	return tea.Batch(d.loadForm(), d.startSpinner())
}

func (d *BuildParamsDialog) updateFocusedField(msg tea.Msg) tea.Cmd {
	if d.focused < 0 || d.focused >= len(d.params) {
		return nil
	}
	p := d.params[d.focused]
	if p.def.Type == classBoolean || p.status == resolveLoading {
		return nil
	}
	var cmd tea.Cmd
	p.field, cmd = p.field.Update(msg)
	return cmd
}

func (d *BuildParamsDialog) focusNext() tea.Cmd {
	d.params[d.focused].field.Blur()
	d.focused = (d.focused + 1) % len(d.params)
	return d.params[d.focused].field.Focus()
}

func (d *BuildParamsDialog) focusPrev() tea.Cmd {
	d.params[d.focused].field.Blur()
	d.focused--
	if d.focused < 0 {
		d.focused = len(d.params) - 1
	}
	return d.params[d.focused].field.Focus()
}

// param returns the named parameter's state, or nil when the dialog has none.
func (d *BuildParamsDialog) param(name string) *paramState {
	for _, p := range d.params {
		if p.name() == name {
			return p
		}
	}
	return nil
}

// degrade marks p failed with a short reason and swaps in a text input seeded
// with the Jenkins default, so the user can still type a value they know.
func (d *BuildParamsDialog) degrade(p *paramState, reason string) tea.Cmd {
	p.status = resolveFailed
	p.reason = reason
	p.field = newTextInputField(p.def, d.inputWidth())
	if d.params[d.focused] == p {
		return p.field.Focus()
	}
	return nil
}

// degradeDynamicParams falls back to text inputs for every Active Choices
// parameter, as the dialog behaved before dynamic parameters were supported.
func (d *BuildParamsDialog) degradeDynamicParams() tea.Cmd {
	var cmds []tea.Cmd
	for _, p := range d.params {
		if isActiveChoiceParam(p.def.Type) {
			cmds = append(cmds, d.degrade(p, "dynamic choices unavailable; enter a value"))
		}
	}
	return tea.Batch(cmds...)
}

func (d *BuildParamsDialog) inputWidth() int {
	return max(1, dialogshell.ContentWidth(dialogWidth(d.width))-fieldIndentWidth)
}

func dialogWidth(windowWidth int) int {
	return dialogshell.Width(windowWidth)
}

func isActiveChoiceParam(paramType string) bool {
	switch paramType {
	case classActiveChoice, classCascadeChoice, classDynamicReference:
		return true
	}
	return false
}

func newTextInputField(def gojenkins.ParameterDefinition, width int) paramField {
	ti := textinput.New()
	ti.SetVirtualCursor(true)
	ti.Prompt = "> "
	ti.Placeholder = def.Name
	ti.CharLimit = 256
	ti.SetWidth(max(1, width))
	if def.DefaultParameterValue.Value != nil {
		ti.SetValue(fmt.Sprintf("%v", def.DefaultParameterValue.Value))
	}
	if def.Type == classPassword {
		ti.EchoMode = textinput.EchoPassword
	}
	return &textInputField{model: ti}
}

func newTextAreaField(def gojenkins.ParameterDefinition, width int) paramField {
	ta := textarea.New()
	ta.SetVirtualCursor(true)
	ta.Placeholder = def.Name
	ta.SetWidth(max(1, width))
	ta.SetHeight(textareaHeight)
	ta.MaxHeight = textareaMaxHeight
	if def.DefaultParameterValue.Value != nil {
		ta.SetValue(fmt.Sprintf("%v", def.DefaultParameterValue.Value))
	}
	return &textAreaField{model: ta}
}

// newStaticChoiceField builds a core ChoiceParameterDefinition, whose options
// the REST API already carries.
func newStaticChoiceField(def gojenkins.ParameterDefinition) *choiceField {
	choices := make([]gojenkins.Choice, 0, len(def.Choices))
	for _, value := range def.Choices {
		choices = append(choices, gojenkins.Choice{Value: value, Label: value})
	}
	field := newChoiceField(choices, false)
	if def.DefaultParameterValue.Value != nil {
		field.SetValue(fmt.Sprintf("%v", def.DefaultParameterValue.Value))
	}
	return field
}

func (d *BuildParamsDialog) buildParamBlocks(t *styles.Theme, contentW int) [][]string {
	surface := dialogshell.Surface()
	activeLabelStyle := surface.Foreground(t.StageFocusedBorder).Bold(true)
	inactiveLabelStyle := surface.Foreground(t.FgBase).Bold(true)
	typeStyle := surface.Foreground(t.Secondary)
	descStyle := dialogshell.Muted().Italic(true)
	warnStyle := surface.Foreground(t.Warning)

	fieldW := max(1, contentW-fieldIndentWidth)
	blocks := make([][]string, 0, len(d.params))

	for i, p := range d.params {
		focused := i == d.focused
		headerLine := renderParamHeader(p, focused, contentW, activeLabelStyle, inactiveLabelStyle, typeStyle)
		lines := []string{headerLine}

		if desc := strings.TrimSpace(safeSingleLine(p.def.Description)); desc != "" {
			for _, dLine := range strings.Split(dialogshell.WrapText(desc, fieldW), "\n") {
				lines = append(lines, fieldIndent+descStyle.Render(dLine))
			}
		}

		switch field := p.field.(type) {
		case *choiceField:
			lines = append(lines, fieldIndent+d.renderChoiceField(t, field, focused, fieldW))
		case *textInputField:
			if p.def.Type == classBoolean {
				lines = append(lines, fieldIndent+d.renderBoolToggle(t, p.boolValue, focused, fieldW))
			} else {
				lines = append(lines, fieldIndent+field.render(t, focused, fieldW))
			}
		case *textAreaField:
			for _, taLine := range field.renderLines(t, focused, fieldW) {
				lines = append(lines, fieldIndent+taLine)
			}
		default:
			lines = append(lines, fieldIndent+ansi.Truncate(p.field.View(), fieldW, "…"))
		}

		if p.reason != "" {
			for _, wLine := range strings.Split(dialogshell.WrapText(safeSingleLine(p.reason), fieldW), "\n") {
				lines = append(lines, fieldIndent+warnStyle.Render(wLine))
			}
		}
		blocks = append(blocks, lines)
	}
	return blocks
}

func renderParamHeader(
	p *paramState,
	focused bool,
	contentW int,
	activeLabelStyle, inactiveLabelStyle, typeStyle lipgloss.Style,
) string {
	prefix := fieldIndent
	labelStyle := inactiveLabelStyle
	if focused {
		prefix = "▸ "
		labelStyle = activeLabelStyle
	}
	name := safeSingleLine(p.name())
	typeTag := paramTypeLabel(p.def.Type)
	tagW := ansi.StringWidth(typeTag)
	const gapW = 2

	availForName := contentW - fieldIndentWidth
	if typeTag != "" && availForName > tagW+gapW+3 {
		nameText := ansi.Truncate(name, availForName-tagW-gapW, "…")
		namePart := labelStyle.Render(prefix + nameText)
		padW := max(gapW, contentW-ansi.StringWidth(namePart)-tagW)
		return namePart + strings.Repeat(" ", padW) + typeStyle.Render(typeTag)
	}
	return labelStyle.Render(prefix + ansi.Truncate(name, max(1, availForName), "…"))
}

// paramTypeLabel maps a Jenkins parameter class to a short tag. Active Choices
// classes lack the ParameterDefinition suffix, so they are named explicitly.
func paramTypeLabel(paramType string) string {
	switch paramType {
	case classBoolean:
		return "bool"
	case classActiveChoice:
		return "choice"
	case classCascadeChoice:
		return "cascade"
	case classDynamicReference:
		return "reference"
	}
	return strings.ToLower(strings.TrimSuffix(paramType, "ParameterDefinition"))
}

// renderChoiceField draws a choice as a select control. The key hint appears
// only on the focused field, so an unfocused value reads on its own.
func (d *BuildParamsDialog) renderChoiceField(t *styles.Theme, field *choiceField, focused bool, maxW int) string {
	muted := dialogshell.Muted()
	if field.loading {
		return ansi.Truncate(d.spinner.View()+muted.Render(field.View()), maxW, "…")
	}
	if field.noChoices() {
		return muted.Italic(true).Render(ansi.Truncate(field.View(), maxW, "…"))
	}
	labels := field.selectedLabels()
	if len(labels) == 0 {
		out := muted.Italic(true).Render("▾ none selected")
		if focused {
			if hint := d.choiceKeyHint(); hint != "" {
				out += muted.Render("  " + hint)
			}
		}
		return ansi.Truncate(out, maxW, "…")
	}

	valueStyle := dialogshell.Surface().Bold(true)
	if focused {
		valueStyle = valueStyle.Foreground(t.Primary)
	}
	hintText := ""
	if focused {
		if h := d.choiceKeyHint(); h != "" {
			hintText = "  " + h
		}
	}
	labelBudget := max(1, maxW-ansi.StringWidth("▾ ")-ansi.StringWidth(hintText))
	safeLabels := safeSingleLine(strings.Join(labels, ", "))
	view := muted.Render("▾ ") + valueStyle.Render(ansi.Truncate(safeLabels, labelBudget, "…"))
	if hintText != "" {
		view += muted.Render(hintText)
	}
	return ansi.Truncate(view, maxW, "…")
}

func (d *BuildParamsDialog) choiceKeyHint() string {
	k := strings.TrimSpace(d.keymap.OpenPicker.Help().Key)
	if k == "" {
		return ""
	}
	return fmt.Sprintf("%s to choose", k)
}

func (d *BuildParamsDialog) renderBoolToggle(t *styles.Theme, value bool, focused bool, maxW int) string {
	surface := dialogshell.Surface()
	trueStyle := surface.Foreground(t.SubtleText)
	falseStyle := surface.Foreground(t.SubtleText)

	if value {
		trueStyle = t.S().Base.Foreground(t.HighlightForeground).Background(t.Primary).Bold(true)
	} else {
		falseStyle = t.S().Base.Foreground(t.HighlightForeground).Background(t.Primary).Bold(true)
	}

	trueBtn := trueStyle.Padding(0, 1).Render("true")
	falseBtn := falseStyle.Padding(0, 1).Render("false")

	toggle := lipgloss.JoinHorizontal(lipgloss.Center, trueBtn, " ", falseBtn)
	if focused {
		if toggleKey := strings.TrimSpace(d.keymap.Toggle.Help().Key); toggleKey != "" {
			toggle += dialogshell.Muted().Render(fmt.Sprintf("  %s to toggle", toggleKey))
		}
	}
	return ansi.Truncate(toggle, maxW, "…")
}

func (d *BuildParamsDialog) renderUnsupportedBanner(t *styles.Theme, contentW int) string {
	classes := d.unsupportedClasses()
	if len(classes) == 0 {
		return ""
	}
	banner := "Unsupported, entered as text: " + strings.Join(classes, ", ")
	return dialogshell.Surface().
		Foreground(t.Warning).
		Italic(true).
		Render(dialogshell.WrapText(banner, contentW))
}

func (d *BuildParamsDialog) renderFullHelp(contentW int) string {
	groups := d.keymap.FullHelp()
	lines := make([]string, 0, len(groups))
	for _, group := range groups {
		if line := dialogshell.FormatHints(dialogshell.HintsFromBindings(group), contentW); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

func (d *BuildParamsDialog) footerHints() []dialogshell.Hint {
	if d.showFullHelp {
		return []dialogshell.Hint{
			{Key: d.keymap.Confirm.Help().Key, Desc: "build"},
			{Key: d.keymap.Close.Help().Key, Desc: "cancel"},
			{Key: d.keymap.HelpToggle.Help().Key, Desc: "hide help"},
		}
	}
	bindings := []key.Binding{d.keymap.Confirm}
	if d.focused >= 0 && d.focused < len(d.params) {
		p := d.params[d.focused]
		switch {
		case p.def.Type == classBoolean:
			bindings = append(bindings, d.keymap.Toggle)
		case isChoiceField(p.field):
			bindings = append(bindings, d.keymap.OpenPicker)
		}
	}
	if d.hasDynamicParams && d.formLoader != nil {
		bindings = append(bindings, d.keymap.Reload)
	}
	bindings = append(bindings, d.keymap.Close, d.keymap.Tab, d.keymap.HelpToggle)
	return dialogshell.HintsFromBindings(bindings)
}

func isChoiceField(f paramField) bool {
	_, ok := f.(*choiceField)
	return ok
}

// unsupportedClasses names the parameter classes the dialog could only offer
// as text inputs. Other degraded fields explain themselves in their reason.
func (d *BuildParamsDialog) unsupportedClasses() []string {
	var classes []string
	for _, p := range d.params {
		if p.def.Type == classDynamicReference && p.status == resolveFailed && !slices.Contains(classes, p.def.Type) {
			classes = append(classes, p.def.Type)
		}
	}
	return classes
}

func assembleParamBlocks(blocks [][]string, focus, budget int, divider string) (string, string) {
	if len(blocks) == 0 {
		return "", ""
	}
	compactTotal := 0
	for _, b := range blocks {
		compactTotal += len(b)
	}
	dividedTotal := compactTotal + len(blocks) - 1

	if budget == 0 || dividedTotal <= budget {
		return joinBlocks(blocks, 0, len(blocks), divider), ""
	}
	if compactTotal <= budget {
		return joinBlocks(blocks, 0, len(blocks), ""), ""
	}

	// Short terminal: keep the focused parameter visible and expand to
	// neighboring parameters that fit within budget.
	focusIdx := min(max(0, focus), len(blocks)-1)
	start, end := focusIdx, focusIdx+1
	used := len(blocks[focusIdx])
	useDivider := true

	blockCost := func(idx int) int {
		cost := len(blocks[idx])
		if useDivider {
			cost++
		}
		return cost
	}

	for {
		expanded := false
		if end < len(blocks) && used+blockCost(end) <= budget {
			used += blockCost(end)
			end++
			expanded = true
		}
		if start > 0 && used+blockCost(start-1) <= budget {
			start--
			used += blockCost(start)
			expanded = true
		}
		if !expanded {
			if useDivider && end-start == 1 && len(blocks) > 1 {
				useDivider = false
				continue
			}
			break
		}
	}

	sep := ""
	if useDivider {
		sep = divider
	}
	out := strings.Split(joinBlocks(blocks, start, end, sep), "\n")
	if len(out) > budget {
		out = out[:budget]
	}
	bottomRight := fmt.Sprintf("%d-%d/%d", start+1, end, len(blocks))
	return strings.Join(out, "\n"), bottomRight
}

func joinBlocks(blocks [][]string, start, end int, sep string) string {
	var out []string
	for i := start; i < end; i++ {
		if i > start && sep != "" {
			out = append(out, sep)
		}
		out = append(out, blocks[i]...)
	}
	return strings.Join(out, "\n")
}

func safeSingleLine(s string) string {
	return util.SanitizeDisplayText(singleLineReplacer.Replace(s))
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
