package build

import (
	cc "context"
	"errors"
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/artifactselector"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/confirm"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/paramsview"
	"github.com/atm1020/jenktui/src/ui/components/logviewer"
	"github.com/atm1020/jenktui/src/ui/stagetimeline"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/log/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const (
	StageBoxWidth  = 22
	StageBoxHeight = 8

	buildInfoPanelHeight = 5 // 2 border lines + 3 compact metadata lines
	narrowSplitThreshold = 56
)

type buildPane int

const (
	paneStages buildPane = iota
	paneSteps
	paneLog
	paneLogSidebar
)

type Model struct {
	ctx              *context.ProgramContext
	wWidth, wHeight  int
	keyMap           *KeyMap
	pipelineRun      gojenkins.PipelineRun
	build            *gojenkins.Build
	startedBy        string
	startedByDetails string
	spinnerModel     spinner.Model
	// clock is the page's one animation timer: the loading and header
	// spinners, the stage pulse, the stage-details step spinner, and the
	// inline log loading indicator all advance on its frames.
	clock animation.FrameClock
	// entered is true between Init and CleanUp. Only an entered page is on
	// screen, so late messages cannot start the clock on any other.
	entered bool
	// sections caches the page by section; a frame re-renders only the
	// sections that show a spinner or pulse.
	sections   pageSections
	stagesPane *stagetimeline.Pane

	stageDetails *StageDetails
	logPane      *logPane
	logSidebar   *logSidebar

	activePane     buildPane
	lastNonLogPane buildPane
	preZoomPane    buildPane
	stagesZoomed   bool
	startInFullLog bool

	loading          bool
	metadataErr      error
	metadataErrTitle string
	jobURL           string
	buildURL         string

	pluginTree         *stagegraph.PluginTree
	stageGraph         stagegraph.Graph
	navStages          []stagegraph.StageNode
	focusedStageIdx    int
	initialStageID     string
	userSelectedStage  bool
	pollWatch          *poll.Watch
	fetchGeneration    int
	cancelRequest      cc.CancelFunc
	nodeGeneration     int
	cancelNodeRequest  cc.CancelFunc
	graphGeneration    int
	cancelGraphRequest cc.CancelFunc
	sidebarNodeGen     int
	sidebarCancels     map[string]cc.CancelFunc
	paramsRequest      buildaction.ParamsRequest
}

func NewModel(ctx *context.ProgramContext, pipelineRun gojenkins.PipelineRun, width, height int) *Model {
	jobURL := ""
	if pipelineRun.Job != nil && pipelineRun.Job.GetDetails() != nil {
		jobURL = pipelineRun.Job.GetDetails().URL
	}
	buildURL := pipelineRun.Base
	if jobURL != "" {
		buildURL = strings.TrimRight(jobURL, "/") + "/" + pipelineRun.ID
	}
	if ctx != nil && ctx.Jenkins != nil {
		buildURL = jobref.ToAbsolute(ctx.Jenkins.Server, buildURL)
	}
	// The source Job page can retain this run in history; own the stage slice.
	pipelineRun.Stages = slices.Clone(pipelineRun.Stages)
	var keyMap *KeyMap
	if ctx != nil && ctx.Config != nil {
		keyMap = UserKeyMap(ctx.Config.KeyMapConfig.Build)
	} else {
		keyMap = &KeyMap{}
	}
	lp := newLogPane(width, height)
	lp.scopeKeyHint = firstKey(keyMap.CycleLogScope, "s")
	lp.zoomKeyHint = firstKey(keyMap.ZoomLog, "z")
	lp.followKeyHint = firstKey(keyMap.FollowLog, "F")
	sb := newLogSidebar(width, height)
	sb.toggleKeyHint = firstKey(keyMap.ToggleLogSidebar, "\\")
	m := &Model{
		loading:        true,
		jobURL:         jobURL,
		buildURL:       strings.TrimRight(buildURL, "/"),
		ctx:            ctx,
		wWidth:         width,
		wHeight:        height,
		pipelineRun:    pipelineRun,
		keyMap:         keyMap,
		spinnerModel:   newSpinnerModel(),
		stagesPane:     stagetimeline.NewPane(width, timelineMinHeight+2),
		stageDetails:   NewStageDetails(width, height, keyMap),
		logPane:        lp,
		logSidebar:     sb,
		activePane:     paneStages,
		lastNonLogPane: paneStages,
		preZoomPane:    paneStages,
	}
	m.syncPaneFocus()
	return m
}

// SetInitialStageID requests that the build open focused on stageID instead of
// smart auto-focus (used when drilling into a stage from the Job page).
func (m *Model) SetInitialStageID(stageID string) {
	m.initialStageID = stageID
}

// NewModelFromURL opens a stored build reference without contacting Jenkins.
func NewModelFromURL(ctx *context.ProgramContext, jobURL, buildID string, width, height int) *Model {
	jobURL = jobref.ToAbsolute(ctx.Jenkins.Server, jobURL)
	m := NewModel(ctx, gojenkins.PipelineRun{
		ID: buildID, Base: strings.TrimRight(jobURL, "/") + "/" + buildID,
	}, width, height)
	m.jobURL = jobURL
	return m
}

// NewModelForLog opens the unified Build page directly in zoomed full console
// log mode (used when pressing 'L' from Job or My Runs). Pressing 'z' unzooms
// into the full Build + Stages + Steps + Log view.
func NewModelForLog(ctx *context.ProgramContext, pipelineRun gojenkins.PipelineRun, width, height int) *Model {
	m := NewModel(ctx, pipelineRun, width, height)
	m.startInFullLog = true
	m.activePane = paneLog
	m.lastNonLogPane = paneSteps
	m.preZoomPane = paneLog
	m.logPane.mode = logModeFull
	m.logPane.zoomed = true
	m.syncPaneFocus()
	m.syncPaneSizes()
	return m
}

// NewModelForLogFromURL opens a stored run reference directly in zoomed full
// console log mode without contacting Jenkins before navigation.
func NewModelForLogFromURL(ctx *context.ProgramContext, jobURL, buildID string, width, height int) *Model {
	absURL := jobref.ToAbsolute(ctx.Jenkins.Server, jobURL)
	jobID, parentIDs := jobref.ToIDAndParents(absURL)
	job := ctx.Jenkins.JobRef(jobID, parentIDs...)
	job.Raw.URL = absURL
	run := gojenkins.PipelineRun{
		ID:   buildID,
		Base: strings.TrimRight(job.Base, "/") + "/" + buildID,
		Job:  job,
	}
	m := NewModelForLog(ctx, run, width, height)
	m.jobURL = absURL
	return m
}

func (m *Model) Init() tea.Cmd {
	m.entered = true
	var cmds []tea.Cmd
	if anim := m.ensureAnimation(); anim != nil {
		cmds = append(cmds, anim)
	}
	if m.loading || m.metadataErr != nil {
		m.metadataErr = nil
		m.metadataErrTitle = ""
		m.loading = true
		cmds = append(cmds, m.fetchBuild())
	} else if !m.isTerminal() {
		cmds = append(cmds, m.watchExactRun())
		if cmd := m.resumeLiveLog(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if m.startInFullLog && m.logPane != nil && m.logPane.viewer == nil && !m.logPane.loading {
		if cmd := m.loadFullLog(false); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	return tea.Batch(cmds...)
}

// Update ends by syncing the animation clock, so any message that starts or
// ends running work also starts or stops the page animation. Crush's UI does
// the same with EnsureAnimating; see animation.FrameClock.Ensure.
func (m *Model) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	return m, tea.Batch(m.handleMsg(msg), m.ensureAnimation())
}

func (m *Model) View() string {
	if m.logPane != nil && m.logPane.zoomed {
		// In zoomed log mode (including when opened directly via 'L'), render
		// the log panel immediately so full-log download does not wait on build metadata.
		return m.renderSections()
	}
	if m.loading {
		return m.renderLoading()
	}
	return m.renderSections()
}

func (m *Model) ID() string {
	return "build:" + m.buildURL
}

func (m *Model) UpdateFooter() tea.Cmd {
	if m.logPane != nil && m.logPane.mode == logModeFull && (m.startInFullLog || m.logPane.zoomed || m.activePane == paneLog) {
		return util.CmdFooterUrl(m.buildURL + "/console")
	}
	return util.CmdFooterUrl(m.buildURL)
}

func (m *Model) CleanUp() tea.Cmd {
	m.cancelInFlightRequest()
	m.cancelNodeFetch()
	m.cancelGraphFetch()
	m.cancelSidebarFetches()
	m.entered = false
	m.clock.Stop()
	m.stagesPane.StopAnimation()
	m.sections.reset()
	m.spinnerModel = newSpinnerModel()
	// Invalidate even a response that finished just before cancellation.
	m.fetchGeneration++
	m.nodeGeneration++
	m.graphGeneration++
	m.sidebarNodeGen++
	m.paramsRequest.Invalidate()
	if m.pollWatch != nil {
		m.pollWatch.Release()
		m.pollWatch = nil
		log.Debug("build: CleanUp released poll watch", "buildID", m.ID())
	}
	if m.logPane != nil {
		return m.logPane.cleanUp()
	}
	return nil
}

func (m *Model) KeyMap() help.KeyMap {
	if m.activePane == paneLogSidebar {
		return &sidebarKeyMap{build: m.keyMap}
	}
	if m.activePane == paneLog {
		var logKM help.KeyMap
		if m.logPane != nil && m.logPane.viewer != nil {
			logKM = m.logPane.viewer.KeyMap()
		}
		return &logFocusedKeyMap{
			build:       m.keyMap,
			log:         logKM,
			zoomed:      m.logPane != nil && m.logPane.zoomed,
			sidebarOpen: m.isLogSidebarOpen(),
		}
	}
	return &paneKeyMap{
		km:     m.keyMap,
		pane:   m.activePane,
		zoomed: m.stagesZoomed && m.activePane == paneStages,
	}
}

// IsCapturingInput reports whether the inline log viewer is actively capturing
// text (search input or visual selection) so the app shell withholds global
// letter shortcuts like Back ("b") and My Runs ("m").
func (m *Model) IsCapturingInput() bool {
	return m.logPane != nil && m.logPane.isCapturingInput()
}

func (m *Model) handleMsg(msg tea.Msg) tea.Cmd {
	switch msg.(type) {
	case animation.FrameMsg, LiveLogTickMsg, FullLogDownloadedMsg:
		// Frame ticks, live-log timer ticks, and no-op incremental chunks avoid
		// invalidating cached sections until visible content actually changes.
	default:
		m.sections.invalidate()
	}
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m.handleKeyPressMsg(msg)
	case tea.WindowSizeMsg:
		return m.handleWindowSizeMsg(msg)
	case BuildFetchedMsg:
		return m.handleBuildFetchMsg(msg)
	case GraphTreeFetchedMsg:
		return m.handleGraphTreeFetched(msg)
	case animation.FrameMsg:
		return m.handleAnimationFrame(msg)
	case BuildParamsFetchedMsg:
		return m.handleBuildParamsFetchMsg(msg)
	case buildaction.ParamsFetchedMsg:
		return m.paramsRequest.HandleWithTrigger(m.ctx, m.wWidth, msg, m.triggerBuildAndNavigate)
	case util.RunTriggeredMsg:
		return m.navigateAfterTrigger(msg)
	case ArtifactsDownloadedMsg:
		return m.handleArtifactDownloaded(msg)
	case ArtifactsDownloadFailedMsg:
		return util.CmdHandler(util.ErrorMsg{
			Title: "Failed to download artifacts",
			Error: msg.Error,
		})
	case NodeDownloadedMsg:
		return m.handleNodeDownloaded(msg)
	case SidebarNodeDownloadedMsg:
		return m.handleSidebarNodeDownloaded(msg)
	case FetchNodeLogMsg:
		return m.handleFetchNodeLog(msg)
	case StepLogFetchedMsg:
		return m.handleStepLogFetched(msg)
	case FullLogDownloadedMsg:
		return m.handleFullLogDownloaded(msg)
	case LiveLogTickMsg:
		return m.handleLiveLogTick(msg)
	case ScopedLogExtractedMsg:
		return m.handleScopedLogExtracted(msg)
	case ScopedLogAppendedMsg:
		return m.handleScopedLogAppended(msg)
	case logviewer.ChunkLoadedMsg:
		cmd := m.updateLogViewer(msg)
		if m.logPane != nil && m.logPane.pendingJumpLine > 0 && m.logPane.viewer != nil && m.logPane.viewer.TotalLines() > 0 {
			jumpLine := m.logPane.pendingJumpLine
			m.logPane.pendingJumpLine = 0
			return tea.Batch(cmd, m.logPane.viewer.JumpToLine(jumpLine))
		}
		return cmd
	}

	var cmds []tea.Cmd
	if cmd := m.updateLogViewer(msg); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if cmd := m.updateStageDetails(msg); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

func (m *Model) renderLoading() string {
	label := "build"
	if m.jobURL != "" {
		label = jobref.ToDisplayName(m.jobURL)
	}
	content := fmt.Sprintf("%s Loading %s #%s...", m.spinnerModel.View(), label, m.pipelineRun.ID)
	content = styles.GetTheme().S().Base.Render(ansi.Truncate(content, max(0, m.wWidth), "…"))
	return lipgloss.Place(m.wWidth, m.wHeight, lipgloss.Center, lipgloss.Center, content)
}

// mergeDownloadedNode copies the executor from the detailed stage response into
// the run summary and cached stage graph used by the build header, timeline,
// and Copy Node action.
func (m *Model) mergeDownloadedNode(node gojenkins.PipelineNode) {
	if m.logSidebar != nil && node.ID != "" {
		m.logSidebar.cacheNode(node)
	}
	if node.ID != "" {
		setStageGraphExecNode(m.stageGraph.Nodes, node.ID, node.ExecNode)
		for i := range m.pipelineRun.Stages {
			if m.pipelineRun.Stages[i].ID == node.ID {
				m.pipelineRun.Stages[i].ExecNode = node.ExecNode
				return
			}
		}
		return
	}
	if m.focusedStageIdx >= 0 && m.focusedStageIdx < len(m.pipelineRun.Stages) {
		m.pipelineRun.Stages[m.focusedStageIdx].ExecNode = node.ExecNode
	}
}

func setStageGraphExecNode(nodes []stagegraph.StageNode, stageID, execNode string) bool {
	for i := range nodes {
		if nodes[i].ID == stageID {
			nodes[i].ExecNode = execNode
			return true
		}
		if setStageGraphExecNode(nodes[i].Children, stageID, execNode) {
			return true
		}
	}
	return false
}

func (m *Model) isRunning() bool {
	return buildstatus.PipelineStatus(m.pipelineRun.Status).IsExecuting()
}

// isActive reports whether Jenkins still has work or user input pending.
func (m *Model) isActive() bool {
	status := buildstatus.PipelineStatus(m.pipelineRun.Status).
		NormalizeQueueState(len(m.pipelineRun.Stages), m.pipelineRun.EndTime)
	return status.IsActive(m.pipelineRun.EndTime)
}

func (m *Model) isTerminal() bool {
	return buildstatus.PipelineStatus(m.pipelineRun.Status).IsTerminal(m.pipelineRun.EndTime)
}

// renderBuildInfo draws the compact Omaci-inspired framed build summary bar
// (5 lines tall including borders), keeping all build metadata and artifacts
// readable while leaving generous vertical space for the timeline, steps, and log.
func (m *Model) renderBuildInfo(spinnerView string) string {
	run := m.pipelineRun
	t := styles.GetTheme()
	width := m.wWidth
	if width <= 0 {
		width = 100
	}
	width = max(20, width)
	innerW := width - 2

	status := buildstatus.PipelineStatus(run.Status).
		NormalizeQueueState(len(run.Stages), run.EndTime)
	statusIcon := m.getStatusIcon(status)
	var spinnerStr string
	if m.isRunning() {
		spinnerStr = spinnerView + " "
	}

	nodes := collectNodes(run.Stages)
	nodeName := "—"
	if len(nodes) == 1 {
		nodeName = middleTruncate(nodes[0].DisplayName(), 30)
	} else if len(nodes) > 1 {
		nodeName = fmt.Sprintf("multiple (%d)", len(nodes))
	}

	sep := t.S().Base.Foreground(t.SecondaryBorder).Render("  ·  ")
	keyStyle := t.S().Base.Foreground(t.SubtleText)
	valStyle := t.S().Base.Foreground(t.FgBase)
	emptyVal := keyStyle.Render("—")
	kv := func(name, value string) string {
		return keyStyle.Render(name+":") + " " + value
	}

	row1 := " " + renderBuildHeadline(spinnerStr, run.Name, statusIcon, t) +
		sep + kv("Started", valStyle.Render(util.FormatStartTime(run.StartTime))) +
		sep + kv("Status", renderBuildStatus(status, run.EndTime, t))

	startedByVal := emptyVal
	if m.startedBy != "" {
		startedByVal = valStyle.Render(m.startedBy)
	}
	nodeVal := emptyVal
	if len(nodes) > 0 {
		nodeVal = valStyle.Render(nodeName)
	}

	row2 := " " + kv("Started by", startedByVal)
	if m.startedByDetails != "" && m.startedByDetails != m.startedBy {
		row2 += sep + kv("Details", valStyle.Render(m.startedByDetails))
	}
	row2 += sep + kv("Node", nodeVal)

	row3 := " " + m.renderArtifactsInline(innerW-1)

	body := strings.Join([]string{
		ansi.Truncate(row1, innerW, "…"),
		ansi.Truncate(row2, innerW, "…"),
		ansi.Truncate(row3, innerW, "…"),
	}, "\n")

	note := ""
	if m.jobURL != "" {
		note = jobref.ToDisplayName(m.jobURL)
	}
	return renderPanelFrame(panelFrameOpts{
		Title:  "build",
		Note:   note,
		Width:  width,
		Height: buildInfoPanelHeight,
		Active: false,
	}, body)
}

func renderBuildHeadline(spinnerStr, runName, statusIcon string, t *styles.Theme) string {
	accent := t.S().Base.Bold(true).Foreground(t.Primary)
	var title string
	switch {
	case runName == "":
		title = accent.Render("Build")
	case strings.HasPrefix(runName, "#"):
		if num, rest, ok := strings.Cut(runName, " "); ok && rest != "" {
			title = accent.Render("Build "+num) + " " + t.S().Title.Render(rest)
		} else {
			title = accent.Render("Build " + runName)
		}
	default:
		title = accent.Render("Build") + " " + t.S().Title.Render(runName)
	}
	if statusIcon != "" {
		title += " " + statusIcon
	}
	return spinnerStr + title
}

func renderBuildStatus(status buildstatus.PipelineStatus, endTime int64, t *styles.Theme) string {
	label := status.Label()
	activity := status.Activity(endTime)
	outcome := status.Outcome()
	var fg color.Color
	switch {
	case activity == buildstatus.ActivityPaused,
		activity == buildstatus.ActivityQueued,
		activity == buildstatus.ActivityPending,
		outcome == buildstatus.OutcomeUnstable:
		fg = t.Warning
	case activity == buildstatus.ActivityRunning:
		fg = t.Running
	case outcome == buildstatus.OutcomeSuccess:
		fg = t.Success
	case outcome == buildstatus.OutcomeFailure:
		fg = t.Error
	case outcome == buildstatus.OutcomeAborted, outcome == buildstatus.OutcomeNotBuilt:
		fg = t.SubtleText
	default:
		fg = t.FgBase
	}
	return t.S().Base.Foreground(fg).Render(label)
}

func (m *Model) renderArtifactsInline(maxW int) string {
	t := styles.GetTheme()
	keyStyle := t.S().Base.Foreground(t.SubtleText)
	prefix := keyStyle.Render("Artifacts:") + " "
	if m.build == nil {
		return prefix + keyStyle.Italic(true).Render("No artifacts created")
	}
	artifacts := m.build.GetArtifacts()
	if len(artifacts) == 0 {
		return prefix + keyStyle.Italic(true).Render("No artifacts created")
	}
	linkStyle := t.S().Base.Foreground(t.Link)
	commaSep := keyStyle.Render(", ")
	names := make([]string, 0, len(artifacts))
	for i, artifact := range artifacts {
		names = append(names, keyStyle.Render(fmt.Sprintf("%d.", i+1))+" "+linkStyle.Render(artifact.FileName))
	}
	return ansi.Truncate(prefix+strings.Join(names, commaSep), max(1, maxW), "…")
}

func (m *Model) renderStagesPanel() string {
	if m.stagesPane == nil {
		m.stagesPane = stagetimeline.NewPane(max(4, m.wWidth), timelineMinHeight+2)
	}
	m.syncStagesPaneSize()
	return m.stagesPane.Render(m.stagesPanelState())
}

func (m *Model) renderLogPanel(spinnerView string) string {
	if m.logPane == nil {
		return ""
	}
	title := "log"
	if m.keyMap != nil {
		title = paneTitle(m.keyMap.FocusLog, "log")
		m.logPane.scopeKeyHint = firstKey(m.keyMap.CycleLogScope, "s")
		m.logPane.zoomKeyHint = firstKey(m.keyMap.ZoomLog, "z")
		m.logPane.followKeyHint = firstKey(m.keyMap.FollowLog, "F")
	}
	return m.logPane.render(
		title,
		spinnerView,
		m.activePane == paneLog,
		m.pipelineRun.ID,
		len(m.pipelineRun.Stages) > 0,
		m.isTerminal(),
	)
}

func (m *Model) getStatusIcon(status buildstatus.PipelineStatus) string {
	t := styles.GetTheme()

	if status.IsExecuting() || status.Activity(0) == buildstatus.ActivityPaused {
		return t.S().StyledIcons.Running
	}
	switch status.Outcome() {
	case buildstatus.OutcomeSuccess:
		return t.S().StyledIcons.Success
	case buildstatus.OutcomeFailure:
		return t.S().StyledIcons.Failure
	case buildstatus.OutcomeAborted:
		return t.S().StyledIcons.Pending
	default:
		return t.S().StyledIcons.NotBuilt
	}
}

func (m *Model) watchExactRun() tea.Cmd {
	if m.pollWatch != nil || m.ctx == nil || m.ctx.PollManager == nil || m.pipelineRun.Job == nil || m.pipelineRun.Job.GetDetails() == nil {
		return nil
	}
	buildNumber, err := strconv.ParseInt(m.pipelineRun.ID, 10, 64)
	if err != nil || buildNumber <= 0 {
		log.Error("build: unsupported Jenkins build ID", "buildID", m.pipelineRun.ID, "err", err)
		return nil
	}
	target := poll.Target{Kind: poll.TargetExactRun, JobURL: m.pipelineRun.Job.GetDetails().URL, BuildNumber: poll.BuildNumber(buildNumber)}
	watch, replay, err := m.ctx.PollManager.Watch(poll.WatchSpec{Target: target})
	if err != nil {
		log.Error("build: failed to watch exact run", "err", err, "jobURL", target.JobURL, "buildID", target.BuildNumber.BuildID())
		return nil
	}
	m.pollWatch = watch
	if replay.OK {
		return m.ApplyPollSnapshot(replay.Snapshot)
	}
	return nil
}

// ApplyPollSnapshot applies exact-run state routed by the app shell.
func (m *Model) ApplyPollSnapshot(snapshot poll.Snapshot) tea.Cmd {
	if m.loading {
		return nil
	}
	if snapshot.Target.Kind != poll.TargetExactRun || snapshot.Target.BuildNumber.BuildID() != m.pipelineRun.ID || len(snapshot.Runs) != 1 {
		return nil
	}
	if m.pollWatch != nil && !m.pollWatch.Matches(snapshot) {
		return nil
	}
	if m.pipelineRun.Job == nil || m.pipelineRun.Job.GetDetails() == nil || snapshot.Target.JobURL != m.pipelineRun.Job.GetDetails().URL {
		return nil
	}
	m.sections.invalidate()

	observed := snapshot.Runs[0]
	run := m.pipelineRun
	run.ID = observed.BuildNumber.BuildID()
	run.Name = observed.Name
	run.Status = string(observed.Status)
	run.StartTime = observed.StartTimeMillis
	run.EndTime = observed.EndTimeMillis
	run.Duration = observed.DurationMillis

	existingStages := make(map[string]gojenkins.PipelineNode, len(run.Stages))
	for i := range run.Stages {
		existingStages[run.Stages[i].ID] = run.Stages[i]
	}
	run.Stages = make([]gojenkins.PipelineNode, len(observed.Stages))
	for i := range observed.Stages {
		stageSnapshot := &observed.Stages[i]
		stage := existingStages[stageSnapshot.ID]
		stage.ID = stageSnapshot.ID
		stage.Name = stageSnapshot.Name
		stage.Status = string(stageSnapshot.Status)
		stage.ExecNode = stageSnapshot.ExecNode
		stage.StartTime = stageSnapshot.StartTimeMillis
		stage.Duration = stageSnapshot.DurationMillis
		run.Stages[i] = stage
	}
	m.pipelineRun = run
	// Pausing stops the clock and invalidates its pending frame; resuming
	// starts a new run of it.
	animationCmd := m.ensureAnimation()
	for i := range m.pipelineRun.Stages {
		m.pipelineRun.Stages[i].Run = &m.pipelineRun
	}

	if observed.Activity == buildstatus.ActivityFinished && m.pollWatch != nil {
		m.pollWatch.Release()
		m.pollWatch = nil
	}

	prevStageID := m.focusedStageID()
	m.rebuildStageGraph(prevStageID, m.userSelectedStage)
	m.ensureFocusedStageVisible()
	if m.isLogSidebarOpen() {
		m.logSidebar.rebuild(m.currentStageGraph())
	}
	m.syncPaneSizes()

	var cmds []tea.Cmd
	if animationCmd != nil {
		cmds = append(cmds, animationCmd)
	}
	if ((!m.isTerminal() && m.isActive()) || (observed.Activity == buildstatus.ActivityFinished && m.pluginTree != nil && m.stageGraph.Source == stagegraph.SourceWFAPI)) && len(m.pipelineRun.Stages) > 0 {
		if graphCmd := m.refreshGraphTree(); graphCmd != nil {
			cmds = append(cmds, graphCmd)
		}
	}
	if m.logPane != nil {
		switch {
		case observed.Activity == buildstatus.ActivityFinished && m.logPane.live && !m.logPane.fullLogFetching:
			// Drain any final lines ("Finished: SUCCESS") immediately on completion.
			if m.logPane.stream != nil {
				if cmd := m.fetchNextLiveLogChunk(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			} else {
				m.logPane.live = false
				m.logPane.following = false
				m.logPane.syncToolbar()
			}
		case m.isActive() && !m.logPane.live && !m.logPane.fullLogFetching:
			if cmd := m.resumeLiveLog(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
		if m.logPane.mode == logModeStage && m.focusedStageID() != prevStageID {
			if cmd := m.applyCurrentLogScope(false); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}
	if m.stageDetails == nil {
		return tea.Batch(cmds...)
	}
	cmds = append(cmds, m.getNode())
	return tea.Batch(cmds...)
}

func (m *Model) cancelInFlightRequest() {
	if m.cancelRequest != nil {
		m.cancelRequest()
		m.cancelRequest = nil
	}
}

func (m *Model) triggerBuildAndNavigate(job *gojenkins.Job, params map[string]string) tea.Cmd {
	trigger := buildaction.Trigger(m.ctx, job, params)
	sourceViewID := m.ID()
	return func() tea.Msg {
		result := trigger()
		if msg, ok := result.(util.RunTriggeredMsg); ok {
			msg.SourceViewID = sourceViewID
			return msg
		}
		return result
	}
}

// navigateAfterTrigger opens the job page for a trigger this view started.
// The job page already shows the queue and later builds, so waiting on a
// queue ID to open the new run is unnecessary.
func (m *Model) navigateAfterTrigger(msg util.RunTriggeredMsg) tea.Cmd {
	if msg.SourceViewID == "" || msg.SourceViewID != m.ID() {
		return nil
	}
	job := msg.Job
	if job == nil {
		job = m.pipelineRun.Job
	}
	if job == nil {
		return nil
	}
	return util.CmdHandler(util.OpenJobComponentMsg{Job: job})
}

func (m *Model) renderStages() string {
	return m.renderTimeline()
}

func (m *Model) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	if m.loading && (m.logPane == nil || !m.logPane.zoomed) {
		return nil
	}
	if m.keyMap == nil {
		return nil
	}

	// While the inline log viewer is in search input or visual selection mode,
	// route every keypress directly to it without intercepting page shortcuts.
	if m.logPane != nil && m.logPane.isCapturingInput() {
		return m.updateLogViewer(msg)
	}

	switch {
	case key.Matches(msg, m.keyMap.FocusStages):
		return m.focusPane(paneStages)
	case key.Matches(msg, m.keyMap.FocusSteps):
		return m.focusPane(paneSteps)
	case key.Matches(msg, m.keyMap.FocusLog):
		return m.focusPane(paneLog)
	case key.Matches(msg, m.keyMap.NextPane):
		return m.cyclePane(1)
	case key.Matches(msg, m.keyMap.PrevPane):
		return m.cyclePane(-1)
	case key.Matches(msg, m.keyMap.ZoomLog):
		return m.toggleZoom()
	case key.Matches(msg, m.keyMap.ToggleLogSidebar):
		return m.toggleLogSidebar()
	case key.Matches(msg, m.keyMap.OpenFullLog):
		return m.toggleFullLog()
	case key.Matches(msg, m.keyMap.CycleLogScope):
		return m.cycleLogScope(1)
	case key.Matches(msg, m.keyMap.PrevLogScope):
		return m.cycleLogScope(-1)
	case key.Matches(msg, m.keyMap.RetryLog):
		return m.applyCurrentLogScope(true)
	case key.Matches(msg, m.keyMap.FollowLog):
		return m.toggleFollowLog()
	case key.Matches(msg, m.keyMap.NextStage):
		return m.stepStage(1)
	case key.Matches(msg, m.keyMap.PrevStage):
		return m.stepStage(-1)
	}

	if cmd, handled := m.handleSharedBuildActions(msg); handled {
		return cmd
	}

	switch m.activePane {
	case paneLog:
		return m.handleKeyPressMsgLogPane(msg)
	case paneLogSidebar:
		return m.handleKeyPressMsgLogSidebar(msg)
	case paneSteps:
		return m.handleKeyPressMsgStepsPane(msg)
	default:
		return m.handleKeyPressMsgStagesPane(msg)
	}
}

func (m *Model) focusPane(target buildPane) tea.Cmd {
	wasLogZoomed := m.logPane != nil && m.logPane.zoomed
	wasStagesZoomed := m.stagesZoomed
	if wasStagesZoomed {
		m.stagesZoomed = false
	}
	if target != paneLog && target != paneLogSidebar {
		m.lastNonLogPane = target
		if wasLogZoomed {
			m.logPane.zoomed = false
			m.closeLogSidebarState()
		}
	} else if target == paneLog && m.activePane != paneLog && m.activePane != paneLogSidebar {
		m.lastNonLogPane = m.activePane
	}
	changed := m.activePane != target || wasStagesZoomed || (wasLogZoomed && target != paneLog && target != paneLogSidebar)
	m.activePane = target
	m.syncPaneFocus()
	m.syncPaneSizes()
	if wasStagesZoomed {
		m.ensureFocusedStageVisible()
	}
	if changed {
		return m.UpdateFooter()
	}
	return nil
}

func (m *Model) cyclePane(delta int) tea.Cmd {
	if m.logPane != nil && m.logPane.zoomed && m.isLogSidebarOpen() {
		if m.activePane == paneLog {
			return m.focusPane(paneLogSidebar)
		}
		return m.focusPane(paneLog)
	}
	const paneCount = 3
	next := buildPane(((int(m.activePane)+delta)%paneCount + paneCount) % paneCount)
	return m.focusPane(next)
}

func (m *Model) toggleZoom() tea.Cmd {
	if m.stagesZoomed {
		return m.unzoomStages()
	}
	if m.logPane != nil && m.logPane.zoomed {
		return m.unzoomLog()
	}
	switch m.activePane {
	case paneStages:
		return m.zoomStages()
	case paneSteps:
		return util.CmdHandler(util.FooterNotiMsg{
			Message: "Zoom is not available for the steps pane",
			Type:    util.NotiInfo,
		})
	default:
		return m.toggleZoomLog()
	}
}

func (m *Model) zoomStages() tea.Cmd {
	if m.stagesZoomed {
		return nil
	}
	if m.logPane != nil && m.logPane.zoomed {
		m.logPane.zoomed = false
		m.closeLogSidebarState()
	}
	m.stagesZoomed = true
	m.activePane = paneStages
	m.lastNonLogPane = paneStages
	m.syncPaneFocus()
	m.syncPaneSizes()
	m.ensureFocusedStageVisible()
	return m.UpdateFooter()
}

func (m *Model) unzoomStages() tea.Cmd {
	if !m.stagesZoomed {
		return nil
	}
	m.stagesZoomed = false
	m.activePane = paneStages
	m.syncPaneFocus()
	m.syncPaneSizes()
	m.ensureFocusedStageVisible()
	return m.UpdateFooter()
}

func (m *Model) toggleZoomLog() tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	if m.logPane.zoomed {
		return m.unzoomLog()
	}
	m.stagesZoomed = false
	m.preZoomPane = m.activePane
	if m.activePane != paneLog {
		m.lastNonLogPane = m.activePane
	}
	m.logPane.zoomed = true
	m.closeLogSidebarState()
	m.activePane = paneLog
	m.syncPaneFocus()
	m.syncPaneSizes()
	return m.UpdateFooter()
}

func (m *Model) unzoomLog() tea.Cmd {
	if m.logPane == nil || !m.logPane.zoomed {
		return nil
	}
	m.logPane.zoomed = false
	m.closeLogSidebarState()
	m.activePane = m.preZoomPane
	if m.activePane == paneLogSidebar {
		m.activePane = paneLog
	}
	m.syncPaneFocus()
	m.syncPaneSizes()
	if m.metadataErr != nil {
		m.metadataErr = nil
		m.metadataErrTitle = ""
		m.loading = true
		return tea.Batch(m.UpdateFooter(), m.fetchBuild())
	}
	return m.UpdateFooter()
}

func (m *Model) toggleFullLog() tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	if m.logPane.mode != logModeFull {
		m.logPane.lastScopedMode = m.logPane.mode
		m.logPane.hasLastScoped = true
		focusCmd := m.focusPane(paneLog)
		return tea.Batch(focusCmd, m.setLogScope(logModeFull, false))
	}
	if m.activePane != paneLog {
		return m.focusPane(paneLog)
	}
	if m.logPane.hasLastScoped {
		return m.setLogScope(m.logPane.lastScopedMode, false)
	}
	if m.hasSelectedStep() && !m.stageDetailsStale() {
		return m.setLogScope(logModeStep, false)
	}
	if _, ok := m.focusedNavStage(); ok {
		return m.setLogScope(logModeStage, false)
	}
	return nil
}

func (m *Model) stepStage(delta int) tea.Cmd {
	navStages := m.navigableStages()
	if len(navStages) == 0 {
		return nil
	}
	n := len(navStages)
	m.focusedStageIdx = ((m.focusedStageIdx+delta)%n + n) % n
	m.userSelectedStage = true
	if m.stageDetails != nil {
		m.stageDetails.init()
	}
	m.ensureFocusedStageVisible()
	if m.isLogSidebarOpen() {
		m.logSidebar.rebuild(m.currentStageGraph())
		m.logSidebar.selectStage(m.focusedStageID())
	}

	var cmds []tea.Cmd
	if cmd := m.getNode(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	if m.logPane != nil {
		// Immediately jump in full-log mode or re-scope stage mode without
		// waiting for wfapi stage details.
		switch m.logPane.mode {
		case logModeFull:
			m.pauseFollow()
			if cmd := m.jumpFullLogToCurrentSelection(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		case logModeStage:
			if cmd := m.applyCurrentLogScope(false); cmd != nil {
				cmds = append(cmds, cmd)
			}
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleLogBridgeKeys(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if m.logPane == nil || m.logPane.viewer == nil {
		return nil, false
	}
	if m.logPane.viewer.MatchesSearchKey(msg) {
		focusCmd := m.focusPane(paneLog)
		searchCmd := m.logPane.viewer.FocusSearch()
		followCmd := m.syncFollowEventFromViewer()
		return tea.Batch(focusCmd, searchCmd, followCmd), true
	}
	if m.logPane.viewer.MatchesWrapKey(msg) {
		m.logPane.viewer.ToggleWrap()
		return nil, true
	}
	if m.logPane.viewer.MatchesTimestampKey(msg) {
		return m.logPane.viewer.CycleTimestampMode(), true
	}
	return nil, false
}

func (m *Model) handleKeyPressMsgLogPane(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.BackPane) {
		if m.logPane != nil && m.logPane.zoomed {
			if m.isLogSidebarOpen() {
				return m.closeLogSidebar()
			}
			return m.unzoomLog()
		}
		target := m.lastNonLogPane
		if target == paneLog || target == paneLogSidebar {
			target = paneSteps
		}
		return m.focusPane(target)
	}

	if key.Matches(msg, m.keyMap.Select) && m.logPane != nil && m.logPane.loadErr != nil {
		return m.applyCurrentLogScope(true)
	}

	return m.updateLogViewer(msg)
}

func (m *Model) handleKeyPressMsgStagesPane(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.BackPane) && m.stagesZoomed {
		return m.unzoomStages()
	}
	if cmd, handled := m.handleLogBridgeKeys(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleNonLogBuildActions(msg); handled {
		return cmd
	}

	switch {
	case key.Matches(msg, m.keyMap.Down):
		return m.stepStage(1)
	case key.Matches(msg, m.keyMap.Up):
		return m.stepStage(-1)
	case key.Matches(msg, m.keyMap.Select):
		if m.stagesZoomed {
			return m.focusPane(paneLog)
		}
		if m.stageDetailsStale() {
			return m.handleStaleDetailsGuard()
		}
		if m.hasSelectedStep() {
			return m.focusPane(paneSteps)
		}
		return m.focusPane(paneLog)
	}

	return m.stagesPane.UpdateViewport(msg)
}

func (m *Model) handleKeyPressMsgStepsPane(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.BackPane) {
		return m.focusPane(paneStages)
	}
	if cmd, handled := m.handleLogBridgeKeys(msg); handled {
		return cmd
	}
	if cmd, handled := m.handleNonLogBuildActions(msg); handled {
		return cmd
	}

	if m.stageDetailsStale() {
		if key.Matches(msg, m.keyMap.Select) {
			return m.handleStaleDetailsGuard()
		}
		return nil
	}

	prevStepID := ""
	if step, ok := m.selectedStep(); ok {
		prevStepID = step.ID
	}

	var cmds []tea.Cmd
	if cmd := m.handleKeyPressMsgDetailsView(msg); cmd != nil {
		cmds = append(cmds, cmd)
	}

	if m.logPane != nil {
		if step, ok := m.selectedStep(); ok && step.ID != "" && step.ID != prevStepID {
			switch m.logPane.mode {
			case logModeFull:
				m.pauseFollow()
				if cmd := m.jumpFullLogToCurrentSelection(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			case logModeStep:
				if cmd := m.applyCurrentLogScope(false); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	}
	return tea.Batch(cmds...)
}

func (m *Model) handleSharedBuildActions(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if m.build == nil {
		return nil, false
	}
	switch {
	case key.Matches(msg, m.keyMap.OpenJob):
		return buildaction.OpenJob(m.pipelineRun.Job), true
	case key.Matches(msg, m.keyMap.Replay):
		return util.CmdHandler(ReplayMsg{
			Job:         m.pipelineRun.Job,
			PipelineRun: m.pipelineRun,
		}), true
	case key.Matches(msg, m.keyMap.TriggerBuild):
		return m.paramsRequest.Fetch(m.pipelineRun.Job), true
	case key.Matches(msg, m.keyMap.CancelBuild):
		return buildaction.ConfirmAbort(m.ctx, m.pipelineRun.Job, m.pipelineRun.ID, m.isTerminal()), true
	case key.Matches(msg, m.keyMap.OpenBuildBrowser):
		return buildaction.OpenBuildInBrowser(m.pipelineRun.Job.Raw.URL, m.pipelineRun.ID), true
	case key.Matches(msg, m.keyMap.OpenJobBrowser):
		return buildaction.OpenJobInBrowser(m.pipelineRun.Job.Raw.URL), true
	case key.Matches(msg, m.keyMap.DownloadAllArtifacts):
		return m.startArtifactDownload(m.build.GetArtifacts()), true
	case key.Matches(msg, m.keyMap.DownloadArtifacts):
		artifacts := m.build.GetArtifacts()
		if len(artifacts) <= 1 {
			return m.startArtifactDownload(artifacts), true
		}
		dialog := artifactselector.New(
			artifacts,
			m.wWidth,
			m.wHeight,
			m.startArtifactDownload,
			m.ctx.Config.KeyMapConfig.Dialog.ArtifactSelector,
		)
		return util.CmdHandler(util.OpenDialogMsg{Dialog: dialog}), true
	}
	return nil, false
}

func (m *Model) handleNonLogBuildActions(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	if key.Matches(msg, m.keyMap.CopyNode) {
		return m.CopyNode(), true
	}
	if m.build == nil {
		return nil, false
	}
	if key.Matches(msg, m.keyMap.ShowParams) {
		return m.fetchBuildParams(), true
	}
	return nil, false
}

// CopyNode copies the build's executor name or opens the node selector when
// stages ran across multiple nodes.
func (m *Model) CopyNode() tea.Cmd {
	return CopyRunNodesCmd(m.ctx, m.pipelineRun.Stages, m.wWidth, m.wHeight)
}

// CopyNodeShortcut returns the user's configured shortcut label for Copy Node.
func (m *Model) CopyNodeShortcut() string {
	if m.keyMap == nil {
		return ""
	}
	return m.keyMap.CopyNode.Help().Key
}

// stageDetailsStale reports whether the details pane still shows a stage other
// than the highlighted one: switching stages moves the highlight at once, but
// the new stage's details arrive asynchronously.
func (m *Model) stageDetailsStale() bool {
	if m.stageDetails == nil || m.stageDetails.pipelineNode == nil {
		return false
	}
	stage, ok := m.focusedNavStage()
	if !ok {
		return false
	}
	return m.stageDetails.pipelineNode.ID != stage.ID
}

// handleStaleDetailsGuard withholds drill-down while the details pane still
// shows the previous stage, so keys cannot act on that stage's steps. With no
// fetch in flight the last load failed, so pressing select retries it.
func (m *Model) handleStaleDetailsGuard() tea.Cmd {
	stage, ok := m.focusedNavStage()
	if !ok {
		return nil
	}
	notice := util.CmdHandler(util.FooterNotiMsg{
		Message: fmt.Sprintf("Loading %s stage…", stage.Name),
	})
	if m.cancelNodeRequest != nil {
		return notice
	}
	return tea.Batch(notice, m.getNode())
}

func (m *Model) handleKeyPressMsgDetailsView(msg tea.KeyPressMsg) tea.Cmd {
	if m.stageDetails == nil {
		return nil
	}
	stageDetails, cmd := m.stageDetails.Update(msg)
	if sd, ok := stageDetails.(*StageDetails); ok {
		m.stageDetails = sd
	}
	return cmd
}

func (m *Model) handleFetchNodeLog(msg FetchNodeLogMsg) tea.Cmd {
	if m.logPane == nil {
		return nil
	}
	focusCmd := m.focusPane(paneLog)

	// When in full-log mode and the step is indexed, jump straight to it;
	// otherwise show the step's scoped log.
	if m.logPane.mode == logModeFull && m.logPane.fullLogIndex != nil {
		if line, ok := m.logPane.fullLogIndex.JumpLineForStep(msg.NodeID); ok && m.logPane.viewer != nil && m.logPane.viewer.TotalLines() > 0 {
			m.pauseFollow()
			return tea.Batch(focusCmd, m.logPane.viewer.JumpToLine(line), m.UpdateFooter())
		}
	}

	m.logPane.mode = logModeStep
	m.logPane.lastScopedMode = logModeStep
	m.logPane.hasLastScoped = true
	stageName := ""
	if m.stageDetails != nil {
		stageName = m.stageDetails.stageName()
	}
	if step, ok := m.findStepByID(msg.NodeID); ok {
		if m.logPane.fullLogPath != "" && m.logPane.fullLogIndex != nil && m.logPane.fullLogIndex.HasNodeTags {
			if len(m.logPane.fullLogIndex.StepRanges[step.ID]) > 0 {
				return tea.Batch(focusCmd, m.extractScopedView(logModeStep, step.ID), m.UpdateFooter())
			}
		}
		force := m.logPane.loadErr != nil || m.logPane.nodeID != step.ID
		return tea.Batch(focusCmd, m.loadStepLog(stageName, step, force), m.UpdateFooter())
	}
	return tea.Batch(focusCmd, m.loadStepLog(stageName, gojenkins.PipelineNode{ID: msg.NodeID}, true), m.UpdateFooter())
}

func (m *Model) selectedStep() (gojenkins.PipelineNode, bool) {
	if m.isLogSidebarOpen() {
		if row, ok := m.logSidebar.currentRow(); ok && row.kind == sidebarRowStep {
			return row.step, true
		}
	}
	if m.stageDetails == nil {
		return gojenkins.PipelineNode{}, false
	}
	return m.stageDetails.selectedStep()
}

func (m *Model) hasSelectedStep() bool {
	_, ok := m.selectedStep()
	return ok
}

func (m *Model) findStepByID(id string) (gojenkins.PipelineNode, bool) {
	if m.stageDetails == nil || m.stageDetails.pipelineNode == nil {
		return gojenkins.PipelineNode{}, false
	}
	for _, step := range m.stageDetails.pipelineNode.StageFlowNodes {
		if step.ID == id {
			return step, true
		}
	}
	return gojenkins.PipelineNode{}, false
}

func (m *Model) syncPaneFocus() {
	if m.stageDetails != nil {
		m.stageDetails.isFocused = m.activePane == paneSteps
	}
	if m.logSidebar != nil {
		m.logSidebar.focused = m.activePane == paneLogSidebar
	}
}

func (m *Model) updateLogViewer(msg tea.Msg) tea.Cmd {
	if m.logPane == nil || m.logPane.viewer == nil {
		return nil
	}
	var cmd tea.Cmd
	m.logPane.viewer, cmd = m.logPane.viewer.Update(msg)
	followCmd := m.syncFollowEventFromViewer()
	if followCmd != nil {
		return tea.Batch(cmd, followCmd)
	}
	return cmd
}

func (m *Model) syncFollowEventFromViewer() tea.Cmd {
	if m.logPane == nil || m.logPane.viewer == nil {
		return nil
	}
	switch m.logPane.viewer.ConsumeFollowEvent() {
	case logviewer.FollowEventPause:
		m.pauseFollow()
	case logviewer.FollowEventResume:
		if m.logPane.live && !m.logPane.following {
			m.logPane.following = true
			m.logPane.followUserOverridden = false
			m.logPane.syncToolbar()
			if !m.logPane.fullLogFetching {
				return m.fetchNextLiveLogChunk()
			}
		}
	}
	return nil
}

func (m *Model) fetchBuildParams() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx.RequestContext()
		// Release the deadline timer as soon as the request finishes instead of
		// retaining it until the timeout expires.
		defer cancel()
		params, err := m.build.GetBuildParameters(ctx)
		if err != nil {
			return BuildParamsFetchedMsg{Error: err}
		}
		return BuildParamsFetchedMsg{Params: params}
	}
}

func (m *Model) handleBuildParamsFetchMsg(msg BuildParamsFetchedMsg) tea.Cmd {
	if msg.Error != nil {
		return util.CmdHandler(util.ErrorMsg{
			Title: "Failed to fetch build parameters",
			Error: msg.Error,
		})
	}
	dialog := paramsview.NewParamsDialog(msg.Params, m.wWidth, m.ctx.Config.KeyMapConfig.Dialog.ParamsView)
	return util.CmdHandler(util.OpenDialogMsg{Dialog: dialog})
}

func (m *Model) startArtifactDownload(artifacts []gojenkins.Artifact) tea.Cmd {
	if len(artifacts) == 0 {
		return util.CmdHandler(util.FooterNotiMsg{
			Message: "No artifacts available for this build",
			Type:    util.NotiWarning,
		})
	}
	return tea.Sequence(
		util.CmdHandler(util.FooterNotiMsg{
			Message: fmt.Sprintf("Downloading %d artifact(s)...", len(artifacts)),
			Type:    util.NotiInfo,
		}),
		m.downloadArtifacts(artifacts),
	)
}

func (m *Model) downloadArtifacts(artifacts []gojenkins.Artifact) tea.Cmd {
	artifacts = append([]gojenkins.Artifact(nil), artifacts...)
	serverID := "jenkins"
	if m.ctx.ServerConfig != nil && m.ctx.ServerConfig.ID != "" {
		serverID = m.ctx.ServerConfig.ID
	}
	jobID := m.pipelineRun.Job.Base
	if jobID == "" {
		jobID = m.pipelineRun.Job.GetName()
	}
	dir := filepath.Join(
		m.ctx.DataArtifactsDir,
		safePathComponent(serverID),
		safePathComponent(jobID),
		safePathComponent(m.pipelineRun.ID),
	)

	return func() tea.Msg {
		if len(artifacts) == 0 {
			return ArtifactsDownloadFailedMsg{Error: fmt.Errorf("no artifacts available")}
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return ArtifactsDownloadFailedMsg{Error: err}
		}
		for _, artifact := range artifacts {
			name := artifact.FileName
			if name == "" || name == "." || name == ".." || filepath.Base(name) != name || strings.ContainsAny(name, `/\\`) {
				return ArtifactsDownloadFailedMsg{Error: fmt.Errorf("unsafe artifact filename %q", name)}
			}

			fileName := filepath.Join(dir, name)
			file, err := os.OpenFile(fileName, os.O_CREATE|os.O_WRONLY, 0o600)
			if err != nil {
				return ArtifactsDownloadFailedMsg{Error: fmt.Errorf("failed to prepare %s: %w", name, err)}
			}
			if err := file.Close(); err != nil {
				return ArtifactsDownloadFailedMsg{Error: fmt.Errorf("failed to prepare %s: %w", name, err)}
			}

			ctx, cancel := m.ctx.DownloadContext()
			saved, err := artifact.SaveToDir(ctx, dir)
			cancel()
			if err != nil {
				_ = os.Remove(fileName)
				return ArtifactsDownloadFailedMsg{Error: fmt.Errorf("failed to save %s: %w", name, err)}
			}
			if !saved {
				_ = os.Remove(fileName)
				return ArtifactsDownloadFailedMsg{Error: fmt.Errorf("failed to save %s: Jenkins client reported an unsuccessful download", name)}
			}
		}

		return ArtifactsDownloadedMsg{Dir: dir, Count: len(artifacts)}
	}
}

func safePathComponent(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}, value)
	value = strings.Trim(value, ".")
	if value == "" {
		return "unknown"
	}
	return value
}

func (m *Model) handleArtifactDownloaded(msg ArtifactsDownloadedMsg) tea.Cmd {
	dialog := confirm.NewConfirmDialog(
		fmt.Sprintf("Downloaded %d artifact(s). Open folder?", msg.Count),
		util.Open(msg.Dir),
		nil,
		m.ctx.Config.KeyMapConfig.Dialog.Confirm,
	)
	return tea.Batch(
		util.CmdHandler(util.FooterNotiMsg{
			Message: fmt.Sprintf("Artifacts saved to %s", msg.Dir),
			Type:    util.NotiInfo,
		}),
		util.CmdHandler(util.OpenDialogMsg{Dialog: dialog}),
	)
}

func (m *Model) handleBuildFetchMsg(msg BuildFetchedMsg) tea.Cmd {
	if msg.model != m || msg.Generation != m.fetchGeneration {
		return nil
	}
	m.cancelInFlightRequest()
	if msg.Error != nil {
		if errors.Is(msg.Error, cc.Canceled) {
			log.Debug("build: request cancelled", "buildID", m.pipelineRun.ID)
			return nil
		}
		if m.startInFullLog && m.logPane != nil && m.logPane.zoomed && (m.logPane.viewer != nil || m.logPane.loading) {
			// Full log mode can still show the console log while zoomed, but retain
			// the metadata failure so leaving zoomed log retries and surfaces errors.
			m.metadataErr = msg.Error
			m.metadataErrTitle = msg.ErrorTitle
			m.loading = false
			return nil
		}
		return util.CmdHandler(LoadFailedMsg{Model: m, Generation: msg.Generation, Error: msg.Error, ErrorTitle: msg.ErrorTitle})
	}

	m.metadataErr = nil
	m.metadataErrTitle = ""
	m.pipelineRun = msg.PipelineRun
	m.pluginTree = msg.PluginTree
	m.startedBy = msg.StartedBy
	m.startedByDetails = msg.StartedByDetails
	m.build = &msg.Build

	m.loading = false
	m.userSelectedStage = m.initialStageID != "" && msg.FocusedStageID == m.initialStageID
	if msg.StageGraph != nil {
		m.stageGraph = *msg.StageGraph
		m.syncNavStages(msg.FocusedStageID, msg.FocusedStageID != "")
	} else {
		m.rebuildStageGraph(msg.FocusedStageID, msg.FocusedStageID != "")
	}

	var cmds []tea.Cmd
	if msg.Node != nil {
		m.mergeDownloadedNode(*msg.Node)
		cmds = append(cmds, m.updateStageDetails(NodeDownloadedMsg{PipelineNode: *msg.Node}))
	}
	m.syncPaneSizes()
	m.ensureFocusedStageVisible()
	if m.isLogSidebarOpen() {
		if len(m.logSidebar.expanded) == 0 {
			stageID := m.focusedStageID()
			stepID := ""
			if step, ok := m.selectedStep(); ok {
				stepID = step.ID
			}
			if m.logSidebar.openWithSelection(m.currentStageGraph(), stageID, stepID) {
				if st, ok := m.focusedNavStage(); ok {
					if cmd := m.fetchSidebarStageNode(st.ID, st.Name); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}
		} else {
			m.logSidebar.rebuild(m.currentStageGraph())
		}
	}

	if m.logPane != nil {
		m.syncLogSelectionMetadata()
		if m.logPane.fullLogPath != "" && m.isActive() && !m.logPane.live && !m.logPane.fullLogFetching {
			// NewModelForLogFromURL may have fetched an initial /consoleText snapshot
			// before build status arrived; activate live streaming & auto-follow now.
			m.logPane.live = true
			if !m.logPane.followUserOverridden && m.shouldAutoFollowInitial() {
				m.logPane.following = true
				if m.logPane.viewer != nil && m.logPane.viewer.TotalLines() > 0 {
					if cmd := m.logPane.viewer.GoToBottom(); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			}
			m.logPane.syncToolbar()
			if cmd := m.scheduleLiveLogTick(); cmd != nil {
				cmds = append(cmds, cmd)
			}
		} else if cmd := m.loadFullLog(false); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}

	if !m.isTerminal() {
		cmds = append(cmds, m.watchExactRun())
	}
	return tea.Batch(cmds...)
}

func (m *Model) getNode() tea.Cmd {
	m.cancelNodeFetch()
	m.nodeGeneration++
	stage, ok := m.focusedNavStage()
	if !ok || stage.ID == "" {
		return nil
	}
	ctx, cancel := m.ctx.RequestContext()
	m.cancelNodeRequest = cancel
	generation := m.nodeGeneration
	run := m.pipelineRun
	return func() tea.Msg {
		defer cancel()
		n, err := run.GetNode(ctx, stage.ID)
		msg := NodeDownloadedMsg{
			model: m, Generation: generation, Error: err,
			ErrorTitle: fmt.Sprintf("Could not get '%s' Build stage details", stage.Name),
		}
		if n != nil {
			msg.PipelineNode = *n
		}
		return msg
	}
}

func (m *Model) cancelNodeFetch() {
	if m.cancelNodeRequest != nil {
		m.cancelNodeRequest()
		m.cancelNodeRequest = nil
	}
}

func (m *Model) handleNodeDownloaded(msg NodeDownloadedMsg) tea.Cmd {
	if msg.model != m || msg.Generation != m.nodeGeneration {
		return nil
	}
	m.cancelNodeFetch()
	if msg.Error != nil {
		if errors.Is(msg.Error, cc.Canceled) {
			return nil
		}
		return util.CmdHandler(util.ErrorMsg{Error: msg.Error, Title: msg.ErrorTitle})
	}
	m.mergeDownloadedNode(msg.PipelineNode)
	if m.isLogSidebarOpen() {
		m.logSidebar.rebuild(m.currentStageGraph())
	}
	var cmds []tea.Cmd
	if cmd := m.updateStageDetails(msg); cmd != nil {
		cmds = append(cmds, cmd)
	}
	m.syncPaneSizes()

	// Sync the inline log pane with the newly loaded stage/step details.
	if m.logPane != nil {
		prevStageID := m.logPane.stageID
		m.syncLogSelectionMetadata()
		stageChanged := m.logPane.stageID != prevStageID
		switch m.logPane.mode {
		case logModeFull:
			if !m.logPane.following && (stageChanged || m.activePane != paneLog) {
				if cmd := m.jumpFullLogToCurrentSelection(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		case logModeStage:
			if stageChanged || m.logPane.scopedMode != logModeStage || m.logPane.scopedKey != m.logPane.stageID || (m.logPane.viewer == nil && !m.logPane.loading) {
				if cmd := m.applyCurrentLogScope(false); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		case logModeStep:
			if step, ok := m.selectedStep(); ok && step.ID != "" {
				if m.logPane.scopedMode != logModeStep || m.logPane.scopedKey != step.ID || (m.logPane.viewer == nil && !m.logPane.loading && !m.logPane.empty) {
					if cmd := m.applyCurrentLogScope(false); cmd != nil {
						cmds = append(cmds, cmd)
					}
				}
			} else {
				m.logPane.invalidateScoped()
				m.logPane.loading = false
				m.logPane.loadErr = nil
				m.logPane.empty = true
				m.logPane.stageName = msg.PipelineNode.Name
				m.logPane.stepName = ""
				m.logPane.nodeID = ""
				if cmd := m.logPane.resetViewer(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	}
	return tea.Batch(cmds...)
}

// MatchesLoadFailure lets the shell reject a failure delivered after Back,
// a retry, another build, or a server switch.
func (m *Model) MatchesLoadFailure(msg LoadFailedMsg) bool {
	return msg.Model == m && msg.Generation == m.fetchGeneration && m.loading
}

func (m *Model) updateStageDetails(msg tea.Msg) tea.Cmd {
	if m.stageDetails == nil {
		return nil
	}
	stageDetails, cmd := m.stageDetails.Update(msg)
	if sd, ok := stageDetails.(*StageDetails); ok {
		m.stageDetails = sd
	}
	return cmd
}

func (m *Model) handleWindowSizeMsg(msg tea.WindowSizeMsg) tea.Cmd {
	m.wWidth = msg.Width
	m.wHeight = msg.Height
	m.syncPaneSizes()
	return nil
}

// bottomPaneWidths computes the responsive horizontal split for the Steps (left)
// and Log (right) framed panels. Ultra-narrow terminals show only the active pane.
func (m *Model) bottomPaneWidths() (stepsW, logW int) {
	if m.logPane != nil && m.logPane.zoomed {
		return 0, max(4, m.wWidth)
	}
	if m.wWidth < narrowSplitThreshold {
		if m.activePane == paneLog {
			return 0, max(4, m.wWidth)
		}
		return max(4, m.wWidth), 0
	}
	if m.wWidth >= 80 {
		stepsW = clampInt(m.wWidth*30/100, 26, 40)
	} else {
		stepsW = 22
	}
	logW = max(16, m.wWidth-stepsW)
	stepsW = max(4, m.wWidth-logW)
	return stepsW, logW
}

// zoomedPaneWidths computes the responsive horizontal split for the zoomed Log
// (left) and collapsible Stages/Steps sidebar (right). Ultra-narrow terminals
// show only the focused pane full-width.
func (m *Model) zoomedPaneWidths() (logW, sideW int) {
	if !m.isLogSidebarOpen() {
		return max(4, m.wWidth), 0
	}
	if m.wWidth < narrowSplitThreshold {
		if m.activePane == paneLogSidebar {
			return 0, max(4, m.wWidth)
		}
		return max(4, m.wWidth), 0
	}
	if m.wWidth >= 80 {
		sideW = clampInt(m.wWidth*30/100, 26, 40)
	} else {
		sideW = 22
	}
	logW = max(16, m.wWidth-sideW)
	sideW = max(4, m.wWidth-logW)
	return logW, sideW
}

func (m *Model) syncPaneSizes() {
	if m.stagesZoomed {
		m.syncStagesPaneSize()
		return
	}
	if m.logPane != nil && m.logPane.zoomed {
		logW, sideW := m.zoomedPaneWidths()
		if logW > 0 {
			m.logPane.setSize(logW, m.wHeight)
		}
		if m.logSidebar != nil && sideW > 0 {
			m.logSidebar.setSize(sideW, m.wHeight)
		}
		return
	}
	bottomH := m.availableBottomHeight()
	stepsW, logW := m.bottomPaneWidths()
	if m.stageDetails != nil && stepsW > 0 {
		_ = m.updateStageDetails(tea.WindowSizeMsg{Width: stepsW, Height: bottomH})
	}
	if m.logPane != nil && logW > 0 {
		m.logPane.setSize(logW, bottomH)
	}
}

func (m *Model) availableBottomHeight() int {
	m.syncStagesPaneSize()
	stagesPanelH := 0
	if m.stagesPane != nil {
		stagesPanelH = m.stagesPane.Height()
	}
	height := m.wHeight - buildInfoPanelHeight - stagesPanelH
	if height < 4 {
		return 4
	}
	return height
}

func (m *Model) currentStageGraph() stagegraph.Graph {
	if len(m.stageGraph.Nodes) > 0 {
		return m.stageGraph
	}
	if len(m.pipelineRun.Stages) == 0 {
		return stagegraph.Graph{Source: stagegraph.SourceWFAPI}
	}
	return stagegraph.FromWFAPI(m.pipelineRun)
}

func (m *Model) navigableStages() []stagegraph.StageNode {
	if len(m.navStages) > 0 {
		return m.navStages
	}
	if len(m.pipelineRun.Stages) == 0 {
		return nil
	}
	return stagetimeline.NavigableStages(stagegraph.Flatten(m.currentStageGraph()))
}

func (m *Model) focusedNavStage() (stagegraph.StageNode, bool) {
	nav := m.navigableStages()
	if m.focusedStageIdx < 0 || m.focusedStageIdx >= len(nav) {
		return stagegraph.StageNode{}, false
	}
	return nav[m.focusedStageIdx], true
}

func (m *Model) focusedStageID() string {
	if stage, ok := m.focusedNavStage(); ok {
		return stage.ID
	}
	return ""
}

func (m *Model) rebuildStageGraph(preserveID string, forcePreserve bool) {
	if m.pluginTree != nil {
		graph := stagegraph.FromPluginTree(m.pluginTree, m.pipelineRun)
		if graphCoversWFAPIStages(graph, m.pipelineRun.Stages) {
			m.stageGraph = graph
		} else {
			m.stageGraph = stagegraph.FromWFAPI(m.pipelineRun)
		}
	} else {
		m.stageGraph = stagegraph.FromWFAPI(m.pipelineRun)
	}
	m.syncNavStages(preserveID, forcePreserve)
}

func graphCoversWFAPIStages(graph stagegraph.Graph, stages []gojenkins.PipelineNode) bool {
	if len(stages) == 0 {
		return true
	}
	ids := make(map[string]struct{}, len(stages))
	collectGraphNodeIDs(graph.Nodes, ids)
	for _, stage := range stages {
		if stage.ID == "" {
			continue
		}
		if _, ok := ids[stage.ID]; !ok {
			return false
		}
	}
	return true
}

func collectGraphNodeIDs(nodes []stagegraph.StageNode, out map[string]struct{}) {
	for i := range nodes {
		if nodes[i].ID != "" {
			out[nodes[i].ID] = struct{}{}
		}
		collectGraphNodeIDs(nodes[i].Children, out)
	}
}

func (m *Model) syncNavStages(preserveID string, forcePreserve bool) {
	rows := stagegraph.Flatten(m.stageGraph)
	m.navStages = stagetimeline.NavigableStages(rows)
	if len(m.navStages) == 0 {
		m.focusedStageIdx = 0
		return
	}
	if forcePreserve && preserveID != "" {
		if idx := indexOfNavStage(m.navStages, preserveID); idx >= 0 {
			m.focusedStageIdx = idx
			return
		}
	}
	if !m.userSelectedStage {
		if focusIdx := stagegraph.InitialFocusIndex(rows); focusIdx >= 0 {
			m.focusedStageIdx = focusIdx
			return
		}
	}
	if preserveID != "" {
		if idx := indexOfNavStage(m.navStages, preserveID); idx >= 0 {
			m.focusedStageIdx = idx
			return
		}
	}
	m.focusedStageIdx = clampInt(m.focusedStageIdx, 0, len(m.navStages)-1)
}

func indexOfNavStage(stages []stagegraph.StageNode, id string) int {
	for i := range stages {
		if stages[i].ID == id {
			return i
		}
	}
	return -1
}

func (m *Model) refreshGraphTree() tea.Cmd {
	if m.ctx == nil || m.ctx.Jenkins == nil || m.ctx.Jenkins.Requester == nil || len(m.pipelineRun.Stages) == 0 {
		return nil
	}
	cache := m.ctx.GraphCapabilityCache()
	serverKey := m.ctx.GraphServerKey()
	if cache.Get(serverKey) == stagegraph.CapabilityUnavailable {
		return nil
	}
	m.cancelGraphFetch()
	ctx, cancel := m.ctx.RequestContext()
	m.cancelGraphRequest = cancel
	m.graphGeneration++
	generation := m.graphGeneration
	jenkins := m.ctx.Jenkins
	run := m.pipelineRun
	return func() tea.Msg {
		defer cancel()
		tree, ok, err := stagegraph.FetchTree(ctx, jenkins, cache, serverKey, run)
		if !ok {
			return GraphTreeFetchedMsg{model: m, Generation: generation, Error: err}
		}
		return GraphTreeFetchedMsg{model: m, Generation: generation, Tree: tree}
	}
}

func (m *Model) cancelGraphFetch() {
	if m.cancelGraphRequest != nil {
		m.cancelGraphRequest()
		m.cancelGraphRequest = nil
	}
}

func (m *Model) handleGraphTreeFetched(msg GraphTreeFetchedMsg) tea.Cmd {
	if msg.model != m || msg.Generation != m.graphGeneration {
		return nil
	}
	m.cancelGraphFetch()
	if msg.Error != nil || msg.Tree == nil {
		return nil
	}
	preserveID := m.focusedStageID()
	m.pluginTree = msg.Tree
	m.rebuildStageGraph(preserveID, m.userSelectedStage)
	m.ensureFocusedStageVisible()
	if m.isLogSidebarOpen() {
		m.logSidebar.rebuild(m.currentStageGraph())
	}
	m.syncPaneSizes()

	newStageID := m.focusedStageID()
	if newStageID == preserveID {
		return nil
	}
	var cmds []tea.Cmd
	m.cancelNodeFetch()
	if m.stageDetails != nil {
		cmds = append(cmds, m.getNode())
	}
	if m.logPane != nil {
		switch m.logPane.mode {
		case logModeStage, logModeStep:
			if cmd := m.applyCurrentLogScope(false); cmd != nil {
				cmds = append(cmds, cmd)
			}
		case logModeFull:
			if !m.logPane.following {
				if cmd := m.jumpFullLogToCurrentSelection(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
		}
	}
	return tea.Batch(cmds...)
}

// shouldAnimate covers the loading spinner, a running build, and an inline log
// fetch. A paused or finished build with an idle/loaded log pane is static, and
// a page outside Init/CleanUp is not on screen, so neither keeps the clock alive.
func (m *Model) shouldAnimate() bool {
	if !m.entered {
		return false
	}
	if m.loading || m.isRunning() {
		return true
	}
	if m.logPane != nil && m.logPane.isAnimating() {
		return true
	}
	return m.isLogSidebarOpen() && m.logSidebar.isAnimating()
}

func (m *Model) ensureAnimation() tea.Cmd {
	return m.clock.Ensure(m.shouldAnimate())
}

func (m *Model) handleAnimationFrame(msg animation.FrameMsg) tea.Cmd {
	if !m.clock.Accept(msg) {
		return nil
	}
	if !m.shouldAnimate() {
		return nil
	}
	m.spinnerModel = animation.AdvanceSpinner(m.spinnerModel)
	if m.loading && (m.logPane == nil || !m.logPane.zoomed) {
		return m.clock.Next()
	}
	m.stagesPane.AdvanceAnimation()
	if m.stageDetails != nil {
		m.stageDetails.advanceAnimation()
	}
	return m.clock.Next()
}

// hasRunningStage reports whether any stage in the timeline is actively
// executing and animates its bar.
func (m *Model) hasRunningStage() bool {
	return stagetimeline.HasRunningStage(m.stageGraph, &m.pipelineRun)
}

func newSpinnerModel() spinner.Model {
	return spinner.New(
		spinner.WithSpinner(spinner.Dot),
		spinner.WithStyle(styles.GetTheme().S().Spinner),
	)
}

// Ensure logviewer stays referenced for embedded help composition.
var _ *logviewer.Model
