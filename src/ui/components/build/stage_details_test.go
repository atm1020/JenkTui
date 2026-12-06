package build

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func TestStageDetailsViewSetsViewportBorderWidthToFullComponentWidth(t *testing.T) {
	const width = 80

	details := NewStageDetails(width, 40, &KeyMap{})
	details.pipelineNode = &gojenkins.PipelineNode{
		ID:     "1",
		Name:   "Build",
		Status: string(buildstatus.StatusSuccess),
	}

	rendered := ansi.Strip(details.View())
	lines := strings.Split(rendered, "\n")
	if strings.Contains(lines[0], "Build") {
		t.Fatalf("top border should omit stage name (shown inside header): %q", lines[0])
	}
	for i, line := range lines {
		if got := ansi.StringWidth(line); got != width {
			t.Fatalf("line %d width = %d, want %d (%q)", i, got, width, line)
		}
	}
}

func TestStageDetailsHeaderRendersNode(t *testing.T) {
	theme := styles.GetTheme()
	keyStyle := theme.S().Base.Foreground(theme.SubtleText)
	valStyle := theme.S().Base.Foreground(theme.FgBase)

	details := NewStageDetails(80, 40, &KeyMap{})
	details.pipelineNode = &gojenkins.PipelineNode{ID: "6", Name: "Build", ExecNode: "linux-1"}
	rendered := details.renderNodeDetailsHeader()
	lines := strings.Split(ansi.Strip(rendered), "\n")
	if len(lines) != stepHeaderLines {
		t.Fatalf("stage details header line count = %d, want %d (%q)", len(lines), stepHeaderLines, lines)
	}
	if strings.TrimSpace(lines[0]) != "Stage ID: 6" {
		t.Fatalf("stage details header line 0 = %q, want Stage ID line", lines[0])
	}
	if strings.TrimSpace(lines[1]) != "Node: linux-1" {
		t.Fatalf("stage details header line 1 = %q, want Node line", lines[1])
	}
	if strings.TrimSpace(lines[2]) != "Stage: Build" {
		t.Fatalf("stage details header line 2 = %q, want Stage line", lines[2])
	}
	for _, want := range []string{
		keyStyle.Render("Stage ID:") + " " + valStyle.Render("6"),
		keyStyle.Render("Node:") + " " + valStyle.Render("linux-1"),
		keyStyle.Render("Stage:") + " " + valStyle.Render("Build"),
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("stage details header missing distinct key/value style %q in %q", want, rendered)
		}
	}

	details.pipelineNode.ExecNode = ""
	builtInLines := strings.Split(ansi.Strip(details.renderNodeDetailsHeader()), "\n")
	if len(builtInLines) != stepHeaderLines || strings.TrimSpace(builtInLines[1]) != "Node: built-in" {
		t.Fatalf("stage details header = %q, want built-in on Node line", builtInLines)
	}

	// Long Kubernetes pod names middle-truncate so the unique pod suffix survives.
	narrow := NewStageDetails(42, 40, &KeyMap{})
	narrow.pipelineNode = &gojenkins.PipelineNode{ID: "6", Name: "Build", ExecNode: "jenkins-agent-go-1-24-worker-x7k9p"}
	narrowLines := strings.Split(ansi.Strip(narrow.renderNodeDetailsHeader()), "\n")
	if len(narrowLines) != stepHeaderLines {
		t.Fatalf("narrow stage details header line count = %d, want %d", len(narrowLines), stepHeaderLines)
	}
	if strings.TrimSpace(narrowLines[0]) != "Stage ID: 6" {
		t.Fatalf("narrow stage details header line 0 = %q, want Stage ID line", narrowLines[0])
	}
	nodeLine := narrowLines[1]
	if !strings.Contains(nodeLine, "…") || !strings.Contains(nodeLine, "x7k9p") {
		t.Fatalf("narrow stage details header should preserve pod suffix via middle truncation: %q", nodeLine)
	}
	if strings.TrimSpace(narrowLines[2]) != "Stage: Build" {
		t.Fatalf("narrow stage details header line 2 = %q, want Stage line", narrowLines[2])
	}
}

func TestStageDetailsRendersPausedInputAsWaitingForApproval(t *testing.T) {
	details := NewStageDetails(80, 40, &KeyMap{})

	got := details.renderFlowNode(1, gojenkins.PipelineNode{
		ID:     "10",
		Name:   "Deploy",
		Status: "PAUSED_PENDING_INPUT",
	}, false, details.spinnerModel.View())

	theme := styles.GetTheme()
	orangeApprovalText := theme.S().Base.Foreground(theme.Warning).Render("Waiting for approval")
	if !strings.Contains(got, orangeApprovalText) {
		t.Fatalf("paused input flow node does not render approval status in warning color: %q", got)
	}

	details.pipelineNode = &gojenkins.PipelineNode{
		ID:     "10",
		Name:   "Deploy",
		Status: "PAUSED_PENDING_INPUT",
	}
	if got := details.renderNodeDetailsHeader(); !strings.Contains(got, orangeApprovalText) {
		t.Fatalf("paused stage header does not render approval status in warning color: %q", got)
	}
}

func TestStageDetailsOpenStepLogAfterRefreshClampsStaleSelection(t *testing.T) {
	details := NewStageDetails(80, 40, &KeyMap{
		Select: key.NewBinding(key.WithKeys("enter")),
	})

	details.pipelineNode = &gojenkins.PipelineNode{
		StageFlowNodes: []gojenkins.PipelineNode{
			{ID: "old-first"},
			{ID: "old-second"},
		},
	}
	details.selectedFlowNodeIdx = 1

	_, _ = details.Update(NodeDownloadedMsg{
		PipelineNode: gojenkins.PipelineNode{
			StageFlowNodes: []gojenkins.PipelineNode{{ID: "new-only"}},
		},
	})

	cmd := details.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("handleKeyPressMsg returned nil command")
	}

	msg := cmd()
	fetchMsg, ok := msg.(FetchNodeLogMsg)
	if !ok {
		t.Fatalf("command returned %T, want FetchNodeLogMsg", msg)
	}
	if fetchMsg.NodeID != "new-only" {
		t.Fatalf("FetchNodeLogMsg.NodeID = %q, want %q", fetchMsg.NodeID, "new-only")
	}
}
