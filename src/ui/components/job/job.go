package job

import (
	cc "context"
	"errors"
	"fmt"
	"image/color"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/log/v2"
)

const (
	jobHeaderHeight              = 4 // 2 border lines + 2 compact metadata lines
	narrowSplitThreshold         = 56
	transientRunParamsRetryDelay = 15 * time.Second
)

var (
	runParamsRequestSeq atomic.Uint64
	copyNodeRequestSeq  atomic.Uint64
)

type ActiveView int

const (
	JobListView ActiveView = iota
	StageView
)

type Model struct {
	activeView         ActiveView
	wWidth, wHeight    int
	ctx                *context.ProgramContext
	keyMap             *CommonKeyMap
	job                *gojenkins.Job
	jobUrl             string
	navigationName     string
	unsupportedMessage string
	loading            bool
	jobLoaded          bool
	runsLoaded         bool
	lastSnapshotAt     time.Time
	lastFailureAt      time.Time
	runsError          string
	loadingSpinner     spinner.Model
	pipelineRuns       []gojenkins.PipelineRun
	isBuildInProgress  bool
	isFavorite         bool
	buildsPane         *buildsPane
	insightsPane       *insightsPane
	stagesPane         *stagesPane
	sections           pageSections
	spinnerModel       spinner.Model
	animating          bool
	clock              animation.FrameClock
	// entered is true between Init and CleanUp. Only an entered page is on
	// screen, so late messages cannot start the clock on any other.
	entered                  bool
	pollWatch                *poll.Watch
	requestGeneration        int
	cancelRequest            cc.CancelFunc
	paramsRequest            buildaction.ParamsRequest
	runsRev                  uint64
	runParams                map[string][]jobParamInsight
	runParamsPermanentFailed map[string]bool
	runParamsRetryAfter      map[string]time.Time
	runParamsLoaded          bool
	runParamsLoading         bool
	runParamsLoadingID       string
	runParamsRequestID       uint64
	cancelRunParams          cc.CancelFunc
	copyNodeRequestID        uint64
	cancelCopyNode           cc.CancelFunc
	resolvedStageNodes       map[string]map[string]string
}

func NewModel(ctx *context.ProgramContext, width, height int, job *gojenkins.Job) *Model {
	km := jobKeyMap(ctx)
	m := &Model{
		ctx:            ctx,
		wWidth:         width,
		wHeight:        height,
		job:            job,
		activeView:     JobListView,
		keyMap:         km,
		jobUrl:         jobref.ToAbsolute(ctx.Jenkins.Server, job.Raw.URL),
		loading:        true,
		loadingSpinner: newSpinnerModel(),
		spinnerModel:   newSpinnerModel(),
		buildsPane:     newBuildsPane(width, height, km),
		insightsPane:   newInsightsPane(width, 0),
		stagesPane:     newStagesPane(width, height, km),
	}
	m.syncPaneFocus()
	m.syncPaneSizes()
	return m
}

func NewModelFromUrl(ctx *context.ProgramContext, width, height int, url string) *Model {
	km := jobKeyMap(ctx)
	m := &Model{
		ctx:            ctx,
		wWidth:         width,
		wHeight:        height,
		jobUrl:         jobref.ToAbsolute(ctx.Jenkins.Server, url),
		loading:        true,
		activeView:     JobListView,
		keyMap:         km,
		loadingSpinner: newSpinnerModel(),
		spinnerModel:   newSpinnerModel(),
		buildsPane:     newBuildsPane(width, height, km),
		insightsPane:   newInsightsPane(width, 0),
		stagesPane:     newStagesPane(width, height, km),
	}
	m.syncPaneFocus()
	m.syncPaneSizes()
	return m
}

func jobKeyMap(ctx *context.ProgramContext) *CommonKeyMap {
	if ctx != nil && ctx.Config != nil {
		return UserCommonKeyMap(ctx.Config.KeyMapConfig.Job)
	}
	return &CommonKeyMap{}
}

func newSpinnerModel() spinner.Model {
	return spinner.New(
		spinner.WithSpinner(spinner.Dot),
		spinner.WithStyle(styles.GetTheme().S().Spinner),
	)
}

// SetNavigationName preserves the caller's label for unsupported-kind feedback.
func (m *Model) SetNavigationName(name string) {
	m.navigationName = name
}

// ViewID is the router identity of the job page for a job URL, so the shell can
// recognise the page a late redirect belongs to without rebuilding the ID.
func ViewID(jobURL string) string {
	return "job:" + jobref.ToDisplayName(jobURL)
}

func (m *Model) Init() tea.Cmd {
	m.unsupportedMessage = ""
	m.loading = true
	m.jobLoaded = m.hasResolvedPipelineJob()
	m.runsLoaded = false
	m.lastSnapshotAt = time.Time{}
	m.lastFailureAt = time.Time{}
	m.runsError = ""
	m.entered = true
	m.resetRunParams()
	m.sections.invalidate()
	// Acquire before choosing the fetch path: replay can supply runs now,
	// while a missing/failed watch requires the standalone runs fetch.
	watchCmd := m.watchJobWindow()
	fetchCmd := m.fetchJob()
	return tea.Batch(
		fetchCmd,
		m.fetchAgentRunIDs(),
		watchCmd,
		m.ensureAnimation(),
	)
}

// Update ends by syncing the animation clock, so any message that starts or
// ends running work also starts or stops the page animation. Crush's UI does
// the same with EnsureAnimating; see animation.FrameClock.Ensure.
func (m *Model) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	return m, tea.Batch(m.handleMsg(msg), m.ensureAnimation())
}

func (m *Model) View() string {
	if m.unsupportedMessage != "" {
		return m.renderNotice(m.unsupportedMessage)
	}
	if m.runsError != "" {
		return m.renderNotice(m.runsError)
	}
	if m.loading && m.job == nil {
		return m.renderLoading()
	}
	return m.renderSections()
}

func (m *Model) ID() string {
	id := ViewID(m.jobUrl)
	log.Debug("job: ID()", "jobUrl", m.jobUrl, "id", id)
	return id
}

func (m *Model) UpdateFooter() tea.Cmd {
	if m.job == nil {
		return util.CmdFooterUrl(m.jobUrl)
	}
	return util.CmdFooterUrl(m.job.GetDetails().URL)
}

func (m *Model) CleanUp() tea.Cmd {
	m.sections.reset()
	m.cancelInFlightRequest()
	m.requestGeneration++
	m.cancelInFlightRunParams()
	m.runParamsRequestID = runParamsRequestSeq.Add(1)
	m.runParamsLoading = false
	m.runParamsLoadingID = ""
	m.cancelInFlightCopyNode()
	m.copyNodeRequestID = copyNodeRequestSeq.Add(1)
	m.paramsRequest.Invalidate()
	m.entered = false
	m.stopAnimation()
	if m.stagesPane != nil {
		m.stagesPane.stopAnimation()
	}
	if m.pollWatch != nil {
		m.pollWatch.Release()
		m.pollWatch = nil
		log.Debug("job: CleanUp released poll watch", "jobID", m.ID())
	}
	return nil
}

func (m *Model) KeyMap() help.KeyMap {
	hasFilter := m.buildsPane != nil && m.buildsPane.hasActiveFilter()
	return &paneKeyMap{km: m.keyMap, pane: m.activeView, filter: hasFilter}
}

func (m *Model) handleMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case JobLoadedMsg:
		return m.handleJobLoadedMsg(msg)
	case AgentRunsLoadedMsg:
		return m.handleAgentRunsLoaded(msg)
	case tea.WindowSizeMsg:
		m.sections.invalidate()
		return m.onWindowSizeChanged(msg)
	case tea.KeyPressMsg:
		return m.handleKeyPressMsg(msg)
	case animation.FrameMsg:
		return m.handleAnimationFrame(msg)
	case buildaction.ParamsFetchedMsg:
		return m.paramsRequest.Handle(m.ctx, m.wWidth, msg)
	case RunParamsLoadedMsg:
		return m.handleRunParamsLoaded(msg)
	case CopyNodesResolvedMsg:
		return m.handleCopyNodesResolved(msg)
	case FavoriteToggledMsg:
		m.sections.invalidate()
		return m.handleFavoriteToggled(msg)
	}
	if m.IsCapturingInput() {
		cmd := m.buildsPane.updateFilterInput(msg)
		m.syncSelectedRun()
		m.sections.invalidateBuilds()
		m.sections.invalidateInsights()
		m.sections.invalidateStages()
		return tea.Batch(cmd, m.ensureRunParamsCmd())
	}
	return nil
}

// RunHistoryQuery returns the My Runs filter for this job. The app shell uses
// it when the global My Runs key is pressed while this view is active.
func (m *Model) RunHistoryQuery() store.RunQuery {
	return store.RunQuery{
		JobName:   jobref.ToDisplayName(m.jobURL()),
		SortBy:    store.RunSortDate,
		Direction: store.SortDescending,
	}
}

// IsCapturingInput reports whether the builds pane's filter is capturing a
// query, so the app shell withholds its global letter shortcuts rather than
// firing them into the filter.
func (m *Model) IsCapturingInput() bool {
	return m.activeView == JobListView && m.buildsPane != nil && m.buildsPane.isFiltering()
}

func (m *Model) handleJobLoadedMsg(msg JobLoadedMsg) tea.Cmd {
	if msg.Generation != m.requestGeneration {
		log.Debug("job: dropping stale load result", "resultGeneration", msg.Generation, "pageGeneration", m.requestGeneration)
		return nil
	}
	m.sections.invalidate()
	// The request has completed. Calling its CancelFunc now releases the
	// deadline timer and clears the cleanup hook; it does not discard the result.
	m.cancelInFlightRequest()
	if msg.Error != nil {
		if errors.Is(msg.Error, cc.Canceled) {
			log.Debug("job: request cancelled", "jobURL", m.jobUrl)
			return nil
		}
		return util.CmdHandler(util.ErrorMsg{Error: msg.Error, Title: msg.ErrorTitle})
	}
	if msg.UnsupportedMessage != "" {
		return m.handleUnsupported(msg.UnsupportedMessage)
	}
	if msg.RedirectTarget != nil {
		return util.CmdHandler(util.OpenJobFolderMsg{Target: *msg.RedirectTarget, Job: msg.Job, ReplaceCurrent: true})
	}

	m.job = msg.Job
	m.jobLoaded = true
	if m.pollWatch == nil {
		m.runsLoaded = true
		m.pipelineRuns = msg.PipelineRuns
		m.setRuns(msg.PipelineRuns)
		m.isBuildInProgress = msg.HasInProgressBuild
	} else {
		// A replay/delivery may precede the job record. Bind its runs to the
		// complete destination job without replacing newer poll state.
		for i := range m.pipelineRuns {
			m.pipelineRuns[i].Job = m.job
			m.pipelineRuns[i].Base = m.job.Base + "/" + m.pipelineRuns[i].ID
		}
		m.setRuns(m.pipelineRuns)
	}
	m.loading = !m.runsLoaded && m.runsError == ""
	m.isFavorite = msg.IsFavorite
	if m.buildsPane != nil && msg.AgentRunIDs != nil {
		m.buildsPane.setAgentRunIDs(msg.AgentRunIDs)
	}
	return m.ensureRunParamsCmd()
}

// PollRunsChanged reloads agent run badges from runs.db when the poller
// commits new or updated run observations (including second-process agent runs).
func (m *Model) PollRunsChanged() tea.Cmd {
	return m.fetchAgentRunIDs()
}

func (m *Model) fetchAgentRunIDs() tea.Cmd {
	if m.ctx == nil || m.ctx.RunStore == nil {
		return nil
	}
	jobURL := m.jobURL()
	if m.ctx.Jenkins != nil {
		jobURL = jobref.ToAbsolute(m.ctx.Jenkins.Server, jobURL)
	}
	if jobURL == "" {
		return nil
	}
	runStore := m.ctx.RunStore
	generation := m.requestGeneration
	return func() tea.Msg {
		ids, err := runStore.AgentBuildIDsForJob(jobURL)
		if err != nil {
			log.Warn("Failed to load agent build IDs", "url", jobURL, "error", err)
			return nil
		}
		return AgentRunsLoadedMsg{Generation: generation, RunIDs: ids}
	}
}

func (m *Model) handleAgentRunsLoaded(msg AgentRunsLoadedMsg) tea.Cmd {
	if msg.Generation != m.requestGeneration || m.buildsPane == nil {
		return nil
	}
	if m.buildsPane.setAgentRunIDs(msg.RunIDs) {
		m.sections.invalidateBuilds()
	}
	return nil
}

func (m *Model) handleUnsupported(message string) tea.Cmd {
	m.sections.invalidate()
	m.unsupportedMessage = message
	m.loading = false
	m.isBuildInProgress = false
	if m.buildsPane != nil {
		m.buildsPane.clearRuns()
		m.runsRev++
	}
	if m.stagesPane != nil {
		m.stagesPane.setRun(nil)
	}
	if m.pollWatch != nil {
		m.pollWatch.Release()
		m.pollWatch = nil
	}
	return nil
}

func (m *Model) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	if m.loading || m.unsupportedMessage != "" || m.runsError != "" {
		return nil
	}
	if m.keyMap == nil {
		return nil
	}

	// While the builds pane is filtering, hand every key to its input
	// (typing the query, enter to apply, esc to cancel) instead of matching
	// page letter shortcuts.
	if m.activeView == JobListView && m.buildsPane != nil && m.buildsPane.isFiltering() {
		cmd := m.buildsPane.updateFilterInput(msg)
		m.syncSelectedRun()
		m.sections.invalidateBuilds()
		m.sections.invalidateInsights()
		m.sections.invalidateStages()
		return tea.Batch(cmd, m.ensureRunParamsCmd())
	}

	switch {
	case key.Matches(msg, m.keyMap.FocusBuilds), key.Matches(msg, m.keyMap.BuildsView):
		m.focusPane(JobListView)
		return nil
	case key.Matches(msg, m.keyMap.FocusStages), key.Matches(msg, m.keyMap.StagesView):
		m.focusPane(StageView)
		return nil
	case key.Matches(msg, m.keyMap.NextPane), key.Matches(msg, m.keyMap.PrevPane):
		m.togglePane()
		return nil
	case key.Matches(msg, m.keyMap.BackPane):
		m.sections.invalidate()
		return m.handleBackPane()
	case key.Matches(msg, m.keyMap.Search):
		m.sections.invalidate()
		return m.startBuildsFilter()
	case key.Matches(msg, m.keyMap.Replay):
		m.sections.invalidate()
		return m.replay()
	case key.Matches(msg, m.keyMap.Logs):
		m.sections.invalidate()
		return m.openLogs()
	case key.Matches(msg, m.keyMap.CancelBuild):
		m.sections.invalidate()
		return m.handleCancelBuild()
	case key.Matches(msg, m.keyMap.TriggerBuild):
		m.sections.invalidate()
		return m.handleTriggerBuild()
	case key.Matches(msg, m.keyMap.Favorite):
		m.sections.invalidate()
		return m.toggleFavorite()
	case key.Matches(msg, m.keyMap.CopyNode):
		m.sections.invalidate()
		return m.CopyNode()
	case key.Matches(msg, m.keyMap.OpenJobBrowser):
		m.sections.invalidate()
		return m.openJobBrowser()
	case key.Matches(msg, m.keyMap.OpenBuildBrowser):
		m.sections.invalidate()
		return m.openBuildBrowser()
	case key.Matches(msg, m.keyMap.OpenBuildView):
		m.sections.invalidate()
		return m.openSelectedBuild()
	}

	return m.handlePaneNavigationKey(msg)
}

func (m *Model) focusPane(target ActiveView) {
	m.activeView = target
	m.syncPaneFocus()
	m.syncPaneSizes()
	m.sections.invalidate()
}

func (m *Model) togglePane() {
	if m.activeView == JobListView {
		m.focusPane(StageView)
		return
	}
	m.focusPane(JobListView)
}

func (m *Model) handleBackPane() tea.Cmd {
	if m.activeView == StageView {
		m.focusPane(JobListView)
		return nil
	}
	if m.buildsPane != nil && m.buildsPane.hasActiveFilter() {
		m.buildsPane.cancelFilter()
		m.syncSelectedRun()
		return m.ensureRunParamsCmd()
	}
	return nil
}

func (m *Model) startBuildsFilter() tea.Cmd {
	if m.buildsPane == nil {
		return nil
	}
	m.focusPane(JobListView)
	return m.buildsPane.startFilter()
}

func (m *Model) handlePaneNavigationKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.activeView == StageView {
		if m.stagesPane == nil {
			return nil
		}
		m.sections.invalidateStages()
		return m.stagesPane.handleKeyPress(msg)
	}
	if m.buildsPane != nil && m.buildsPane.handleKeyPress(msg) {
		m.syncSelectedRun()
		m.sections.invalidateBuilds()
		m.sections.invalidateInsights()
		m.sections.invalidateStages()
		// Explicit reselection allows immediate retry of any prior transient
		// parameter fetch failure for this build.
		if run, ok := m.buildsPane.selectedRun(); ok && run != nil {
			delete(m.runParamsRetryAfter, run.ID)
		}
		return m.ensureRunParamsCmd()
	}
	return nil
}

func (m *Model) syncPaneFocus() {
	if m.buildsPane != nil {
		m.buildsPane.isFocused = m.activeView == JobListView
	}
	if m.stagesPane != nil {
		m.stagesPane.isFocused = m.activeView == StageView
	}
}

func (m *Model) splitPaneWidths() (buildsW, stagesW int) {
	if m.wWidth < narrowSplitThreshold {
		if m.activeView == StageView {
			return 0, max(4, m.wWidth)
		}
		return max(4, m.wWidth), 0
	}
	if m.wWidth >= 80 {
		buildsW = clampInt(m.wWidth*36/100, 28, 50)
	} else {
		buildsW = 24
	}
	stagesW = max(20, m.wWidth-buildsW)
	buildsW = max(4, m.wWidth-stagesW)
	return buildsW, stagesW
}

func (m *Model) splitLeftHeights(buildsW, paneH int) (buildsH, insightsH int) {
	if buildsW < minInsightsPaneWidth || m.loading || m.buildsPane == nil || len(m.buildsPane.allRuns) == 0 {
		return paneH, 0
	}
	if paneH < minBuildsPaneHeight+minInsightsPaneHeight {
		return paneH, 0
	}
	naturalBuildsH := 2 + buildsHeaderLines + max(1, len(m.buildsPane.allRuns))
	maxBuildsH := max(minBuildsPaneHeight, min(paneH-minInsightsPaneHeight, paneH*60/100))
	buildsH = clampInt(naturalBuildsH, minBuildsPaneHeight, maxBuildsH)
	insightsH = paneH - buildsH
	return buildsH, insightsH
}

func (m *Model) syncPaneSizes() {
	paneH := max(4, m.wHeight-jobHeaderHeight)
	buildsW, stagesW := m.splitPaneWidths()
	buildsH, insightsH := m.splitLeftHeights(buildsW, paneH)
	if m.buildsPane != nil && buildsW > 0 {
		m.buildsPane.setSize(buildsW, buildsH)
	}
	if m.insightsPane != nil && buildsW > 0 {
		m.insightsPane.setSize(buildsW, insightsH)
	}
	if m.stagesPane != nil && stagesW > 0 {
		m.stagesPane.setSize(stagesW, paneH)
	}
}

func (m *Model) setRuns(runs []gojenkins.PipelineRun) {
	if m.buildsPane != nil {
		m.buildsPane.setRuns(runs)
	}
	m.runsRev++
	m.syncPaneSizes()
	m.syncSelectedRun()
}

func (m *Model) syncSelectedRun() {
	if m.stagesPane == nil {
		return
	}
	if m.buildsPane == nil {
		m.stagesPane.setRun(nil)
		return
	}
	run, ok := m.buildsPane.selectedRun()
	if !ok {
		m.stagesPane.setRun(nil)
		return
	}
	m.stagesPane.setRun(run)
}

func (m *Model) selectedRun() (gojenkins.PipelineRun, bool) {
	if m.buildsPane == nil {
		return gojenkins.PipelineRun{}, false
	}
	run, ok := m.buildsPane.selectedRun()
	if !ok || run == nil {
		return gojenkins.PipelineRun{}, false
	}
	out := *run
	if out.Job == nil && m.job != nil {
		out.Job = m.job
	}
	if out.Base == "" && out.Job != nil && out.Job.Base != "" && out.ID != "" && out.ID != queuedRunID {
		out.Base = strings.TrimRight(out.Job.Base, "/") + "/" + out.ID
	}
	return out, true
}

// CopyNode copies the focused stage's executor when [2] stages is active, or
// copies the selected build's executor / opens the node selector when [1]
// builds is active. Summary stages with omitted ExecNode values are resolved
// via Jenkins stage-detail requests first so agent names are not misreported as
// built-in.
func (m *Model) CopyNode() tea.Cmd {
	if m.loading {
		return build.CopyRunNodesCmd(m.ctx, nil, m.wWidth, m.wHeight)
	}
	run, ok := m.selectedRun()
	if !ok {
		return build.CopyRunNodesCmd(m.ctx, nil, m.wWidth, m.wHeight)
	}
	var targetStages []gojenkins.PipelineNode
	if m.activeView == StageView && m.stagesPane != nil {
		if st, ok := m.stagesPane.focusedStage(); ok {
			targetStages = []gojenkins.PipelineNode{{
				ID:       st.ID,
				Name:     st.Name,
				Status:   string(st.Status),
				ExecNode: st.ExecNode,
			}}
		}
	}
	if len(targetStages) == 0 {
		targetStages = slices.Clone(run.Stages)
	}

	// Apply any previously resolved executor names for this run and collect
	// executed stages whose summary still omits ExecNode.
	cached := m.resolvedStageNodes[run.ID]
	var unresolvedIdx []int
	for i := range targetStages {
		if targetStages[i].ExecNode != "" || !build.StageHasKnownExecutor(targetStages[i].Status) {
			continue
		}
		if resolved, ok := cached[targetStages[i].ID]; ok {
			targetStages[i].ExecNode = resolved
			continue
		}
		if targetStages[i].ID != "" {
			unresolvedIdx = append(unresolvedIdx, i)
		}
	}

	canFetch := len(unresolvedIdx) > 0 &&
		run.ID != "" && run.ID != queuedRunID && run.Base != "" &&
		run.Job != nil && run.Job.Jenkins != nil && run.Job.Jenkins.Requester != nil &&
		m.ctx != nil
	if !canFetch {
		return build.CopyRunNodesCmd(m.ctx, targetStages, m.wWidth, m.wHeight)
	}

	m.cancelInFlightCopyNode()
	reqCtx, cancel := m.ctx.RequestContext()
	m.cancelCopyNode = cancel
	reqID := copyNodeRequestSeq.Add(1)
	m.copyNodeRequestID = reqID
	runCopy := run
	stagesCopy := targetStages
	indicesCopy := unresolvedIdx

	return func() tea.Msg {
		defer cancel()
		resolved := make(map[string]string, len(indicesCopy))
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for _, idx := range indicesCopy {
			stageID := stagesCopy[idx].ID
			wg.Add(1)
			go func(stageIdx int, id string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-reqCtx.Done():
					return
				}
				defer func() { <-sem }()

				node, err := runCopy.GetNode(reqCtx, id)
				if err != nil || node == nil {
					return
				}
				mu.Lock()
				stagesCopy[stageIdx].ExecNode = node.ExecNode
				resolved[id] = node.ExecNode
				mu.Unlock()
			}(idx, stageID)
		}
		wg.Wait()
		if err := reqCtx.Err(); err != nil {
			return CopyNodesResolvedMsg{RequestID: reqID, RunID: runCopy.ID, Err: err}
		}
		return CopyNodesResolvedMsg{
			RequestID:     reqID,
			RunID:         runCopy.ID,
			Stages:        stagesCopy,
			ResolvedNodes: resolved,
		}
	}
}

func (m *Model) cancelInFlightCopyNode() {
	if m.cancelCopyNode != nil {
		m.cancelCopyNode()
		m.cancelCopyNode = nil
	}
}

func (m *Model) handleCopyNodesResolved(msg CopyNodesResolvedMsg) tea.Cmd {
	if msg.RequestID == 0 || msg.RequestID != m.copyNodeRequestID {
		return nil
	}
	m.cancelInFlightCopyNode()
	if msg.Err != nil {
		if !errors.Is(msg.Err, cc.Canceled) {
			log.Debug("job: failed to resolve stage nodes", "runID", msg.RunID, "err", msg.Err)
		}
		return nil
	}
	if len(msg.ResolvedNodes) > 0 && msg.RunID != "" {
		if m.resolvedStageNodes == nil {
			m.resolvedStageNodes = make(map[string]map[string]string)
		}
		runCache := m.resolvedStageNodes[msg.RunID]
		if runCache == nil {
			runCache = make(map[string]string, len(msg.ResolvedNodes))
			m.resolvedStageNodes[msg.RunID] = runCache
		}
		maps.Copy(runCache, msg.ResolvedNodes)
	}
	return build.CopyRunNodesCmd(m.ctx, msg.Stages, m.wWidth, m.wHeight)
}

// CopyNodeShortcut returns the user's configured shortcut label for Copy Node.
func (m *Model) CopyNodeShortcut() string {
	if m.keyMap == nil {
		return ""
	}
	return m.keyMap.CopyNode.Help().Key
}

// jobDetailsTree projects only the job fields needed for header rendering,
// container/unsupported classification, and instant trigger dialogs. Omitting
// builds, actions, and extra build refs keeps startup fast; the builds pane is
// populated from the classic 10-run stage view instead.
const jobDetailsTree = "_class,name,url,color," +
	"healthReport[description,score]," +
	"lastBuild[number]," +
	"nextBuildNumber," +
	"property[parameterDefinitions[name,type,description,choices,defaultParameterValue[name,value]]]"

func fetchJobDetails(ctx cc.Context, jenkins *gojenkins.Jenkins, id string, parentIDs ...string) (*gojenkins.Job, error) {
	j := jenkins.JobRef(id, parentIDs...)
	resp, err := jenkins.Requester.GetJSON(ctx, j.Base, j.Raw, map[string]string{"tree": jobDetailsTree})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty response from Jenkins")
	}
	// The requester has already drained and closed the body.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		return j, nil
	}
	return nil, errors.New(strconv.Itoa(resp.StatusCode))
}

func (m *Model) fetchJob() tea.Cmd {
	m.cancelInFlightRequest()
	requestCtx, cancel := m.ctx.RequestContext()
	m.cancelRequest = cancel
	m.requestGeneration++
	generation := m.requestGeneration
	jobURL := m.jobUrl
	navigationName := m.navigationName
	jenkins := m.ctx.Jenkins
	runStore := m.ctx.RunStore
	fetchRuns := m.pollWatch == nil

	return func() tea.Msg {
		id, parentIds := jobref.ToIDAndParents(jobURL)
		j, err := fetchJobDetails(requestCtx, jenkins, id, parentIds...)
		if err != nil {
			return JobLoadedMsg{Generation: generation, Error: err, ErrorTitle: "Could not open job — it may have been deleted"}
		}
		target := util.TargetFromJob(jenkins, j)
		if target.Kind.IsContainer() {
			return JobLoadedMsg{Generation: generation, Job: j, RedirectTarget: &target}
		}
		if target.Kind != jobref.KindPipeline {
			// Keep the caller's name when available; otherwise retain the
			// resolved name/URL fallback used by navigation before first paint.
			if strings.TrimSpace(navigationName) != "" {
				target = jobref.Target{URL: jobURL, Name: navigationName}
			}
			return JobLoadedMsg{Generation: generation, UnsupportedMessage: util.UnsupportedNavigationMessage(target)}
		}
		var runs []gojenkins.PipelineRun
		if fetchRuns {
			runs, err = j.GetPipelineRuns(requestCtx)
			if err != nil {
				return JobLoadedMsg{Generation: generation, Error: err, ErrorTitle: fmt.Sprintf("Could not load pipeline runs: %s", id)}
			}
		}
		isFavorite := false
		var agentRunIDs map[string]struct{}
		if runStore != nil {
			isFavorite, err = runStore.IsFavorite(j.GetDetails().URL)
			if err != nil {
				log.Warn("Failed to check favorite status", "url", j.GetDetails().URL, "error", err)
			}
			agentRunIDs, err = runStore.AgentBuildIDsForJob(j.GetDetails().URL)
			if err != nil {
				log.Warn("Failed to load agent build IDs", "url", j.GetDetails().URL, "error", err)
			}
		}
		return JobLoadedMsg{
			Generation:         generation,
			Job:                j,
			PipelineRuns:       runs,
			HasInProgressBuild: m.hasInProgressRun(runs),
			IsFavorite:         isFavorite,
			AgentRunIDs:        agentRunIDs,
		}
	}
}

func (m *Model) cancelInFlightRequest() {
	if m.cancelRequest != nil {
		m.cancelRequest()
		m.cancelRequest = nil
	}
}

func (m *Model) cancelInFlightRunParams() {
	if m.cancelRunParams != nil {
		m.cancelRunParams()
		m.cancelRunParams = nil
	}
}

func (m *Model) resetRunParams() {
	m.cancelInFlightRunParams()
	m.runParamsRequestID = runParamsRequestSeq.Add(1)
	m.runParams = nil
	m.runParamsPermanentFailed = nil
	m.runParamsRetryAfter = nil
	m.runParamsLoaded = false
	m.runParamsLoading = false
	m.runParamsLoadingID = ""
}

func (m *Model) insightsRunParamsState() runParamsState {
	return runParamsState{
		byRun:        m.runParams,
		loadingBatch: m.runParamsLoading,
		loadingRunID: m.runParamsLoadingID,
	}
}

func (m *Model) ensureRunParamsCmd() tea.Cmd {
	if m.loading || !m.entered || m.job == nil || m.job.Base == "" || !hasJobParams(m.job) {
		return nil
	}
	if m.ctx == nil || m.ctx.Jenkins == nil || m.ctx.Jenkins.Requester == nil {
		return nil
	}
	if !m.runParamsLoaded {
		if m.runParamsLoading {
			return nil
		}
		m.cancelInFlightRunParams()
		requestCtx, cancel := m.ctx.RequestContext()
		m.cancelRunParams = cancel
		reqID := runParamsRequestSeq.Add(1)
		m.runParamsRequestID = reqID
		m.runParamsLoading = true
		m.runParamsLoadingID = ""
		jenkins := m.ctx.Jenkins
		jobBase := m.job.Base
		return func() tea.Msg {
			params, err := fetchRecentRunParams(requestCtx, jenkins, jobBase)
			return RunParamsLoadedMsg{
				RequestID: reqID,
				Params:    params,
				Err:       err,
			}
		}
	}

	if m.buildsPane == nil {
		return nil
	}
	run, ok := m.buildsPane.selectedRun()
	if !ok || run == nil || run.ID == "" || run.ID == queuedRunID {
		return nil
	}
	if _, cached := m.runParams[run.ID]; cached {
		return nil
	}
	if m.runParamsPermanentFailed[run.ID] || m.runParamsLoadingID == run.ID {
		return nil
	}
	if retryAt, ok := m.runParamsRetryAfter[run.ID]; ok && time.Now().Before(retryAt) {
		return nil
	}

	m.cancelInFlightRunParams()
	requestCtx, cancel := m.ctx.RequestContext()
	m.cancelRunParams = cancel
	reqID := runParamsRequestSeq.Add(1)
	m.runParamsRequestID = reqID
	m.runParamsLoadingID = run.ID
	jenkins := m.ctx.Jenkins
	jobBase := m.job.Base
	runID := run.ID
	return func() tea.Msg {
		params, err := fetchSingleRunParams(requestCtx, jenkins, jobBase, runID)
		var mapped map[string][]jobParamInsight
		if err == nil {
			mapped = map[string][]jobParamInsight{runID: params}
		}
		return RunParamsLoadedMsg{
			RequestID: reqID,
			Params:    mapped,
			RunID:     runID,
			Err:       err,
		}
	}
}

func (m *Model) handleRunParamsLoaded(msg RunParamsLoadedMsg) tea.Cmd {
	if msg.RequestID == 0 || msg.RequestID != m.runParamsRequestID {
		return nil
	}
	m.cancelInFlightRunParams()
	m.sections.invalidateInsights()

	if msg.RunID == "" {
		m.runParamsLoading = false
		m.runParamsLoaded = true
	} else if m.runParamsLoadingID == msg.RunID {
		m.runParamsLoadingID = ""
	}

	if msg.Err != nil {
		if !errors.Is(msg.Err, cc.Canceled) {
			log.Debug("job: failed to load build parameters", "runID", msg.RunID, "err", msg.Err)
			if msg.RunID != "" {
				if isPermanentParamFetchErr(msg.Err) {
					if m.runParamsPermanentFailed == nil {
						m.runParamsPermanentFailed = make(map[string]bool)
					}
					m.runParamsPermanentFailed[msg.RunID] = true
				} else {
					if m.runParamsRetryAfter == nil {
						m.runParamsRetryAfter = make(map[string]time.Time)
					}
					m.runParamsRetryAfter[msg.RunID] = time.Now().Add(transientRunParamsRetryDelay)
				}
			} else {
				// Bulk lookup failed: immediately fall back to fetching the
				// currently selected build's parameters individually.
				return m.ensureRunParamsCmd()
			}
		}
		return nil
	}

	if m.runParams == nil {
		m.runParams = make(map[string][]jobParamInsight, len(msg.Params))
	}
	for id, params := range msg.Params {
		m.runParams[id] = params
		delete(m.runParamsRetryAfter, id)
	}
	if msg.RunID == "" {
		// If the user already selected a run outside the initial 10-build batch,
		// fetch that single run's parameters now.
		return m.ensureRunParamsCmd()
	}
	return nil
}

// renderJobHeader draws the compact Omaci-inspired framed job summary bar
// (4 lines tall including borders), matching the Build page's compact build bar.
func (m *Model) renderJobHeader(spinnerView string) string {
	t := styles.GetTheme()
	width := m.wWidth
	if width <= 0 {
		width = 100
	}
	width = max(20, width)
	innerW := width - 2

	sep := t.S().Base.Foreground(t.SecondaryBorder).Render("  ·  ")
	keyStyle := t.S().Base.Foreground(t.SubtleText)

	var jobName, jobColor string
	var hasHealth bool
	var score int64
	var description string
	if m.job != nil {
		jobName = m.job.GetName()
		if details := m.job.GetDetails(); details != nil {
			jobColor = details.Color
			if len(details.HealthReport) > 0 {
				hasHealth = true
				score = details.HealthReport[0].Score
				description = details.HealthReport[0].Description
			}
		}
	}
	if jobName == "" {
		jobName = jobref.ToDisplayName(m.jobURL())
	}

	var jobIcon string
	switch buildstatus.JobColor(jobColor).Outcome() {
	case buildstatus.OutcomeSuccess:
		jobIcon = t.S().StyledIcons.Success
	case buildstatus.OutcomeFailure:
		jobIcon = t.S().StyledIcons.Failure
	case buildstatus.OutcomeUnstable:
		jobIcon = t.S().StyledIcons.Pending
	}

	var spinnerStr string
	if m.animating {
		spinnerStr = spinnerView
		if !strings.HasSuffix(ansi.Strip(spinnerView), " ") {
			spinnerStr += " "
		}
	}

	title := t.S().Title.Render(jobName)
	if m.isFavorite {
		title = t.S().StyledIcons.BookMark + title
	}
	iconPrefix := ""
	if jobIcon != "" {
		iconPrefix = jobIcon + " "
	}

	var healthPart string
	if hasHealth {
		healthIcon := healthScoreIcon(score, t)
		scoreStyle := t.S().Base.Foreground(healthScoreColor(score, t))
		healthPart = keyStyle.Render("Health Score:") + " " + scoreStyle.Render(fmt.Sprintf("%d%%", score)) + " " + healthIcon
	} else {
		healthPart = keyStyle.Italic(true).Render("No health report available")
	}

	row1 := " " + spinnerStr + iconPrefix + title + sep + healthPart
	if m.buildsPane != nil && len(m.buildsPane.allRuns) > 0 {
		runCount := len(m.buildsPane.allRuns)
		runsText := fmt.Sprintf("%d runs", runCount)
		if runCount == 1 {
			runsText = "1 run"
		}
		row1 += sep + t.S().Base.Foreground(t.SubtleText).Render(runsText)
	}

	row2Text := description
	if row2Text == "" {
		row2Text = "No build stability report"
	}
	row2 := " " + t.S().Base.Foreground(t.SubtleText).Render(row2Text)

	body := strings.Join([]string{
		ansi.Truncate(row1, innerW, "…"),
		ansi.Truncate(row2, innerW, "…"),
	}, "\n")

	note := ""
	if display := jobref.ToDisplayName(m.jobURL()); display != "" && display != jobName {
		note = display
	}
	return block.RenderFrame(block.FrameOpts{
		Title:  "job",
		Note:   note,
		Width:  width,
		Height: jobHeaderHeight,
		Active: false,
	}, body)
}

func healthScoreColor(score int64, t *styles.Theme) color.Color {
	switch {
	case score >= 80:
		return t.Success
	case score >= 40:
		return t.Warning
	default:
		return t.Error
	}
}

func healthScoreIcon(score int64, t *styles.Theme) string {
	switch score {
	case 100:
		return t.S().StyledIcons.Sunny
	case 80:
		return t.S().StyledIcons.OneCloud
	case 60:
		return t.S().StyledIcons.Cloudy
	case 40:
		return t.S().StyledIcons.ThunderStorm
	default:
		return t.S().StyledIcons.Thunder
	}
}

func (m *Model) renderLoading() string {
	base := styles.GetTheme().S().Base
	content := base.Render(fmt.Sprintf("%s Loading job...", m.loadingSpinner.View()))
	return lipgloss.Place(m.wWidth, m.wHeight, lipgloss.Center, lipgloss.Center, content, lipgloss.WithWhitespaceStyle(base))
}

func (m *Model) renderNotice(message string) string {
	base := styles.GetTheme().S().Base
	back := m.ctx.Config.KeyMapConfig.Global.Back.HelpText()
	content := base.Render(message + "\n\n" + back + ": Back returns to the previous page")
	return lipgloss.Place(m.wWidth, m.wHeight, lipgloss.Center, lipgloss.Center, content, lipgloss.WithWhitespaceStyle(base))
}

// watchJobWindow acquires this view's polling demand and applies cached state.
func (m *Model) watchJobWindow() tea.Cmd {
	if m.pollWatch != nil || m.ctx == nil || m.ctx.PollManager == nil {
		return nil
	}
	target := poll.Target{Kind: poll.TargetJobWindow, JobURL: m.jobURL()}
	watch, replay, err := m.ctx.PollManager.Watch(poll.WatchSpec{Target: target})
	if err != nil {
		log.Error("job: failed to watch poll target", "err", err, "jobURL", m.jobURL())
		return nil
	}
	m.pollWatch = watch
	if replay.OK {
		return m.ApplyPollSnapshot(replay.Snapshot)
	}
	return nil
}

// ApplyPollSnapshot applies typed state routed by the app shell.
func (m *Model) ApplyPollSnapshot(snapshot poll.Snapshot) tea.Cmd {
	if m.pollWatch == nil || !m.pollWatch.Matches(snapshot) || m.observedBefore(snapshot.ObservedAt) {
		return nil
	}
	m.sections.invalidate()
	m.lastSnapshotAt = snapshot.ObservedAt
	// Runs — even an empty set — are only one of the two loading prerequisites,
	// and a success clears startup failure feedback so a retry can recover.
	m.runsLoaded = true
	m.runsError = ""
	m.loading = !m.jobLoaded
	return m.applySnapshotData(
		m.pipelineRunsFromSnapshots(snapshot.Runs),
		hasActiveRun(snapshot.Runs),
	)
}

// ApplyPollFailure receives typed failures from the shell's single delivery
// consumer. Only startup needs an error page; background refresh failures keep
// already usable runs on screen. Retain the watch so retries can recover.
func (m *Model) ApplyPollFailure(failure poll.PollFailure) tea.Cmd {
	identity := poll.Snapshot{Target: failure.Target, Generation: failure.Generation}
	if m.pollWatch == nil || !m.pollWatch.Matches(identity) || m.runsLoaded || failure.Err == nil ||
		m.observedBefore(failure.At) {
		return nil
	}
	m.sections.invalidate()
	m.lastFailureAt = failure.At
	id, _ := jobref.ToIDAndParents(m.jobUrl)
	m.runsError = fmt.Sprintf("Could not load pipeline runs: %s\n\n%s", id, failure.Err)
	m.loading = false
	return m.ensureAnimation()
}

// observedBefore reports whether an observation predates the newest poll state
// this page has already applied.
func (m *Model) observedBefore(at time.Time) bool {
	return at.Before(m.lastSnapshotAt) || at.Before(m.lastFailureAt)
}

func hasActiveRun(runs []poll.RunSnapshot) bool {
	for _, run := range runs {
		if run.Activity.IsActive() {
			return true
		}
	}
	return false
}

func (m *Model) pipelineRunsFromSnapshots(snapshots []poll.RunSnapshot) []gojenkins.PipelineRun {
	runs := make([]gojenkins.PipelineRun, len(snapshots))
	for i := range snapshots {
		snapshot := &snapshots[i]
		buildID := snapshot.BuildNumber.BuildID()
		run := gojenkins.PipelineRun{
			ID:        buildID,
			Name:      snapshot.Name,
			Status:    string(snapshot.Status),
			StartTime: snapshot.StartTimeMillis,
			EndTime:   snapshot.EndTimeMillis,
			Duration:  snapshot.DurationMillis,
		}
		if m.job != nil {
			run.Job = m.job
			run.Base = m.job.Base + "/" + buildID
		}

		run.Stages = make([]gojenkins.PipelineNode, len(snapshot.Stages))
		for j := range snapshot.Stages {
			stageSnapshot := &snapshot.Stages[j]
			run.Stages[j] = gojenkins.PipelineNode{
				ID:        stageSnapshot.ID,
				Name:      stageSnapshot.Name,
				Status:    string(stageSnapshot.Status),
				ExecNode:  stageSnapshot.ExecNode,
				StartTime: stageSnapshot.StartTimeMillis,
				Duration:  stageSnapshot.DurationMillis,
			}
		}
		runs[i] = run
	}
	return runs
}

func (m *Model) applySnapshotData(runs []gojenkins.PipelineRun, hasInProgress bool) tea.Cmd {
	m.sections.invalidate()
	m.pipelineRuns = runs
	m.setRuns(runs)
	m.isBuildInProgress = hasInProgress
	return tea.Batch(m.ensureAnimation(), m.ensureRunParamsCmd())
}

// hasResolvedPipelineJob reports whether m.job already holds a classified
// pipeline record with a Jenkins base path (e.g. router Back/Forward or
// returning from a build page). Combined with a poll replay snapshot, Init can
// render immediately while fetchJob refreshes metadata in the background.
func (m *Model) hasResolvedPipelineJob() bool {
	if m.job == nil || m.job.Base == "" || m.job.GetDetails() == nil {
		return false
	}
	return jobref.KindFromClass(m.job.GetDetails().Class) == jobref.KindPipeline
}

// jobURL returns the canonical URL for this job, regardless of how the model
// was constructed (NewModel with *Job or NewModelFromUrl with raw URL string).
func (m *Model) jobURL() string {
	if m.job != nil && m.job.GetDetails() != nil && m.job.GetDetails().URL != "" {
		return m.job.GetDetails().URL
	}
	return m.jobUrl
}

func (m *Model) hasInProgressRun(runs []gojenkins.PipelineRun) bool {
	for _, run := range runs {
		// A queued build reports run-level IN_PROGRESS with no stage graph
		// yet, so the run status itself must count, not just stage statuses.
		runStatus := buildstatus.PipelineStatus(run.Status).
			NormalizeQueueState(len(run.Stages), run.EndTime)
		if runStatus.IsActive(run.EndTime) {
			return true
		}
		for _, stage := range run.Stages {
			if buildstatus.PipelineStatus(stage.Status).IsActive(0) {
				return true
			}
		}
	}
	return false
}

func (m *Model) openLogs() tea.Cmd {
	run, ok := m.selectedRun()
	if !ok {
		return nil
	}
	return buildaction.OpenLog(run)
}

func (m *Model) replay() tea.Cmd {
	run, ok := m.selectedRun()
	if !ok {
		return nil
	}
	return util.CmdHandler(OpenScriptViewMsg{
		Job:         m.job,
		PipelineRun: run,
	})
}

func (m *Model) openJobBrowser() tea.Cmd {
	if m.job == nil || m.job.Raw == nil {
		return nil
	}
	return buildaction.OpenJobInBrowser(m.job.Raw.URL)
}

func (m *Model) openBuildBrowser() tea.Cmd {
	if m.job == nil || m.job.Raw == nil {
		return nil
	}
	run, ok := m.selectedRun()
	if !ok {
		return nil
	}
	return buildaction.OpenBuildInBrowser(m.job.Raw.URL, run.ID)
}

func (m *Model) handleCancelBuild() tea.Cmd {
	run, ok := m.selectedRun()
	if !ok {
		return util.CmdHandler(util.FooterNotiMsg{
			Message: "No build available to cancel",
			Type:    util.NotiWarning,
		})
	}
	finished := buildstatus.PipelineStatus(run.Status).IsTerminal(run.EndTime)
	return buildaction.ConfirmAbort(m.ctx, run.Job, run.ID, finished)
}

func (m *Model) handleTriggerBuild() tea.Cmd {
	return m.paramsRequest.Fetch(m.job)
}

func (m *Model) toggleFavorite() tea.Cmd {
	url := m.jobURL()
	name := jobref.ToDisplayName(url)
	wasFavorite := m.isFavorite
	return func() tea.Msg {
		var err error
		if wasFavorite {
			err = m.ctx.RunStore.RemoveFavorite(url)
		} else {
			err = m.ctx.RunStore.AddFavorite(store.FavoriteRecord{
				URL:       url,
				Name:      name,
				Kind:      "job",
				CreatedAt: time.Now().UnixMilli(),
			})
		}
		if err != nil {
			return util.FooterNotiMsg{
				Message: fmt.Sprintf("Failed to update favorite: %s", err),
				Type:    util.NotiError,
			}
		}
		return FavoriteToggledMsg{Favorited: !wasFavorite}
	}
}

func (m *Model) handleFavoriteToggled(msg FavoriteToggledMsg) tea.Cmd {
	m.sections.invalidate()
	m.isFavorite = msg.Favorited
	message := "Removed from favorites"
	if msg.Favorited {
		message = "Added to favorites"
	}
	return util.CmdHandler(util.FooterNotiMsg{Message: message})
}

func (m *Model) openSelectedBuild() tea.Cmd {
	run, ok := m.selectedRun()
	if !ok {
		return nil
	}
	msg := build.OpenBuildMsg{PipelineRun: run}
	if m.activeView == StageView && m.stagesPane != nil {
		if stage, ok := m.stagesPane.focusedStage(); ok && stage.ID != "" {
			msg.InitialStageID = stage.ID
		}
	}
	return util.CmdHandler(msg)
}

func (m *Model) onWindowSizeChanged(msg tea.WindowSizeMsg) tea.Cmd {
	m.sections.invalidate()
	m.wWidth = msg.Width
	m.wHeight = msg.Height
	m.syncPaneSizes()
	return nil
}
