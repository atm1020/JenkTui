package build

import (
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/stagetimeline"
)

const (
	timelineMinHeight = 4
	timelineMaxHeight = 11
)

func (m *Model) pulseBar() *animation.PulseBar {
	if m.stagesPane == nil {
		return nil
	}
	return m.stagesPane.PulseBar()
}

func (m *Model) stagesPanelState() stagetimeline.PanelState {
	title := "stages"
	copyNodeKey := "n"
	if m.keyMap != nil {
		title = paneTitle(m.keyMap.FocusStages, "stages")
		copyNodeKey = firstKey(m.keyMap.CopyNode, "n")
	}
	run := m.pipelineRun
	return stagetimeline.PanelState{
		Title:           title,
		Run:             &run,
		Graph:           m.currentStageGraph(),
		NavStages:       m.navigableStages(),
		FocusedIdx:      m.focusedStageIdx,
		Active:          m.activePane == paneStages,
		Zoomed:          m.stagesZoomed,
		CopyNodeKeyHint: copyNodeKey,
	}
}

func (m *Model) stagesPanelHeight() int {
	if m.stagesZoomed {
		return max(3, m.wHeight)
	}
	width := max(4, m.wWidth)
	maxInnerH := timelineMaxHeight
	if m.wHeight > 0 {
		maxInnerH = clampInt(m.wHeight*28/100, timelineMinHeight, timelineMaxHeight)
	}
	return stagetimeline.FitHeight(width, maxInnerH, m.stagesPanelState())
}

func (m *Model) syncStagesPaneSize() {
	if m.stagesPane == nil {
		return
	}
	m.stagesPane.SetSize(max(4, m.wWidth), m.stagesPanelHeight())
}

// renderTimeline draws the Build page's Stage Timeline View body.
func (m *Model) renderTimeline() string {
	var pulseView string
	if pb := m.pulseBar(); pb != nil {
		pulseView = pb.View()
	}
	return stagetimeline.Render(stagetimeline.Options{
		Graph:        m.currentStageGraph(),
		ContentWidth: m.timelineContentWidth(),
		FocusedIdx:   m.focusedStageIdx,
		PulseView:    pulseView,
	})
}

func (m *Model) timelineContentWidth() int {
	// Framed stages panel reserves 2 columns for left/right borders.
	w := m.wWidth - 2
	if w <= 0 {
		return 80
	}
	return w
}

func runningBarPattern(width int, pulseRunes []rune) string {
	return stagetimeline.RunningBarPattern(width, pulseRunes)
}

func (m *Model) ensureFocusedStageVisible() {
	if m.stagesPane == nil || len(m.pipelineRun.Stages) == 0 {
		return
	}
	m.syncStagesPaneSize()
	m.stagesPane.EnsureStageVisible(m.currentStageGraph(), m.focusedStageIdx)
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
