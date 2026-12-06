package stagetimeline

import (
	"fmt"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
)

// PanelState describes the data and visual state rendered by a framed Stage
// Timeline panel on both the Job page ([2] stages) and Build page ([1] stages).
type PanelState struct {
	Title           string
	Run             *gojenkins.PipelineRun
	QueuedRunID     string
	Graph           stagegraph.Graph
	NavStages       []stagegraph.StageNode
	FocusedIdx      int
	Active          bool
	Zoomed          bool
	Loading         bool
	LoadingSpinner  string
	PulseView       string
	NowMillis       int64
	CopyNodeKeyHint string
}

// Pane is the shared framed Stage Timeline panel used by both the Job page
// preview pane and the Build page top stages pane. It owns the rounded frame
// header (#N · summary and status/duration readout), empty/queued/no-stage-data
// placeholders, vertical viewport scrolling, and running-stage pulse animation.
type Pane struct {
	width, height int
	viewport      viewport.Model
	yOffset       int
	pulseBar      *animation.PulseBar
}

// NewPane creates a framed stages timeline pane with the given outer cell size.
func NewPane(width, height int) *Pane {
	p := &Pane{
		viewport: viewport.New(),
		pulseBar: animation.New(animation.Settings{Width: 14, FPS: 10}),
	}
	p.SetSize(width, height)
	return p
}

// SetSize updates the pane's outer cell dimensions and syncs its viewport.
func (p *Pane) SetSize(width, height int) {
	p.width = max(4, width)
	p.height = max(3, height)
	iw, ih := p.InnerSize()
	p.viewport.SetWidth(iw)
	p.viewport.SetHeight(ih)
}

// Width returns the pane's outer width including left/right borders.
func (p *Pane) Width() int { return p.width }

// Height returns the pane's outer height including top/bottom borders.
func (p *Pane) Height() int { return p.height }

// InnerSize returns the drawable content dimensions inside the frame borders.
func (p *Pane) InnerSize() (w, h int) {
	return max(1, p.width-2), max(1, p.height-2)
}

// PulseBar returns the pulse animation backing running stage bars.
func (p *Pane) PulseBar() *animation.PulseBar {
	if p == nil {
		return nil
	}
	return p.pulseBar
}

// AdvanceAnimation advances the running-stage pulse bar by one frame.
func (p *Pane) AdvanceAnimation() {
	if p != nil && p.pulseBar != nil {
		p.pulseBar.Step()
	}
}

// StopAnimation stops the pulse bar animation.
func (p *Pane) StopAnimation() {
	if p != nil && p.pulseBar != nil {
		p.pulseBar.Stop()
	}
}

// Viewport returns the underlying vertical scroll viewport.
func (p *Pane) Viewport() *viewport.Model {
	if p == nil {
		return nil
	}
	return &p.viewport
}

// YOffset returns the current vertical scroll offset.
func (p *Pane) YOffset() int {
	if p == nil {
		return 0
	}
	if p.viewport.TotalLineCount() > 0 {
		return p.viewport.YOffset()
	}
	return p.yOffset
}

// SetYOffset sets the vertical scroll offset, preserving it until the first
// timeline render populates the viewport.
func (p *Pane) SetYOffset(y int) {
	if p == nil {
		return
	}
	y = max(0, y)
	p.yOffset = y
	p.viewport.SetYOffset(y)
}

// UpdateViewport forwards viewport scroll keys/messages to the timeline.
func (p *Pane) UpdateViewport(msg tea.Msg) tea.Cmd {
	if p == nil {
		return nil
	}
	vp, cmd := p.viewport.Update(msg)
	p.viewport = vp
	p.yOffset = p.viewport.YOffset()
	return cmd
}

// EnsureStageVisible scrolls the viewport so focusedIdx stays on screen.
func (p *Pane) EnsureStageVisible(g stagegraph.Graph, focusedIdx int) {
	if p == nil || focusedIdx < 0 {
		return
	}
	iw, ih := p.InnerSize()
	if ih <= 0 {
		return
	}
	line := FocusedLineIndex(g, iw, focusedIdx)
	y := p.YOffset()
	if line < y {
		p.SetYOffset(max(0, line-1))
	} else if line >= y+ih {
		p.SetYOffset(line - ih + 1)
	}
}

// FrameOpts constructs the shared rounded frame border options for state.
func (p *Pane) FrameOpts(state PanelState) block.FrameOpts {
	title := state.Title
	if title == "" {
		title = "stages"
	}
	iw, _ := p.InnerSize()
	note := RunNote(state.Run, state.NavStages, state.QueuedRunID)
	if state.Zoomed {
		if note != "" {
			note += " · zoomed"
		} else {
			note = "zoomed"
		}
	}
	return block.FrameOpts{
		Title:       title,
		Note:        note,
		Right:       RunRightReadout(state.Run),
		BottomRight: StageNodeReadout(state.NavStages, state.FocusedIdx, state.CopyNodeKeyHint, iw),
		Width:       p.width,
		Height:      p.height,
		Active:      state.Active,
	}
}

// StageNodeReadout formats the bottom-right border readout showing the focused
// stage's execution node — or, when no stage is focused (such as the Job page
// while [1] builds is active), the selected build's node summary — paired with
// an optional `[key]` fast-copy hint (e.g. `[n] node: k8s-worker-x7k9p`).
// Long names middle-truncate only when they exceed the available border width so
// Kubernetes pod names fit in full on wide terminals and still keep their unique
// suffix on narrow screens.
func StageNodeReadout(nav []stagegraph.StageNode, focusedIdx int, copyKeyHint string, innerW int) string {
	text, isNamed := stageNodeSummary(nav, focusedIdx)
	if text == "" {
		return ""
	}
	const labelText = "node:"
	prefixLen := len(labelText)
	if copyKeyHint != "" {
		prefixLen += len(copyKeyHint) + 3 // "[<key>] "
	}
	// Reserve `╰─`, `" "` + prefix + `" "`, `" ─╯"` so the node name can use
	// almost the entire bottom border before middle-truncating.
	if maxNodeW := innerW - prefixLen - 6; maxNodeW > 0 {
		text = middleTruncate(text, maxNodeW)
	}
	t := styles.GetTheme()
	keyStyle := t.S().Base.Foreground(t.SubtleText)
	var valStyle lipgloss.Style
	switch {
	case isNamed:
		valStyle = t.S().Base.Foreground(t.Info)
	case text == "—":
		valStyle = keyStyle
	default:
		valStyle = t.S().Base.Foreground(t.FgBase)
	}
	var prefix string
	if copyKeyHint != "" {
		hintStyle := t.S().Base.Foreground(t.Primary).Bold(true)
		prefix = hintStyle.Render("["+copyKeyHint+"]") + " "
	}
	return prefix + keyStyle.Render(labelText) + " " + valStyle.Render(text)
}

func stageNodeSummary(nav []stagegraph.StageNode, focusedIdx int) (text string, isNamed bool) {
	if len(nav) == 0 {
		return "", false
	}
	if focusedIdx >= 0 && focusedIdx < len(nav) {
		return stageNodeDisplay(nav[focusedIdx])
	}
	// No stage row focused (e.g. Job page while [1] builds is active): summarize
	// distinct nodes across all navigable stages in first-appearance order.
	seen := make(map[string]struct{}, len(nav))
	var distinct []string
	var distinctNamed []bool
	for i := range nav {
		label, named := stageNodeDisplay(nav[i])
		if label == "" || label == "—" {
			continue
		}
		if _, ok := seen[label]; ok {
			continue
		}
		seen[label] = struct{}{}
		distinct = append(distinct, label)
		distinctNamed = append(distinctNamed, named)
	}
	switch len(distinct) {
	case 0:
		return "—", false
	case 1:
		return distinct[0], distinctNamed[0]
	default:
		return fmt.Sprintf("multiple (%d)", len(distinct)), false
	}
}

// Render draws the framed Stage Timeline panel for state.
func (p *Pane) Render(state PanelState) string {
	opts := p.FrameOpts(state)
	iw, ih := p.InnerSize()
	t := styles.GetTheme()

	if state.Loading {
		body := t.S().Base.Render(fmt.Sprintf("%s Loading...", state.LoadingSpinner))
		return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, body))
	}
	if state.Run == nil {
		empty := t.S().Base.Foreground(t.Grey).Italic(true).Render("No pipeline runs found")
		return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, empty))
	}
	if len(state.Run.Stages) == 0 {
		status := buildstatus.PipelineStatus(state.Run.Status).
			NormalizeQueueState(0, state.Run.EndTime)
		var placeholder string
		if status.IsActive(state.Run.EndTime) {
			placeholder = t.S().Base.Foreground(t.Grey).Bold(true).Italic(true).Render("Build in queue...")
		} else {
			placeholder = lipgloss.JoinVertical(lipgloss.Center,
				t.S().Base.Foreground(t.Grey).Bold(true).Render("No stage data"),
				t.S().Base.Foreground(t.SubtleText).Italic(true).Render("check console log"),
			)
		}
		return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, placeholder))
	}

	pulseView := state.PulseView
	if pulseView == "" && p.pulseBar != nil {
		pulseView = p.pulseBar.View()
	}
	timeline := Render(Options{
		Graph:        state.Graph,
		ContentWidth: iw,
		FocusedIdx:   state.FocusedIdx,
		PulseView:    pulseView,
		NowMillis:    state.NowMillis,
	})
	p.viewport.SetWidth(iw)
	p.viewport.SetHeight(ih)
	p.viewport.Style = lipgloss.NewStyle()
	y := p.YOffset()
	p.viewport.SetContent(timeline)
	p.viewport.SetYOffset(y)
	p.yOffset = p.viewport.YOffset()
	return block.RenderFrame(opts, p.viewport.View())
}

// LineCount returns the number of lines Render produces for g at contentW.
func LineCount(g stagegraph.Graph, contentW int) int {
	rows := stagegraph.Flatten(g)
	if len(rows) == 0 {
		return 0
	}
	_, barW, _ := ColumnWidths(contentW)
	lines := len(rows)
	if barW >= MinBarWidth {
		lines += 2
	}
	return lines
}

// FitHeight computes the outer framed height (including top/bottom borders)
// needed for state at outer width, capping the inner content height at maxInnerH.
func FitHeight(width, maxInnerH int, state PanelState) int {
	maxInnerH = max(1, maxInnerH)
	if state.Loading || state.Run == nil {
		return 1 + 2
	}
	if len(state.Run.Stages) == 0 {
		status := buildstatus.PipelineStatus(state.Run.Status).
			NormalizeQueueState(0, state.Run.EndTime)
		if status.IsActive(state.Run.EndTime) {
			return 1 + 2
		}
		return min(2, maxInnerH) + 2
	}
	iw := max(1, max(4, width)-2)
	lines := LineCount(state.Graph, iw)
	if lines <= 0 {
		lines = 1
	}
	return max(1, min(lines, maxInnerH)) + 2
}

// RunNote formats the left-edge secondary note for a stages panel border
// (e.g. "#18 · 29 passed", "queue", or "#18").
func RunNote(run *gojenkins.PipelineRun, nav []stagegraph.StageNode, queuedRunID string) string {
	if run == nil {
		return ""
	}
	runLabel := ""
	switch {
	case queuedRunID != "" && run.ID == queuedRunID:
		runLabel = "queue"
	case run.ID != "":
		runLabel = "#" + run.ID
	case run.Name != "":
		runLabel = run.Name
	}
	summary, _ := SummaryMeta(nav)
	switch {
	case runLabel != "" && summary != "":
		return runLabel + " · " + summary
	case runLabel != "":
		return runLabel
	default:
		return summary
	}
}

// RunRightReadout formats the right-edge status and compact duration readout
// for a stages panel border (e.g. "✓ 1m 1s", "In queue", or "◔ Waiting for approval").
func RunRightReadout(run *gojenkins.PipelineRun) string {
	if run == nil {
		return ""
	}
	t := styles.GetTheme()
	status := buildstatus.PipelineStatus(run.Status).
		NormalizeQueueState(len(run.Stages), run.EndTime)
	switch status.Activity(run.EndTime) {
	case buildstatus.ActivityQueued:
		return t.S().Base.Foreground(t.Grey).Italic(true).Render("In queue")
	case buildstatus.ActivityPaused:
		return t.S().Base.Foreground(t.Warning).Render(styles.WaitingIcon + " " + status.Label())
	}

	icon := runStatusIcon(run, status, t)
	dur := util.FormatCompactDuration(run.Duration)
	return icon + " " + t.S().Base.Foreground(t.SubtleText).Render(dur)
}

// RunShowsSpinner reports whether run is executing or has an actively running stage.
func RunShowsSpinner(run *gojenkins.PipelineRun) bool {
	if run == nil {
		return false
	}
	status := buildstatus.PipelineStatus(run.Status).
		NormalizeQueueState(len(run.Stages), run.EndTime)
	if status.IsExecuting() {
		return true
	}
	for i := range run.Stages {
		if buildstatus.PipelineStatus(run.Stages[i].Status).Activity(0) == buildstatus.ActivityRunning {
			return true
		}
	}
	return false
}

// HasRunningStage reports whether any stage in g (or run when g is empty) is
// actively executing and should animate its bar.
func HasRunningStage(g stagegraph.Graph, run *gojenkins.PipelineRun) bool {
	if len(g.Nodes) > 0 {
		return g.HasRunningStage()
	}
	if run == nil {
		return false
	}
	for i := range run.Stages {
		if buildstatus.PipelineStatus(run.Stages[i].Status).Activity(0) == buildstatus.ActivityRunning {
			return true
		}
	}
	return false
}

func runStatusIcon(run *gojenkins.PipelineRun, status buildstatus.PipelineStatus, t *styles.Theme) string {
	if RunShowsSpinner(run) {
		return t.S().Base.Foreground(t.Running).Render(styles.WaitingIcon)
	}
	switch status.Outcome() {
	case buildstatus.OutcomeSuccess:
		return t.S().StyledIcons.Success
	case buildstatus.OutcomeFailure:
		return t.S().StyledIcons.Failure
	case buildstatus.OutcomeUnstable:
		return t.S().Base.Foreground(t.Warning).Render(styles.WaitingIcon)
	case buildstatus.OutcomeAborted:
		return t.S().Base.Foreground(t.Grey).Render(styles.NotBuildedIcon)
	default:
		return t.S().StyledIcons.NotBuilt
	}
}
