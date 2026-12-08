package build

import (
	cc "context"
	"errors"
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

type sidebarRowKind int

const (
	sidebarRowGroup sidebarRowKind = iota
	sidebarRowStage
	sidebarRowStep
	sidebarRowLoading
	sidebarRowEmpty
)

type sidebarRow struct {
	kind       sidebarRowKind
	depth      int
	stageID    string
	stageName  string
	navIdx     int
	status     buildstatus.PipelineStatus
	durationMs int64
	expanded   bool
	step       gojenkins.PipelineNode
	stepIdx    int
}

func (r sidebarRow) selectable() bool {
	return r.kind == sidebarRowStage || r.kind == sidebarRowStep
}

// logSidebar is the collapsible Stages/Steps outline rendered on the right side
// of the zoomed log pane. It preserves stagegraph's parallel/nested hierarchy
// and caches downloaded stage flow nodes per stage ID.
type logSidebar struct {
	open          bool
	focused       bool
	width, height int
	scrollOffset  int

	expanded     map[string]bool
	nodeCache    map[string]gojenkins.PipelineNode
	loadingStage map[string]bool

	rows          []sidebarRow
	cursor        int
	toggleKeyHint string
}

func newLogSidebar(width, height int) *logSidebar {
	return &logSidebar{
		width:        max(4, width),
		height:       max(4, height),
		expanded:     make(map[string]bool),
		nodeCache:    make(map[string]gojenkins.PipelineNode),
		loadingStage: make(map[string]bool),
		cursor:       -1,
	}
}

func (s *logSidebar) innerSize() (w, h int) {
	return max(1, s.width-2), max(1, s.height-2)
}

func (s *logSidebar) setSize(width, height int) {
	s.width = max(4, width)
	s.height = max(4, height)
	s.ensureCursorVisible()
}

func (s *logSidebar) cacheNode(node gojenkins.PipelineNode) {
	if node.ID == "" {
		return
	}
	s.nodeCache[node.ID] = node
	delete(s.loadingStage, node.ID)
}

func (s *logSidebar) cachedNode(stageID string) (gojenkins.PipelineNode, bool) {
	if stageID == "" {
		return gojenkins.PipelineNode{}, false
	}
	node, ok := s.nodeCache[stageID]
	return node, ok
}

func (s *logSidebar) clearLoading(stageID string) {
	delete(s.loadingStage, stageID)
}

func (s *logSidebar) currentRow() (sidebarRow, bool) {
	if s.cursor < 0 || s.cursor >= len(s.rows) {
		return sidebarRow{}, false
	}
	return s.rows[s.cursor], true
}

func (s *logSidebar) rebuild(graph stagegraph.Graph) {
	var prevKind sidebarRowKind
	var prevStageID, prevStepID string
	hadPrev := false
	if row, ok := s.currentRow(); ok {
		hadPrev = true
		prevKind = row.kind
		prevStageID = row.stageID
		prevStepID = row.step.ID
	}

	flat := stagegraph.Flatten(graph)
	rows := make([]sidebarRow, 0, len(flat))
	for _, tr := range flat {
		if !tr.Navigable {
			rows = append(rows, sidebarRow{
				kind:       sidebarRowGroup,
				depth:      tr.Depth,
				stageID:    tr.Node.ID,
				stageName:  tr.Node.Name,
				navIdx:     -1,
				status:     tr.Node.Status,
				durationMs: tr.Node.DurationMillis,
			})
			continue
		}

		isExpanded := s.expanded[tr.Node.ID]
		rows = append(rows, sidebarRow{
			kind:       sidebarRowStage,
			depth:      tr.Depth,
			stageID:    tr.Node.ID,
			stageName:  tr.Node.Name,
			navIdx:     tr.NavIndex,
			status:     tr.Node.Status,
			durationMs: tr.Node.DurationMillis,
			expanded:   isExpanded,
		})

		if !isExpanded {
			continue
		}
		if node, ok := s.nodeCache[tr.Node.ID]; ok {
			if len(node.StageFlowNodes) == 0 {
				rows = append(rows, sidebarRow{
					kind:    sidebarRowEmpty,
					depth:   tr.Depth + 1,
					stageID: tr.Node.ID,
					navIdx:  -1,
				})
				continue
			}
			for i, step := range node.StageFlowNodes {
				rows = append(rows, sidebarRow{
					kind:       sidebarRowStep,
					depth:      tr.Depth + 1,
					stageID:    tr.Node.ID,
					stageName:  tr.Node.Name,
					navIdx:     tr.NavIndex,
					status:     buildstatus.PipelineStatus(step.Status),
					durationMs: step.Duration,
					step:       step,
					stepIdx:    i,
				})
			}
		} else {
			rows = append(rows, sidebarRow{
				kind:    sidebarRowLoading,
				depth:   tr.Depth + 1,
				stageID: tr.Node.ID,
				navIdx:  -1,
			})
		}
	}

	s.rows = rows
	s.restoreCursor(hadPrev, prevKind, prevStageID, prevStepID)
	s.ensureCursorVisible()
}

func (s *logSidebar) restoreCursor(hadPrev bool, prevKind sidebarRowKind, prevStageID, prevStepID string) {
	if len(s.rows) == 0 {
		s.cursor = -1
		s.scrollOffset = 0
		return
	}
	if hadPrev {
		if prevKind == sidebarRowStep && prevStepID != "" {
			for i, r := range s.rows {
				if r.kind == sidebarRowStep && r.stageID == prevStageID && r.step.ID == prevStepID {
					s.cursor = i
					return
				}
			}
		}
		if prevStageID != "" {
			for i, r := range s.rows {
				if r.kind == sidebarRowStage && r.stageID == prevStageID {
					s.cursor = i
					return
				}
			}
		}
	}
	if s.cursor >= 0 && s.cursor < len(s.rows) && s.rows[s.cursor].selectable() {
		return
	}
	s.cursor = s.firstSelectableIndex()
}

func (s *logSidebar) firstSelectableIndex() int {
	for i, r := range s.rows {
		if r.selectable() {
			return i
		}
	}
	return -1
}

// openWithSelection opens the side panel with only activeStageID expanded
// (other stages collapsed) and positions the cursor on activeStepID or activeStageID.
// It reports whether activeStageID needs an on-demand GetNode fetch.
func (s *logSidebar) openWithSelection(graph stagegraph.Graph, activeStageID, activeStepID string) bool {
	s.open = true
	clear(s.expanded)
	needsFetch := false
	if activeStageID != "" {
		s.expanded[activeStageID] = true
		if _, ok := s.nodeCache[activeStageID]; !ok && !s.loadingStage[activeStageID] {
			s.loadingStage[activeStageID] = true
			needsFetch = true
		}
	}
	s.rebuild(graph)
	if !s.selectStep(activeStageID, activeStepID) {
		s.selectStage(activeStageID)
	}
	s.ensureCursorVisible()
	return needsFetch
}

func (s *logSidebar) selectStage(stageID string) bool {
	if stageID == "" {
		return false
	}
	for i, r := range s.rows {
		if r.kind == sidebarRowStage && r.stageID == stageID {
			s.cursor = i
			s.ensureCursorVisible()
			return true
		}
	}
	return false
}

func (s *logSidebar) selectStep(stageID, stepID string) bool {
	if stageID == "" || stepID == "" {
		return false
	}
	for i, r := range s.rows {
		if r.kind == sidebarRowStep && r.stageID == stageID && r.step.ID == stepID {
			s.cursor = i
			s.ensureCursorVisible()
			return true
		}
	}
	return false
}

func (s *logSidebar) moveCursor(delta int) (sidebarRow, bool) {
	if len(s.rows) == 0 || delta == 0 {
		return sidebarRow{}, false
	}
	step := 1
	if delta < 0 {
		step = -1
	}
	start := s.cursor
	if start < 0 {
		if idx := s.firstSelectableIndex(); idx >= 0 {
			s.cursor = idx
			s.ensureCursorVisible()
			return s.rows[idx], true
		}
		return sidebarRow{}, false
	}
	for i := start + step; i >= 0 && i < len(s.rows); i += step {
		if s.rows[i].selectable() {
			s.cursor = i
			s.ensureCursorVisible()
			return s.rows[i], true
		}
	}
	return s.rows[s.cursor], false
}

func (s *logSidebar) jumpToParentStage() (sidebarRow, bool) {
	row, ok := s.currentRow()
	if !ok || row.kind != sidebarRowStep {
		return sidebarRow{}, false
	}
	for i := s.cursor - 1; i >= 0; i-- {
		if s.rows[i].kind == sidebarRowStage && s.rows[i].stageID == row.stageID {
			s.cursor = i
			s.ensureCursorVisible()
			return s.rows[i], true
		}
	}
	return sidebarRow{}, false
}

func (s *logSidebar) setExpanded(stageID string, expanded bool, graph stagegraph.Graph) bool {
	if stageID == "" {
		return false
	}
	needsFetch := false
	if expanded {
		s.expanded[stageID] = true
		if _, ok := s.nodeCache[stageID]; !ok && !s.loadingStage[stageID] {
			s.loadingStage[stageID] = true
			needsFetch = true
		}
	} else {
		delete(s.expanded, stageID)
	}
	s.rebuild(graph)
	return needsFetch
}

func (s *logSidebar) ensureCursorVisible() {
	_, ih := s.innerSize()
	if ih <= 0 || len(s.rows) == 0 {
		s.scrollOffset = 0
		return
	}
	maxOffset := max(0, len(s.rows)-ih)
	if s.scrollOffset > maxOffset {
		s.scrollOffset = maxOffset
	}
	if s.scrollOffset < 0 {
		s.scrollOffset = 0
	}
	if s.cursor < 0 {
		return
	}
	if s.cursor < s.scrollOffset {
		s.scrollOffset = s.cursor
	} else if s.cursor >= s.scrollOffset+ih {
		s.scrollOffset = s.cursor - ih + 1
	}
	if s.scrollOffset > maxOffset {
		s.scrollOffset = maxOffset
	}
}

func (s *logSidebar) isAnimating() bool {
	if len(s.loadingStage) > 0 {
		return true
	}
	for _, r := range s.rows {
		if r.status.IsExecuting() {
			return true
		}
	}
	return false
}

func (s *logSidebar) render(loading bool, spinnerView string, stageCount int) string {
	t := styles.GetTheme()
	iw, ih := s.innerSize()

	title := "stages"
	if s.toggleKeyHint != "" {
		title = fmt.Sprintf("[%s] stages", s.toggleKeyHint)
	}
	var right string
	if stageCount > 0 {
		right = t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("%d", stageCount))
	}

	var body string
	switch {
	case loading && len(s.rows) == 0:
		msg := t.S().Base.Foreground(t.SubtleText).Render(spinnerView + " Loading stages…")
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, ansi.Truncate(msg, iw, "…"))
	case len(s.rows) == 0:
		msg := t.S().Base.Foreground(t.Grey).Italic(true).Render("No stages available")
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, ansi.Truncate(msg, iw, "…"))
	default:
		s.ensureCursorVisible()
		start := min(s.scrollOffset, len(s.rows))
		end := min(start+ih, len(s.rows))
		lines := make([]string, 0, ih)
		for i := start; i < end; i++ {
			lines = append(lines, s.renderRow(s.rows[i], i == s.cursor, iw, spinnerView, t))
		}
		for len(lines) < ih {
			lines = append(lines, "")
		}
		body = strings.Join(lines, "\n")
	}

	return renderPanelFrame(panelFrameOpts{
		Title:  title,
		Right:  right,
		Width:  s.width,
		Height: s.height,
		Active: s.focused,
	}, body)
}

func (s *logSidebar) renderRow(row sidebarRow, isSelected bool, innerW int, spinnerView string, t *styles.Theme) string {
	indent := strings.Repeat("  ", min(row.depth, 4))

	switch row.kind {
	case sidebarRowGroup:
		prefix := " " + indent
		name := row.stageName
		if name == "" {
			name = "Parallel"
		}
		line := t.S().Base.Foreground(t.SubtleText).Bold(true).Render(prefix + name)
		return ansi.Truncate(line, innerW, "…")

	case sidebarRowLoading:
		text := " " + indent + "  " + spinnerView + " Loading steps…"
		return ansi.Truncate(t.S().Base.Foreground(t.SubtleText).Italic(true).Render(text), innerW, "…")

	case sidebarRowEmpty:
		text := " " + indent + "  No steps"
		return ansi.Truncate(t.S().Base.Foreground(t.Grey).Italic(true).Render(text), innerW, "…")
	}

	rowBase := t.S().Base
	if isSelected {
		rowBase = rowBase.Background(t.SelectedBackground)
	}

	var leadText string
	var leadStyled string
	if row.kind == sidebarRowStage {
		chevron := "▸"
		if row.expanded {
			chevron = "▾"
		}
		leadText = " " + indent + chevron + " "
		if isSelected {
			leadStyled = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render(leadText)
		} else {
			leadStyled = rowBase.Foreground(t.SubtleText).Render(leadText)
		}
	} else {
		leadText = " " + indent + "  "
		if isSelected {
			leadStyled = rowBase.Foreground(t.StageFocusedBorder).Bold(true).Render(" " + indent + "▸ ")
		} else {
			leadStyled = rowBase.Render(leadText)
		}
	}

	icon := sidebarStatusIcon(row.status, isSelected, spinnerView, t)
	iconW := ansi.StringWidth(icon)

	var rightText string
	var rightStyled string
	if row.status.Activity(0) == buildstatus.ActivityPaused {
		rightText = "paused"
		rightStyled = rowBase.Foreground(t.Warning).Render(rightText)
	} else {
		if row.status.Outcome() == buildstatus.OutcomeNotBuilt {
			rightText = "-"
		} else {
			rightText = util.FormatDuration(row.durationMs)
		}
		durStyle := rowBase.Foreground(t.SubtleText)
		if isSelected {
			durStyle = rowBase.Foreground(t.FgBase).Bold(true)
		}
		rightStyled = durStyle.Render(rightText)
	}

	leadW := ansi.StringWidth(leadText)
	rightW := ansi.StringWidth(rightText)
	// Layout: lead + icon + " "(1) + name + gap(>=1) + right + " "(1)
	availNameW := innerW - leadW - iconW - 1 - 1 - rightW - 1
	if availNameW < 4 {
		rightStyled = ""
		rightW = 0
		availNameW = max(1, innerW-leadW-iconW-1-1)
	}

	rawName := row.stageName
	if row.kind == sidebarRowStep {
		rawName = row.step.Name
	}
	name := ansi.Truncate(rawName, availNameW, "…")
	nameStyle := rowBase
	switch {
	case isSelected:
		nameStyle = nameStyle.Foreground(t.FgBase).Bold(true)
	case row.status.Outcome() == buildstatus.OutcomeFailure:
		nameStyle = nameStyle.Foreground(t.Error)
	case row.status.Outcome() == buildstatus.OutcomeNotBuilt:
		nameStyle = nameStyle.Foreground(t.SubtleText)
	case row.kind == sidebarRowStage:
		nameStyle = nameStyle.Foreground(t.FgBase)
	}

	used := leadW + iconW + 1 + ansi.StringWidth(name) + rightW
	if rightW > 0 {
		used++
	}
	gap := max(0, innerW-used)

	var b strings.Builder
	b.WriteString(leadStyled)
	b.WriteString(icon)
	b.WriteString(rowBase.Render(" "))
	b.WriteString(nameStyle.Render(name))
	if gap > 0 {
		b.WriteString(rowBase.Render(strings.Repeat(" ", gap)))
	}
	if rightW > 0 {
		b.WriteString(rightStyled)
		b.WriteString(rowBase.Render(" "))
	}
	return b.String()
}

func sidebarStatusIcon(status buildstatus.PipelineStatus, isSelected bool, spinnerView string, t *styles.Theme) string {
	base := t.S().Base
	if isSelected {
		base = base.Background(t.SelectedBackground)
	}
	if status.IsExecuting() {
		return base.Foreground(t.Warning).Render(spinnerView)
	}
	if status.Activity(0) == buildstatus.ActivityPaused || status.IsActive(0) {
		return base.Foreground(t.Warning).Render(styles.WaitingIcon)
	}
	switch status.Outcome() {
	case buildstatus.OutcomeSuccess:
		return base.Foreground(t.Success).Render(styles.SuccessIcon)
	case buildstatus.OutcomeFailure:
		return base.Foreground(t.Error).Render(styles.FailureIcon)
	default:
		return base.Foreground(t.Grey).Render(styles.NotBuildedIcon)
	}
}

func (m *Model) isLogSidebarOpen() bool {
	return m.logPane != nil && m.logPane.zoomed && m.logSidebar != nil && m.logSidebar.open
}

func (m *Model) renderLogSidebar(spinnerView string) string {
	if m.logSidebar == nil {
		return ""
	}
	if m.keyMap != nil {
		m.logSidebar.toggleKeyHint = firstKey(m.keyMap.ToggleLogSidebar, "\\")
	}
	return m.logSidebar.render(m.loading, spinnerView, len(m.navigableStages()))
}

func (m *Model) toggleLogSidebar() tea.Cmd {
	if m.logPane == nil || !m.logPane.zoomed || m.logSidebar == nil {
		return nil
	}
	if m.logSidebar.open {
		return m.closeLogSidebar()
	}
	return m.openLogSidebar()
}

func (m *Model) openLogSidebar() tea.Cmd {
	if m.logPane == nil || !m.logPane.zoomed || m.logSidebar == nil {
		return nil
	}
	activeStageID := m.focusedStageID()
	activeStepID := ""
	if !m.stageDetailsStale() {
		if step, ok := m.selectedStep(); ok {
			activeStepID = step.ID
		}
	}
	needsFetch := m.logSidebar.openWithSelection(m.currentStageGraph(), activeStageID, activeStepID)
	m.activePane = paneLogSidebar
	m.syncPaneFocus()
	m.syncPaneSizes()

	var cmds []tea.Cmd
	if needsFetch && activeStageID != "" {
		stageName := ""
		if st, ok := m.focusedNavStage(); ok {
			stageName = st.Name
		}
		if cmd := m.fetchSidebarStageNode(activeStageID, stageName); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if cmd := m.UpdateFooter(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) closeLogSidebar() tea.Cmd {
	if m.logSidebar == nil || !m.logSidebar.open {
		return nil
	}
	m.closeLogSidebarState()
	if m.activePane == paneLogSidebar {
		m.activePane = paneLog
	}
	m.syncPaneFocus()
	m.syncPaneSizes()
	return m.UpdateFooter()
}

func (m *Model) closeLogSidebarState() {
	if m.logSidebar != nil {
		m.logSidebar.open = false
		m.logSidebar.focused = false
	}
}

func (m *Model) handleKeyPressMsgLogSidebar(msg tea.KeyPressMsg) tea.Cmd {
	if m.logSidebar == nil {
		return nil
	}
	if key.Matches(msg, m.keyMap.BackPane) {
		return m.closeLogSidebar()
	}
	if key.Matches(msg, m.keyMap.Select) {
		return m.focusPane(paneLog)
	}
	if cmd, handled := m.handleLogBridgeKeys(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleNonLogBuildActions(msg); handled {
		return cmd
	}

	switch {
	case key.Matches(msg, m.keyMap.Down):
		if row, moved := m.logSidebar.moveCursor(1); moved {
			return m.syncLogToSidebarRow(row)
		}
		return nil
	case key.Matches(msg, m.keyMap.Up):
		if row, moved := m.logSidebar.moveCursor(-1); moved {
			return m.syncLogToSidebarRow(row)
		}
		return nil
	}

	switch msg.String() {
	case " ":
		row, ok := m.logSidebar.currentRow()
		if !ok || row.kind != sidebarRowStage {
			return nil
		}
		if m.logSidebar.setExpanded(row.stageID, !row.expanded, m.currentStageGraph()) {
			return m.fetchSidebarStageNode(row.stageID, row.stageName)
		}
		return nil
	case "l", "right":
		row, ok := m.logSidebar.currentRow()
		if !ok || row.kind != sidebarRowStage || row.expanded {
			return nil
		}
		if m.logSidebar.setExpanded(row.stageID, true, m.currentStageGraph()) {
			return m.fetchSidebarStageNode(row.stageID, row.stageName)
		}
		return nil
	case "h", "left":
		row, ok := m.logSidebar.currentRow()
		if !ok {
			return nil
		}
		if row.kind == sidebarRowStep {
			if parent, moved := m.logSidebar.jumpToParentStage(); moved {
				return m.syncLogToSidebarRow(parent)
			}
			return nil
		}
		if row.kind == sidebarRowStage && row.expanded {
			m.logSidebar.setExpanded(row.stageID, false, m.currentStageGraph())
		}
		return nil
	}
	return nil
}

func (m *Model) syncLogToSidebarRow(row sidebarRow) tea.Cmd {
	m.userSelectedStage = true
	if row.navIdx >= 0 && row.navIdx < len(m.navigableStages()) {
		m.focusedStageIdx = row.navIdx
	}

	if m.stageDetails != nil {
		if cached, ok := m.logSidebar.cachedNode(row.stageID); ok {
			if m.stageDetails.pipelineNode == nil || m.stageDetails.pipelineNode.ID != cached.ID {
				nodeCopy := cached
				m.stageDetails.pipelineNode = &nodeCopy
				m.stageDetails.selectedFlowNodeIdx = 0
			}
			if row.kind == sidebarRowStep && row.stepIdx >= 0 && row.stepIdx < len(m.stageDetails.pipelineNode.StageFlowNodes) {
				m.stageDetails.selectedFlowNodeIdx = row.stepIdx
			}
		}
	}

	if m.logPane == nil {
		return nil
	}
	m.logPane.stageID = row.stageID
	m.logPane.stageName = row.stageName
	if row.kind == sidebarRowStep {
		m.logPane.nodeID = row.step.ID
		m.logPane.stepName = row.step.Name
	} else {
		m.logPane.nodeID = ""
		m.logPane.stepName = ""
	}

	switch m.logPane.mode {
	case logModeFull:
		m.pauseFollow()
		if m.logPane.fullLogIndex == nil {
			return nil
		}
		var line int
		var ok bool
		if row.kind == sidebarRowStep {
			line, ok = m.logPane.fullLogIndex.JumpLineForStep(row.step.ID)
		}
		if !ok {
			line, ok = m.logPane.fullLogIndex.JumpLineForStage(row.stageID)
		}
		if !ok || line <= 0 {
			return nil
		}
		if m.logPane.viewer != nil && m.logPane.viewer.TotalLines() > 0 {
			return m.logPane.viewer.JumpToLine(line)
		}
		m.logPane.pendingJumpLine = line
		return nil
	case logModeStage:
		return m.applyCurrentLogScope(false)
	case logModeStep:
		if row.kind == sidebarRowStep {
			return m.applyCurrentLogScope(false)
		}
		if _, ok := m.logSidebar.cachedNode(row.stageID); ok {
			return m.applyCurrentLogScope(false)
		}
		return m.getNode()
	default:
		return nil
	}
}

func (m *Model) fetchSidebarStageNode(stageID, _ string) tea.Cmd {
	if stageID == "" || m.ctx == nil || m.pipelineRun.Job == nil || m.pipelineRun.Job.Jenkins == nil {
		if m.logSidebar != nil {
			m.logSidebar.clearLoading(stageID)
		}
		return nil
	}
	if m.sidebarCancels == nil {
		m.sidebarCancels = make(map[string]cc.CancelFunc)
	}
	if prev, ok := m.sidebarCancels[stageID]; ok {
		prev()
	}
	ctx, cancel := m.ctx.RequestContext()
	m.sidebarCancels[stageID] = cancel
	generation := m.sidebarNodeGen
	run := m.pipelineRun
	return func() tea.Msg {
		defer cancel()
		n, err := run.GetNode(ctx, stageID)
		msg := SidebarNodeDownloadedMsg{
			model:      m,
			Generation: generation,
			StageID:    stageID,
			Error:      err,
		}
		if n != nil {
			msg.PipelineNode = *n
		}
		return msg
	}
}

func (m *Model) cancelSidebarFetches() {
	for id, cancel := range m.sidebarCancels {
		if cancel != nil {
			cancel()
		}
		delete(m.sidebarCancels, id)
	}
}

func (m *Model) handleSidebarNodeDownloaded(msg SidebarNodeDownloadedMsg) tea.Cmd {
	if msg.model != m || msg.Generation != m.sidebarNodeGen {
		return nil
	}
	if cancel, ok := m.sidebarCancels[msg.StageID]; ok {
		cancel()
		delete(m.sidebarCancels, msg.StageID)
	}
	if msg.Error != nil {
		if m.logSidebar != nil {
			m.logSidebar.clearLoading(msg.StageID)
			m.logSidebar.rebuild(m.currentStageGraph())
		}
		if errors.Is(msg.Error, cc.Canceled) {
			return nil
		}
		return nil
	}
	if msg.PipelineNode.ID == "" {
		msg.PipelineNode.ID = msg.StageID
	}
	m.mergeDownloadedNode(msg.PipelineNode)
	if m.logSidebar != nil {
		m.logSidebar.rebuild(m.currentStageGraph())
	}
	if m.stageDetails != nil && m.focusedStageID() == msg.StageID && (m.stageDetails.pipelineNode == nil || m.stageDetails.pipelineNode.ID != msg.StageID) {
		return m.updateStageDetails(NodeDownloadedMsg{PipelineNode: msg.PipelineNode})
	}
	return nil
}
