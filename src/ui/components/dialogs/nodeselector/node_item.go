package nodeselector

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/ui/dialogshell"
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
	return util.SanitizeSingleLine(i.DisplayName())
}

func (i NodeItem) stagesLineText() string {
	if len(i.Stages) == 0 {
		return "Stages: —"
	}
	safeStages := make([]string, len(i.Stages))
	for idx, s := range i.Stages {
		safeStages[idx] = util.SanitizeSingleLine(s)
	}
	return fmt.Sprintf("Stages: %s", strings.Join(safeStages, ", "))
}

func renderNodeRow(node NodeItem, selected, compact bool, m dialogshell.RowLayout, t *styles.Theme) string {
	rowBase := t.S().Base
	nameStyle := rowBase.Foreground(t.FgBase)
	pointer := rowBase.Render("  ")
	if selected {
		rowBase = rowBase.Background(t.SelectedBackground)
		nameStyle = rowBase.Foreground(t.FgBase).Bold(true)
		pointer = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
	}
	stageStyle := rowBase.Foreground(t.SubtleText)

	prefix, availW := "", m.ContentW
	if m.ContentW > pointerWidth {
		prefix, availW = pointer, m.ContentW-pointerWidth
	}
	truncName := util.TruncateMiddle(node.safeDisplayName(), availW)
	trail := max(0, availW-ansi.StringWidth(truncName))
	nameLine := m.PadRow(prefix+nameStyle.Render(truncName)+rowBase.Render(strings.Repeat(" ", trail)), rowBase)

	if compact {
		return nameLine
	}

	indent := stageIndent
	if m.ContentW <= len(stageIndent)+6 {
		indent = narrowStageIndent
	}
	if m.ContentW <= len(indent) {
		indent = ""
	}
	stagesText := ansi.Truncate(indent+node.stagesLineText(), m.ContentW, "…")
	stagesTrail := max(0, m.ContentW-ansi.StringWidth(stagesText))
	stagesLine := m.PadRow(stageStyle.Render(stagesText)+rowBase.Render(strings.Repeat(" ", stagesTrail)), rowBase)

	return lipgloss.JoinVertical(lipgloss.Left, nameLine, stagesLine)
}
