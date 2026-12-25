package stagetimeline

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/styles"

	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func TestPaneRenderHeaderMatchesJobAndBuildContract(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	base := int64(1_700_000_000_000)
	run := &gojenkins.PipelineRun{
		ID:        "18",
		Name:      "#18",
		Status:    "SUCCESS",
		StartTime: base,
		EndTime:   base + 61_000,
		Duration:  61_000,
		Stages: []gojenkins.PipelineNode{
			{ID: "6", Name: "Checkout", Status: "SUCCESS", StartTime: base, Duration: 1000},
			{ID: "7", Name: "Build", Status: "SUCCESS", StartTime: base + 1000, Duration: 60_000},
		},
	}
	g := stagegraph.FromWFAPI(*run)
	nav := NavigableStages(stagegraph.Flatten(g))

	pane := NewPane(100, FitHeight(100, 11, PanelState{
		Title:     "[1] stages",
		Run:       run,
		Graph:     g,
		NavStages: nav,
	}))
	rendered := ansi.Strip(pane.Render(PanelState{
		Title:      "[1] stages",
		Run:        run,
		Graph:      g,
		NavStages:  nav,
		FocusedIdx: 0,
		Active:     true,
	}))

	firstLine, _, _ := strings.Cut(rendered, "\n")
	for _, want := range []string{"[1] stages", "#18 · 2 passed", "1m 1s"} {
		if !strings.Contains(firstLine, want) {
			t.Fatalf("stages top border missing %q:\n%s", want, firstLine)
		}
	}
	if !strings.Contains(rendered, "Checkout") || !strings.Contains(rendered, "Build") {
		t.Fatalf("stages body missing stage rows:\n%s", rendered)
	}
}

func TestPaneRenderSpecialStates(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	t.Run("queued", func(t *testing.T) {
		run := &gojenkins.PipelineRun{ID: "queued", Status: "QUEUED"}
		state := PanelState{Title: "[2] stages", Run: run, QueuedRunID: "queued"}
		pane := NewPane(80, FitHeight(80, 11, state))
		plain := ansi.Strip(pane.Render(state))
		if !strings.Contains(plain, "queue") || !strings.Contains(plain, "In queue") || !strings.Contains(plain, "Build in queue...") {
			t.Fatalf("queued pane missing expected text:\n%s", plain)
		}
	})

	t.Run("paused", func(t *testing.T) {
		run := &gojenkins.PipelineRun{
			ID:     "42",
			Status: "PAUSED_PENDING_INPUT",
			Stages: []gojenkins.PipelineNode{{ID: "10", Name: "Approve", Status: "PAUSED_PENDING_INPUT"}},
		}
		g := stagegraph.FromWFAPI(*run)
		state := PanelState{
			Title:      "[1] stages",
			Run:        run,
			Graph:      g,
			NavStages:  NavigableStages(stagegraph.Flatten(g)),
			FocusedIdx: 0,
		}
		pane := NewPane(100, FitHeight(100, 11, state))
		plain := ansi.Strip(pane.Render(state))
		firstLine, _, _ := strings.Cut(plain, "\n")
		if !strings.Contains(firstLine, "#42 · 1 paused") || !strings.Contains(firstLine, "Waiting for approval") {
			t.Fatalf("paused pane header missing expected text:\n%s", firstLine)
		}
	})

	t.Run("no stage data", func(t *testing.T) {
		run := &gojenkins.PipelineRun{ID: "9", Status: "FAILED", EndTime: 1000, Duration: 500}
		state := PanelState{Title: "[1] stages", Run: run}
		pane := NewPane(80, FitHeight(80, 11, state))
		plain := ansi.Strip(pane.Render(state))
		if !strings.Contains(plain, "No stage data") || !strings.Contains(plain, "check console log") {
			t.Fatalf("no-stage-data pane missing placeholder:\n%s", plain)
		}
		if !strings.Contains(strings.Split(plain, "\n")[0], "500ms") {
			t.Fatalf("no-stage-data header missing duration:\n%s", plain)
		}
	})
}

func TestPanePreservesScrollBeforeFirstRender(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	base := int64(1_700_000_000_000)
	stages := make([]gojenkins.PipelineNode, 0, 20)
	for i := range 20 {
		stages = append(stages, gojenkins.PipelineNode{
			ID:        string(rune('a' + i)),
			Name:      "Stage",
			Status:    "SUCCESS",
			StartTime: base + int64(i)*1000,
			Duration:  1000,
		})
	}
	run := &gojenkins.PipelineRun{ID: "5", Status: "SUCCESS", StartTime: base, EndTime: base + 20_000, Duration: 20_000, Stages: stages}
	g := stagegraph.FromWFAPI(*run)
	nav := NavigableStages(stagegraph.Flatten(g))

	pane := NewPane(100, 8)
	pane.EnsureStageVisible(g, 15)
	if pane.YOffset() == 0 {
		t.Fatal("EnsureStageVisible before first Render did not record non-zero YOffset")
	}
	_ = pane.Render(PanelState{Title: "[1] stages", Run: run, Graph: g, NavStages: nav, FocusedIdx: 15})
	if pane.YOffset() == 0 {
		t.Fatal("Render reset YOffset to 0")
	}
}

func TestPaneBottomBorderShowsFocusedStageNode(t *testing.T) {
	styles.SwitchTheme(styles.TokyoNight)
	theme := styles.GetTheme()
	base := int64(1_700_000_000_000)

	longPod := "jenkins-agent-go-1-24-multi-region-canary-worker-x7k9p"
	run := &gojenkins.PipelineRun{
		ID:        "20",
		Name:      "#20",
		Status:    "SUCCESS",
		StartTime: base,
		EndTime:   base + 12_000,
		Duration:  12_000,
		Stages: []gojenkins.PipelineNode{
			{ID: "6", Name: "Checkout", Status: "SUCCESS", StartTime: base, Duration: 2000, ExecNode: ""},
			{ID: "20", Name: "Unit", Status: "SUCCESS", StartTime: base + 2000, Duration: 5000, ExecNode: longPod},
			{ID: "30", Name: "Deploy", Status: "NOT_EXECUTED"},
		},
	}
	g := stagegraph.FromWFAPI(*run)
	nav := NavigableStages(stagegraph.Flatten(g))

	renderAt := func(width, focusedIdx int) (raw, plain, bottomLine string) {
		state := PanelState{
			Title:           "[1] stages",
			Run:             run,
			Graph:           g,
			NavStages:       nav,
			FocusedIdx:      focusedIdx,
			Active:          focusedIdx >= 0,
			CopyNodeKeyHint: "n",
		}
		pane := NewPane(width, FitHeight(width, 11, state))
		raw = pane.Render(state)
		plain = ansi.Strip(raw)
		lines := strings.Split(plain, "\n")
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != width {
				t.Errorf("width %d focus %d line %d = %d cells, want %d: %q", width, focusedIdx, i, got, width, line)
			}
		}
		return raw, plain, lines[len(lines)-1]
	}

	// Timeline table has no NODE column squeezing bars.
	_, plain0, bot0 := renderAt(120, 0)
	if strings.Contains(strings.Split(plain0, "\n")[1], "NODE") {
		t.Fatalf("timeline axis header should not include NODE column:\n%s", plain0)
	}
	if !strings.HasSuffix(bot0, " [n] node: built-in ─╯") {
		t.Fatalf("focused built-in stage bottom border = %q, want right-aligned [n] built-in readout", bot0)
	}

	// Long Kubernetes pod name fits untruncated on wide screens with [n] key hint and Info color.
	raw1, _, bot1 := renderAt(120, 1)
	if !strings.HasSuffix(bot1, " [n] node: "+longPod+" ─╯") {
		t.Fatalf("focused pod stage bottom border = %q, want full pod name with key hint", bot1)
	}
	wantStyled := theme.S().Base.Foreground(theme.Primary).Bold(true).Render("[n]") + " " +
		theme.S().Base.Foreground(theme.SubtleText).Render("node:") + " " +
		theme.S().Base.Foreground(theme.Info).Render(longPod)
	if !strings.Contains(raw1, wantStyled) {
		t.Fatalf("bottom border missing distinct key/value styles (%q): %q", wantStyled, raw1)
	}

	// Not-executed stage shows dimmed placeholder.
	_, _, bot2 := renderAt(120, 2)
	if !strings.HasSuffix(bot2, " [n] node: — ─╯") {
		t.Fatalf("not-executed stage bottom border = %q, want em-dash placeholder", bot2)
	}

	// Unfocused pane (FocusedIdx < 0, e.g. Job page while [1] builds is active)
	// summarizes the selected build's distinct nodes instead of hiding the readout.
	_, _, botUnfocused := renderAt(120, -1)
	if !strings.HasSuffix(botUnfocused, " [n] node: multiple (2) ─╯") {
		t.Fatalf("unfocused multi-node pane bottom border = %q, want multiple (2) summary", botUnfocused)
	}

	singlePodRun := &gojenkins.PipelineRun{
		ID: "21", Name: "#21", Status: "SUCCESS", StartTime: base, EndTime: base + 5_000, Duration: 5_000,
		Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: "SUCCESS", StartTime: base, Duration: 5000, ExecNode: longPod}},
	}
	singleGraph := stagegraph.FromWFAPI(*singlePodRun)
	singleNav := NavigableStages(stagegraph.Flatten(singleGraph))
	singleState := PanelState{
		Title: "[2] stages", Run: singlePodRun, Graph: singleGraph, NavStages: singleNav,
		FocusedIdx: -1, CopyNodeKeyHint: "n",
	}
	singlePane := NewPane(120, FitHeight(120, 11, singleState))
	singlePlain := ansi.Strip(singlePane.Render(singleState))
	singleBot := strings.Split(singlePlain, "\n")[len(strings.Split(singlePlain, "\n"))-1]
	if !strings.HasSuffix(singleBot, " [n] node: "+longPod+" ─╯") {
		t.Fatalf("unfocused single-node pane bottom border = %q, want single pod name", singleBot)
	}

	// Narrow panes middle-truncate very long pod names while keeping the unique suffix and exact width.
	_, _, botNarrow := renderAt(40, 1)
	if !strings.Contains(botNarrow, "[n] node:") || !strings.Contains(botNarrow, "…") || !strings.Contains(botNarrow, "x7k9p") {
		t.Fatalf("narrow bottom border should preserve pod suffix via middle truncation: %q", botNarrow)
	}
}

func TestPaneZoomedNoteInTopBorder(t *testing.T) {
	base := int64(1_700_000_000_000)
	run := &gojenkins.PipelineRun{
		ID: "21", Name: "#21", Status: "SUCCESS", StartTime: base, EndTime: base + 5_000, Duration: 5_000,
		Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: "SUCCESS", StartTime: base, Duration: 5000}},
	}
	g := stagegraph.FromWFAPI(*run)
	nav := NavigableStages(stagegraph.Flatten(g))
	state := PanelState{
		Title: "[1] stages", Run: run, Graph: g, NavStages: nav,
		FocusedIdx: 0, Active: true, Zoomed: true,
	}
	p := NewPane(100, 20)
	plain := ansi.Strip(p.Render(state))
	topBorder, _, _ := strings.Cut(plain, "\n")
	if !strings.Contains(topBorder, "#21 · 1 passed · zoomed") {
		t.Fatalf("zoomed stages top border = %q, want zoomed note", topBorder)
	}
}
