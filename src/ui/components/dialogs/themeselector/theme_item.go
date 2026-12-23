package themeselector

import (
	"strings"

	"github.com/atm1020/jenktui/src/ui/dialogshell"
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

func renderThemeRow(item ThemeItem, selected bool, m dialogshell.RowLayout, t *styles.Theme) string {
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

	if m.ContentW <= pointerWidth+markerWidth {
		truncName := ansi.Truncate(item.name, m.ContentW, "…")
		trail := max(0, m.ContentW-ansi.StringWidth(truncName))
		return m.PadRow(nameStyle.Render(truncName)+rowBase.Render(strings.Repeat(" ", trail)), rowBase)
	}

	prefix := pointer + markerStyle.Render(glyph+" ")
	availW := m.ContentW - pointerWidth - markerWidth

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
		return m.PadRow(prefix+nameStyle.Render(truncName)+rowBase.Render(strings.Repeat(" ", gap))+currentStyle.Render(currentLabel), rowBase)
	}
	trail := max(0, availW-nameW)
	return m.PadRow(prefix+nameStyle.Render(truncName)+rowBase.Render(strings.Repeat(" ", trail)), rowBase)
}
