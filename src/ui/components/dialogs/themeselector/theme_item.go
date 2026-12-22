package themeselector

import (
	"strings"

	"github.com/atm1020/jenktui/src/ui/styles"

	"github.com/charmbracelet/x/ansi"
)

const (
	pointerWidth   = 2
	markerWidth    = 2
	currentTagGap  = 2
	currentLabel   = "current"
	minNameForTag  = 6
	currentGlyph   = "●"
	availableGlyph = "○"
)

type rowMetrics struct {
	outerW   int
	innerW   int
	padX     int
	contentW int
}

// ThemeItem represents one selectable entry in the theme catalog.
type ThemeItem struct {
	name      string
	themeType styles.ThemeType
	isCurrent bool
}

func NewThemeItem(themeType styles.ThemeType, isCurrent bool) ThemeItem {
	return ThemeItem{
		name:      themeType.String(),
		themeType: themeType,
		isCurrent: isCurrent,
	}
}

func renderThemeRow(item ThemeItem, selected bool, m rowMetrics, t *styles.Theme) string {
	rowBase := t.S().Base
	nameStyle := rowBase.Foreground(t.FgBase)
	pointer := rowBase.Render("  ")
	if selected {
		rowBase = rowBase.Background(t.SelectedBackground)
		nameStyle = rowBase.Foreground(t.FgBase).Bold(true)
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
	}

	markerStyle := rowBase.Foreground(t.SubtleText)
	glyph := availableGlyph
	if item.isCurrent {
		glyph = currentGlyph
		markerStyle = rowBase.Foreground(t.Success)
	}
	currentStyle := rowBase.Foreground(t.Success)

	pad := func(body string) string {
		left := rowBase.Render(strings.Repeat(" ", m.padX))
		rightW := max(0, m.innerW-m.padX-ansi.StringWidth(body))
		return left + body + rowBase.Render(strings.Repeat(" ", rightW))
	}

	if m.contentW <= pointerWidth+markerWidth {
		truncName := ansi.Truncate(item.name, m.contentW, "…")
		trail := max(0, m.contentW-ansi.StringWidth(truncName))
		return pad(nameStyle.Render(truncName) + rowBase.Render(strings.Repeat(" ", trail)))
	}

	prefix := pointer + markerStyle.Render(glyph+" ")
	availW := m.contentW - pointerWidth - markerWidth

	tagW := ansi.StringWidth(currentLabel)
	showTag := item.isCurrent && availW >= minNameForTag+currentTagGap+tagW
	nameBudget := availW
	if showTag {
		nameBudget = availW - currentTagGap - tagW
	}

	truncName := ansi.Truncate(item.name, nameBudget, "…")
	nameW := ansi.StringWidth(truncName)
	if showTag {
		gap := max(currentTagGap, availW-nameW-tagW)
		return pad(prefix + nameStyle.Render(truncName) + rowBase.Render(strings.Repeat(" ", gap)) + currentStyle.Render(currentLabel))
	}
	trail := max(0, availW-nameW)
	return pad(prefix + nameStyle.Render(truncName) + rowBase.Render(strings.Repeat(" ", trail)))
}
