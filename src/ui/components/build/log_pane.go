package build

import (
	stdctx "context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/components/logviewer"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
)

const (
	defaultLiveLogInterval = time.Second
	maxTerminalDrainMisses = 3
)

type logMode int

const (
	logModeFull logMode = iota
	logModeStage
	logModeStep
	logModeOutside
)

func (m logMode) keyName() string {
	switch m {
	case logModeFull:
		return "full"
	case logModeStage:
		return "stage"
	case logModeStep:
		return "step"
	case logModeOutside:
		return "outside"
	default:
		return "full"
	}
}

type stepLogCacheEntry struct {
	filePath string
	empty    bool
}

var logScopeOrder = []logMode{
	logModeFull,
	logModeStage,
	logModeStep,
	logModeOutside,
}

// logPane owns the Build page's inline log viewer across four scopes cycled
// with CycleLogScope/PrevLogScope (default s/S):
//   - full:    complete build log with instant stage/step line jumping
//   - stage:   de-interleaved lines for the focused stage only
//   - step:    lines for the focused step only (from index or wfapi/log)
//   - outside: pre-stage setup & post-stage errors/stacktraces outside stages
type logPane struct {
	mode           logMode
	lastScopedMode logMode
	hasLastScoped  bool
	zoomed         bool
	scopeKeyHint   string
	zoomKeyHint    string
	followKeyHint  string

	width  int
	height int

	viewer  *logviewer.Model
	loading bool
	empty   bool
	loadErr error

	stageID   string
	stageName string
	stepName  string
	nodeID    string

	// pendingJumpLine is applied as soon as the full console log's first chunk
	// loads in logviewer, landing the cursor right on the focused stage/step.
	pendingJumpLine int

	// Cached full console log + its progressiveHtml/plain-text LogIndex.
	fullLogPath     string
	fullLogIndex    *LogIndex
	fullLogStageSig string
	fullLogTerminal bool
	fullLogFetching bool
	fullLogGen      int
	cancelFullLog   stdctx.CancelFunc

	// Live progressive streaming & auto-follow state for in-progress builds.
	live                 bool
	following            bool
	followUserOverridden bool
	liveInterval         time.Duration
	liveTickScheduled    bool
	terminalDrainMisses  int
	stream               *progressiveLogStream
	lastFullTotalLines   int
	lastOutsideCount     int
	scopedMode           logMode
	scopedKey            string

	// Per-page step fallback cache (used when progressiveHtml has no step tags).
	stepCache map[string]stepLogCacheEntry

	// Active scoped view fetch/extract generation & cancellation.
	generation int
	cancel     stdctx.CancelFunc
}

func newLogPane(width, height int) *logPane {
	return &logPane{
		mode:         logModeFull,
		width:        max(4, width),
		height:       max(4, height),
		liveInterval: defaultLiveLogInterval,
		stepCache:    make(map[string]stepLogCacheEntry),
	}
}

func (p *logPane) innerSize() (w, h int) {
	return max(1, p.width-2), max(1, p.height-2)
}

func (p *logPane) setSize(width, height int) {
	p.width = max(4, width)
	p.height = max(4, height)
	if p.viewer != nil {
		iw, ih := p.innerSize()
		p.viewer.Resize(iw, ih)
	}
}

func (p *logPane) cancelInFlight() {
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
}

func (p *logPane) cancelFullInFlight() {
	if p.cancelFullLog != nil {
		p.cancelFullLog()
		p.cancelFullLog = nil
	}
	p.fullLogFetching = false
}

func (p *logPane) cleanUp() tea.Cmd {
	p.cancelInFlight()
	p.cancelFullInFlight()
	p.generation++
	p.fullLogGen++
	p.loading = false
	p.pendingJumpLine = 0
	p.liveTickScheduled = false
	p.terminalDrainMisses = 0
	p.stream = nil
	if p.viewer != nil {
		return p.viewer.CleanUp()
	}
	return nil
}

func (p *logPane) resetViewer() tea.Cmd {
	if p.viewer == nil {
		return nil
	}
	cmd := p.viewer.CleanUp()
	p.viewer = nil
	return cmd
}

func (p *logPane) openFile(ctx *context.ProgramContext, filePath string) tea.Cmd {
	return p.openFileAt(ctx, filePath, false)
}

func (p *logPane) openFileAtBottom(ctx *context.ProgramContext, filePath string) tea.Cmd {
	return p.openFileAt(ctx, filePath, true)
}

func (p *logPane) openFileAt(ctx *context.ProgramContext, filePath string, atBottom bool) tea.Cmd {
	preserveWrap := p.viewer != nil && p.viewer.WrapEnabled()
	hasTimestampMode := p.viewer != nil
	preserveTimestampMode := logviewer.TimestampCompact
	if hasTimestampMode {
		preserveTimestampMode = p.viewer.TimestampMode()
	}
	cleanup := p.resetViewer()
	iw, ih := p.innerSize()
	p.viewer = logviewer.NewEmbeddedModel(ctx, iw, ih, filePath)
	if preserveWrap {
		p.viewer.ToggleWrap()
	}
	if hasTimestampMode {
		p.viewer.SetTimestampMode(preserveTimestampMode)
	}
	p.viewer.SetStartAtBottom(atBottom)
	p.syncToolbar()
	p.loading = false
	p.empty = false
	p.loadErr = nil
	if cleanup != nil {
		return tea.Batch(cleanup, p.viewer.Init())
	}
	return p.viewer.Init()
}

func (p *logPane) syncToolbar() {
	if p.viewer == nil {
		return
	}
	p.viewer.SetEmbeddedToolbar(p.mode.keyName(), p.zoomed)
	p.viewer.SetEmbeddedKeys(p.scopeKeyHint, p.zoomKeyHint)
	p.viewer.SetEmbeddedFollow(p.live, p.following, p.followKeyHint)
}

func (p *logPane) isCapturingInput() bool {
	return p.viewer != nil && p.viewer.IsCapturingInput()
}

func (p *logPane) isAnimating() bool {
	return p.loading
}

// render draws the framed log panel. Static when loaded; re-renders on frames
// only while actively fetching or extracting a log.
func (p *logPane) render(title, spinnerView string, active bool, buildID string, hasStages bool, isTerminal bool) string {
	t := styles.GetTheme()
	p.syncToolbar()

	if title == "" {
		title = "log"
	}
	scopeHint := p.scopeKeyHint
	if scopeHint == "" {
		scopeHint = "s"
	}
	zoomHint := p.zoomKeyHint
	if zoomHint == "" {
		zoomHint = "z"
	}

	note := p.panelNote(buildID)
	right := p.panelRight(spinnerView, t)

	iw, ih := p.innerSize()
	var body string
	switch {
	case p.loading:
		label := p.loadingLabel(buildID)
		text := t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("%s Fetching %s…", spinnerView, label))
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, text)
	case p.loadErr != nil:
		errTitle := t.S().Base.Foreground(t.Error).Bold(true).Render("Failed to load log")
		errDetail := t.S().Base.Foreground(t.SubtleText).Render(p.loadErr.Error())
		hint := t.S().Base.Foreground(t.Grey).Italic(true).Render(fmt.Sprintf("Press [Enter] or [R] to retry · [%s] scope · [L] full", scopeHint))
		msg := lipgloss.JoinVertical(lipgloss.Center, errTitle, errDetail, "", hint)
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, msg)
	case p.empty:
		emptyTitle := t.S().Base.Foreground(t.Grey).Italic(true).Render(p.emptyLabel())
		hint := t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("Press [%s] to switch scope (full · stage · step · outside) · [L] full", scopeHint))
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, lipgloss.JoinVertical(lipgloss.Center, emptyTitle, hint))
	case p.viewer != nil:
		body = p.viewer.View()
	case p.live:
		followHint := p.followKeyHint
		if followHint == "" {
			followHint = "F"
		}
		text := t.S().Base.Foreground(t.Grey).Italic(true).Render("Waiting for live log output…")
		hint := t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("[%s] follow · [%s] scope · [%s] zoom", followHint, scopeHint, zoomHint))
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, lipgloss.JoinVertical(lipgloss.Center, text, hint))
	case !hasStages && !isTerminal:
		text := t.S().Base.Foreground(t.Grey).Italic(true).Render("Build in queue — waiting for log output")
		hint := t.S().Base.Foreground(t.SubtleText).Render("Press [L] or [R] to fetch console log")
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, lipgloss.JoinVertical(lipgloss.Center, text, hint))
	default:
		text := t.S().Base.Foreground(t.Grey).Italic(true).Render("Select a stage or step to inspect its log")
		hint := t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("[%s] scope (full · stage · step · outside) · [L] full · [%s] zoom", scopeHint, zoomHint))
		body = lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, lipgloss.JoinVertical(lipgloss.Center, text, hint))
	}

	return renderPanelFrame(panelFrameOpts{
		Title:  title,
		Note:   note,
		Right:  right,
		Width:  p.width,
		Height: p.height,
		Active: active,
	}, body)
}

func (p *logPane) loadingLabel(buildID string) string {
	switch p.mode {
	case logModeFull:
		return fmt.Sprintf("full console log #%s", buildID)
	case logModeStage:
		if p.stageName != "" {
			return fmt.Sprintf("stage %q log", p.stageName)
		}
		return "stage log"
	case logModeOutside:
		return "outside-stage log"
	default:
		if p.stepName != "" {
			return p.stepName
		}
		return "step log"
	}
}

func (p *logPane) emptyLabel() string {
	switch p.mode {
	case logModeStage:
		return "No log output recorded for this stage"
	case logModeOutside:
		return "No log output outside pipeline stages"
	default:
		return "No log output for this step"
	}
}

func (p *logPane) panelNote(buildID string) string {
	switch p.mode {
	case logModeFull:
		base := "Full Console"
		if buildID != "" {
			base = fmt.Sprintf("Full Console (#%s)", buildID)
		}
		if p.stageName != "" {
			return base + " · " + p.stageName
		}
		return base
	case logModeStage:
		if p.stageName != "" {
			return "Stage: " + p.stageName
		}
		return "Stage"
	case logModeOutside:
		return "Outside Stages (Pre & Post)"
	default:
		if p.stageName != "" && p.stepName != "" {
			return p.stageName + " › " + p.stepName
		}
		if p.stepName != "" {
			return p.stepName
		}
		return p.stageName
	}
}

func (p *logPane) panelRight(spinnerView string, t *styles.Theme) string {
	if p.loading {
		return t.S().Base.Foreground(t.SubtleText).Render(spinnerView + " loading")
	}
	var parts []string
	if p.live {
		if p.following {
			parts = append(parts, t.S().Base.Foreground(t.Success).Bold(true).Render("● LIVE"))
		} else {
			parts = append(parts, t.S().Base.Foreground(t.Warning).Render("○ PAUSED"))
		}
	}
	if p.zoomed {
		parts = append(parts, t.S().Base.Foreground(t.SubtleText).Render("zoomed"))
	}
	if p.viewer != nil && p.viewer.TotalLines() > 0 {
		parts = append(parts, t.S().Base.Foreground(t.SubtleText).Render(p.viewer.LineCountLabel()))
	}
	if len(parts) == 0 {
		return ""
	}
	sep := t.S().Base.Foreground(t.FaintBorder).Render(" · ")
	return strings.Join(parts, sep)
}

func (m *Model) shouldAutoFollowInitial() bool {
	if !m.isActive() {
		return false
	}
	if m.initialStageID == "" {
		return true
	}
	if st, ok := m.focusedNavStage(); ok {
		status := buildstatus.PipelineStatus(st.Status)
		return status.IsExecuting() || status.Activity(0) == buildstatus.ActivityPaused
	}
	return true
}

// loadFullLog downloads and indexes the full build console log via Jenkins'
// `/logText/progressiveHtml?start=0` (with fallback to `/logText/progressiveText`
// and `/consoleText`). For in-progress builds, it initializes an incremental
// progressive stream and enables live follow automatically.
func (m *Model) loadFullLog(forceRefresh bool) tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	p := m.logPane
	p.loadErr = nil

	if !forceRefresh && p.fullLogPath != "" && p.fullLogTerminal {
		if _, err := os.Stat(p.fullLogPath); err == nil {
			if p.mode == logModeFull {
				if p.viewer != nil && p.viewer.FilePath() == p.fullLogPath {
					return m.jumpFullLogToCurrentSelection()
				}
				p.pendingJumpLine = m.desiredFullLogJumpLine()
				return p.openFile(m.ctx, p.fullLogPath)
			}
			return m.applyCurrentLogScope(false)
		}
		p.fullLogPath = ""
		p.fullLogIndex = nil
		p.fullLogStageSig = ""
		p.fullLogTerminal = false
	}

	if !forceRefresh && p.fullLogFetching {
		return nil
	}

	if !forceRefresh && p.fullLogPath != "" && p.live && p.stream != nil {
		return m.scheduleLiveLogTick()
	}

	run := m.pipelineRun
	if run.Job == nil || run.Job.Jenkins == nil {
		return nil
	}

	p.cancelFullInFlight()
	p.liveTickScheduled = false
	p.terminalDrainMisses = 0
	p.lastFullTotalLines = 0
	p.lastOutsideCount = 0
	var cleanup tea.Cmd
	if p.mode == logModeFull {
		p.cancelInFlight()
		p.generation++
		cleanup = p.resetViewer()
		p.loading = true
		p.empty = false
		p.loadErr = nil
	}
	if !p.followUserOverridden && m.shouldAutoFollowInitial() {
		p.live = true
		p.following = true
	}
	p.fullLogGen++
	generation := p.fullLogGen
	p.fullLogFetching = true

	ctx, cancel := m.ctx.DownloadContext()
	p.cancelFullLog = cancel
	cacheDir := m.fullLogsBaseDir()
	filePath := buildLogFilePath(cacheDir, &run, generation)
	stream := newProgressiveLogStream(cacheDir, filePath)
	p.stream = nil // ownership transfers to the goroutine until result returns
	stages := slices.Clone(run.Stages)
	stageSig := stageMetadataSignature(stages)
	terminal := m.isTerminal()

	download := func() tea.Msg {
		defer cancel()
		chunk, err := stream.FetchNext(ctx, &run, stages)
		return FullLogDownloadedMsg{
			model:       m,
			Generation:  generation,
			Stream:      stream,
			FilePath:    chunk.FilePath,
			Index:       chunk.Index,
			StageSig:    stageSig,
			NewLines:    chunk.NewLines,
			TotalLines:  chunk.TotalLines,
			MoreData:    chunk.MoreData,
			Incremental: false,
			Terminal:    terminal,
			Error:       err,
		}
	}

	if cleanup != nil {
		return tea.Batch(cleanup, download)
	}
	return download
}

// fetchNextLiveLogChunk pulls only the newly emitted bytes since the stream's
// last X-Text-Size offset. Strictly non-overlapping per build.
func (m *Model) fetchNextLiveLogChunk() tea.Cmd {
	if m.logPane == nil || !m.entered {
		return nil
	}
	p := m.logPane
	if p.fullLogFetching || p.stream == nil {
		return nil
	}
	run := m.pipelineRun
	if run.Job == nil || run.Job.Jenkins == nil {
		return nil
	}

	p.liveTickScheduled = false
	p.fullLogFetching = true
	generation := p.fullLogGen
	stream := p.stream
	p.stream = nil // exclusive ownership while fetch is in flight
	stages := slices.Clone(run.Stages)
	stageSig := stageMetadataSignature(stages)
	terminal := m.isTerminal()

	ctx, cancel := m.ctx.RequestContext()
	p.cancelFullLog = cancel

	return func() tea.Msg {
		defer cancel()
		chunk, err := stream.FetchNext(ctx, &run, stages)
		return FullLogDownloadedMsg{
			model:       m,
			Generation:  generation,
			Stream:      stream,
			FilePath:    chunk.FilePath,
			Index:       chunk.Index,
			StageSig:    stageSig,
			NewLines:    chunk.NewLines,
			TotalLines:  chunk.TotalLines,
			MoreData:    chunk.MoreData,
			Incremental: true,
			Terminal:    terminal,
			Error:       err,
		}
	}
}

func (m *Model) scheduleLiveLogTick() tea.Cmd {
	if !m.entered || m.logPane == nil {
		return nil
	}
	p := m.logPane
	if !p.live || p.liveTickScheduled || p.fullLogFetching {
		return nil
	}
	interval := p.liveInterval
	if interval <= 0 {
		interval = defaultLiveLogInterval
	}
	p.liveTickScheduled = true
	gen := p.fullLogGen
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return LiveLogTickMsg{model: m, Generation: gen}
	})
}

func (m *Model) handleLiveLogTick(msg LiveLogTickMsg) tea.Cmd {
	if m.logPane == nil || msg.model != m || msg.Generation != m.logPane.fullLogGen {
		return nil
	}
	p := m.logPane
	p.liveTickScheduled = false
	if !m.entered || !p.live {
		return nil
	}
	return m.fetchNextLiveLogChunk()
}

func (m *Model) resumeLiveLog() tea.Cmd {
	if m.logPane == nil || !m.entered {
		return nil
	}
	p := m.logPane
	if !p.live && !m.isActive() {
		return nil
	}
	if !p.live {
		p.live = true
		if !p.followUserOverridden && m.shouldAutoFollowInitial() {
			p.following = true
		}
	}
	if p.fullLogFetching {
		return nil
	}
	if p.stream != nil {
		return m.fetchNextLiveLogChunk()
	}
	if p.fullLogPath != "" {
		return m.loadFullLog(true)
	}
	return nil
}

func (m *Model) pauseFollow() {
	if m.logPane == nil {
		return
	}
	if m.logPane.following {
		m.logPane.following = false
		m.logPane.followUserOverridden = true
		m.logPane.syncToolbar()
	}
}

func (m *Model) toggleFollowLog() tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	p := m.logPane
	if !p.live {
		if m.isActive() {
			p.live = true
			p.following = true
			p.followUserOverridden = false
			p.syncToolbar()
			var cmds []tea.Cmd
			if p.viewer != nil && p.viewer.TotalLines() > 0 {
				if cmd := p.viewer.GoToBottom(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			if p.stream != nil {
				if cmd := m.fetchNextLiveLogChunk(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			} else if cmd := m.loadFullLog(true); cmd != nil {
				cmds = append(cmds, cmd)
			}
			cmds = append(cmds, util.CmdHandler(util.FooterNotiMsg{
				Message: "Following live logs",
				Type:    util.NotiInfo,
			}))
			return tea.Batch(cmds...)
		}
		return util.CmdHandler(util.FooterNotiMsg{
			Message: "Build has finished — live follow is only available while running",
			Type:    util.NotiInfo,
		})
	}

	if p.following {
		p.following = false
		p.followUserOverridden = true
		p.syncToolbar()
		return util.CmdHandler(util.FooterNotiMsg{
			Message: "Live log follow paused",
			Type:    util.NotiInfo,
		})
	}

	p.following = true
	p.followUserOverridden = false
	p.syncToolbar()
	var cmds []tea.Cmd
	if p.viewer != nil && p.viewer.TotalLines() > 0 {
		if cmd := p.viewer.GoToBottom(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if !p.fullLogFetching {
		if cmd := m.fetchNextLiveLogChunk(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	cmds = append(cmds, util.CmdHandler(util.FooterNotiMsg{
		Message: "Following live logs",
		Type:    util.NotiInfo,
	}))
	return tea.Batch(cmds...)
}

func (m *Model) appendScopedLogLines(scope logMode, key, filePath string, newLines []string) tea.Cmd {
	if m.logPane == nil || len(newLines) == 0 || filePath == "" {
		return nil
	}
	gen := m.logPane.generation
	linesCopy := slices.Clone(newLines)
	return func() tea.Msg {
		_, err := appendLinesToFile(filePath, linesCopy)
		return ScopedLogAppendedMsg{
			model:      m,
			Generation: gen,
			Scope:      scope,
			Key:        key,
			NewLines:   linesCopy,
			Error:      err,
		}
	}
}

func (m *Model) handleScopedLogAppended(msg ScopedLogAppendedMsg) tea.Cmd {
	if m.logPane == nil || msg.model != m || msg.Generation != m.logPane.generation {
		return nil
	}
	if msg.Error != nil || len(msg.NewLines) == 0 {
		return nil
	}
	p := m.logPane
	if p.viewer == nil || p.mode != msg.Scope || p.scopedKey != msg.Key {
		return nil
	}
	return p.viewer.AppendLines(msg.NewLines, p.following)
}

// setLogScope switches the inline log pane to one of the 4 scopes (full,
// stage, step, outside) and refreshes the footer breadcrumb.
func (m *Model) setLogScope(mode logMode, forceRefresh bool) tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	if mode != logModeFull {
		m.logPane.lastScopedMode = mode
		m.logPane.hasLastScoped = true
	}
	m.logPane.mode = mode
	return tea.Batch(m.applyCurrentLogScope(forceRefresh), m.UpdateFooter())
}

func (m *Model) cycleLogScope(delta int) tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	idx := 0
	for i, mode := range logScopeOrder {
		if mode == m.logPane.mode {
			idx = i
			break
		}
	}
	n := len(logScopeOrder)
	next := logScopeOrder[((idx+delta)%n+n)%n]
	return m.setLogScope(next, false)
}

// applyCurrentLogScope renders or jumps the inline log pane for the active
// scope using the cached full-log index whenever possible.
func (m *Model) applyCurrentLogScope(forceRefresh bool) tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	p := m.logPane
	m.syncLogSelectionMetadata()

	switch p.mode {
	case logModeFull:
		if !forceRefresh && p.fullLogPath != "" {
			if p.viewer != nil && p.viewer.FilePath() == p.fullLogPath {
				if p.following {
					return p.viewer.GoToBottom()
				}
				return m.jumpFullLogToCurrentSelection()
			}
			if p.following {
				p.pendingJumpLine = 0
				return p.openFileAtBottom(m.ctx, p.fullLogPath)
			}
			p.pendingJumpLine = m.desiredFullLogJumpLine()
			return p.openFile(m.ctx, p.fullLogPath)
		}
		return m.loadFullLog(forceRefresh)

	case logModeStage:
		if p.fullLogPath == "" || forceRefresh {
			p.loading = true
			return m.loadFullLog(forceRefresh)
		}
		return m.extractScopedView(logModeStage, p.stageID)

	case logModeOutside:
		if p.fullLogPath == "" || forceRefresh {
			p.loading = true
			return m.loadFullLog(forceRefresh)
		}
		return m.extractScopedView(logModeOutside, "outside")

	default: // logModeStep
		step, ok := m.selectedStep()
		if !ok || step.ID == "" {
			p.cancelInFlight()
			p.loading = false
			p.loadErr = nil
			p.empty = true
			return p.resetViewer()
		}
		// Prefer instant zero-HTTP extraction from the progressiveHtml index.
		if !forceRefresh && p.fullLogPath != "" && p.fullLogIndex != nil && p.fullLogIndex.HasNodeTags {
			if ranges := p.fullLogIndex.StepRanges[step.ID]; len(ranges) > 0 {
				return m.extractScopedView(logModeStep, step.ID)
			}
		}
		return m.loadStepLog(p.stageName, step, forceRefresh)
	}
}

func (m *Model) syncLogSelectionMetadata() {
	if m.logPane == nil {
		return
	}
	if st, ok := m.focusedNavStage(); ok {
		m.logPane.stageID = st.ID
		m.logPane.stageName = st.Name
	} else if m.stageDetails != nil && m.stageDetails.pipelineNode != nil {
		m.logPane.stageID = m.stageDetails.pipelineNode.ID
		m.logPane.stageName = m.stageDetails.pipelineNode.Name
	}
	if !m.stageDetailsStale() {
		if step, ok := m.selectedStep(); ok {
			m.logPane.nodeID = step.ID
			m.logPane.stepName = step.Name
		} else {
			m.logPane.nodeID = ""
			m.logPane.stepName = ""
		}
	}
}

func (m *Model) desiredFullLogJumpLine() int {
	if m.logPane == nil || m.logPane.fullLogIndex == nil {
		return 0
	}
	idx := m.logPane.fullLogIndex
	// Opened directly via 'L' (full log) starts at line 1 until the user explicitly selects a stage/step.
	if m.startInFullLog && m.logPane.zoomed && !m.userSelectedStage {
		return 0
	}
	if !m.stageDetailsStale() {
		if step, ok := m.selectedStep(); ok && step.ID != "" {
			if line, found := idx.JumpLineForStep(step.ID); found {
				return line
			}
		}
	}
	if st, ok := m.focusedNavStage(); ok && st.ID != "" {
		if line, found := idx.JumpLineForStage(st.ID); found {
			return line
		}
	}
	if len(m.pipelineRun.Stages) == 0 {
		if line, found := idx.JumpLineForPostStage(); found {
			return line
		}
	}
	return 0
}

func (m *Model) jumpFullLogToCurrentSelection() tea.Cmd {
	if m.logPane == nil || m.logPane.mode != logModeFull || m.logPane.fullLogIndex == nil {
		return nil
	}
	m.syncLogSelectionMetadata()
	line := m.desiredFullLogJumpLine()
	if line <= 0 {
		return nil
	}
	if m.logPane.viewer == nil || m.logPane.viewer.TotalLines() == 0 {
		m.logPane.pendingJumpLine = line
		return nil
	}
	m.logPane.pendingJumpLine = 0
	return m.logPane.viewer.JumpToLine(line)
}

func (m *Model) extractScopedView(scope logMode, key string) tea.Cmd {
	p := m.logPane
	if p == nil || p.fullLogPath == "" {
		return nil
	}
	idx := p.fullLogIndex
	if idx == nil {
		p.cancelInFlight()
		p.loading = false
		p.loadErr = nil
		p.empty = true
		return p.resetViewer()
	}

	var ranges []LineRange
	switch scope {
	case logModeStage:
		ranges = idx.StageRanges[key]
	case logModeStep:
		ranges = idx.StepRanges[key]
	case logModeOutside:
		if idx.OutsideLineCount() == 0 {
			p.cancelInFlight()
			p.loading = false
			p.loadErr = nil
			p.empty = true
			return p.resetViewer()
		}
	}
	if scope != logModeOutside && len(ranges) == 0 {
		p.cancelInFlight()
		p.loading = false
		p.loadErr = nil
		p.empty = true
		return p.resetViewer()
	}

	p.cancelInFlight()
	cleanup := p.resetViewer()
	p.generation++
	generation := p.generation
	p.loading = true
	p.empty = false
	p.loadErr = nil

	fullPath := p.fullLogPath
	outDir := filepath.Join(m.stepLogsBaseDir(), "scoped", safePathComponent(m.pipelineRun.ID))
	outPath := filepath.Join(outDir, fmt.Sprintf("%s_%s.log", scope.keyName(), safePathComponent(key)))
	rangesCopy := append([]LineRange(nil), ranges...)

	extract := func() tea.Msg {
		var (
			n   int
			err error
		)
		if scope == logModeOutside {
			n, err = extractOutsideStageLog(fullPath, idx, outPath)
		} else {
			n, err = extractLogRanges(fullPath, rangesCopy, outPath)
		}
		return ScopedLogExtractedMsg{
			model:      m,
			Generation: generation,
			Scope:      scope,
			Key:        key,
			FilePath:   outPath,
			Empty:      n == 0 && err == nil,
			Error:      err,
		}
	}
	if cleanup != nil {
		return tea.Batch(cleanup, extract)
	}
	return extract
}

// loadStepLog starts an async wfapi/log fetch (or instant cache hit) for a step.
// Used when progressiveHtml node tags are unavailable or a step wasn't indexed yet.
func (m *Model) loadStepLog(stageName string, step gojenkins.PipelineNode, forceRefresh bool) tea.Cmd {
	if m.logPane == nil || step.ID == "" {
		return nil
	}
	p := m.logPane
	p.mode = logModeStep
	p.stageName = stageName
	p.stepName = step.Name
	p.nodeID = step.ID

	stepTerminal := buildstatus.PipelineStatus(step.Status).IsTerminal(step.StartTime + step.Duration)
	if !forceRefresh && stepTerminal {
		if cached, ok := p.stepCache[step.ID]; ok {
			p.cancelInFlight()
			p.generation++
			p.loadErr = nil
			p.loading = false
			if cached.empty {
				cleanup := p.resetViewer()
				p.empty = true
				return cleanup
			}
			if _, err := os.Stat(cached.filePath); err == nil {
				return p.openFile(m.ctx, cached.filePath)
			}
			delete(p.stepCache, step.ID)
		}
	}

	if m.pipelineRun.Job == nil || m.pipelineRun.Job.Jenkins == nil {
		return nil
	}

	p.cancelInFlight()
	cleanup := p.resetViewer()
	p.generation++
	generation := p.generation
	p.loading = true
	p.empty = false
	p.loadErr = nil

	ctx, cancel := m.ctx.RequestContext()
	p.cancel = cancel
	run := m.pipelineRun
	nodeID := step.ID
	stepName := step.Name
	logsRoot := m.stepLogsBaseDir()

	fetch := func() tea.Msg {
		defer cancel()
		nodeLog, err := run.GetNodeLog(ctx, nodeID)
		if err != nil {
			return StepLogFetchedMsg{
				model:      m,
				Generation: generation,
				NodeID:     nodeID,
				StepName:   stepName,
				Terminal:   stepTerminal,
				Error:      err,
			}
		}
		if nodeLog == nil || nodeLog.Text == "" {
			return StepLogFetchedMsg{
				model:      m,
				Generation: generation,
				NodeID:     nodeID,
				StepName:   stepName,
				Terminal:   stepTerminal,
				Empty:      true,
			}
		}

		dir := filepath.Join(logsRoot, "flow_nodes", safePathComponent(run.ID))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return StepLogFetchedMsg{model: m, Generation: generation, NodeID: nodeID, StepName: stepName, Error: err}
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return StepLogFetchedMsg{model: m, Generation: generation, NodeID: nodeID, StepName: stepName, Error: err}
		}

		fileName := filepath.Join(dir, fmt.Sprintf("%s.log", safePathComponent(nodeID)))
		if err := os.WriteFile(fileName, []byte(nodeLog.Text), 0o600); err != nil {
			return StepLogFetchedMsg{model: m, Generation: generation, NodeID: nodeID, StepName: stepName, Error: err}
		}
		if err := os.Chmod(fileName, 0o600); err != nil {
			return StepLogFetchedMsg{model: m, Generation: generation, NodeID: nodeID, StepName: stepName, Error: err}
		}

		return StepLogFetchedMsg{
			model:      m,
			Generation: generation,
			NodeID:     nodeID,
			StepName:   stepName,
			FilePath:   fileName,
			Terminal:   stepTerminal,
		}
	}

	if cleanup != nil {
		return tea.Batch(cleanup, fetch)
	}
	return fetch
}

func (m *Model) handleStepLogFetched(msg StepLogFetchedMsg) tea.Cmd {
	if m.logPane == nil || msg.model != m || msg.Generation != m.logPane.generation {
		return nil
	}
	p := m.logPane
	p.cancelInFlight()
	p.loading = false

	if msg.Error != nil {
		if errors.Is(msg.Error, stdctx.Canceled) {
			return nil
		}
		p.loadErr = msg.Error
		p.empty = false
		return nil
	}

	if msg.Empty {
		p.empty = true
		p.loadErr = nil
		if msg.Terminal {
			p.stepCache[msg.NodeID] = stepLogCacheEntry{empty: true}
		}
		return p.resetViewer()
	}

	if msg.Terminal {
		p.stepCache[msg.NodeID] = stepLogCacheEntry{filePath: msg.FilePath}
	}
	p.scopedMode = logModeStep
	p.scopedKey = msg.NodeID
	if p.following {
		return p.openFileAtBottom(m.ctx, msg.FilePath)
	}
	return p.openFile(m.ctx, msg.FilePath)
}

func (m *Model) handleFullLogDownloaded(msg FullLogDownloadedMsg) tea.Cmd {
	if m.logPane == nil || msg.model != m || msg.Generation != m.logPane.fullLogGen {
		return nil
	}
	p := m.logPane
	p.cancelFullInFlight()

	if msg.Error != nil {
		if errors.Is(msg.Error, stdctx.Canceled) {
			return nil
		}
		// Keep already-loaded live output visible on a transient poll error and retry next tick.
		if msg.Incremental && p.fullLogPath != "" {
			p.stream = msg.Stream
			if p.live && m.entered {
				return m.scheduleLiveLogTick()
			}
			return nil
		}
		m.sections.invalidate()
		if p.mode == logModeFull || p.mode == logModeStage || p.mode == logModeOutside {
			p.loading = false
			p.loadErr = msg.Error
			p.empty = false
		}
		p.live = false
		p.following = false
		return nil
	}

	oldTotal := p.lastFullTotalLines
	wasLive := p.live
	wasFollowing := p.following

	p.stream = msg.Stream
	p.fullLogPath = msg.FilePath
	if msg.Index != nil {
		p.fullLogIndex = msg.Index
	}
	p.fullLogStageSig = msg.StageSig
	p.lastFullTotalLines = msg.TotalLines
	m.syncLogSelectionMetadata()

	buildActive := m.isActive()
	buildTerminal := m.isTerminal()
	stillLive := msg.MoreData || buildActive
	if buildTerminal && msg.MoreData {
		if len(msg.NewLines) == 0 {
			p.terminalDrainMisses++
			if p.terminalDrainMisses >= maxTerminalDrainMisses {
				stillLive = false
			}
		} else {
			p.terminalDrainMisses = 0
		}
	} else {
		p.terminalDrainMisses = 0
	}

	needsConsoleDrain := buildTerminal && !stillLive && !msg.Terminal && m.entered &&
		p.stream != nil && p.stream.endpoint == streamEndpointConsoleText

	p.live = stillLive
	if stillLive {
		p.fullLogTerminal = false
		if !wasLive && !p.followUserOverridden && (msg.MoreData || m.shouldAutoFollowInitial()) {
			p.following = true
		}
	} else {
		p.following = false
		if buildTerminal && !needsConsoleDrain {
			p.fullLogTerminal = true
		}
	}

	if !msg.Incremental || len(msg.NewLines) > 0 || wasLive != p.live || wasFollowing != p.following {
		m.sections.invalidate()
	}

	var cmds []tea.Cmd
	if !needsConsoleDrain {
		if cmd := m.refreshFullLogIndexWithStages(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	switch p.mode {
	case logModeFull:
		if p.viewer != nil && p.viewer.FilePath() == msg.FilePath {
			if len(msg.NewLines) > 0 {
				if cmd := p.viewer.AppendLines(msg.NewLines, p.following); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		} else if msg.TotalLines > 0 {
			p.loading = false
			p.empty = false
			if p.following {
				p.pendingJumpLine = 0
				cmds = append(cmds, p.openFileAtBottom(m.ctx, msg.FilePath))
			} else {
				p.pendingJumpLine = m.desiredFullLogJumpLine()
				cmds = append(cmds, p.openFile(m.ctx, msg.FilePath))
			}
		} else {
			p.loading = false
			p.empty = !p.live
		}

	case logModeStage:
		if msg.Incremental && p.viewer != nil && p.scopedMode == logModeStage && p.scopedKey == p.stageID && p.fullLogIndex != nil {
			stageNew := sliceNewLinesForRanges(p.fullLogIndex.StageRanges[p.stageID], oldTotal, msg.NewLines)
			if len(stageNew) > 0 {
				cmds = append(cmds, m.appendScopedLogLines(logModeStage, p.stageID, p.viewer.FilePath(), stageNew))
			}
		} else if !msg.Incremental || (p.viewer == nil && p.fullLogIndex != nil && len(p.fullLogIndex.StageRanges[p.stageID]) > 0) {
			cmds = append(cmds, m.extractScopedView(logModeStage, p.stageID))
		}

	case logModeOutside:
		outsideCount := 0
		if p.fullLogIndex != nil {
			outsideCount = p.fullLogIndex.OutsideLineCount()
		}
		if !msg.Incremental || outsideCount != p.lastOutsideCount {
			p.lastOutsideCount = outsideCount
			cmds = append(cmds, m.extractScopedView(logModeOutside, "outside"))
		}

	default: // logModeStep
		if p.fullLogIndex != nil && p.fullLogIndex.HasNodeTags && p.nodeID != "" {
			if msg.Incremental && p.viewer != nil && p.scopedMode == logModeStep && p.scopedKey == p.nodeID {
				stepNew := sliceNewLinesForRanges(p.fullLogIndex.StepRanges[p.nodeID], oldTotal, msg.NewLines)
				if len(stepNew) > 0 {
					cmds = append(cmds, m.appendScopedLogLines(logModeStep, p.nodeID, p.viewer.FilePath(), stepNew))
				}
			} else if p.viewer == nil && len(p.fullLogIndex.StepRanges[p.nodeID]) > 0 {
				cmds = append(cmds, m.extractScopedView(logModeStep, p.nodeID))
			}
		}
	}

	p.syncToolbar()
	if needsConsoleDrain {
		if drain := m.fetchNextLiveLogChunk(); drain != nil {
			cmds = append(cmds, drain)
		}
	} else if p.live && m.entered {
		if tick := m.scheduleLiveLogTick(); tick != nil {
			cmds = append(cmds, tick)
		}
	}
	return tea.Batch(cmds...)
}

// syncLogPaneAfterBuildFetch starts the initial log download on normal build
// opens, or reconciles an in-flight/completed direct-log fetch in place.
func (m *Model) syncLogPaneAfterBuildFetch() tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	p := m.logPane
	m.syncLogSelectionMetadata()

	if p.fullLogFetching {
		return nil
	}
	if p.fullLogPath == "" {
		if p.loadErr != nil {
			return nil
		}
		return m.loadFullLog(false)
	}

	switch {
	case m.isActive():
		return m.syncActiveLogAfterBuildFetch()
	case m.isTerminal() && p.stream != nil && (p.live || (!p.fullLogTerminal && p.stream.endpoint == streamEndpointConsoleText)):
		// Drain remaining output in place when the build finished after an
		// active progressive fetch or an unverified consoleText snapshot.
		return m.fetchNextLiveLogChunk()
	case m.isTerminal():
		wasLive := p.live
		p.live = false
		p.following = false
		p.fullLogTerminal = true
		if wasLive {
			p.syncToolbar()
		}
		return tea.Batch(m.refreshFullLogIndexWithStages(), m.applyPendingFullLogSelection())
	default:
		return m.refreshFullLogIndexWithStages()
	}
}

func (m *Model) syncActiveLogAfterBuildFetch() tea.Cmd {
	p := m.logPane
	var jumpCmd tea.Cmd
	if !p.live {
		p.live = true
		if !p.followUserOverridden && m.shouldAutoFollowInitial() {
			p.following = true
			if p.viewer != nil && p.viewer.TotalLines() > 0 {
				jumpCmd = p.viewer.GoToBottom()
			}
		}
		p.syncToolbar()
	}
	var streamCmd tea.Cmd
	if p.stream == nil {
		streamCmd = m.resumeLiveLog()
	} else {
		streamCmd = m.scheduleLiveLogTick()
	}
	return tea.Batch(m.refreshFullLogIndexWithStages(), jumpCmd, streamCmd)
}

func (m *Model) applyPendingFullLogSelection() tea.Cmd {
	p := m.logPane
	if p.mode == logModeFull {
		if p.following {
			return nil
		}
		return m.jumpFullLogToCurrentSelection()
	}
	if p.viewer == nil && !p.loading {
		return m.applyCurrentLogScope(false)
	}
	return nil
}

// refreshFullLogIndexWithStages updates the full-log index once stage metadata
// arrives for a URL-opened log, without making HTTP requests.
func (m *Model) refreshFullLogIndexWithStages() tea.Cmd {
	if m.logPane == nil || m.logPane.fullLogPath == "" {
		return nil
	}
	p := m.logPane
	sig := stageMetadataSignature(m.pipelineRun.Stages)
	if sig == "" || p.fullLogStageSig == sig {
		return nil
	}
	if p.stream != nil && p.stream.htmlParser != nil && p.stream.htmlParser.hasNodeTags {
		p.fullLogIndex = p.stream.htmlParser.BuildIndex(collectStageIDSet(m.pipelineRun.Stages))
		p.fullLogStageSig = sig
		return nil
	}
	if p.live {
		return nil
	}
	filePath := p.fullLogPath
	stages := slices.Clone(m.pipelineRun.Stages)
	gen := p.fullLogGen
	return func() tea.Msg {
		idx, err := indexPlainConsoleLog(filePath, stages)
		if err != nil {
			return nil
		}
		return FullLogReindexedMsg{
			model:      m,
			Generation: gen,
			StageSig:   sig,
			Index:      idx,
		}
	}
}

func (m *Model) handleFullLogReindexed(msg FullLogReindexedMsg) tea.Cmd {
	if m.logPane == nil || msg.model != m || msg.Generation != m.logPane.fullLogGen || msg.Index == nil {
		return nil
	}
	m.logPane.fullLogIndex = msg.Index
	m.logPane.fullLogStageSig = msg.StageSig
	return m.applyPendingFullLogSelection()
}

func (m *Model) handleScopedLogExtracted(msg ScopedLogExtractedMsg) tea.Cmd {
	if m.logPane == nil || msg.model != m || msg.Generation != m.logPane.generation {
		return nil
	}
	p := m.logPane
	p.loading = false
	if msg.Error != nil {
		p.loadErr = msg.Error
		p.empty = false
		return nil
	}
	if msg.Empty {
		p.empty = true
		p.loadErr = nil
		p.scopedMode = msg.Scope
		p.scopedKey = msg.Key
		return p.resetViewer()
	}
	p.scopedMode = msg.Scope
	p.scopedKey = msg.Key
	if p.following {
		return p.openFileAtBottom(m.ctx, msg.FilePath)
	}
	return p.openFile(m.ctx, msg.FilePath)
}

func (m *Model) stepLogsBaseDir() string {
	if m.ctx != nil {
		if m.ctx.DataLogsDir != "" {
			return m.ctx.DataLogsDir
		}
		if m.ctx.CacheDir != "" {
			return m.ctx.CacheDir
		}
	}
	return filepath.Join(os.TempDir(), "jenktui-logs")
}

func (m *Model) fullLogsBaseDir() string {
	if m.ctx != nil {
		if m.ctx.CacheDir != "" {
			return m.ctx.CacheDir
		}
		if m.ctx.DataLogsDir != "" {
			return m.ctx.DataLogsDir
		}
	}
	return filepath.Join(os.TempDir(), "jenktui-cache")
}
