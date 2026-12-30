package job

import (
	"fmt"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/stagetimeline"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const (
	queuedRunID       = "queued"
	buildsHeaderLines = 2 // column/filter bar + horizontal divider
	buildsDurColW     = 7
	buildsTimeColW    = 12
)

// buildsPane is the Job page's left master pane ([1] builds). It displays
// recent pipeline runs as compact single-line rows with status icons/spinners,
// mini stage-status dots, durations, optional start timestamps, and inline `/`
// filtering.
type buildsPane struct {
	wWidth, wHeight int
	allRuns         []*gojenkins.PipelineRun
	runIndex        map[string]int
	filtered        []*gojenkins.PipelineRun
	agentRunIDs     map[string]struct{}
	selectedIdx     int
	selectedID      string
	isFocused       bool

	filtering   bool
	filterInput textinput.Model
	filterQuery string

	yOffset int
	keyMap  *CommonKeyMap
}

func newBuildsPane(width, height int, keyMap *CommonKeyMap) *buildsPane {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "id, status, or stage…"
	ti.CharLimit = 64

	return &buildsPane{
		wWidth:      max(4, width),
		wHeight:     max(4, height),
		runIndex:    make(map[string]int),
		isFocused:   true,
		filterInput: ti,
		keyMap:      keyMap,
	}
}

func (b *buildsPane) setSize(width, height int) {
	w := max(4, width)
	h := max(4, height)
	if b.wWidth == w && b.wHeight == h {
		return
	}
	b.wWidth = w
	b.wHeight = h
	iw, _ := b.innerSize()
	b.filterInput.SetWidth(max(4, iw-4))
	b.ensureSelectedVisible()
}

func (b *buildsPane) innerSize() (w, h int) {
	return max(1, b.wWidth-2), max(1, b.wHeight-2)
}

func (b *buildsPane) rowsHeight() int {
	_, ih := b.innerSize()
	return max(1, ih-buildsHeaderLines)
}

// setRuns merges incoming runs newest-first while preserving selection by run
// ID across polling updates and dropping stale legacy "queued" shadows.
func (b *buildsPane) setRuns(pr []gojenkins.PipelineRun) {
	if len(pr) == 0 {
		return
	}

	prevSelectedID := b.selectedRunID()

	data := make([]*gojenkins.PipelineRun, 0, len(pr)+len(b.allRuns))
	nextIndex := make(map[string]int, len(pr)+len(b.allRuns))
	seen := make(map[string]struct{}, len(pr))

	for i := range pr {
		run := pr[i]
		data = append(data, &run)
		seen[run.ID] = struct{}{}
	}
	for _, prev := range b.allRuns {
		if prev == nil || prev.ID == queuedRunID {
			continue
		}
		if _, ok := seen[prev.ID]; ok {
			continue
		}
		data = append(data, prev)
	}
	for i, run := range data {
		nextIndex[run.ID] = i
	}
	b.allRuns = data
	b.runIndex = nextIndex
	b.applyFilter(prevSelectedID)
}

func (b *buildsPane) clearRuns() {
	b.allRuns = nil
	b.runIndex = make(map[string]int)
	b.filtered = nil
	b.selectedIdx = 0
	b.selectedID = ""
	b.yOffset = 0
}

func (b *buildsPane) applyFilter(preserveID string) {
	query := strings.TrimSpace(b.filterQuery)
	if query == "" {
		b.filtered = b.allRuns
	} else {
		lower := strings.ToLower(query)
		matched := make([]*gojenkins.PipelineRun, 0, len(b.allRuns))
		for _, run := range b.allRuns {
			if matchesBuildFilter(run, lower) {
				matched = append(matched, run)
			}
		}
		b.filtered = matched
	}

	if len(b.filtered) == 0 {
		b.selectedIdx = 0
		b.selectedID = ""
		b.yOffset = 0
		return
	}
	if preserveID != "" {
		for i, run := range b.filtered {
			if run != nil && run.ID == preserveID {
				b.selectedIdx = i
				b.selectedID = run.ID
				b.ensureSelectedVisible()
				return
			}
		}
	}
	b.selectedIdx = clampInt(b.selectedIdx, 0, len(b.filtered)-1)
	if b.filtered[b.selectedIdx] != nil {
		b.selectedID = b.filtered[b.selectedIdx].ID
	}
	b.ensureSelectedVisible()
}

func matchesBuildFilter(run *gojenkins.PipelineRun, lowerQuery string) bool {
	if run == nil {
		return false
	}
	if fuzzySubsequenceMatch(strings.ToLower("#"+run.ID), lowerQuery) {
		return true
	}
	status := buildstatus.PipelineStatus(run.Status).
		NormalizeQueueState(len(run.Stages), run.EndTime)
	if strings.Contains(strings.ToLower(status.Label()), lowerQuery) ||
		strings.Contains(strings.ToLower(run.Status), lowerQuery) {
		return true
	}
	for i := range run.Stages {
		if strings.Contains(strings.ToLower(run.Stages[i].Name), lowerQuery) {
			return true
		}
	}
	return false
}

// fuzzySubsequenceMatch reports whether every rune of query appears in target
// in order (preserving Bubble Tea's previous fuzzy build-ID matching).
func fuzzySubsequenceMatch(target, query string) bool {
	if query == "" {
		return true
	}
	tRunes := []rune(target)
	ti := 0
	for _, qr := range query {
		found := false
		for ti < len(tRunes) {
			if tRunes[ti] == qr {
				ti++
				found = true
				break
			}
			ti++
		}
		if !found {
			return false
		}
	}
	return true
}

func (b *buildsPane) startFilter() tea.Cmd {
	if len(b.allRuns) == 0 {
		return nil
	}
	b.filtering = true
	b.filterInput.SetValue(b.filterQuery)
	b.filterInput.CursorEnd()
	return b.filterInput.Focus()
}

func (b *buildsPane) cancelFilter() {
	b.filtering = false
	b.filterInput.Blur()
	b.filterInput.SetValue("")
	b.filterQuery = ""
	b.applyFilter(b.selectedRunID())
}

func (b *buildsPane) commitFilter() {
	b.filtering = false
	b.filterInput.Blur()
	b.filterQuery = b.filterInput.Value()
	b.applyFilter(b.selectedRunID())
}

func (b *buildsPane) setFilterText(query string) {
	b.filterQuery = query
	b.filterInput.SetValue(query)
	b.applyFilter(b.selectedRunID())
}

func (b *buildsPane) isFiltering() bool {
	return b.filtering
}

func (b *buildsPane) hasActiveFilter() bool {
	return strings.TrimSpace(b.filterQuery) != ""
}

func (b *buildsPane) updateFilterInput(msg tea.Msg) tea.Cmd {
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok {
		switch keyMsg.String() {
		case "enter":
			b.commitFilter()
			return nil
		case "esc":
			b.cancelFilter()
			return nil
		case "up", "down":
			if strings.TrimSpace(b.filterInput.Value()) != "" && len(b.filtered) > 0 {
				b.commitFilter()
				return nil
			}
		}
	}
	var cmd tea.Cmd
	b.filterInput, cmd = b.filterInput.Update(msg)
	if next := b.filterInput.Value(); next != b.filterQuery {
		b.filterQuery = next
		b.applyFilter(b.selectedRunID())
	}
	return cmd
}

func (b *buildsPane) handleKeyPress(msg tea.KeyPressMsg) bool {
	if b.keyMap == nil || len(b.filtered) == 0 {
		return false
	}
	prev := b.selectedIdx
	switch {
	case key.Matches(msg, b.keyMap.Down):
		if b.selectedIdx < len(b.filtered)-1 {
			b.selectedIdx++
		}
	case key.Matches(msg, b.keyMap.Up):
		if b.selectedIdx > 0 {
			b.selectedIdx--
		}
	case msg.String() == "pgdown", msg.String() == "right", msg.String() == "l":
		b.selectedIdx = min(len(b.filtered)-1, b.selectedIdx+b.rowsHeight())
	case msg.String() == "pgup", msg.String() == "left", msg.String() == "h":
		b.selectedIdx = max(0, b.selectedIdx-b.rowsHeight())
	case msg.String() == "home", msg.String() == "g":
		b.selectedIdx = 0
	case msg.String() == "end", msg.String() == "G":
		b.selectedIdx = len(b.filtered) - 1
	default:
		return false
	}
	if b.selectedIdx != prev {
		b.selectedID = b.filtered[b.selectedIdx].ID
		b.ensureSelectedVisible()
	}
	return true
}

func (b *buildsPane) selectedRun() (*gojenkins.PipelineRun, bool) {
	if len(b.filtered) == 0 {
		return nil, false
	}
	idx := clampInt(b.selectedIdx, 0, len(b.filtered)-1)
	if b.filtered[idx] == nil {
		return nil, false
	}
	return b.filtered[idx], true
}

func (b *buildsPane) selectedRunID() string {
	if run, ok := b.selectedRun(); ok {
		return run.ID
	}
	return b.selectedID
}

func (b *buildsPane) hasExecutingRun() bool {
	for _, run := range b.filtered {
		if run == nil {
			continue
		}
		if runShowsSpinner(run) {
			return true
		}
	}
	return false
}

func runShowsSpinner(run *gojenkins.PipelineRun) bool {
	return stagetimeline.RunShowsSpinner(run)
}

func (b *buildsPane) ensureSelectedVisible() {
	if len(b.filtered) == 0 {
		b.yOffset = 0
		return
	}
	rowsH := b.rowsHeight()
	maxOffset := max(0, len(b.filtered)-rowsH)
	y := clampInt(b.yOffset, 0, maxOffset)
	if b.selectedIdx < y {
		y = b.selectedIdx
	} else if b.selectedIdx >= y+rowsH {
		y = b.selectedIdx - rowsH + 1
	}
	b.yOffset = clampInt(y, 0, maxOffset)
}

func (b *buildsPane) visibleRange() (start, end int) {
	if len(b.filtered) == 0 {
		return 0, 0
	}
	b.ensureSelectedVisible()
	rowsH := b.rowsHeight()
	start = min(b.yOffset, len(b.filtered))
	end = min(start+rowsH, len(b.filtered))
	return start, end
}

func (b *buildsPane) frameOpts() block.FrameOpts {
	title := "builds"
	if b.keyMap != nil {
		title = paneTitle(b.keyMap.FocusBuilds, "builds")
	}
	var note, right string
	t := styles.GetTheme()
	total := len(b.allRuns)
	shown := len(b.filtered)
	switch {
	case b.filtering:
		note = "filtering"
	case b.hasActiveFilter():
		note = fmt.Sprintf("filter: %s", strings.TrimSpace(b.filterQuery))
	default:
		note = runsStatusNote(b.allRuns)
	}
	if total > 0 {
		countText := fmt.Sprintf("%d", total)
		if b.hasActiveFilter() || b.filtering {
			countText = fmt.Sprintf("%d/%d", shown, total)
		}
		right = t.S().Base.Foreground(t.SubtleText).Render(countText)
	}
	return block.FrameOpts{
		Title:  title,
		Note:   note,
		Right:  right,
		Width:  b.wWidth,
		Height: b.wHeight,
		Active: b.isFocused,
	}
}

func runsStatusNote(runs []*gojenkins.PipelineRun) string {
	if len(runs) == 0 {
		return ""
	}
	var running, paused, failed int
	for _, run := range runs {
		if run == nil {
			continue
		}
		status := buildstatus.PipelineStatus(run.Status).
			NormalizeQueueState(len(run.Stages), run.EndTime)
		switch {
		case status.Activity(run.EndTime) == buildstatus.ActivityRunning:
			running++
		case status.Activity(run.EndTime) == buildstatus.ActivityPaused:
			paused++
		case status.Outcome() == buildstatus.OutcomeFailure:
			failed++
		}
	}
	var parts []string
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%d running", running))
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", paused))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	return strings.Join(parts, ", ")
}

type buildsColumns struct {
	idW      int
	dotsW    int
	durW     int
	timeW    int
	showDots bool
	showTime bool
}

func (b *buildsPane) setAgentRunIDs(ids map[string]struct{}) bool {
	if len(b.agentRunIDs) == len(ids) {
		same := true
		for id := range ids {
			if _, ok := b.agentRunIDs[id]; !ok {
				same = false
				break
			}
		}
		if same {
			return false
		}
	}
	b.agentRunIDs = ids
	return true
}

func (b *buildsPane) isAgentRun(run *gojenkins.PipelineRun) bool {
	if run == nil || len(b.agentRunIDs) == 0 {
		return false
	}
	_, ok := b.agentRunIDs[run.ID]
	return ok
}

func (b *buildsPane) columns(innerW int) buildsColumns {
	// Prefix: pointer(2) + icon(1) + " "(1) = 4 cells.
	const prefixW = 4
	idW := 5
	for _, run := range b.filtered {
		if run == nil {
			continue
		}
		w := len(run.ID) + 1 // "#" + ID
		if b.isAgentRun(run) {
			w += 2 // " " + AgentIcon
		}
		if runHasArtifacts(run) {
			w += 2 // " " + AttachmentIcon
		}
		if w > idW {
			idW = w
		}
	}
	idW = min(idW, 13)

	durW := buildsDurColW
	if innerW < 22 {
		durW = 5
	}

	cols := buildsColumns{idW: idW, durW: durW}
	// Reserve 1 trailing space at right edge + 1 space gap before duration.
	rem := innerW - prefixW - idW - durW - 2
	// Keep at least 7 cells for STAGES before adding the STARTED column so
	// neither "STAGES" nor "queued" gets clipped at standard terminal widths.
	if rem >= buildsTimeColW+2+7 {
		cols.showTime = true
		cols.timeW = buildsTimeColW
		rem -= buildsTimeColW + 2
	}
	if rem >= 6 {
		cols.showDots = true
		cols.dotsW = min(rem-1, 10)
	}
	return cols
}

func (b *buildsPane) render(spinnerView string, loading bool, loadingSpinner string) string {
	opts := b.frameOpts()
	iw, ih := b.innerSize()
	t := styles.GetTheme()
	if loading {
		body := t.S().Base.Render(fmt.Sprintf("%s Loading...", loadingSpinner))
		return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, body))
	}
	if len(b.allRuns) == 0 {
		empty := t.S().Base.Foreground(t.Grey).Italic(true).Render("No pipeline runs found")
		return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, empty))
	}

	content := b.renderContent(spinnerView)
	return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Left, lipgloss.Top, content))
}

func (b *buildsPane) renderHeader() string {
	iw, _ := b.innerSize()
	t := styles.GetTheme()
	divider := t.S().Base.Foreground(t.FaintBorder).Render(strings.Repeat("─", iw))

	if b.filtering {
		prefix := t.S().Base.Foreground(t.StageFocusedBorder).Bold(true).Render(" / ")
		line := ansi.Truncate(prefix+b.filterInput.View(), iw, "")
		return line + "\n" + divider
	}
	if b.hasActiveFilter() {
		label := fmt.Sprintf(" Filter: %q  (Esc clears)", strings.TrimSpace(b.filterQuery))
		line := t.S().Base.Foreground(t.SubtleText).Render(ansi.Truncate(label, iw, "…"))
		return line + "\n" + divider
	}

	cols := b.columns(iw)
	subtle := t.S().Base.Foreground(t.SubtleText)
	var line strings.Builder
	// Align BUILD above pointer(2)+icon(1)+" "(1)+id.
	buildCol := "  BUILD"
	leftW := 4 + cols.idW
	if len(buildCol) > leftW {
		buildCol = ansi.Truncate(buildCol, leftW, "")
	}
	line.WriteString(buildCol)
	line.WriteString(strings.Repeat(" ", max(0, leftW-ansi.StringWidth(buildCol))))

	if cols.showDots {
		dotsLabel := "STAGES"
		if len(dotsLabel) > cols.dotsW {
			dotsLabel = ansi.Truncate(dotsLabel, cols.dotsW, "")
		}
		line.WriteString(" ")
		line.WriteString(dotsLabel)
		line.WriteString(strings.Repeat(" ", max(0, cols.dotsW-ansi.StringWidth(dotsLabel))))
	}

	rightParts := ""
	durLabel := "DUR"
	rightParts += strings.Repeat(" ", max(0, cols.durW-len(durLabel))) + durLabel
	if cols.showTime {
		timeLabel := "STARTED"
		rightParts += "  " + strings.Repeat(" ", max(0, cols.timeW-len(timeLabel))) + timeLabel
	}
	rightParts += " "

	used := ansi.StringWidth(line.String()) + ansi.StringWidth(rightParts)
	if gap := iw - used; gap > 0 {
		line.WriteString(strings.Repeat(" ", gap))
	}
	line.WriteString(rightParts)

	headerLine := subtle.Render(ansi.Truncate(line.String(), iw, ""))
	return headerLine + "\n" + divider
}

func (b *buildsPane) renderContent(spinnerView string) string {
	header := b.renderHeader()
	iw, ih := b.innerSize()
	t := styles.GetTheme()
	if len(b.filtered) == 0 {
		empty := lipgloss.Place(
			iw,
			max(1, ih-buildsHeaderLines),
			lipgloss.Center,
			lipgloss.Center,
			t.S().Base.Foreground(t.Grey).Italic(true).Render("No matching builds"),
		)
		return header + "\n" + empty
	}
	cols := b.columns(iw)
	start, end := b.visibleRange()
	lines := make([]string, 0, (end-start)+1)
	lines = append(lines, header)
	for i := start; i < end; i++ {
		lines = append(lines, b.renderRow(b.filtered[i], i == b.selectedIdx, spinnerView, iw, cols))
	}
	return strings.Join(lines, "\n")
}

func (b *buildsPane) renderRow(run *gojenkins.PipelineRun, isSelected bool, spinnerView string, innerW int, cols buildsColumns) string {
	t := styles.GetTheme()
	rowBase := t.S().Base
	if isSelected {
		rowBase = rowBase.Background(t.SelectedBackground)
	}

	if run == nil {
		return rowBase.Render(strings.Repeat(" ", innerW))
	}

	pointer := rowBase.Render("  ")
	if isSelected {
		pointerColor := t.StageFocusedBorder
		if !b.isFocused {
			pointerColor = t.SubtleText
		}
		pointer = rowBase.Foreground(pointerColor).Bold(true).Render("▸ ")
	}

	status := buildstatus.PipelineStatus(run.Status).
		NormalizeQueueState(len(run.Stages), run.EndTime)
	icon := buildRowStatusIcon(run, status, isSelected, spinnerView, t)

	idText := "#" + run.ID
	if run.ID == queuedRunID {
		idText = "queue"
	}
	idStyle := rowBase
	switch {
	case isSelected:
		idStyle = idStyle.Foreground(t.FgBase).Bold(true)
	case status.Outcome() == buildstatus.OutcomeFailure:
		idStyle = idStyle.Foreground(t.Error)
	case status.Activity(run.EndTime) == buildstatus.ActivityRunning:
		idStyle = idStyle.Foreground(t.Running)
	case status.Activity(run.EndTime) == buildstatus.ActivityPaused, status.Outcome() == buildstatus.OutcomeUnstable:
		idStyle = idStyle.Foreground(t.Warning)
	case status.Outcome() == buildstatus.OutcomeAborted, status.Outcome() == buildstatus.OutcomeNotBuilt:
		idStyle = idStyle.Foreground(t.SubtleText)
	}

	var badges strings.Builder
	badgesW := 0
	if b.isAgentRun(run) {
		badge := rowBase.Foreground(t.Info).Render(" " + styles.AgentIcon)
		badges.WriteString(badge)
		badgesW += ansi.StringWidth(badge)
	}
	if runHasArtifacts(run) {
		badge := rowBase.Foreground(t.Info).Render(" " + styles.AttachmentIcon)
		badges.WriteString(badge)
		badgesW += ansi.StringWidth(badge)
	}

	maxIDW := max(1, cols.idW-badgesW)
	idText = ansi.Truncate(idText, maxIDW, "…")
	idUsed := ansi.StringWidth(idText) + badgesW
	idPad := rowBase.Render(strings.Repeat(" ", max(0, cols.idW-idUsed)))
	idCell := idStyle.Render(idText) + badges.String() + idPad

	dotsCell := ""
	dotsUsed := 0
	if cols.showDots {
		dotsCell, dotsUsed = renderStageDots(run, status, cols.dotsW, rowBase, t)
	}

	durText := util.FormatCompactDuration(run.Duration)
	if status.Activity(run.EndTime) == buildstatus.ActivityQueued && run.Duration == 0 {
		durText = "-"
	}
	if ansi.StringWidth(durText) > cols.durW {
		durText = ansi.Truncate(durText, cols.durW, "…")
	}
	durPadded := strings.Repeat(" ", max(0, cols.durW-ansi.StringWidth(durText))) + durText
	durStyle := rowBase.Foreground(t.SubtleText)
	if isSelected {
		durStyle = rowBase.Foreground(t.FgBase).Bold(true)
	}
	durCell := durStyle.Render(durPadded)

	timeCell := ""
	timeUsed := 0
	if cols.showTime {
		timeText := formatCompactStartTime(run.StartTime)
		if ansi.StringWidth(timeText) > cols.timeW {
			timeText = ansi.Truncate(timeText, cols.timeW, "…")
		}
		timePadded := strings.Repeat(" ", max(0, cols.timeW-ansi.StringWidth(timeText))) + timeText
		timeCell = rowBase.Render("  ") + rowBase.Foreground(t.SubtleText).Render(timePadded)
		timeUsed = 2 + cols.timeW
	}

	iconW := ansi.StringWidth(icon)
	leftUsed := 2 + iconW + 1 + cols.idW
	if cols.showDots {
		leftUsed += 1 + dotsUsed
	}
	rightUsed := cols.durW + timeUsed + 1
	gap := max(1, innerW-leftUsed-rightUsed)

	var out strings.Builder
	out.WriteString(pointer)
	out.WriteString(icon)
	out.WriteString(rowBase.Render(" "))
	out.WriteString(idCell)
	if cols.showDots {
		out.WriteString(rowBase.Render(" "))
		out.WriteString(dotsCell)
	}
	out.WriteString(rowBase.Render(strings.Repeat(" ", gap)))
	out.WriteString(durCell)
	out.WriteString(timeCell)
	out.WriteString(rowBase.Render(" "))

	line := out.String()
	if w := ansi.StringWidth(line); w > innerW {
		line = ansi.Truncate(line, innerW, "")
		if pad := innerW - ansi.StringWidth(line); pad > 0 {
			line += rowBase.Render(strings.Repeat(" ", pad))
		}
	} else if w < innerW {
		line += rowBase.Render(strings.Repeat(" ", innerW-w))
	}
	return line
}

func buildRowStatusIcon(run *gojenkins.PipelineRun, status buildstatus.PipelineStatus, isSelected bool, spinnerView string, t *styles.Theme) string {
	base := t.S().Base
	if isSelected {
		base = base.Background(t.SelectedBackground)
	}
	if runShowsSpinner(run) {
		glyph := strings.TrimSpace(ansi.Strip(spinnerView))
		if glyph == "" {
			glyph = styles.WaitingIcon
		}
		return base.Foreground(t.Running).Render(glyph)
	}
	activity := status.Activity(run.EndTime)
	outcome := status.Outcome()
	switch {
	case activity == buildstatus.ActivityPaused:
		return base.Foreground(t.Warning).Render(styles.WaitingIcon)
	case activity == buildstatus.ActivityQueued:
		return base.Foreground(t.Grey).Render(styles.WaitingIcon)
	case outcome == buildstatus.OutcomeFailure:
		return base.Foreground(t.Error).Render(styles.FailureIcon)
	case outcome == buildstatus.OutcomeUnstable:
		return base.Foreground(t.Warning).Render(styles.WaitingIcon)
	case outcome == buildstatus.OutcomeSuccess:
		return base.Foreground(t.Success).Render(styles.SuccessIcon)
	case outcome == buildstatus.OutcomeAborted, outcome == buildstatus.OutcomeNotBuilt:
		return base.Foreground(t.Grey).Render(styles.NotBuildedIcon)
	default:
		return base.Foreground(t.Grey).Render(styles.UknownStateIcon)
	}
}

func renderStageDots(run *gojenkins.PipelineRun, runStatus buildstatus.PipelineStatus, colW int, rowBase lipgloss.Style, t *styles.Theme) (string, int) {
	if colW <= 0 {
		return "", 0
	}
	if len(run.Stages) == 0 {
		var label string
		style := rowBase.Foreground(t.Grey).Italic(true)
		switch runStatus.Activity(run.EndTime) {
		case buildstatus.ActivityQueued:
			label = "queued"
		case buildstatus.ActivityPaused:
			label = "paused"
			style = rowBase.Foreground(t.Warning)
		default:
			label = "—"
		}
		text := ansi.Truncate(label, colW, "…")
		pad := max(0, colW-ansi.StringWidth(text))
		return style.Render(text) + rowBase.Render(strings.Repeat(" ", pad)), colW
	}

	graph := stagegraph.FromWFAPI(*run)
	nodes := graph.Nodes
	limit := len(nodes)
	overflow := false
	if limit > colW {
		limit = max(0, colW-1)
		overflow = true
	}

	var b strings.Builder
	used := 0
	for i := range limit {
		st := nodes[i].Status
		if nodes[i].IsGroup() {
			st = stagegraph.AggregateStatus(nodes[i].Children)
		}
		b.WriteString(stageDotGlyph(st, rowBase, t))
		used++
	}
	if overflow && colW > 0 {
		b.WriteString(rowBase.Foreground(t.SubtleText).Render("+"))
		used++
	}
	if pad := colW - used; pad > 0 {
		b.WriteString(rowBase.Render(strings.Repeat(" ", pad)))
		used += pad
	}
	return b.String(), used
}

func stageDotGlyph(status buildstatus.PipelineStatus, rowBase lipgloss.Style, t *styles.Theme) string {
	activity := status.Activity(0)
	outcome := status.Outcome()
	switch {
	case outcome == buildstatus.OutcomeFailure:
		return rowBase.Foreground(t.Error).Render("✖")
	case activity == buildstatus.ActivityRunning:
		return rowBase.Foreground(t.Running).Render("◐")
	case activity == buildstatus.ActivityPaused, outcome == buildstatus.OutcomeUnstable:
		return rowBase.Foreground(t.Warning).Render("◔")
	case outcome == buildstatus.OutcomeSuccess:
		return rowBase.Foreground(t.Success).Render("●")
	default:
		return rowBase.Foreground(t.Grey).Render("○")
	}
}

func formatCompactStartTime(ms int64) string {
	if ms <= 0 {
		return "-"
	}
	return time.UnixMilli(ms).Format("Jan 02 15:04")
}

func runHasArtifacts(run *gojenkins.PipelineRun) bool {
	return run != nil && run.URLs != nil && run.URLs["artifacts"] != nil
}
