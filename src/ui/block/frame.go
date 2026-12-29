package block

import (
	"image/color"
	"strings"

	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// FrameOpts describes an Omaci-inspired framed panel with its title, optional
// secondary note, and optional right-edge readout embedded directly into the
// top border line.
type FrameOpts struct {
	Title       string
	Note        string
	Right       string
	BottomRight string
	Width       int
	Height      int
	Active      bool
	BorderColor color.Color
}

// RenderFrame draws a single-line rounded frame around body with exact cell
// dimensions (Width × Height, or natural height when Height <= 0). Unstyled
// cells stay transparent so the terminal's OSC 11 BgBase shines through.
func RenderFrame(opts FrameOpts, body string) string {
	t := styles.GetTheme()
	width := max(4, opts.Width)
	innerW := width - 2

	active, borderColor, borderStyle := frameBorder(t, opts)
	titleStyle := t.S().Base.Bold(true).Foreground(t.FgBase)
	if active {
		titleStyle = titleStyle.Foreground(borderColor)
	}
	noteStyle := t.S().Base.Foreground(t.SubtleText)

	topLine := RenderFrameTopBorder(innerW, opts.Title, opts.Note, opts.Right, borderStyle, titleStyle, noteStyle)

	rawLines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	innerH := len(rawLines)
	if opts.Height > 0 {
		innerH = max(1, opts.Height-2)
	}

	leftBar := borderStyle.Render("│")
	rightBar := borderStyle.Render("│")
	blankInner := strings.Repeat(" ", innerW)

	lines := make([]string, 0, innerH+2)
	lines = append(lines, topLine)
	for i := range innerH {
		var line string
		if i < len(rawLines) {
			line = rawLines[i]
		}
		w := ansi.StringWidth(line)
		switch {
		case w > innerW:
			line = ansi.Truncate(line, innerW, "")
			if pad := innerW - ansi.StringWidth(line); pad > 0 {
				line += strings.Repeat(" ", pad)
			}
		case w < innerW:
			if w == 0 {
				line = blankInner
			} else {
				line += strings.Repeat(" ", innerW-w)
			}
		}
		lines = append(lines, leftBar+line+rightBar)
	}
	lines = append(lines, RenderFrameBottomBorder(innerW, opts.BottomRight, borderStyle))
	return strings.Join(lines, "\n")
}

// RenderFrameBottomBorder draws the bottom border line of a framed panel with
// an optional right-edge readout embedded into the border rule.
func RenderFrameBottomBorder(
	innerW int,
	right string,
	borderStyle interface{ Render(...string) string },
) string {
	if right == "" || innerW < 4 {
		return borderStyle.Render("╰" + strings.Repeat("─", innerW) + "╯")
	}
	// Reserve 1 leading rule, 1 space on each side of right, and 1 trailing rule.
	maxContent := innerW - 4
	r := right
	if ansi.StringWidth(r) > maxContent {
		r = ansi.Truncate(r, max(0, maxContent), "…")
	}
	if ansi.StringWidth(r) == 0 {
		return borderStyle.Render("╰" + strings.Repeat("─", innerW) + "╯")
	}
	rightPart := " " + r + " "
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

// RenderFrameTopBorder draws the top border line of a framed panel with
// embedded title, optional secondary note, and optional right-edge readout.
func RenderFrameTopBorder(
	innerW int,
	title, note, right string,
	borderStyle, titleStyle, noteStyle interface{ Render(...string) string },
) string {
	var rightPart string
	rightW := 0
	if right != "" {
		// Keep at least a small title area before accepting the right readout.
		maxRight := max(0, innerW-8)
		if maxRight > 0 {
			r := right
			if ansi.StringWidth(r) > maxRight-2 {
				r = ansi.Truncate(r, max(0, maxRight-2), "…")
			}
			if ansi.StringWidth(r) > 0 {
				rightPart = " " + r + " "
				rightW = ansi.StringWidth(rightPart)
			}
		}
	}

	var leftPart string
	leftW := 0
	// Reserve 1 leading rule, at least 1 middle rule, and 1 trailing rule when right is present.
	maxLeft := innerW - rightW - 2
	if rightW > 0 {
		maxLeft--
	}
	if title != "" && maxLeft >= 3 {
		tText := ansi.Truncate(title, max(0, maxLeft-2), "…")
		leftPart = " " + titleStyle.Render(tText) + " "
		leftW = ansi.StringWidth(leftPart)

		if note != "" {
			rem := maxLeft - leftW - 3 // "─ " + note + " "
			if rem >= 3 {
				nText := ansi.Truncate(note, rem, "…")
				leftPart += borderStyle.Render("─") + " " + noteStyle.Render(nText) + " "
				leftW = ansi.StringWidth(leftPart)
			}
		}
	}

	lead := 1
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

// FrameChrome holds the pre-rendered border pieces for a framed viewport whose
// inner width is constant across animation frames.
type FrameChrome struct {
	Top, Bot, Left, Right string
}

// BuildFrameChrome constructs the reusable border chrome for opts.
func BuildFrameChrome(opts FrameOpts) FrameChrome {
	t := styles.GetTheme()
	iw := max(2, opts.Width-2)
	active, borderColor, borderStyle := frameBorder(t, opts)
	titleStyle := t.S().Base.Bold(true).Foreground(t.FgBase)
	if active {
		titleStyle = titleStyle.Foreground(borderColor)
	}
	noteStyle := t.S().Base.Foreground(t.SubtleText)
	return FrameChrome{
		Top:   RenderFrameTopBorder(iw, opts.Title, opts.Note, opts.Right, borderStyle, titleStyle, noteStyle),
		Bot:   RenderFrameBottomBorder(iw, opts.BottomRight, borderStyle),
		Left:  borderStyle.Render("│"),
		Right: borderStyle.Render("│"),
	}
}

// BuildFrameBottom is the bottom border of BuildFrameChrome(opts), for
// callers whose bottom readout changes while the rest of the chrome stands.
func BuildFrameBottom(opts FrameOpts) string {
	_, _, borderStyle := frameBorder(styles.GetTheme(), opts)
	return RenderFrameBottomBorder(max(2, opts.Width-2), opts.BottomRight, borderStyle)
}

func frameBorder(t *styles.Theme, opts FrameOpts) (active bool, borderColor color.Color, borderStyle lipgloss.Style) {
	active = opts.Active && !t.FocusDimmed
	borderColor = t.Border
	if active {
		borderColor = t.StageFocusedBorder
	}
	if opts.BorderColor != nil {
		borderColor = opts.BorderColor
	}
	return active, borderColor, t.S().Base.Foreground(borderColor)
}

// Join frames lines, each already exactly the chrome's inner width, without
// measuring them. It gives the same bytes as RenderFrame for such lines.
func (c FrameChrome) Join(lines []string) string {
	size := len(c.Top) + len(c.Bot) + 1 + len(lines)*(len(c.Left)+len(c.Right)+1)
	for _, line := range lines {
		size += len(line)
	}
	var b strings.Builder
	b.Grow(size)
	b.WriteString(c.Top)
	for _, line := range lines {
		b.WriteByte('\n')
		b.WriteString(c.Left)
		b.WriteString(line)
		b.WriteString(c.Right)
	}
	b.WriteByte('\n')
	b.WriteString(c.Bot)
	return b.String()
}

// WrapFitted surrounds a pre-fitted inner block (already iw × ih) with the
// cached frame chrome without measuring ANSI widths again.
func (c FrameChrome) WrapFitted(fitted Block, iw, ih int) Block {
	outerW := iw + 2
	lines := make([]string, 0, ih+2)
	widths := make([]int, 0, ih+2)
	lines = append(lines, c.Top)
	widths = append(widths, outerW)
	for _, line := range fitted.Lines {
		lines = append(lines, c.Left+line+c.Right)
		widths = append(widths, outerW)
	}
	lines = append(lines, c.Bot)
	widths = append(widths, outerW)
	return Block{Lines: lines, Widths: widths, Width: outerW}
}
