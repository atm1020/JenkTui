package nodeselector

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

const (
	builtInDisplayName = "built-in"
	pointerWidth       = 2
	stageIndent        = "    "
	narrowStageIndent  = "  "
)

var singleLineReplacer = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ")

type rowMetrics struct {
	outerW   int
	innerW   int
	padX     int
	contentW int
}

// NodeItem is one executor and the stages that used it.
type NodeItem struct {
	Name   string
	Stages []string
}

func NewNodeItem(name string, stages []string) NodeItem {
	return NodeItem{Name: name, Stages: append([]string(nil), stages...)}
}

func (i NodeItem) DisplayName() string {
	if i.Name == "" {
		return builtInDisplayName
	}
	return i.Name
}

func (i NodeItem) safeDisplayName() string {
	return util.SanitizeDisplayText(singleLineReplacer.Replace(i.DisplayName()))
}

func (i NodeItem) stagesLineText() string {
	if len(i.Stages) == 0 {
		return "Stages: —"
	}
	safeStages := make([]string, len(i.Stages))
	for idx, s := range i.Stages {
		safeStages[idx] = util.SanitizeDisplayText(singleLineReplacer.Replace(s))
	}
	return fmt.Sprintf("Stages: %s", strings.Join(safeStages, ", "))
}

func renderNodeRow(node NodeItem, selected, compact bool, m rowMetrics, t *styles.Theme) string {
	rowBase := t.S().Base
	nameStyle := rowBase.Foreground(t.FgBase)
	pointer := rowBase.Render("  ")
	if selected {
		rowBase = rowBase.Background(t.SelectedBackground)
		nameStyle = rowBase.Foreground(t.FgBase).Bold(true)
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
	}
	stageStyle := rowBase.Foreground(t.SubtleText)

	pad := func(body string) string {
		left := rowBase.Render(strings.Repeat(" ", m.padX))
		rightW := max(0, m.innerW-m.padX-ansi.StringWidth(body))
		return left + body + rowBase.Render(strings.Repeat(" ", rightW))
	}

	prefix, availW := "", m.contentW
	if m.contentW > pointerWidth {
		prefix, availW = pointer, m.contentW-pointerWidth
	}
	truncName := truncateMiddle(node.safeDisplayName(), availW)
	trail := max(0, availW-ansi.StringWidth(truncName))
	nameLine := pad(prefix + nameStyle.Render(truncName) + rowBase.Render(strings.Repeat(" ", trail)))

	if compact {
		return nameLine
	}

	indent := stageIndent
	if m.contentW <= len(stageIndent)+6 {
		indent = narrowStageIndent
	}
	if m.contentW <= len(indent) {
		indent = ""
	}
	stagesText := ansi.Truncate(indent+node.stagesLineText(), m.contentW, "…")
	stagesTrail := max(0, m.contentW-ansi.StringWidth(stagesText))
	stagesLine := pad(stageStyle.Render(stagesText) + rowBase.Render(strings.Repeat(" ", stagesTrail)))

	return lipgloss.JoinVertical(lipgloss.Left, nameLine, stagesLine)
}

func truncateMiddle(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	width := ansi.StringWidth(s)
	if width <= maxWidth {
		return s
	}

	const ellipsis = "…"
	if maxWidth == 1 {
		return ellipsis
	}

	rem := maxWidth - 1
	headW := (rem + 1) / 2
	tailW := rem - headW
	return ansi.Truncate(s, headW, "") + ellipsis + ansi.Cut(s, width-tailW, width)
}
