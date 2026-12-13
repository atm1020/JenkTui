package build

import (
	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/nodeselector"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const builtInNodeDisplayName = "built-in"

// NodeUsage is one distinct executor and the stages that ran on it.
type NodeUsage struct {
	Name   string
	Stages []string
}

// DisplayName renders Name for the UI. Jenkins identifies its built-in node
// with the empty string, which would otherwise render as a blank line.
func (n NodeUsage) DisplayName() string {
	if n.Name == "" {
		return builtInNodeDisplayName
	}
	return n.Name
}

// collectNodes reduces a run's stages to distinct executors, keeping
// first-appearance order. Unexecuted/pending stages with an empty ExecNode are
// excluded so they are not misreported as the built-in executor.
func collectNodes(stages []gojenkins.PipelineNode) []NodeUsage {
	var nodes []NodeUsage
	indices := make(map[string]int)
	for i := range stages {
		stage := &stages[i]
		if stage.ExecNode == "" && !StageHasKnownExecutor(stage.Status) {
			continue
		}
		index, ok := indices[stage.ExecNode]
		if !ok {
			index = len(nodes)
			indices[stage.ExecNode] = index
			nodes = append(nodes, NodeUsage{Name: stage.ExecNode})
		}
		nodes[index].Stages = append(nodes[index].Stages, stage.Name)
	}
	return nodes
}

// StageHasKnownExecutor reports whether a stage with rawStatus actually
// executed (as opposed to NOT_EXECUTED, QUEUED, or PENDING), meaning an empty
// ExecNode represents the built-in controller rather than an unknown executor.
func StageHasKnownExecutor(rawStatus string) bool {
	status := buildstatus.PipelineStatus(rawStatus)
	activity := status.Activity(0)
	return status.Outcome() != buildstatus.OutcomeNotBuilt &&
		activity != buildstatus.ActivityQueued &&
		activity != buildstatus.ActivityPending
}

// middleTruncate shortens s to maxWidth while keeping its head and tail.
func middleTruncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}

	const ellipsis = "…"
	ellipsisWidth := lipgloss.Width(ellipsis)
	if maxWidth <= ellipsisWidth {
		return ansi.Truncate(ellipsis, maxWidth, "")
	}

	remaining := maxWidth - ellipsisWidth
	headWidth := (remaining + 1) / 2
	tailWidth := remaining - headWidth
	width := lipgloss.Width(s)

	head := ansi.Truncate(s, headWidth, "")
	tail := ansi.Cut(s, width-tailWidth, width)
	return head + ellipsis + tail
}

// CopyRunNodesCmd copies the build's executor name when all stages ran on one
// node, opens the node selector dialog when stages ran across multiple nodes,
// or shows a warning notification when no stage node information is available.
func CopyRunNodesCmd(ctx *context.ProgramContext, stages []gojenkins.PipelineNode, width, height int) tea.Cmd {
	nodes := collectNodes(stages)
	switch len(nodes) {
	case 0:
		return util.CmdHandler(util.FooterNotiMsg{
			Message: "No node information available for this build",
			Type:    util.NotiWarning,
		})
	case 1:
		return tea.Batch(
			tea.SetClipboard(nodes[0].Name),
			util.CmdHandler(nodeselector.CopyNotification(nodes[0].Name)),
		)
	default:
		items := make([]nodeselector.NodeItem, len(nodes))
		for i := range nodes {
			items[i] = nodeselector.NewNodeItem(nodes[i].Name, nodes[i].Stages)
		}
		return util.CmdHandler(util.OpenDialogMsg{
			Dialog: nodeselector.New(ctx, items, width, height),
		})
	}
}
