// Package stagetimeline renders an Omaci-inspired Stage Timeline View for a
// stagegraph.Graph. Both the Build page and the Job page consume it so stage
// bars, parallel tree connectors, status icons, and time axes stay identical
// across screens.
package stagetimeline

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/charmbracelet/x/ansi"
)

const (
	MinBarWidth   = 6
	DurationWidth = 8
	GapWidth      = 2
)

// Options controls how a stage timeline is rendered.
type Options struct {
	Graph        stagegraph.Graph
	ContentWidth int
	// FocusedIdx is the navigable stage index to highlight, or < 0 for none.
	FocusedIdx int
	PulseView  string
	NowMillis  int64
}

// Render draws every stage and parallel branch on one shared horizontal time
// axis with tree connectors, status indicators, monospace block bars, a live
// `now` marker while running, and right-aligned durations.
func Render(opts Options) string {
	contentW := opts.ContentWidth
	if contentW <= 0 {
		contentW = 80
	}
	nameW, barW, durW := ColumnWidths(contentW)
	layout := stagegraph.ComputeTimeline(opts.Graph, barW, opts.NowMillis)

	t := styles.GetTheme()
	lines := make([]string, 0, len(layout.Rows)+2)
	tickCols := buildTickColSet(layout, barW)

	if barW >= MinBarWidth {
		lines = append(lines, renderAxisHeader(layout, nameW, barW, durW, t))
		lines = append(lines, renderHeaderDivider(contentW, nameW, tickCols, t))
	}

	var pulseRunes []rune
	if opts.PulseView != "" {
		pulseRunes = []rune(opts.PulseView)
	}
	for i := range layout.Rows {
		row := &layout.Rows[i]
		focused := opts.FocusedIdx >= 0 && row.Navigable && row.NavIndex == opts.FocusedIdx
		lines = append(lines, renderRow(row, layout, tickCols, contentW, nameW, barW, durW, focused, pulseRunes, t))
	}

	return strings.Join(lines, "\n")
}

// ColumnWidths computes the responsive stage-name, bar-track, and duration
// column widths for contentW.
func ColumnWidths(contentW int) (nameW, barW, durW int) {
	// Left fixed prefix: "▸ " (2) + status icon + " " (2) = 4 cells.
	const prefixW = 4
	durW = DurationWidth
	if contentW < 24 {
		durW = 6
	}

	switch {
	case contentW >= 100:
		nameW = clampInt(contentW*28/100, 22, 34)
	case contentW >= 70:
		nameW = clampInt(contentW*30/100, 16, 26)
	case contentW >= 40:
		nameW = clampInt(contentW*38/100, 12, 20)
	default:
		nameW = max(6, contentW-prefixW-durW-1)
	}

	barW = contentW - prefixW - nameW - GapWidth - durW - 1
	if barW < MinBarWidth {
		barW = 0
		nameW = max(4, contentW-prefixW-durW-1)
	}
	return nameW, barW, durW
}

// SummaryMeta summarizes navigable stages for a framed panel header's note and
// right count (e.g. "1 failed, 3 passed" and "4").
func SummaryMeta(nav []stagegraph.StageNode) (note, count string) {
	if len(nav) == 0 {
		return "", ""
	}
	var running, failed, paused, passed, pending int
	for _, st := range nav {
		act := st.Status.Activity(0)
		out := st.Status.Outcome()
		switch {
		case out == buildstatus.OutcomeFailure:
			failed++
		case act == buildstatus.ActivityRunning:
			running++
		case act == buildstatus.ActivityPaused:
			paused++
		case out == buildstatus.OutcomeSuccess:
			passed++
		default:
			pending++
		}
	}
	var parts []string
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if running > 0 {
		parts = append(parts, fmt.Sprintf("%d running", running))
	}
	if paused > 0 {
		parts = append(parts, fmt.Sprintf("%d paused", paused))
	}
	if pending > 0 {
		parts = append(parts, fmt.Sprintf("%d to come", pending))
	}
	if passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", passed))
	}
	return strings.Join(parts, ", "), fmt.Sprintf("%d", len(nav))
}

// NavigableStages extracts the navigable stages from flattened timeline rows.
func NavigableStages(rows []stagegraph.TimelineRow) []stagegraph.StageNode {
	var nav []stagegraph.StageNode
	for i := range rows {
		if rows[i].Navigable {
			nav = append(nav, rows[i].Node)
		}
	}
	return nav
}

// FocusedLineIndex returns the 0-based rendered line index of focusedIdx inside
// Render's output so a viewport can scroll it into view.
func FocusedLineIndex(g stagegraph.Graph, contentW, focusedIdx int) int {
	if focusedIdx < 0 {
		return 0
	}
	rows := stagegraph.Flatten(g)
	_, barW, _ := ColumnWidths(contentW)
	headerOffset := 0
	if barW >= MinBarWidth {
		// Axis label row + horizontal divider row.
		headerOffset = 2
	}
	for i := range rows {
		if rows[i].Navigable && rows[i].NavIndex == focusedIdx {
			return i + headerOffset
		}
	}
	return 0
}

func buildTickColSet(layout stagegraph.TimelineLayout, barW int) []bool {
	if barW <= 0 {
		return nil
	}
	cols := make([]bool, barW)
	for _, tick := range layout.Ticks {
		if tick.Label == "now" {
			continue
		}
		if tick.Col >= 0 && tick.Col < barW {
			cols[tick.Col] = true
		}
	}
	return cols
}

func renderHeaderDivider(contentW, nameW int, tickCols []bool, t *styles.Theme) string {
	rule := make([]rune, contentW)
	for i := range rule {
		rule[i] = '─'
	}
	barOffset := 4 + nameW + GapWidth
	for col, hasTick := range tickCols {
		if !hasTick {
			continue
		}
		pos := barOffset + col
		if pos >= 0 && pos < contentW {
			rule[pos] = '┬'
		}
	}
	return t.S().Base.Foreground(t.FaintBorder).Render(string(rule))
}

func renderAxisHeader(layout stagegraph.TimelineLayout, nameW, barW, durW int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	leftPad := 4 + nameW + GapWidth
	stageLabel := "  STAGE"
	if len(stageLabel) > leftPad {
		stageLabel = ansi.Truncate(stageLabel, leftPad, "")
	}
	left := subtle.Render(stageLabel + strings.Repeat(" ", max(0, leftPad-ansi.StringWidth(stageLabel))))

	// Lay out tick labels onto a rune canvas of exactly barW cells.
	axis := make([]rune, barW)
	for i := range axis {
		axis[i] = ' '
	}
	nowStart, nowEnd := -1, -1
	for _, tick := range layout.Ticks {
		runes := []rune(tick.Label)
		for j, r := range runes {
			pos := tick.Col + j
			if pos >= 0 && pos < barW {
				axis[pos] = r
			}
		}
		if tick.Label == "now" {
			nowStart = tick.Col
			nowEnd = min(barW, tick.Col+len(runes))
		}
	}

	var axisRendered string
	if nowStart >= 0 && nowEnd > nowStart {
		nowStyle := t.S().Base.Foreground(t.Warning).Bold(true)
		axisRendered = subtle.Render(string(axis[:nowStart])) +
			nowStyle.Render(string(axis[nowStart:nowEnd])) +
			subtle.Render(string(axis[nowEnd:]))
	} else {
		axisRendered = subtle.Render(string(axis))
	}

	durLabel := "DUR"
	durHeader := subtle.Render(strings.Repeat(" ", max(0, durW-len(durLabel))) + durLabel)

	return left + axisRendered + " " + durHeader
}

func renderRow(
	row *stagegraph.TimelineRow,
	layout stagegraph.TimelineLayout,
	tickCols []bool,
	contentW, nameW, barW, durW int,
	focused bool,
	pulseRunes []rune,
	t *styles.Theme,
) string {
	rowBase := t.S().Base
	if focused {
		rowBase = rowBase.Background(t.SelectedBackground)
	}

	pointer := rowBase.Render("  ")
	if focused {
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
	}

	// Place tree connectors before the status icon so parallel children hang
	// directly beneath their parent stage rather than behind a flat column of icons.
	labelColW := nameW + 2
	label := renderLabel(row, labelColW, focused, t)
	dur := renderDuration(row.Node, durW, focused, t)

	if barW < MinBarWidth {
		line := pointer + label + " " + dur
		return ansi.Truncate(line, contentW, "…")
	}

	track := renderTrack(row, layout, tickCols, barW, pulseRunes, t)
	return pointer + label + strings.Repeat(" ", GapWidth) + track + " " + dur
}

// middleTruncate keeps both the prefix and unique suffix (such as a Kubernetes
// pod hash) when a node name exceeds maxWidth cells.
func middleTruncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	width := ansi.StringWidth(s)
	if width <= maxWidth {
		return s
	}
	const ellipsis = "…"
	if maxWidth <= 1 {
		return ellipsis
	}
	remaining := maxWidth - 1
	headWidth := (remaining + 1) / 2
	tailWidth := remaining - headWidth
	head := ansi.Truncate(s, headWidth, "")
	tail := ansi.Cut(s, width-tailWidth, width)
	return head + ellipsis + tail
}

func stageNodeDisplay(node stagegraph.StageNode) (text string, isNamed bool) {
	if node.ExecNode != "" {
		return util.SanitizeDisplayText(node.ExecNode), true
	}
	if node.IsWrapper && node.IsGroup() {
		return "", false
	}
	activity := node.Status.Activity(0)
	if node.Status.Outcome() == buildstatus.OutcomeNotBuilt ||
		activity == buildstatus.ActivityQueued ||
		activity == buildstatus.ActivityPending {
		return "—", false
	}
	return "built-in", false
}

func renderLabel(row *stagegraph.TimelineRow, colW int, focused bool, t *styles.Theme) string {
	rowBase := t.S().Base
	if focused {
		rowBase = rowBase.Background(t.SelectedBackground)
	}

	prefix := row.TreePrefix
	prefixW := ansi.StringWidth(prefix)
	icon := statusIcon(row.Node.Status, focused, t)
	iconW := ansi.StringWidth(icon) + 1 // icon + trailing space

	availNameW := max(0, colW-prefixW-iconW)
	name := ansi.Truncate(util.SanitizeDisplayText(row.Node.Name), availNameW, "…")
	usedW := prefixW + iconW + ansi.StringWidth(name)
	pad := strings.Repeat(" ", max(0, colW-usedW))

	treeStyle := rowBase.Foreground(t.SubtleText)
	nameStyle := rowBase
	switch {
	case focused:
		nameStyle = nameStyle.Bold(true).Foreground(t.FgBase)
	case row.Node.IsWrapper && row.Node.IsGroup():
		nameStyle = nameStyle.Bold(true).Foreground(t.SubtleText)
	case row.Node.Status.Outcome() == buildstatus.OutcomeFailure:
		nameStyle = nameStyle.Foreground(t.Error)
	case row.Node.Status.Outcome() == buildstatus.OutcomeNotBuilt:
		nameStyle = nameStyle.Foreground(t.SubtleText)
	}

	return treeStyle.Render(prefix) + icon + rowBase.Render(" ") + nameStyle.Render(name) + rowBase.Render(pad)
}

func renderTrack(
	row *stagegraph.TimelineRow,
	layout stagegraph.TimelineLayout,
	tickCols []bool,
	barW int,
	pulseRunes []rune,
	t *styles.Theme,
) string {
	status := row.Node.Status
	activity := status.Activity(0)

	// Paused stages surface the explicit approval prompt so users immediately
	// see that Jenkins is waiting for input.
	if activity == buildstatus.ActivityPaused {
		label := "Waiting for approval"
		if barW >= len(label) {
			pad := strings.Repeat(" ", barW-len(label))
			return t.S().Base.Foreground(t.Warning).Render(label) + pad
		}
		return t.S().Base.Foreground(t.Warning).Render(ansi.Truncate(label, barW, "…"))
	}

	nowCol := -1
	if layout.Active && layout.NowCol >= 0 && layout.NowCol < barW {
		nowCol = layout.NowCol
	}

	if !row.HasBar || row.BarLen <= 0 {
		return renderGapSegment(0, barW, nowCol, tickCols, t)
	}

	barStart := clampInt(row.BarStart, 0, barW-1)
	barEnd := clampInt(barStart+row.BarLen, barStart+1, barW)

	var b strings.Builder
	b.WriteString(renderGapSegment(0, barStart, nowCol, tickCols, t))
	b.WriteString(renderBarSegment(row, barEnd-barStart, pulseRunes, t))
	b.WriteString(renderGapSegment(barEnd, barW, nowCol, tickCols, t))
	return b.String()
}

func renderGapSegment(from, to, nowCol int, tickCols []bool, t *styles.Theme) string {
	if to <= from {
		return ""
	}
	gridStyle := t.S().Base.Foreground(t.FaintBorder)
	nowStyle := t.S().Base.Foreground(t.Warning)

	var b strings.Builder
	spanStart := from
	flushSpaces := func(end int) {
		if end <= spanStart {
			return
		}
		b.WriteString(strings.Repeat(" ", end-spanStart))
	}

	for col := from; col < to; col++ {
		switch {
		case col == nowCol:
			flushSpaces(col)
			b.WriteString(nowStyle.Render("│"))
			spanStart = col + 1
		case col < len(tickCols) && tickCols[col]:
			flushSpaces(col)
			b.WriteString(gridStyle.Render("│"))
			spanStart = col + 1
		}
	}
	flushSpaces(to)
	return b.String()
}

func renderBarSegment(row *stagegraph.TimelineRow, width int, pulseRunes []rune, t *styles.Theme) string {
	if width <= 0 {
		return ""
	}
	status := row.Node.Status
	activity := status.Activity(0)
	outcome := status.Outcome()

	barColor := barColor(status, t)
	if row.Node.IsWrapper && row.Node.IsGroup() {
		// Group headings use a light rule so the half-block branch bars below stand out cleanly.
		glyph := "─"
		if activity == buildstatus.ActivityRunning {
			glyph = "╌"
		}
		return t.S().Base.Foreground(barColor).Render(strings.Repeat(glyph, width))
	}

	if activity == buildstatus.ActivityRunning {
		return t.S().Base.Foreground(barColor).Render(RunningBarPattern(width, pulseRunes))
	}

	// Lower half-block ("▄") leaves a 50% vertical gap between adjacent rows so
	// concurrent parallel bars never visually fuse into a single solid block.
	glyph := "▄"
	if outcome == buildstatus.OutcomeAborted || activity == buildstatus.ActivityQueued || activity == buildstatus.ActivityPending {
		glyph = "┄"
	}
	return t.S().Base.Foreground(barColor).Render(strings.Repeat(glyph, width))
}

// RunningBarPattern renders the animated lower-block pulse pattern for a
// running stage bar.
func RunningBarPattern(width int, pulseRunes []rune) string {
	if width <= 0 {
		return ""
	}
	if len(pulseRunes) == 0 {
		return strings.Repeat("▄", width)
	}
	var b strings.Builder
	b.Grow(width * 3)
	for i := range width {
		b.WriteRune(separatedPulseRune(pulseRunes[i%len(pulseRunes)]))
	}
	return b.String()
}

// separatedPulseRune maps full-height pulse glyphs onto lower-block heights
// (max 5/8 cell) so concurrently running parallel rows stay visually separated.
func separatedPulseRune(r rune) rune {
	switch r {
	case '█':
		return '▅'
	case '▓':
		return '▄'
	case '▒':
		return '▃'
	case '░':
		return '▂'
	default:
		return '▄'
	}
}

func barColor(status buildstatus.PipelineStatus, t *styles.Theme) color.Color {
	activity := status.Activity(0)
	outcome := status.Outcome()
	switch {
	case outcome == buildstatus.OutcomeFailure:
		return t.Error
	case activity == buildstatus.ActivityRunning:
		return t.Running
	case activity == buildstatus.ActivityPaused, outcome == buildstatus.OutcomeUnstable:
		return t.Warning
	case outcome == buildstatus.OutcomeSuccess:
		return t.Success
	case outcome == buildstatus.OutcomeAborted:
		return t.Grey
	default:
		return t.SubtleText
	}
}

func statusIcon(status buildstatus.PipelineStatus, focused bool, t *styles.Theme) string {
	base := t.S().Base
	if focused {
		base = base.Background(t.SelectedBackground)
	}
	activity := status.Activity(0)
	outcome := status.Outcome()
	switch {
	case outcome == buildstatus.OutcomeFailure:
		return base.Foreground(t.Error).Render(styles.FailureIcon)
	case activity == buildstatus.ActivityRunning:
		return base.Foreground(t.Running).Render(styles.WaitingIcon)
	case activity == buildstatus.ActivityPaused:
		return base.Foreground(t.Warning).Render(styles.WaitingIcon)
	case outcome == buildstatus.OutcomeUnstable:
		return base.Foreground(t.Warning).Render(styles.WaitingIcon)
	case outcome == buildstatus.OutcomeSuccess:
		return base.Foreground(t.Success).Render(styles.SuccessIcon)
	case outcome == buildstatus.OutcomeAborted:
		return base.Foreground(t.Grey).Render(styles.NotBuildedIcon)
	case outcome == buildstatus.OutcomeNotBuilt:
		return base.Foreground(t.Grey).Render(styles.NotBuildedIcon)
	default:
		return base.Foreground(t.Grey).Render(styles.UknownStateIcon)
	}
}

func renderDuration(node stagegraph.StageNode, durW int, focused bool, t *styles.Theme) string {
	var text string
	if node.Status.Outcome() == buildstatus.OutcomeNotBuilt {
		text = "-"
	} else {
		text = util.FormatDuration(node.DurationMillis)
	}
	if ansi.StringWidth(text) > durW {
		text = ansi.Truncate(text, durW, "…")
	}
	padded := strings.Repeat(" ", max(0, durW-ansi.StringWidth(text))) + text
	style := t.S().Base.Foreground(t.SubtleText)
	if focused {
		style = style.Foreground(t.FgBase).Bold(true)
	}
	return style.Render(padded)
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
