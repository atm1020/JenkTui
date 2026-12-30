package myruns

import (
	"image/color"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/table"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Fixed column widths, each including a one-cell gutter. JOB takes whatever
// width remains.
const (
	buildFullWidth     = 10 // "#123456"
	buildCompactWidth  = 8  // "#12345"
	buildNarrowWidth   = 7  // "#1234"
	statusFullWidth    = 24 // icon + "Waiting for approval"
	statusCompactWidth = 16 // icon + "In progress" / "Not executed"
	statusIconWidth    = 3  // icon + gutter
	startedWidth       = 18 // "2006-01-02 15:04"
	durationWidth      = 13 // "1473min 43s"
	minJobWidth        = 16
	minTaggedNameWidth = 6 // job name cells kept next to the agent icon
)

var agentIconWidth = ansi.StringWidth(styles.AgentIcon)

// columns is the row layout for one inner width. A zero width hides the
// column.
type columns struct {
	job, build, status, started, duration int
	statusLabel                           bool
}

// layoutColumns fits the columns into innerW, narrowing and dropping the least
// critical metadata first until JOB keeps at least minJobWidth:
//  1. compact status + build (keeps all 5 columns down to ~80 cols)
//  2. drop duration
//  3. drop started
//  4. shrink status to icon-only and narrow build
//  5. drop build
//
// JOB and the status icon always stay.
func layoutColumns(innerW int) columns {
	c := columns{
		build:       buildFullWidth,
		status:      statusFullWidth,
		statusLabel: true,
		started:     startedWidth,
		duration:    durationWidth,
	}
	// Pointer on the left, one blank cell on the right.
	available := innerW - table.PointerWidth - 1
	for step := 0; step < 5 && available-c.fixed() < minJobWidth; step++ {
		switch step {
		case 0:
			c.status, c.build = statusCompactWidth, buildCompactWidth
		case 1:
			c.duration = 0
		case 2:
			c.started = 0
		case 3:
			c.status, c.statusLabel = statusIconWidth, false
			c.build = buildNarrowWidth
		case 4:
			c.build = 0
		}
	}
	c.job = max(1, available-c.fixed())
	return c
}

// memoColumns returns layoutColumns remembering the last width, which every
// visible row and the header share.
func memoColumns() func(int) columns {
	var c columns
	width := -1
	return func(innerW int) columns {
		if innerW != width {
			c, width = layoutColumns(innerW), innerW
		}
		return c
	}
}

func (c columns) fixed() int {
	return c.build + c.status + c.started + c.duration
}

// header returns the column labels aligned with renderRunRow's cells.
func (c columns) header() string {
	statusHeader := "STATUS"
	if !c.statusLabel {
		statusHeader = ""
	}
	parts := []string{
		strings.Repeat(" ", table.PointerWidth),
		cell("JOB", c.job),
		cell("BUILD", c.build),
		cell(statusHeader, c.status),
		cell("STARTED", c.started),
		cell("DURATION", c.duration),
	}
	return strings.Join(parts, "")
}

// cell fits s into a column of width cells, keeping the last cell as a
// gutter so neighbouring columns never touch. A zero width hides it.
func cell(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return table.PadRight(s, width-1) + " "
}

// renderRunRow draws one run record as a single line. Icons and spinner glyphs
// are rendered with r.Base rather than taken pre-styled from the theme, because
// a pre-styled icon ends with a reset that would cut a selected row's
// background highlight short.
func renderRunRow(rec store.RunRecord, r table.Row, c columns, spinnerFrame, triggeringID string) string {
	t := styles.GetTheme()
	base := r.Base
	subtle := base.Foreground(t.SubtleText)

	jobStyle := base
	if r.Selected {
		jobStyle = base.Foreground(t.FgBase).Bold(true)
	}
	jobCell := renderJobCell(rec, c.job, r, jobStyle)

	buildText := ""
	if rec.BuildID != "" {
		buildText = "#" + rec.BuildID
	}

	statusText := renderStatusCell(rec, base, c.statusLabel, spinnerFrame, triggeringID)

	startTime := ""
	if rec.StartTime > 0 {
		startTime = util.FormatStartTime(rec.StartTime)
	}

	duration := ""
	if rec.Duration > 0 {
		duration = util.FormatDuration(rec.Duration)
	}

	var b strings.Builder
	b.WriteString(r.Pointer())
	b.WriteString(jobCell)
	b.WriteString(r.Cell(subtle.Render(buildText), c.build))
	b.WriteString(r.Cell(statusText, c.status))
	b.WriteString(r.Cell(subtle.Render(startTime), c.started))
	b.WriteString(r.Cell(subtle.Render(duration), c.duration))
	return b.String()
}

// renderJobCell draws the job name. A run an agent started also carries
// styles.AgentIcon at the cell's right edge, next to its build number, so
// icons line up down the list. Only a cell too narrow for both drops it.
func renderJobCell(rec store.RunRecord, width int, r table.Row, nameStyle lipgloss.Style) string {
	nameW := max(0, width-1)
	taggedW := nameW - agentIconWidth - 1
	if rec.Actor != store.ActorAgent || taggedW < minTaggedNameWidth {
		return r.Cell(nameStyle.Render(ansi.Truncate(rec.JobName, nameW, "…")), width)
	}
	name := nameStyle.Render(ansi.Truncate(rec.JobName, taggedW, "…"))
	icon := r.Base.Foreground(styles.GetTheme().Info).Render(styles.AgentIcon)
	return r.Cell(name, taggedW+1) + r.Cell(icon, agentIconWidth+1)
}

func renderStatusCell(rec store.RunRecord, base lipgloss.Style, showLabel bool, spinnerFrame, triggeringID string) string {
	t := styles.GetTheme()
	triggering := spinnerFrame != "" && triggeringID != "" && rec.ID == triggeringID
	spinning := triggering || (spinnerFrame != "" && rec.Status.ShouldAnimate(rec.EndTime))

	var icon string
	if spinning {
		rawFrame := strings.TrimSpace(ansi.Strip(spinnerFrame))
		icon = base.Foreground(t.SpinnerColor).Bold(true).Render(rawFrame)
	} else {
		icon = statusGlyph(rec.Status, base)
	}

	if !showLabel {
		return icon
	}

	label := rec.Status.Label()
	if triggering {
		label = "Triggering"
	}
	return icon + base.Render(" "+label)
}

func statusGlyph(status buildstatus.PipelineStatus, base lipgloss.Style) string {
	t := styles.GetTheme()
	switch status.Outcome() {
	case buildstatus.OutcomeSuccess:
		return glyph(base, t.Success, styles.SuccessIcon)
	case buildstatus.OutcomeFailure:
		return glyph(base, t.Error, styles.FailureIcon)
	case buildstatus.OutcomeAborted, buildstatus.OutcomeNotBuilt:
		return glyph(base, t.Grey, styles.NotBuildedIcon)
	default:
		if status.IsActive(0) {
			return glyph(base, t.Warning, styles.WaitingIcon)
		}
		return glyph(base, t.Grey, styles.NotBuildedIcon)
	}
}

func glyph(base lipgloss.Style, fg color.Color, icon string) string {
	return base.Foreground(fg).Render(strings.TrimSpace(icon))
}
