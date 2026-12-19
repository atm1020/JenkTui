package folder

import (
	"fmt"
	"image/color"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/table"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

// child is one row of a container listing: a job, branch, or nested
// container.
type child struct {
	Class      string
	Name       string
	URL        string
	Color      string
	IsFavorite bool

	// ParentKind is the kind of container this row was listed from. A child's
	// own class doesn't always say what it is to the user: every branch of a
	// MultiBranch Pipeline is a plain WorkflowJob, so without knowing where
	// the row came from the whole page reads "Pipeline".
	ParentKind jobref.Kind

	// Buildable is nil when Jenkins did not report buildability at all —
	// which is the normal case for a container child (a nested Folder is not
	// a buildable thing), and must not be confused with the explicit false
	// that marks a disabled or orphaned job.
	Buildable           *bool
	HealthReport        []gojenkins.HealthReport
	LastSuccessfulBuild *gojenkins.BuildRef
	LastFailedBuild     *gojenkins.BuildRef
	LastBuild           *gojenkins.BuildRef
}

// Fixed column widths, each including a one-cell gutter. NAME takes whatever
// is left.
const (
	typeFullWidth   = 14 // icon + "Multibranch"
	typeIconWidth   = 4
	statusFullWidth = 13 // icon + "Not built"
	statusIconWidth = 3
	weatherWidth    = 4
	buildRefWidth   = 23 // "2006-01-02 15:04 #1234"
	durationWidth   = 15 // "LAST DURATION" header; values like "120min 59s"
	minNameWidth    = 16
)

// columns is the row layout for one inner width. A zero width hides the
// column.
type columns struct {
	typ, name, status, weather, success, failure, duration int
	typeLabel, statusLabel                                 bool
}

// layoutColumns fits the columns into innerW, dropping the least useful ones
// first until NAME keeps at least minNameWidth: last duration, last failure,
// the type label, last success, weather, and finally the status label. The
// status icon and the name always stay.
func layoutColumns(innerW int) columns {
	c := columns{
		typ: typeFullWidth, typeLabel: true,
		status: statusFullWidth, statusLabel: true,
		weather: weatherWidth, success: buildRefWidth, failure: buildRefWidth, duration: durationWidth,
	}
	// Pointer on the left, one blank cell on the right.
	available := innerW - table.PointerWidth - 1
	drops := []func(){
		func() { c.duration = 0 },
		func() { c.failure = 0 },
		func() { c.typ, c.typeLabel = typeIconWidth, false },
		func() { c.success = 0 },
		func() { c.weather = 0 },
		func() { c.status, c.statusLabel = statusIconWidth, false },
	}
	for _, drop := range drops {
		if available-c.fixed() >= minNameWidth {
			break
		}
		drop()
	}
	c.name = max(1, available-c.fixed())
	return c
}

func (c columns) fixed() int {
	return c.typ + c.status + c.weather + c.success + c.failure + c.duration
}

// header returns the column labels aligned with render's cells.
func (c columns) header() string {
	typeLabel := "TYPE"
	if !c.typeLabel {
		typeLabel = ""
	}
	parts := []string{
		strings.Repeat(" ", table.PointerWidth),
		cell(typeLabel, c.typ),
		cell("NAME", c.name),
		cell("STATUS", c.status),
		cell("W", c.weather),
		cell("LAST SUCCESS", c.success),
		cell("LAST FAILURE", c.failure),
		cell("LAST DURATION", c.duration),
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

// styledCell is cell for content that carries styling: padding is rendered
// with base so a selected row's background stays unbroken.
func styledCell(s string, width int, base lipgloss.Style) string {
	if width <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > width-1 {
		s = ansi.Truncate(s, width-1, "…")
	}
	return s + base.Render(strings.Repeat(" ", width-ansi.StringWidth(s)))
}

// render draws the row in one line. Icons are rendered from their raw glyphs
// with r.Base rather than taken pre-styled from the theme, because a
// pre-styled icon ends with a reset that would cut a selected row's
// background short.
func (d child) render(r table.Row, c columns) string {
	t := styles.GetTheme()
	base := r.Base
	subtle := base.Foreground(t.SubtleText)

	typeText := d.classIcon(base)
	if c.typeLabel {
		typeText += base.Render(" " + d.classLabel())
	}

	statusText := d.statusIcon(base)
	if c.statusLabel {
		statusText += base.Render(" " + d.statusLabel())
	}

	var b strings.Builder
	b.WriteString(r.Pointer())
	b.WriteString(styledCell(typeText, c.typ, base))
	b.WriteString(styledCell(d.renderName(base, r.Selected, c.name-1), c.name, base))
	b.WriteString(styledCell(statusText, c.status, base))
	b.WriteString(styledCell(d.weatherIcon(base), c.weather, base))
	b.WriteString(styledCell(subtle.Render(formatBuildRefTime(d.LastSuccessfulBuild)), c.success, base))
	b.WriteString(styledCell(subtle.Render(formatBuildRefTime(d.LastFailedBuild)), c.failure, base))
	b.WriteString(styledCell(subtle.Render(d.lastBuildDuration()), c.duration, base))
	return b.String()
}

// renderName draws the bookmark and name within width cells. The bare name
// is truncated and decorated first and the bookmark prepended after, since
// combining Strikethrough with pre-rendered nested ANSI in one Render call
// garbles the output.
func (d child) renderName(base lipgloss.Style, selected bool, width int) string {
	t := styles.GetTheme()
	bookmark := ""
	if d.IsFavorite {
		bookmark = base.Foreground(t.Info).Render(styles.BookmarkIcon)
	}
	name := ansi.Truncate(d.Name, max(0, width-ansi.StringWidth(bookmark)), "…")
	style := base
	switch {
	case d.isOrphaned():
		style = base.Foreground(t.SubtleText).Strikethrough(true)
	case selected:
		style = base.Foreground(t.FgBase).Bold(true)
	}
	return bookmark + style.Render(name)
}

// isOrphaned reports whether the row should render as struck-through/muted,
// i.e. a real pipeline job that Jenkins has explicitly marked non-buildable
// (an orphaned MultiBranch branch, or a manually-disabled job).
//
// Two things keep this from over-firing. Jenkins omits buildable entirely
// for kinds that are not buildable at all, so a nil value means "not
// applicable", never "disabled". And container children are excluded by
// class regardless, so a plain sub-folder never looks disabled.
func (d child) isOrphaned() bool {
	return d.Buildable != nil && !*d.Buildable && jobref.IsPipeline(d.Class)
}

// isBranch reports whether this row is a branch of a MultiBranch Pipeline.
// Jenkins models a branch as an ordinary WorkflowJob, so the only thing that
// distinguishes one is the container it was listed from.
func (d child) isBranch() bool {
	return d.ParentKind == jobref.KindMultiBranch && jobref.IsPipeline(d.Class)
}

func (d child) statusIcon(base lipgloss.Style) string {
	t := styles.GetTheme()
	jobColor := buildstatus.JobColor(d.Color)
	if jobColor.IsRunning() {
		return glyph(base, t.Warning, styles.WaitingIcon)
	}
	switch jobColor.Outcome() {
	case buildstatus.OutcomeSuccess:
		return glyph(base, t.Success, styles.SuccessIcon)
	case buildstatus.OutcomeFailure:
		return glyph(base, t.Error, styles.FailureIcon)
	case buildstatus.OutcomeNotBuilt:
		return glyph(base, t.Grey, styles.NotBuildedIcon)
	default:
		return glyph(base, t.Grey, styles.NotAvailable)
	}
}

func (d child) statusLabel() string {
	return buildstatus.JobColor(d.Color).Label()
}

// weatherIcon buckets a job's recent build-health score (0-100) into the
// same four-level scheme classic Jenkins uses. Jenkins can report several
// health reports for one job (build stability, test results, coverage, …);
// classic Jenkins shows the worst of them, since that is the one worth
// acting on. A job with no health data at all gets NotAvailable — "…" would
// misread as unstyled text at this width.
func (d child) weatherIcon(base lipgloss.Style) string {
	t := styles.GetTheme()
	if len(d.HealthReport) == 0 {
		return glyph(base, t.Grey, styles.NotAvailable)
	}
	score := d.HealthReport[0].Score
	for _, r := range d.HealthReport[1:] {
		score = min(score, r.Score)
	}
	switch {
	case score >= 80:
		return glyph(base, t.Warning, styles.SunnyIcon)
	case score >= 60:
		return glyph(base, t.Info, styles.OvercastIcon)
	case score >= 40:
		return glyph(base, t.Grey, styles.CloudyIcon)
	default:
		return glyph(base, t.Error, styles.ThunderStormIcon)
	}
}

func (d child) classIcon(base lipgloss.Style) string {
	t := styles.GetTheme()
	switch {
	case d.isBranch(), jobref.IsMultiBranch(d.Class):
		return glyph(base, t.Info, styles.BranchIcon)
	case jobref.IsFolder(d.Class):
		return glyph(base, t.Yellow, styles.FolderIcon)
	case jobref.IsPipeline(d.Class):
		return glyph(base, t.Grey, styles.WorkflowJobIcon)
	default:
		return base.Render("•")
	}
}

func (d child) classLabel() string {
	switch {
	case d.isBranch():
		return "Branch"
	case jobref.IsMultiBranch(d.Class):
		return "Multibranch"
	case jobref.IsFolder(d.Class):
		return "Folder"
	case jobref.IsPipeline(d.Class):
		return "Pipeline"
	case strings.Contains(d.Class, "FreeStyleProject"):
		return "Freestyle"
	default:
		return "Job"
	}
}

// lastBuildDuration renders the latest build's duration. Jenkins reports
// duration 0 for a build that is still running, so an in-progress job —
// which its animated color is what actually tells us — says Running
// instead of claiming it finished in 0ms.
func (d child) lastBuildDuration() string {
	if d.LastBuild == nil {
		return "N/A"
	}
	if buildstatus.JobColor(d.Color).IsRunning() {
		return "Running"
	}
	return util.FormatDuration(d.LastBuild.Duration)
}

func formatBuildRefTime(ref *gojenkins.BuildRef) string {
	if ref == nil {
		return "N/A"
	}
	return fmt.Sprintf("%s #%d", util.FormatStartTime(ref.Timestamp), ref.Number)
}

func glyph(base lipgloss.Style, fg color.Color, icon string) string {
	return base.Foreground(fg).Render(strings.TrimSpace(icon))
}
