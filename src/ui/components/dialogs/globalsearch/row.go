package globalsearch

import (
	"image/color"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// breadcrumbSep separates folder segments in a Jenkins full display name.
const breadcrumbSep = " » "

const (
	rowHeight         = 2
	rowMinLeafWidth   = 10
	rowBadgeGap       = 2
	rowIconCellWidth  = 2
	rowPointerWidth   = 2
	rowNormalMarginX  = 1
	rowNormalRightPad = 2
)

type rowMetadata struct {
	leaf        string
	breadcrumb  string
	icon        string
	iconColor   color.Color
	typeLabel   string
	statusGlyph string
	statusColor color.Color
	openable    bool
}

// renderResultRow renders one 2-line result entry spanning exactly width cells
// on the opaque dialog surface (or SelectedBackground when selected).
func renderResultRow(item resultItem, width int, selected bool) string {
	if width <= 0 {
		return ""
	}
	meta, ok := describeItem(item)
	if !ok {
		return ""
	}

	t := styles.GetTheme()
	base := t.S().Base
	if selected {
		base = lipgloss.NewStyle().Background(t.SelectedBackground).Foreground(t.FgBase)
	}

	leftMarginW := rowNormalMarginX
	rightPadW := rowNormalRightPad
	if width < 12 {
		rightPadW = 1
	}
	if width < 8 {
		leftMarginW = 0
		rightPadW = 0
	}

	leftMargin := ""
	if leftMarginW > 0 {
		leftMargin = base.Render(strings.Repeat(" ", leftMarginW))
	}

	pointer := base.Render("  ")
	if selected {
		ptrColor := t.StageFocusedBorder
		if !meta.openable {
			ptrColor = t.SubtleText
		}
		pointer = base.Foreground(ptrColor).Bold(true).Render("▸ ")
	}

	iconRaw := util.PadWidth(strings.TrimSpace(meta.icon), rowIconCellWidth) + " "
	iconColor := meta.iconColor
	if !meta.openable || iconColor == nil {
		iconColor = t.SubtleText
	}
	styledIcon := base.Foreground(iconColor).Render(iconRaw)

	prefixW := leftMarginW + rowPointerWidth + ansi.StringWidth(iconRaw)
	if prefixW >= width {
		clipped := ansi.Truncate(leftMargin+pointer+styledIcon, width, "")
		pad := base.Render(strings.Repeat(" ", max(0, width-ansi.StringWidth(clipped))))
		blank := base.Render(strings.Repeat(" ", width))
		return clipped + pad + "\n" + blank
	}

	bodyW := max(0, width-prefixW-rightPadW)
	badge := renderRowBadge(meta, base, t)
	badgeW := ansi.StringWidth(badge)

	showBadge := badgeW > 0 && bodyW >= badgeW+rowBadgeGap+rowMinLeafWidth
	leafMaxW := bodyW
	if showBadge {
		leafMaxW = bodyW - badgeW - rowBadgeGap
	}

	leaf := ansi.Truncate(meta.leaf, leafMaxW, "…")
	leafW := ansi.StringWidth(leaf)
	leafStyle := base.Foreground(t.FgBase)
	switch {
	case !meta.openable:
		leafStyle = base.Foreground(t.SubtleText)
	case selected:
		leafStyle = base.Foreground(t.FgBase).Bold(true)
	}
	styledLeaf := leafStyle.Render(leaf)

	var line1 strings.Builder
	line1.WriteString(leftMargin)
	line1.WriteString(pointer)
	line1.WriteString(styledIcon)
	line1.WriteString(styledLeaf)
	if showBadge {
		gapW := max(rowBadgeGap, bodyW-leafW-badgeW)
		line1.WriteString(base.Render(strings.Repeat(" ", gapW)))
		line1.WriteString(badge)
		if rightPadW > 0 {
			line1.WriteString(base.Render(strings.Repeat(" ", rightPadW)))
		}
	} else {
		trailW := max(0, width-prefixW-leafW)
		if trailW > 0 {
			line1.WriteString(base.Render(strings.Repeat(" ", trailW)))
		}
	}

	crumbMaxW := max(0, width-prefixW-rightPadW)
	crumb := truncateLeft(meta.breadcrumb, crumbMaxW, "…")
	crumbW := ansi.StringWidth(crumb)
	trail2W := max(0, width-prefixW-crumbW)

	var line2 strings.Builder
	line2.WriteString(base.Render(strings.Repeat(" ", prefixW)))
	line2.WriteString(base.Foreground(t.SubtleText).Render(crumb))
	if trail2W > 0 {
		line2.WriteString(base.Render(strings.Repeat(" ", trail2W)))
	}

	return line1.String() + "\n" + line2.String()
}

func renderRowBadge(meta rowMetadata, base lipgloss.Style, t *styles.Theme) string {
	var parts []string
	if meta.statusGlyph != "" && meta.openable {
		parts = append(parts, base.Foreground(meta.statusColor).Render(meta.statusGlyph))
	}
	if meta.typeLabel != "" {
		parts = append(parts, base.Foreground(t.SubtleText).Render(meta.typeLabel))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, base.Render(" "))
}

func describeItem(ii resultItem) (rowMetadata, bool) {
	t := styles.GetTheme()
	var (
		name, group, url, favoriteParent, rawType, rawIcon string
		kind                                               jobref.Kind
		saved                                              bool
		favKind                                            string
	)
	switch i := ii.(type) {
	case SearchResultItem:
		if i.Suggestion == nil {
			return rowMetadata{}, false
		}
		name, group, url = i.Name, i.Group, i.URL
		rawType, rawIcon = i.Type, i.Icon
		kind = jobref.KindFromClass(i.Type)
	case LegacySearchResultItem:
		if i.LegacySuggestion == nil {
			return rowMetadata{}, false
		}
		name, group, url = i.Name, "Items", i.URL
	case favoriteItem:
		saved = true
		favKind = i.Kind
		name, group, url = jobref.DecodeName(i.leaf), "Items", i.URL
		kind, favoriteParent = i.target().Kind, i.parent
		if name == "" {
			name = i.Name
		}
	default:
		return rowMetadata{}, false
	}

	// Non-item URLs (nodes, views, users, manage pages) are dimmed so the
	// user sees they are not openable before pressing Enter. URL shape is
	// the source of truth — Group is a server display string and may be
	// localized — matching the gate HandleJobTarget uses.
	openable := jobref.IsJobURL(url)
	icon := getGroupIcon(group)
	iconColor := t.Grey
	typeLabel := itemTypeLabel(kind, rawType, group, favKind, saved, openable)

	switch kind {
	case jobref.KindFolder:
		icon = t.S().RawIcon.Folder
		iconColor = t.Yellow
	case jobref.KindMultiBranch:
		icon = styles.BranchIcon
		iconColor = t.Info
	case jobref.KindPipeline:
		icon = styles.WorkflowJobIcon
		iconColor = t.Grey
	default:
		if saved && favKind == "job" {
			icon = styles.WorkflowJobIcon
			iconColor = t.Grey
		}
	}

	leaf, breadcrumb := splitBreadcrumb(name)
	if favoriteParent != "" {
		breadcrumb = favoriteParent
	}
	if breadcrumb == "" {
		breadcrumb = "(root)"
		if !openable {
			breadcrumb = group
		}
	}

	statusGlyph, statusColor := suggestionStatusIndicator(rawIcon, t)

	return rowMetadata{
		leaf:        leaf,
		breadcrumb:  breadcrumb,
		icon:        icon,
		iconColor:   iconColor,
		typeLabel:   typeLabel,
		statusGlyph: statusGlyph,
		statusColor: statusColor,
		openable:    openable,
	}, true
}

func itemTypeLabel(kind jobref.Kind, rawType, group, favKind string, saved, openable bool) string {
	if !openable {
		return "Not openable"
	}
	switch kind {
	case jobref.KindFolder:
		return "Folder"
	case jobref.KindMultiBranch:
		return "Multibranch"
	case jobref.KindPipeline:
		return "Pipeline"
	}
	if saved && favKind == "job" {
		return "Job"
	}
	switch {
	case strings.Contains(rawType, "FreeStyleProject"):
		return "Freestyle"
	case strings.Contains(rawType, "MatrixProject"):
		return "Matrix"
	case strings.EqualFold(group, "folder"), strings.EqualFold(group, "folders"):
		return "Folder"
	default:
		return "Item"
	}
}

// suggestionStatusIndicator extracts a buildstatus-backed glyph and color when
// Jenkins includes a status symbol (e.g. "symbol-status-blue") in Suggestion.Icon.
func suggestionStatusIndicator(rawIcon string, t *styles.Theme) (string, color.Color) {
	icon := strings.ToLower(strings.TrimSpace(rawIcon))
	if !strings.HasPrefix(icon, "symbol-status-") {
		return "", nil
	}
	token := strings.TrimPrefix(icon, "symbol-status-")
	token = strings.Split(token, " ")[0]
	token = strings.ReplaceAll(token, "nobuilt", "notbuilt")
	token = strings.ReplaceAll(token, "-anime", "_anime")

	jobColor := buildstatus.JobColor(token)
	if jobColor.IsRunning() {
		return styles.WaitingIcon, t.Warning
	}
	switch jobColor.Outcome() {
	case buildstatus.OutcomeSuccess:
		return styles.SuccessIcon, t.Success
	case buildstatus.OutcomeFailure:
		return styles.FailureIcon, t.Error
	case buildstatus.OutcomeUnstable:
		return styles.WaitingIcon, t.Warning
	case buildstatus.OutcomeAborted:
		return styles.NotAvailable, t.Grey
	case buildstatus.OutcomeNotBuilt:
		return styles.NotBuildedIcon, t.Grey
	default:
		if jobColor.Activity() == buildstatus.ActivityDisabled {
			return styles.NotAvailable, t.SubtleText
		}
		return "", nil
	}
}

// splitBreadcrumb splits a Jenkins full display name ("Ops » Monitoring » scan")
// into its leaf ("scan") and folder breadcrumb ("Ops » Monitoring").
func splitBreadcrumb(name string) (leaf, breadcrumb string) {
	idx := strings.LastIndex(name, breadcrumbSep)
	if idx < 0 {
		return name, ""
	}
	return name[idx+len(breadcrumbSep):], name[:idx]
}

// truncateLeft cuts s from the left to fit width, keeping the rightmost
// segments, which are the folders nearest the result.
func truncateLeft(s string, width int, prefix string) string {
	if lipgloss.Width(s) <= width {
		return s
	}
	if width <= lipgloss.Width(prefix) {
		return ansi.Truncate(prefix, width, "")
	}
	return prefix + ansi.TruncateLeft(s, lipgloss.Width(s)-width+lipgloss.Width(prefix), "")
}

func getGroupIcon(group string) string {
	t := styles.GetTheme()
	switch strings.ToLower(group) {
	case "folder", "folders":
		return t.S().RawIcon.Folder
	case "view", "views":
		return t.S().RawIcon.View
	case "items":
		return t.S().RawIcon.Item
	case "nodes":
		return t.S().RawIcon.Node
	default:
		return "•"
	}
}
