package job

import (
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/stagetimeline"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// stagesPane is the Job page's right detail pane ([2] stages). It previews the
// currently selected build's stages using the shared stagetimeline.Pane with
// zero horizontal overflow, vertical scrolling, and stage-level drill-in.
type stagesPane struct {
	pane              *stagetimeline.Pane
	run               *gojenkins.PipelineRun
	runID             string
	graph             stagegraph.Graph
	navStages         []stagegraph.StageNode
	focusedStageIdx   int
	userSelectedStage bool
	isFocused         bool

	keyMap *CommonKeyMap
}

func newStagesPane(width, height int, keyMap *CommonKeyMap) *stagesPane {
	return &stagesPane{
		pane:   stagetimeline.NewPane(width, max(4, height)),
		keyMap: keyMap,
	}
}

func (s *stagesPane) setSize(width, height int) {
	w := max(4, width)
	h := max(4, height)
	changed := s.pane.Width() != w || s.pane.Height() != h
	s.pane.SetSize(w, h)
	if changed {
		s.ensureFocusedStageVisible()
	}
}

func (s *stagesPane) pulseBar() *animation.PulseBar {
	if s == nil || s.pane == nil {
		return nil
	}
	return s.pane.PulseBar()
}

func (s *stagesPane) advanceAnimation() {
	if s != nil && s.pane != nil {
		s.pane.AdvanceAnimation()
	}
}

func (s *stagesPane) stopAnimation() {
	if s != nil && s.pane != nil {
		s.pane.StopAnimation()
	}
}

func (s *stagesPane) setRun(run *gojenkins.PipelineRun) {
	if run == nil {
		s.run = nil
		s.runID = ""
		s.graph = stagegraph.Graph{}
		s.navStages = nil
		s.focusedStageIdx = 0
		s.userSelectedStage = false
		s.pane.SetYOffset(0)
		return
	}

	prevRunID := s.runID
	prevStageID := s.focusedStageID()
	prevStageIdx := s.focusedStageIdx
	iw, ih := s.pane.InnerSize()
	prevLine := -1
	prevVisible := false
	if prevRunID == run.ID && len(s.navStages) > 0 {
		prevLine = stagetimeline.FocusedLineIndex(s.graph, iw, prevStageIdx)
		y := s.pane.YOffset()
		prevVisible = prevLine >= y && prevLine < y+ih
	}

	s.run = run
	s.runID = run.ID
	s.graph = stagegraph.FromWFAPI(*run)
	rows := stagegraph.Flatten(s.graph)
	s.navStages = stagetimeline.NavigableStages(rows)

	if len(s.navStages) == 0 {
		s.focusedStageIdx = 0
		s.userSelectedStage = false
		s.pane.SetYOffset(0)
		return
	}

	if prevRunID != run.ID {
		s.userSelectedStage = false
		if focusIdx := stagegraph.InitialFocusIndex(rows); focusIdx >= 0 {
			s.focusedStageIdx = focusIdx
		} else {
			s.focusedStageIdx = 0
		}
		s.pane.SetYOffset(0)
		s.ensureFocusedStageVisible()
		return
	}

	revealIfMoved := func(selectionChanged bool) {
		if selectionChanged {
			s.ensureFocusedStageVisible()
			return
		}
		if prevVisible && prevLine >= 0 {
			nextLine := stagetimeline.FocusedLineIndex(s.graph, iw, s.focusedStageIdx)
			if nextLine != prevLine {
				s.ensureFocusedStageVisible()
			}
		}
	}

	if s.userSelectedStage && prevStageID != "" {
		for i := range s.navStages {
			if s.navStages[i].ID == prevStageID {
				s.focusedStageIdx = i
				revealIfMoved(i != prevStageIdx)
				return
			}
		}
		// Previously selected stage disappeared; fall back to status-based focus.
		s.userSelectedStage = false
	}
	if !s.userSelectedStage {
		if focusIdx := stagegraph.InitialFocusIndex(rows); focusIdx >= 0 {
			changed := focusIdx != prevStageIdx || prevStageID != s.navStages[focusIdx].ID
			s.focusedStageIdx = focusIdx
			revealIfMoved(changed)
			return
		}
	}
	nextIdx := clampInt(s.focusedStageIdx, 0, len(s.navStages)-1)
	changed := nextIdx != prevStageIdx
	s.focusedStageIdx = nextIdx
	revealIfMoved(changed)
}

func (s *stagesPane) focusedStage() (stagegraph.StageNode, bool) {
	if s.focusedStageIdx < 0 || s.focusedStageIdx >= len(s.navStages) {
		return stagegraph.StageNode{}, false
	}
	return s.navStages[s.focusedStageIdx], true
}

func (s *stagesPane) focusedStageID() string {
	if st, ok := s.focusedStage(); ok {
		return st.ID
	}
	return ""
}

func (s *stagesPane) hasRunningStage() bool {
	if s.run == nil || len(s.run.Stages) == 0 {
		return false
	}
	return stagetimeline.HasRunningStage(s.graph, s.run)
}

func (s *stagesPane) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if s.keyMap == nil {
		return nil
	}
	if len(s.navStages) > 0 {
		switch {
		case key.Matches(msg, s.keyMap.Down):
			if s.focusedStageIdx < len(s.navStages)-1 {
				s.focusedStageIdx++
			}
			s.userSelectedStage = true
			s.ensureFocusedStageVisible()
			return nil
		case key.Matches(msg, s.keyMap.Up):
			if s.focusedStageIdx > 0 {
				s.focusedStageIdx--
			}
			s.userSelectedStage = true
			s.ensureFocusedStageVisible()
			return nil
		}
	}
	return s.pane.UpdateViewport(msg)
}

func (s *stagesPane) ensureFocusedStageVisible() {
	if s.pane == nil || s.run == nil || len(s.run.Stages) == 0 {
		return
	}
	s.pane.EnsureStageVisible(s.graph, s.focusedStageIdx)
}

func (s *stagesPane) panelState(loading bool, loadingSpinner string) stagetimeline.PanelState {
	title := "stages"
	copyNodeKey := "n"
	if s.keyMap != nil {
		title = paneTitle(s.keyMap.FocusStages, "stages")
		copyNodeKey = firstKey(s.keyMap.CopyNode, "n")
	}
	focusedIdx := -1
	if s.isFocused {
		focusedIdx = s.focusedStageIdx
	}
	return stagetimeline.PanelState{
		Title:           title,
		Run:             s.run,
		QueuedRunID:     queuedRunID,
		Graph:           s.graph,
		NavStages:       s.navStages,
		FocusedIdx:      focusedIdx,
		Active:          s.isFocused,
		Loading:         loading,
		LoadingSpinner:  loadingSpinner,
		CopyNodeKeyHint: copyNodeKey,
	}
}

func (s *stagesPane) render(loading bool, loadingSpinner string) string {
	return s.pane.Render(s.panelState(loading, loadingSpinner))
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
