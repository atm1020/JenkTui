// Package dialogshell renders JenkTui's shared framed modal dialog shell.
//
// Dialogs built on this package share the app's rounded titled frame language
// (matching block.RenderFrame) while adding modal-specific ergonomics:
// consistent width/height clamping, subtle horizontal section dividers,
// footer key-hint rows, and a shared popup surface configured centrally via
// styles.Theme.DialogBackground (transparent by default so the terminal's
// OSC 11 canvas shines through uniformly across all popups).
package dialogshell

import (
	"fmt"
	"image/color"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	// HorizontalPadding is the left and right cell inset applied to padded
	// dialog sections.
	HorizontalPadding = 2
	// HorizontalFrame is the total horizontal chrome for a padded section:
	// left border (1) + left padding (2) + right padding (2) + right border (1).
	HorizontalFrame = 2 + HorizontalPadding*2
	// VerticalFrame is the top and bottom border rows.
	VerticalFrame = 2
	// MinWidth is the smallest outer width that can render rounded corners and
	// an interior column.
	MinWidth = 4
)

// Hint is a single keybinding hint rendered in the dialog footer row.
type Hint struct {
	Key  string
	Desc string
}

// Section is one vertical content block inside a framed dialog. Adjacent
// sections are separated by a subtle horizontal divider unless OmitDivider is
// set.
type Section struct {
	Body string
	// FullWidth renders Body across the full inner width without horizontal
	// inset padding (useful for full-width selectable list rows).
	FullWidth bool
	// OmitDivider suppresses the horizontal divider immediately above this
	// section.
	OmitDivider bool
	// Pinned marks a section as essential (such as action buttons or security
	// warnings). When height clamping trims overflow, unpinned sections yield
	// rows first so pinned sections remain visible.
	Pinned bool
}

// Options configures a framed modal dialog shell.
type Options struct {
	// Title is embedded on the left of the top rounded border.
	Title string
	// Note is an optional secondary label beside Title on the top border.
	Note string
	// Subtitle is an optional right-aligned label on the top border. Plain
	// strings render in SubtleText; pre-styled strings keep their foreground
	// colors on the shared dialog surface.
	Subtitle string
	// BottomRight is an optional right-aligned readout on the bottom border.
	BottomRight string

	// Width is the desired outer width (borders included). When <= 0, the shell
	// sizes to its content and clamps using WindowWidth.
	Width int
	// Height is an optional fixed outer height (borders included). When <= 0,
	// the dialog sizes to its content, clamped by MaxHeight or WindowHeight.
	Height int
	// MaxHeight optionally caps the outer height (borders included) when Height
	// is <= 0.
	MaxHeight int
	// WindowWidth clamps natural outer width via ClampWidth when Width <= 0.
	WindowWidth int
	// WindowHeight caps outer height to fit above the footer when Height <= 0
	// and MaxHeight <= 0.
	WindowHeight int

	// AccentColor overrides the border and title accent color. Defaults to the
	// active theme's StageFocusedBorder.
	AccentColor color.Color

	// FooterHints renders a subtle divider and formatted key-hint row at the
	// bottom of the dialog when non-empty.
	FooterHints []Hint
}

// Width returns the standard modal outer width for a window width.
func Width(windowWidth int) int {
	return max(MinWidth, styles.DialogWidth(windowWidth))
}

// Height returns the standard modal outer height for a window height.
func Height(windowHeight int) int {
	return max(3, styles.DialogHeight(windowHeight))
}

// ClampWidth fits a content-driven dialog's natural outer width into the shared
// modal bounds for windowWidth.
func ClampWidth(naturalOuterWidth, windowWidth int) int {
	return max(MinWidth, styles.ClampDialogWidth(naturalOuterWidth, windowWidth))
}

// InnerWidth returns the cell width between the left and right frame borders.
func InnerWidth(outerWidth int) int {
	return max(MinWidth, outerWidth) - 2
}

// EffectivePadX returns the horizontal cell inset applied to padded sections
// inside a frame with innerW interior columns. Callers rendering FullWidth
// sections (such as selectable list rows) can use this to align text with
// padded sections.
func EffectivePadX(innerW int) int {
	if innerW >= HorizontalPadding*2+1 {
		return HorizontalPadding
	}
	return max(0, (innerW-1)/2)
}

// ContentWidth returns the cell width available inside a padded section.
func ContentWidth(outerWidth int) int {
	return max(1, outerWidth-HorizontalFrame)
}

// RowLayout holds the derived width metrics for dialogs that render FullWidth
// list rows aligned with padded sections.
type RowLayout struct {
	OuterW   int
	InnerW   int
	PadX     int
	ContentW int
}

// NewRowLayout computes row layout metrics for outerW.
func NewRowLayout(outerW int) RowLayout {
	innerW := InnerWidth(outerW)
	padX := EffectivePadX(innerW)
	return RowLayout{
		OuterW:   outerW,
		InnerW:   innerW,
		PadX:     padX,
		ContentW: max(1, innerW-padX*2),
	}
}

// PadRow pads a styled row body to the full interior width using base.
func (l RowLayout) PadRow(body string, base lipgloss.Style) string {
	left := base.Render(strings.Repeat(" ", l.PadX))
	rightW := max(0, l.InnerW-l.PadX-ansi.StringWidth(body))
	return left + body + base.Render(strings.Repeat(" ", rightW))
}

// ClampScroll clamps cursor and viewport scroll offset for a list of count
// items with at most limit visible rows.
func ClampScroll(cursor, offset, count, limit int) (int, int) {
	if count == 0 {
		return 0, 0
	}
	limit = max(1, limit)
	cursor = min(max(0, cursor), count-1)
	if cursor < offset {
		offset = cursor
	}
	if cursor >= offset+limit {
		offset = cursor - limit + 1
	}
	maxOffset := max(0, count-limit)
	offset = min(max(0, offset), maxOffset)
	return cursor, offset
}

// ApplyScrollKey updates a vertical scroll offset for common scroll navigation
// keys (j/k/arrows, pgup/pgdown, home/g, end/G).
func ApplyScrollKey(offset, maxOff, page int, keyStr string) int {
	if maxOff <= 0 {
		return offset
	}
	switch keyStr {
	case "down", "j":
		return min(maxOff, offset+1)
	case "up", "k":
		return max(0, offset-1)
	case "pgdown":
		return min(maxOff, offset+page)
	case "pgup":
		return max(0, offset-page)
	case "home", "g":
		return 0
	case "end", "G":
		return maxOff
	default:
		return offset
	}
}

// InputListBudget computes whether a filter input and its divider fit inside an
// overlay dialog for windowHeight, along with the visible list row limit.
func InputListBudget(windowHeight, total int) (showInput, showDivider bool, rowLimit int) {
	if windowHeight <= 0 {
		return true, true, max(1, total)
	}
	maxInnerH := max(1, MaxOverlayHeight(windowHeight)-VerticalFrame)
	switch {
	case maxInnerH >= 5:
		return true, true, BodyHeightBudget(windowHeight, 2, true)
	case maxInnerH >= 2:
		return true, false, 1
	default:
		return false, false, 1
	}
}

// MaxOverlayHeight returns the maximum outer height that fits inside an overlay
// positioned at row 2 without colliding with the bottom footer bar. Returns 0
// when windowHeight <= 0 (unmeasured).
func MaxOverlayHeight(windowHeight int) int {
	if windowHeight <= 0 {
		return 0
	}
	return max(3, windowHeight-3)
}

// BodyHeightBudget returns the number of body rows available inside an overlay
// dialog for windowHeight after subtracting frame borders, optional footer
// chrome, reservedRows from other sections (including their dividers), and the
// top/bottom breathing rows added by padBodyVertically when enough vertical
// space remains. Returns 0 when windowHeight <= 0 (unmeasured).
func BodyHeightBudget(windowHeight, reservedRows int, hasFooter bool) int {
	if windowHeight <= 0 {
		return 0
	}
	maxInnerH := max(1, MaxOverlayHeight(windowHeight)-VerticalFrame)
	reserved := max(0, reservedRows)
	if hasFooter {
		switch {
		case maxInnerH >= 4:
			reserved += 2 // footer divider + hint row
		case maxInnerH == 3:
			reserved++ // footer hint row without divider
		}
	}
	remaining := maxInnerH - reserved
	// Reserve padBodyVertically's top/bottom breathing rows once the viewport
	// is roomy enough that padding will not crowd out multi-line content.
	if remaining >= 6 {
		remaining -= 2
	}
	return max(1, remaining)
}

// Surface returns a base style configured with the active theme's general
// dialog surface background (transparent when DialogBackground is nil) and
// primary text foreground.
func Surface() lipgloss.Style {
	t := styles.GetTheme()
	s := t.S().Base
	if t.DialogBackground != nil {
		s = s.Background(t.DialogBackground)
	}
	return s
}

// Muted returns a subtle text style on the active theme's shared dialog surface.
func Muted() lipgloss.Style {
	t := styles.GetTheme()
	return Surface().Foreground(t.SubtleText)
}

// Divider renders a subtle horizontal rule spanning innerW cells on the active
// theme's shared dialog surface.
func Divider(innerW int) string {
	if innerW <= 0 {
		return ""
	}
	t := styles.GetTheme()
	return Surface().
		Foreground(t.FaintBorder).
		Render(strings.Repeat("─", innerW))
}

// WrapText wraps text on word boundaries to width cells, hard-wrapping any
// unbreakable token longer than width while preserving explicit newlines.
func WrapText(text string, width int) string {
	if width <= 0 || text == "" {
		return text
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	wrapped := ansi.Wordwrap(normalized, width, "")
	return ansi.Wrap(wrapped, width, "")
}

// HintsFromBindings converts enabled Bubble Tea key bindings into footer hints.
func HintsFromBindings(bindings []key.Binding) []Hint {
	hints := make([]Hint, 0, len(bindings))
	for _, b := range bindings {
		if !b.Enabled() {
			continue
		}
		h := b.Help()
		if strings.TrimSpace(h.Key) == "" && strings.TrimSpace(h.Desc) == "" {
			continue
		}
		hints = append(hints, Hint{Key: h.Key, Desc: h.Desc})
	}
	return hints
}

// FormatHints formats hints into a single styled line that fits within
// maxWidth cells. Complete hints are packed greedily so trailing hints are
// never awkwardly cut mid-word when earlier ones fit.
func FormatHints(hints []Hint, maxWidth int) string {
	if maxWidth <= 0 || len(hints) == 0 {
		return ""
	}
	labels := make([]string, 0, len(hints))
	for _, h := range hints {
		k := strings.TrimSpace(h.Key)
		d := strings.TrimSpace(h.Desc)
		switch {
		case k != "" && d != "":
			labels = append(labels, k+" "+d)
		case k != "":
			labels = append(labels, k)
		case d != "":
			labels = append(labels, d)
		}
	}
	if len(labels) == 0 {
		return ""
	}

	const sepText = " · "
	sepW := ansi.StringWidth(sepText)

	chosen := make([]string, 0, len(labels))
	used := 0
	for _, label := range labels {
		w := ansi.StringWidth(label)
		need := w
		if len(chosen) > 0 {
			need += sepW
		}
		if used+need <= maxWidth {
			chosen = append(chosen, label)
			used += need
		}
	}
	if len(chosen) == 0 {
		chosen = append(chosen, ansi.Truncate(labels[0], maxWidth, "…"))
	}

	t := styles.GetTheme()
	surface := Surface()
	hintStyle := surface.Foreground(t.SubtleText)
	sepStyle := surface.Foreground(t.FaintBorder)
	sep := sepStyle.Render(sepText)

	var b strings.Builder
	for i, label := range chosen {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(hintStyle.Render(label))
	}
	return b.String()
}

type bodyRow struct {
	text      string
	padX      int
	isDivider bool
}

type sectionBlock struct {
	rows        []bodyRow
	pinned      bool
	omitDivider bool
	padX        int
}

// Render draws a framed modal dialog around sections using the active theme's
// shared dialog surface background (transparent when DialogBackground is nil),
// rounded titled border, subtle section dividers, and optional footer key hints.
func Render(opts Options, sections ...Section) string {
	t := styles.GetTheme()
	accent := opts.AccentColor
	if accent == nil {
		accent = t.StageFocusedBorder
	}

	outerW := resolveOuterWidth(opts, sections)
	innerW := InnerWidth(outerW)
	padX := EffectivePadX(innerW)
	contentW := max(1, innerW-padX*2)

	surface := Surface()
	borderStyle := surface.Foreground(accent)
	titleStyle := surface.Foreground(accent).Bold(true)
	noteStyle := surface.Foreground(t.SubtleText)
	divLine := Divider(innerW)

	var bgSeq, surfaceSeq string
	space := " "
	blankRow := strings.Repeat(" ", innerW)
	if bg := t.DialogBackground; bg != nil {
		bgSeq = sgrBg(bg)
		surfaceSeq = sgrSurface(t.FgBase, bg)
		space = lipgloss.NewStyle().Background(bg).Render(" ")
		blankRow = surfaceSeq + strings.Repeat(" ", innerW) + "\x1b[m"
	}

	topLine := renderTopBorder(
		innerW,
		flattenSingleLine(opts.Title),
		flattenSingleLine(opts.Note),
		flattenSingleLine(opts.Subtitle),
		borderStyle, titleStyle, noteStyle, space, surfaceSeq, bgSeq,
	)

	blocks := make([]sectionBlock, 0, len(sections))
	for _, sec := range sections {
		secPad := padX
		if sec.FullWidth {
			secPad = 0
		}
		normalized := strings.ReplaceAll(sec.Body, "\r\n", "\n")
		lines := strings.Split(normalized, "\n")
		secRows := make([]bodyRow, 0, len(lines))
		for _, line := range lines {
			secRows = append(secRows, bodyRow{text: line, padX: secPad})
		}
		blocks = append(blocks, sectionBlock{
			rows:        secRows,
			pinned:      sec.Pinned,
			omitDivider: sec.OmitDivider,
			padX:        secPad,
		})
	}

	footerLine := FormatHints(opts.FooterHints, contentW)
	rows := clampAndPadSections(blocks, footerLine, padX, innerW, contentW, opts)

	leftBar := borderStyle.Render("│")
	rightBar := borderStyle.Render("│")

	out := make([]string, 0, len(rows)+2)
	out = append(out, topLine)
	for _, r := range rows {
		switch {
		case r.isDivider:
			out = append(out, leftBar+divLine+rightBar)
		case r.text == "":
			out = append(out, leftBar+blankRow+rightBar)
		default:
			out = append(out, leftBar+paintLine(r.text, innerW, r.padX, surfaceSeq, bgSeq)+rightBar)
		}
	}
	out = append(out, renderBottomBorder(
		innerW,
		flattenSingleLine(opts.BottomRight),
		borderStyle, noteStyle, space, surfaceSeq, bgSeq,
	))
	return strings.Join(out, "\n")
}

func resolveOuterWidth(opts Options, sections []Section) int {
	if opts.Width > 0 {
		return max(MinWidth, opts.Width)
	}
	natural := MinWidth
	for _, sec := range sections {
		frame := HorizontalFrame
		if sec.FullWidth {
			frame = 2
		}
		normalized := strings.ReplaceAll(sec.Body, "\r\n", "\n")
		for line := range strings.SplitSeq(normalized, "\n") {
			if w := ansi.StringWidth(line) + frame; w > natural {
				natural = w
			}
		}
	}
	return ClampWidth(natural, opts.WindowWidth)
}

func clampAndPadSections(blocks []sectionBlock, footerLine string, padX, innerW, contentW int, opts Options) []bodyRow {
	hasFooter := footerLine != ""
	var maxInnerH int
	var fixedInnerH int

	if opts.Height > 0 {
		fixedInnerH = max(1, opts.Height-VerticalFrame)
		maxInnerH = fixedInnerH
	} else {
		capH := opts.MaxHeight
		if capH <= 0 && opts.WindowHeight > 0 {
			capH = MaxOverlayHeight(opts.WindowHeight)
		}
		if capH > 0 {
			maxInnerH = max(1, capH-VerticalFrame)
		}
	}

	var footerRows []bodyRow
	if hasFooter {
		footerRows = []bodyRow{
			{isDivider: true},
			{text: footerLine, padX: padX},
		}
	}

	body := flattenBlocks(blocks, true)
	paddedBody := padBodyVertically(body)
	if maxInnerH == 0 || len(paddedBody)+len(footerRows) <= maxInnerH {
		return assembleWithPadding(paddedBody, footerRows, fixedInnerH)
	}

	// Pass 1: shed decorative leading/trailing blank rows from unpinned
	// sections before trimming any real text.
	trimmed := make([]sectionBlock, len(blocks))
	copy(trimmed, blocks)
	for i := range trimmed {
		if !trimmed[i].pinned {
			trimmed[i].rows = trimBlankPadding(trimmed[i].rows)
		}
	}
	body = flattenBlocks(trimmed, true)
	if len(body)+len(footerRows) <= maxInnerH {
		return assembleWithPadding(body, footerRows, fixedInnerH)
	}

	// Pass 2: reserve space for pinned sections first, then footer hints, then
	// distribute remaining rows to unpinned sections with explicit overflow
	// indicators when content is clipped.
	pinnedOnly := pinnedBlocks(trimmed)
	pinnedRows := flattenBlocks(pinnedOnly, true)
	pinnedDividers := true
	if len(pinnedRows) > maxInnerH {
		pinnedRows = flattenBlocks(pinnedOnly, false)
		pinnedDividers = false
	}
	pinnedCost := len(pinnedRows)

	switch {
	case pinnedCost+len(footerRows) <= maxInnerH:
		// Keep full footer (divider + hint row).
	case hasFooter && pinnedCost+1 <= maxInnerH:
		// Drop footer divider so pinned sections and hint row both fit.
		footerRows = footerRows[1:]
	default:
		// Pinned sections (e.g. HTML sensitivity warnings or action buttons)
		// take precedence over footer hints on impossibly tiny terminals.
		footerRows = nil
	}

	if pinnedCost > maxInnerH {
		clippedPinned := clipRowsWithEllipsis(pinnedRows, maxInnerH, innerW, contentW)
		return assembleWithPadding(clippedPinned, nil, fixedInnerH)
	}

	availForUnpinned := maxInnerH - pinnedCost - len(footerRows)
	hasUnpinned := false
	for _, b := range trimmed {
		if !b.pinned && len(b.rows) > 0 {
			hasUnpinned = true
			break
		}
	}

	if !hasUnpinned || availForUnpinned <= 0 {
		return assembleWithPadding(pinnedRows, footerRows, fixedInnerH)
	}

	// Count divider overhead introduced when both unpinned and pinned blocks
	// are rendered together.
	includeDividers := pinnedDividers
	extraDividers := countExtraDividers(trimmed, includeDividers)
	unpinnedBudget := availForUnpinned - extraDividers
	if unpinnedBudget <= 0 {
		includeDividers = false
		unpinnedBudget = availForUnpinned
	}

	fitted := fitUnpinnedBlocks(trimmed, unpinnedBudget, innerW, contentW)
	body = flattenBlocks(fitted, includeDividers)
	if len(body)+len(footerRows) > maxInnerH {
		body = flattenBlocks(fitted, false)
	}
	return assembleWithPadding(body, footerRows, fixedInnerH)
}

func assembleWithPadding(body, footerRows []bodyRow, fixedInnerH int) []bodyRow {
	total := len(body) + len(footerRows)
	out := make([]bodyRow, 0, max(total, fixedInnerH))
	out = append(out, body...)
	if fixedInnerH > total {
		for range fixedInnerH - total {
			out = append(out, bodyRow{})
		}
	}
	out = append(out, footerRows...)
	if len(out) == 0 {
		out = append(out, bodyRow{})
	}
	return out
}

func padBodyVertically(rows []bodyRow) []bodyRow {
	if len(rows) == 0 {
		return rows
	}
	needTop := !rows[0].isDivider && rows[0].text != ""
	needBottom := !rows[len(rows)-1].isDivider && rows[len(rows)-1].text != ""
	if !needTop && !needBottom {
		return rows
	}
	out := make([]bodyRow, 0, len(rows)+2)
	if needTop {
		out = append(out, bodyRow{})
	}
	out = append(out, rows...)
	if needBottom {
		out = append(out, bodyRow{})
	}
	return out
}

func flattenBlocks(blocks []sectionBlock, includeDividers bool) []bodyRow {
	var out []bodyRow
	emitted := false
	for _, b := range blocks {
		if len(b.rows) == 0 {
			continue
		}
		if emitted && includeDividers && !b.omitDivider {
			out = append(out, bodyRow{isDivider: true})
		}
		out = append(out, b.rows...)
		emitted = true
	}
	return out
}

func pinnedBlocks(blocks []sectionBlock) []sectionBlock {
	var out []sectionBlock
	for _, b := range blocks {
		if b.pinned && len(b.rows) > 0 {
			out = append(out, b)
		}
	}
	return out
}

func trimBlankPadding(rows []bodyRow) []bodyRow {
	start := 0
	for start < len(rows) && rows[start].text == "" {
		start++
	}
	end := len(rows)
	for end > start && rows[end-1].text == "" {
		end--
	}
	if start == end {
		if len(rows) > 0 {
			return rows[:1]
		}
		return nil
	}
	return rows[start:end]
}

// countExtraDividers returns how many additional divider rows appear when
// unpinned blocks are rendered alongside pinned blocks, compared to rendering
// pinned blocks alone.
func countExtraDividers(blocks []sectionBlock, includeDividers bool) int {
	if !includeDividers {
		return 0
	}
	allDivs := 0
	emittedAll := false
	pinnedDivs := 0
	emittedPinned := false
	for _, b := range blocks {
		if len(b.rows) == 0 {
			continue
		}
		if emittedAll && !b.omitDivider {
			allDivs++
		}
		emittedAll = true
		if b.pinned {
			if emittedPinned && !b.omitDivider {
				pinnedDivs++
			}
			emittedPinned = true
		}
	}
	return max(0, allDivs-pinnedDivs)
}

func fitUnpinnedBlocks(blocks []sectionBlock, budget, innerW, contentW int) []sectionBlock {
	out := make([]sectionBlock, len(blocks))
	copy(out, blocks)

	totalUnpinned := 0
	for _, b := range out {
		if !b.pinned {
			totalUnpinned += len(b.rows)
		}
	}
	if totalUnpinned <= budget {
		return out
	}

	remaining := budget
	lastKeptIdx := -1
	hiddenRows := 0
	for i := range out {
		if out[i].pinned {
			continue
		}
		n := len(out[i].rows)
		if remaining <= 0 {
			hiddenRows += n
			out[i].rows = nil
			continue
		}
		if n <= remaining {
			remaining -= n
			lastKeptIdx = i
			continue
		}
		hiddenRows += n - remaining
		out[i].rows = append([]bodyRow(nil), out[i].rows[:remaining]...)
		remaining = 0
		lastKeptIdx = i
	}

	if lastKeptIdx >= 0 && hiddenRows > 0 {
		b := &out[lastKeptIdx]
		maxW := contentW
		if b.padX == 0 {
			maxW = innerW
		}
		if len(b.rows) >= 2 {
			// Replace the last kept row with a muted overflow indicator so
			// truncation is always explicit rather than silent.
			hiddenCount := hiddenRows + 1
			overflowStyle := Muted().Italic(true)
			b.rows[len(b.rows)-1] = bodyRow{
				text: overflowStyle.Render(ansi.Truncate(moreLinesLabel(hiddenCount), maxW, "…")),
				padX: b.padX,
			}
		} else if len(b.rows) == 1 {
			b.rows[0] = truncateRowWithEllipsis(b.rows[0], maxW)
		}
	}
	return out
}

func clipRowsWithEllipsis(rows []bodyRow, maxRows, innerW, contentW int) []bodyRow {
	if maxRows <= 0 || len(rows) <= maxRows {
		return rows
	}
	out := append([]bodyRow(nil), rows[:maxRows]...)
	last := out[maxRows-1]
	maxW := contentW
	if last.padX == 0 {
		maxW = innerW
	}
	out[maxRows-1] = truncateRowWithEllipsis(last, maxW)
	return out
}

func truncateRowWithEllipsis(row bodyRow, maxW int) bodyRow {
	if row.isDivider || maxW <= 0 {
		return row
	}
	if ansi.StringWidth(row.text) >= maxW {
		row.text = ansi.Truncate(row.text, maxW, "…")
	} else {
		row.text += "…"
	}
	return row
}

func moreLinesLabel(n int) string {
	if n == 1 {
		return "… (1 more line)"
	}
	return fmt.Sprintf("… (%d more lines)", n)
}

func renderTopBorder(
	innerW int,
	title, note, subtitle string,
	borderStyle, titleStyle, noteStyle lipgloss.Style,
	space, surfaceSeq, bgSeq string,
) string {
	const lead = 1

	// Title takes priority over optional note and right-aligned subtitle so
	// important dialog headlines (e.g. error titles) are never truncated to
	// preserve decorative right-edge labels on narrow modals.
	var leftPart string
	leftW := 0
	maxTitleArea := innerW - lead - 1 // leave at least 1 trailing rule
	if title != "" && maxTitleArea >= 3 {
		tText := ansi.Truncate(title, max(0, maxTitleArea-2), "…")
		leftPart = space + titleStyle.Render(tText) + space
		leftW = ansi.StringWidth(leftPart)
	}

	var rightPart string
	rightW := 0
	if subtitle != "" {
		// Reserve at least 1 middle rule and 1 trailing rule.
		maxRight := innerW - lead - leftW - 2
		if maxRight >= 3 {
			r := subtitle
			if ansi.StringWidth(r) > maxRight-2 {
				r = ansi.Truncate(r, max(0, maxRight-2), "…")
			}
			if ansi.StringWidth(r) > 0 {
				styledR := styleBorderLabel(r, noteStyle, surfaceSeq, bgSeq)
				rightPart = space + styledR + space
				rightW = ansi.StringWidth(rightPart)
			}
		}
	}

	if title != "" && note != "" {
		trailReserve := 1
		if rightW > 0 {
			trailReserve = 2 // 1 middle rule + 1 trailing rule
		}
		rem := innerW - lead - leftW - rightW - trailReserve - 3 // "─ " + note + " "
		if rem >= 3 {
			nText := ansi.Truncate(note, rem, "…")
			leftPart += borderStyle.Render("─") + space + noteStyle.Render(nText) + space
			leftW = ansi.StringWidth(leftPart)
		}
	}

	trail := 0
	if rightW > 0 {
		trail = 1
	}
	mid := innerW - lead - leftW - rightW - trail
	if mid < 0 {
		mid = 0
		trail = max(0, innerW-lead-leftW-rightW)
	}

	var b strings.Builder
	b.WriteString(borderStyle.Render("╭" + strings.Repeat("─", lead)))
	b.WriteString(leftPart)
	if mid > 0 {
		b.WriteString(borderStyle.Render(strings.Repeat("─", mid)))
	}
	b.WriteString(rightPart)
	if trail > 0 {
		b.WriteString(borderStyle.Render(strings.Repeat("─", trail)))
	}
	b.WriteString(borderStyle.Render("╮"))
	return b.String()
}

func renderBottomBorder(
	innerW int,
	right string,
	borderStyle, noteStyle lipgloss.Style,
	space, surfaceSeq, bgSeq string,
) string {
	if right == "" || innerW < 4 {
		return borderStyle.Render("╰" + strings.Repeat("─", innerW) + "╯")
	}
	maxContent := innerW - 4
	r := right
	if ansi.StringWidth(r) > maxContent {
		r = ansi.Truncate(r, max(0, maxContent), "…")
	}
	if ansi.StringWidth(r) == 0 {
		return borderStyle.Render("╰" + strings.Repeat("─", innerW) + "╯")
	}
	styledR := styleBorderLabel(r, noteStyle, surfaceSeq, bgSeq)
	rightPart := space + styledR + space
	lead := innerW - ansi.StringWidth(rightPart) - 1
	if lead < 1 {
		return borderStyle.Render("╰" + strings.Repeat("─", innerW) + "╯")
	}
	var b strings.Builder
	b.WriteString(borderStyle.Render("╰" + strings.Repeat("─", lead)))
	b.WriteString(rightPart)
	b.WriteString(borderStyle.Render("─╯"))
	return b.String()
}

func styleBorderLabel(label string, noteStyle lipgloss.Style, surfaceSeq, bgSeq string) string {
	if !strings.Contains(label, "\x1b[") {
		return noteStyle.Render(label)
	}
	if surfaceSeq == "" && bgSeq == "" {
		return label
	}
	painted, _ := injectSurfaceBg(label, surfaceSeq, bgSeq)
	return surfaceSeq + painted + "\x1b[m"
}

// paintLine fits text to innerW with padX cells of left/right inset while
// ensuring every unstyled cell (including gaps after embedded ANSI resets)
// carries the opaque dialog surface background.
func paintLine(text string, innerW, padX int, surfaceSeq, bgSeq string) string {
	contentW := max(1, innerW-padX*2)
	if ansi.StringWidth(text) > contentW {
		text = ansi.Truncate(text, contentW, "")
	}
	w := ansi.StringWidth(text)
	rightPad := max(0, innerW-padX-w)

	if surfaceSeq == "" && bgSeq == "" {
		return strings.Repeat(" ", padX) + text + strings.Repeat(" ", rightPad)
	}

	var b strings.Builder
	b.Grow(len(text) + len(surfaceSeq)*2 + innerW + 8)
	b.WriteString(surfaceSeq)
	if padX > 0 {
		b.WriteString(strings.Repeat(" ", padX))
	}
	hasANSI := strings.Contains(text, "\x1b[")
	endsOnSurface := !hasANSI
	if hasANSI {
		var painted string
		painted, endsOnSurface = injectSurfaceBg(text, surfaceSeq, bgSeq)
		b.WriteString(painted)
	} else {
		b.WriteString(text)
	}
	if rightPad > 0 {
		if !endsOnSurface {
			b.WriteString(surfaceSeq)
		}
		b.WriteString(strings.Repeat(" ", rightPad))
	}
	b.WriteString("\x1b[m")
	return b.String()
}

type sgrEffect uint8

const (
	sgrNone sgrEffect = iota
	sgrPureReset
	sgrRestoreBg
)

// injectSurfaceBg re-applies the opaque dialog background immediately after any
// SGR sequence that resets attributes or restores the default background
// without setting a replacement background. It also reports whether the active
// state at the end of the returned string is already on the dialog surface
// (both foreground and background).
func injectSurfaceBg(s, surfaceSeq, bgSeq string) (string, bool) {
	var b strings.Builder
	b.Grow(len(s) + len(surfaceSeq)*2)
	onSurface := true
	i := 0
	for i < len(s) {
		rel := strings.Index(s[i:], "\x1b[")
		if rel < 0 {
			b.WriteString(s[i:])
			break
		}
		esc := i + rel
		b.WriteString(s[i:esc])

		// Find CSI terminator (0x40..0x7e).
		end := esc + 2
		for end < len(s) && (s[end] < 0x40 || s[end] > 0x7e) {
			end++
		}
		if end >= len(s) {
			b.WriteString(s[esc:])
			break
		}
		seq := s[esc : end+1]
		b.WriteString(seq)
		if s[end] == 'm' {
			switch classifySGR(s[esc+2 : end]) {
			case sgrPureReset:
				b.WriteString(surfaceSeq)
				onSurface = true
			case sgrRestoreBg:
				b.WriteString(bgSeq)
				onSurface = false
			default:
				onSurface = false
			}
		}
		i = end + 1
	}
	return b.String(), onSurface
}

func classifySGR(params string) sgrEffect {
	if params == "" || params == "0" {
		return sgrPureReset
	}

	needsBg := false
	onlyResets := true

	for rest := params; ; {
		tok, after, hasMore := strings.Cut(rest, ";")
		code, ok := parseSGRCode(tok)
		switch {
		case !ok:
			onlyResets = false
		case code == 0:
			needsBg = true
		case code == 49:
			needsBg = true
			onlyResets = false
		case (code >= 40 && code <= 47) || (code >= 100 && code <= 107):
			needsBg = false
			onlyResets = false
		case code == 38 || code == 48 || code == 58:
			onlyResets = false
			if code == 48 {
				needsBg = false
			}
			after, hasMore = skipExtendedColorParams(after, hasMore)
		default:
			onlyResets = false
		}
		if !hasMore {
			break
		}
		rest = after
	}

	if onlyResets && needsBg {
		return sgrPureReset
	}
	if needsBg {
		return sgrRestoreBg
	}
	return sgrNone
}

// skipExtendedColorParams consumes extended color arguments: 2;r;g;b or 5;n.
func skipExtendedColorParams(after string, hasMore bool) (string, bool) {
	if !hasMore {
		return after, false
	}
	modeTok, rest, more := strings.Cut(after, ";")
	skip := 0
	switch modeTok {
	case "2":
		skip = 3
	case "5":
		skip = 1
	}
	for range skip {
		if !more {
			break
		}
		_, rest, more = strings.Cut(rest, ";")
	}
	return rest, more
}

func parseSGRCode(tok string) (int, bool) {
	if tok == "" {
		return 0, true
	}
	n := 0
	for i := range len(tok) {
		c := tok[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

func appendSGRRGB(dst []byte, prefix string, c color.Color) []byte {
	rgba := color.RGBAModel.Convert(c).(color.RGBA)
	dst = append(dst, prefix...)
	dst = strconv.AppendInt(dst, int64(rgba.R), 10)
	dst = append(dst, ';')
	dst = strconv.AppendInt(dst, int64(rgba.G), 10)
	dst = append(dst, ';')
	return strconv.AppendInt(dst, int64(rgba.B), 10)
}

func sgrBg(c color.Color) string {
	var buf [24]byte
	return string(append(appendSGRRGB(buf[:0], "\x1b[48;2;", c), 'm'))
}

func sgrSurface(fg, bg color.Color) string {
	if fg == nil {
		return sgrBg(bg)
	}
	var buf [44]byte
	out := appendSGRRGB(buf[:0], "\x1b[38;2;", fg)
	out = appendSGRRGB(out, ";48;2;", bg)
	return string(append(out, 'm'))
}

func flattenSingleLine(s string) string {
	if !strings.ContainsAny(s, "\r\n") {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.TrimSpace(s)
}
