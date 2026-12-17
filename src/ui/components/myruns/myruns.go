package myruns

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/table"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/log/v2"
	"github.com/charmbracelet/x/ansi"
)

// Layout heights for the stacked My Runs frames.
const (
	summaryHeight   = 3
	minFilterHeight = 3
	minTableHeight  = 4
	minFrameWidth   = 4
)

// filterDebounceDelay bounds how often the inline name/build editor re-runs
// QueryRuns while the user is typing: each keystroke reschedules the tick,
// so only the last keystroke within this window actually queries SQLite.
const filterDebounceDelay = 200 * time.Millisecond

// Fields of the inline filter editor.
const (
	filterFieldName = iota
	filterFieldBuild
	filterFieldStatus
)

type Model struct {
	ctx           *context.ProgramContext
	wWidth        int
	wHeight       int
	keyMap        KeyMap
	runs          []store.RunRecord
	table         *table.Model[store.RunRecord]
	loaded        bool
	spinnerModel  spinner.Model
	hasInProgress bool
	// triggeringID is the row whose job is being resolved for a trigger. Its
	// status cell animates until the parameters arrive and the dialog opens.
	triggeringID  string
	query         store.RunQuery
	loadReqID     int64
	paramsRequest buildaction.ParamsRequest

	// Inline name/build/status filter editor (opened by Filter, "/"). Sort
	// and direction act immediately; status uses a dropdown in this editor.
	filtering      bool
	nameInput      textinput.Model
	buildInput     textinput.Model
	filterFocus    int
	preFilterQuery store.RunQuery
	filterGen      int64

	// Status options are the fixed set of known Jenkins statuses (plus an
	// "All" entry); they don't depend on what's currently in the store.
	statusOptions []buildstatus.PipelineStatus // empty string is the "All" option
	statusCursor  int
}

func NewModel(ctx *context.ProgramContext, width, height int) *Model {
	keyMap := UserKeyMap(ctx.Config.KeyMapConfig.MyRuns)
	m := &Model{
		ctx:          ctx,
		keyMap:       keyMap,
		query:        defaultRunQuery(),
		spinnerModel: newSpinner(),
	}
	m.table = table.New(m.runSpec(), table.KeyMap{Up: keyMap.Up, Down: keyMap.Down})
	m.setSize(width, height)
	return m
}

// NewModelWithQuery starts My Runs pre-filtered to query instead of the
// default unfiltered, date-descending view. Used by the job page's run
// history action and the favorites dialog's "open runs" action.
func NewModelWithQuery(ctx *context.ProgramContext, width, height int, query store.RunQuery) *Model {
	m := NewModel(ctx, width, height)
	m.query = query
	return m
}

func newSpinner() spinner.Model {
	t := styles.GetTheme()
	return spinner.New(
		spinner.WithSpinner(spinner.Spinner{Frames: spinner.Dot.Frames, FPS: animation.FrameInterval}),
		spinner.WithStyle(t.S().Spinner),
	)
}

// defaultRunQuery is the no-filter, newest-first view My Runs opens with.
func defaultRunQuery() store.RunQuery {
	return store.RunQuery{
		SortBy:    store.RunSortDate,
		Direction: store.SortDescending,
	}
}

func (m *Model) runSpec() table.Spec[store.RunRecord] {
	return table.Spec[store.RunRecord]{
		ID: func(r store.RunRecord) string { return r.ID },
		// Filtering is SQLite-backed through the inline Name/Build/Status
		// editor, so the table's own in-memory "/" filter stays disabled.
		Match:  nil,
		Header: func(innerW int) string { return layoutColumns(innerW).header() },
		Row: func(rec store.RunRecord, r table.Row) string {
			frame := ""
			if m.shouldAnimate() {
				frame = m.spinnerModel.View()
			}
			return renderRunRow(rec, r, layoutColumns(r.Width), frame, m.triggeringID)
		},
		RowSeparator: true,
		EmptyText:    "No runs yet",
	}
}

func (m *Model) ensureTable() {
	if m.table != nil {
		return
	}
	m.table = table.New(m.runSpec(), table.KeyMap{Up: m.keyMap.Up, Down: m.keyMap.Down})
	m.syncTableSize()
}

func (m *Model) Init() tea.Cmd {
	return m.loadRuns()
}

func (m *Model) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m, m.handleWindowSizeMsg(msg)
	case RunsLoadedMsg:
		return m, m.handleRunsLoaded(msg)
	case RunsQueriedMsg:
		return m, m.handleRunsQueried(msg)
	case FilterDebounceMsg:
		return m, m.handleFilterDebounce(msg)
	case buildaction.ParamsFetchedMsg:
		m.finishTriggerWait()
		return m, m.paramsRequest.Handle(m.ctx, m.wWidth, msg)
	case RunDeletedMsg:
		return m, m.loadRuns()
	case spinner.TickMsg:
		return m, m.handleSpinnerTick(msg)
	case tea.KeyPressMsg:
		return m, m.handleKeyPress(msg)
	default:
		return m, m.handleNonKeyMsg(msg)
	}
}

// View draws the framed My Runs summary above the framed runs table (with the
// framed inline filter editor between them while filtering). On short panes,
// secondary frames yield space so the view stays within the pane bounds.
func (m *Model) View() string {
	m.ensureTable()
	summaryH, filterH, tableH := m.paneHeights()

	parts := make([]string, 0, 3)
	if summaryH > 0 {
		parts = append(parts, m.renderSummary())
	}
	if filterH > 0 {
		parts = append(parts, m.renderFilterFrame(filterH))
	}
	if tableH > 0 {
		parts = append(parts, m.renderListing())
	}
	return m.clipToViewport(strings.Join(parts, "\n"))
}

func (m *Model) ID() string {
	return "myruns"
}

func (m *Model) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("My Runs")
}

func (m *Model) CleanUp() tea.Cmd {
	m.paramsRequest.Invalidate()
	m.hasInProgress = false
	m.triggeringID = ""
	m.filtering = false
	m.nameInput.Blur()
	m.buildInput.Blur()
	m.spinnerModel = newSpinner()
	m.syncTableSize()
	return nil
}

func (m *Model) KeyMap() help.KeyMap {
	return m.keyMap
}

// IsCapturingInput reports whether the inline filter editor is open and
// receiving text, so the app shell withholds its global letter shortcuts
// (Back "b", Forward "f", MyRuns "m", Help "?") rather than firing them into
// the field.
func (m *Model) IsCapturingInput() bool {
	return m.filtering
}

// PollRunsChanged reloads the active query after the poller commits observation changes.
func (m *Model) PollRunsChanged() tea.Cmd {
	return m.reloadQueryPreservingSelection()
}

func (m *Model) renderListing() string {
	t := styles.GetTheme()
	opts := block.FrameOpts{
		Title:  "runs",
		Right:  m.countText(),
		Active: !m.filtering,
	}
	switch {
	case !m.loaded:
		return m.table.Message(opts, t.S().Base.Render("Loading runs..."))
	case len(m.runs) == 0 && m.hasActiveFilter():
		return m.table.Message(opts, table.Muted("No runs match the current filter"))
	default:
		return m.table.View(opts)
	}
}

func (m *Model) renderSummary() string {
	t := styles.GetTheme()
	width := max(minFrameWidth, m.wWidth)

	titleIcon := t.S().Base.Foreground(t.Success).Render(strings.TrimSpace(styles.SuccessIcon))
	if m.hasInProgress {
		titleIcon = strings.TrimSpace(m.spinnerModel.View())
	}
	line := " " + titleIcon + " " + t.S().Title.Render("My Runs")

	note := ""
	if m.hasActiveFilter() {
		note = "filtered  (R resets)"
	}

	if m.loaded {
		sep := t.S().Base.Foreground(t.SecondaryBorder).Render("  ·  ")
		if rem := width - 2 - ansi.StringWidth(line) - ansi.StringWidth(sep); rem > 0 {
			if m.hasActiveFilter() && !m.filtering {
				if summary := m.renderFilterSummary(t, rem); summary != "" {
					line += sep + summary
				}
			} else if breakdown := m.breakdown(); breakdown != "" {
				line += sep + t.S().Base.Foreground(t.SubtleText).Render(breakdown)
			}
		}
	}

	return block.RenderFrame(block.FrameOpts{
		Title:  "my runs",
		Note:   note,
		Width:  width,
		Height: summaryHeight,
	}, ansi.Truncate(line, width-2, "…"))
}

// breakdown summarizes the visible runs by status bucket ("1 in progress · 4 passed · 1 failed").
func (m *Model) breakdown() string {
	if len(m.runs) == 0 {
		return ""
	}
	var inProgress, passed, failed, aborted, other int
	for _, r := range m.runs {
		if !r.IsTerminal() {
			inProgress++
			continue
		}
		switch r.Status.Outcome() {
		case buildstatus.OutcomeSuccess:
			passed++
		case buildstatus.OutcomeFailure:
			failed++
		case buildstatus.OutcomeAborted:
			aborted++
		default:
			other++
		}
	}
	var parts []string
	if inProgress > 0 {
		parts = append(parts, fmt.Sprintf("%d in progress", inProgress))
	}
	if passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", passed))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if aborted > 0 {
		parts = append(parts, fmt.Sprintf("%d aborted", aborted))
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d other", other))
	}
	return strings.Join(parts, "  ·  ")
}

func (m *Model) countText() string {
	if !m.loaded {
		return ""
	}
	if len(m.runs) == 1 {
		return "1 run"
	}
	return fmt.Sprintf("%d runs", len(m.runs))
}

// paneHeights divides m.wHeight across the summary, optional filter editor,
// and runs table without overflowing short panes. When the pane is too short
// to show every frame at its minimum height, the summary drops first, and
// while filtering the active filter editor takes precedence over the table.
func (m *Model) paneHeights() (summaryH, filterH, tableH int) {
	h := m.wHeight
	if !m.filtering {
		if h >= summaryHeight+minTableHeight {
			return summaryHeight, 0, h - summaryHeight
		}
		return 0, 0, max(minTableHeight, h)
	}

	if h >= summaryHeight+minFilterHeight+minTableHeight {
		maxFilterH := h - summaryHeight - minTableHeight
		filterH = m.desiredFilterHeight(maxFilterH)
		return summaryHeight, filterH, h - summaryHeight - filterH
	}
	if h >= minFilterHeight+minTableHeight {
		maxFilterH := h - minTableHeight
		filterH = m.desiredFilterHeight(maxFilterH)
		return 0, filterH, h - filterH
	}
	return 0, max(minFilterHeight, h), 0
}

func (m *Model) desiredFilterHeight(maxH int) int {
	if !m.filtering {
		return 0
	}
	if m.filterFocus != filterFieldStatus {
		return minFilterHeight
	}
	// Top border + fields row + divider + status options + bottom border.
	// When maxH < 5 (innerH < 3), there is no room for the divider plus even
	// one status option, so keep the compact bar and give the row to the table.
	if maxH < minFilterHeight+2 {
		return minFilterHeight
	}
	desired := minFilterHeight + 1 + len(m.statusOptions)
	return min(desired, maxH)
}

func (m *Model) renderFilterFrame(height int) string {
	t := styles.GetTheme()
	width := max(minFrameWidth, m.wWidth)
	innerW := max(1, width-2)
	innerH := max(1, height-2)

	body := m.renderFilterEditor(t, innerW, innerH)
	return block.RenderFrame(block.FrameOpts{
		Title:  "filter",
		Note:   "tab next · enter apply · esc cancel",
		Width:  width,
		Height: height,
		Active: true,
	}, body)
}

// clipToViewport enforces m.wWidth × m.wHeight when the pane is smaller than
// a single frame's minimum dimensions (width < 4, or height < 4 / < 3 while
// filtering). For all larger panes paneHeights already fits exact bounds.
func (m *Model) clipToViewport(view string) string {
	needW := m.wWidth > 0 && m.wWidth < minFrameWidth
	minH := minTableHeight
	if m.filtering {
		minH = minFilterHeight
	}
	needH := m.wHeight > 0 && m.wHeight < minH
	if !needW && !needH {
		return view
	}
	lines := strings.Split(view, "\n")
	if needH && len(lines) > m.wHeight {
		lines = lines[:m.wHeight]
	}
	if needW {
		for i, line := range lines {
			line = ansi.Truncate(line, m.wWidth, "")
			if pad := m.wWidth - ansi.StringWidth(line); pad > 0 {
				line += strings.Repeat(" ", pad)
			}
			lines[i] = line
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Model) setSize(width, height int) {
	m.wWidth = width
	m.wHeight = height
	m.syncTableSize()
}

func (m *Model) syncTableSize() {
	if m.table == nil {
		return
	}
	_, _, tableH := m.paneHeights()
	if tableH > 0 {
		m.table.SetSize(max(minFrameWidth, m.wWidth), tableH)
	}
}

func (m *Model) handleNonKeyMsg(msg tea.Msg) tea.Cmd {
	if m.filtering {
		return m.updateFocusedFilterAnimation(msg)
	}
	return nil
}

// loadRuns issues the one-time initial query on Init.
func (m *Model) loadRuns() tea.Cmd {
	query := m.query
	return func() tea.Msg {
		runs, err := m.ctx.RunStore.QueryRuns(query)
		return RunsLoadedMsg{Runs: runs, Error: err}
	}
}

// beginLoad issues a new request ID for a query reload, invalidating any
// still-in-flight reload's result so overlapping filter/poll-driven reloads
// can't overwrite fresher rows with a stale response that resolves later.
func (m *Model) beginLoad() int64 {
	m.loadReqID++
	return m.loadReqID
}

func (m *Model) isStale(reqID int64) bool {
	return reqID != m.loadReqID
}

// reloadQuery re-runs the active query, used by filter apply and by
// poll-driven updates now that SQLite (not m.runs) is the source of truth
// for what's displayed. preserveSelection is forwarded to RunsQueriedMsg
// as-is; callers should go through reloadQueryPreservingSelection or
// reloadQueryKeepingCursorPosition below rather than passing a bare bool
// here, so the call site reads as a decision rather than a magic value.
func (m *Model) reloadQuery(preserveSelection bool) tea.Cmd {
	reqID := m.beginLoad()
	query := m.query
	return func() tea.Msg {
		runs, err := m.ctx.RunStore.QueryRuns(query)
		return RunsQueriedMsg{Runs: runs, Error: err, ReqID: reqID, PreserveSelection: preserveSelection}
	}
}

// reloadQueryPreservingSelection reloads and tries to keep the same run
// selected by chasing its ID to the new result set.
func (m *Model) reloadQueryPreservingSelection() tea.Cmd {
	return m.reloadQuery(true)
}

// reloadQueryKeepingCursorPosition reloads and leaves the table's current
// cursor index alone instead of chasing the previous selection.
func (m *Model) reloadQueryKeepingCursorPosition() tea.Cmd {
	return m.reloadQuery(false)
}

func (m *Model) checkInProgress() bool {
	for _, r := range m.runs {
		if !r.IsTerminal() {
			return true
		}
	}
	return false
}

// shouldAnimate reports whether anything on screen is moving: a live run, or a
// row waiting on the parameters its trigger needs.
func (m *Model) shouldAnimate() bool {
	return m.hasInProgress || m.triggeringID != ""
}

func (m *Model) setRuns(runs []store.RunRecord, preserveSelection bool) {
	m.ensureTable()
	prevCursor := m.table.Cursor()
	m.runs = runs
	m.loaded = true
	m.table.SetItems(runs)
	if !preserveSelection {
		m.table.SelectIndex(prevCursor)
	}
}

func (m *Model) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	if !m.loaded {
		return nil
	}

	if m.filtering {
		return m.handleFiltering(msg)
	}

	switch {
	case key.Matches(msg, m.keyMap.Filter):
		return m.enterFiltering()
	case key.Matches(msg, m.keyMap.SortCycle):
		return m.cycleSort()
	case key.Matches(msg, m.keyMap.Direction):
		return m.toggleDirection()
	case key.Matches(msg, m.keyMap.StatusCycle):
		return m.enterStatusFiltering()
	case key.Matches(msg, m.keyMap.ResetFilter):
		return m.resetFilter()
	case key.Matches(msg, m.keyMap.Enter):
		return m.withSelectedRecord(m.openRun)
	case key.Matches(msg, m.keyMap.OpenJob):
		return m.withSelectedRecord(m.openJobOfRun)
	case key.Matches(msg, m.keyMap.Logs):
		return m.withSelectedRecord(m.openLog)
	case key.Matches(msg, m.keyMap.OpenBuildBrowser):
		return m.withSelectedRecord(m.openBuildInBrowser)
	case key.Matches(msg, m.keyMap.OpenJobBrowser):
		return m.withSelectedRecord(m.openJobInBrowser)
	case key.Matches(msg, m.keyMap.Replay):
		return m.withSelectedRecord(m.replayRun)
	case key.Matches(msg, m.keyMap.TriggerBuild):
		return m.withSelectedRecord(m.triggerBuildForRun)
	case key.Matches(msg, m.keyMap.CancelBuild):
		return m.withSelectedRecord(m.abortRun)
	case key.Matches(msg, m.keyMap.Delete):
		return m.withSelectedRecord(m.deleteRun)
	}

	m.ensureTable()
	_, cmd := m.table.HandleKey(msg)
	return cmd
}

// withSelectedRecord runs a row action against the highlighted run, and does
// nothing when the table has no selection.
func (m *Model) withSelectedRecord(action func(store.RunRecord) tea.Cmd) tea.Cmd {
	if m.table == nil {
		return nil
	}
	rec, ok := m.table.Selected()
	if !ok {
		return nil
	}
	return action(rec)
}

func (m *Model) handleFiltering(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, m.keyMap.Cancel):
		return m.exitFiltering(false)
	case key.Matches(msg, m.keyMap.Enter):
		return m.exitFiltering(true)
	case key.Matches(msg, m.keyMap.NextField):
		return m.focusNextFilterField()
	}
	if m.filterFocus == filterFieldStatus {
		return m.updateStatusField(msg)
	}
	return m.updateFilterField(msg)
}

// enterFiltering opens the inline name/build/status editor, seeded from the
// currently active query. preFilterQuery is snapshotted so Cancel can
// restore it exactly.
func (m *Model) enterFiltering() tea.Cmd {
	m.filtering = true
	m.preFilterQuery = m.query
	m.filterFocus = filterFieldName

	nameW, buildW := 24, 16
	if m.wWidth > 0 && m.wWidth < 90 {
		nameW = max(8, min(20, (m.wWidth-36)/2))
		buildW = max(6, min(12, (m.wWidth-36)/3))
	}

	m.nameInput = textinput.New()
	m.nameInput.Placeholder = "partial job name"
	m.nameInput.SetWidth(nameW)
	m.nameInput.SetValue(m.query.JobName)

	m.buildInput = textinput.New()
	m.buildInput.Placeholder = "42 or #42"
	m.buildInput.SetWidth(buildW)
	m.buildInput.SetValue(m.query.BuildID)

	m.statusOptions = statusFilterOptions()
	m.statusCursor = slices.Index(m.statusOptions, m.query.Status)
	if m.statusCursor < 0 {
		m.statusCursor = 0
	}

	m.syncTableSize()
	return tea.Batch(m.nameInput.Focus(), textinput.Blink)
}

// exitFiltering leaves the inline editor. On commit it forces an immediate
// reload of whatever's currently typed (superseding any pending debounce
// tick via the reqID staleness check); on cancel it restores the
// pre-edit query and reloads that instead.
func (m *Model) exitFiltering(commit bool) tea.Cmd {
	m.filtering = false
	m.nameInput.Blur()
	m.buildInput.Blur()
	if !commit {
		m.query = m.preFilterQuery
	}
	m.syncTableSize()
	return m.reloadQueryPreservingSelection()
}

func (m *Model) focusNextFilterField() tea.Cmd {
	m.nameInput.Blur()
	m.buildInput.Blur()
	var cmd tea.Cmd
	switch m.filterFocus {
	case filterFieldName:
		m.filterFocus = filterFieldBuild
		cmd = m.buildInput.Focus()
	case filterFieldBuild:
		m.filterFocus = filterFieldStatus
	default:
		m.filterFocus = filterFieldName
		cmd = m.nameInput.Focus()
	}
	m.syncTableSize()
	return cmd
}

// updateFilterField forwards a keystroke to whichever inline field is
// focused, updates the query's JobName/BuildID immediately (so the field
// value and m.query never disagree), and reschedules the debounced reload.
func (m *Model) updateFilterField(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch m.filterFocus {
	case filterFieldName:
		m.nameInput, cmd = m.nameInput.Update(msg)
		m.query.JobName = strings.TrimSpace(m.nameInput.Value())
	case filterFieldBuild:
		m.buildInput, cmd = m.buildInput.Update(msg)
		m.query.BuildID = strings.TrimSpace(m.buildInput.Value())
	}
	return tea.Batch(cmd, m.scheduleFilterDebounce())
}

// updateFocusedFilterAnimation forwards non-key messages, especially cursor
// blink messages, to the active text input without treating them as edits or
// scheduling another debounced query.
func (m *Model) updateFocusedFilterAnimation(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch m.filterFocus {
	case filterFieldName:
		m.nameInput, cmd = m.nameInput.Update(msg)
	case filterFieldBuild:
		m.buildInput, cmd = m.buildInput.Update(msg)
	}
	return cmd
}

func (m *Model) scheduleFilterDebounce() tea.Cmd {
	m.filterGen++
	gen := m.filterGen
	return tea.Tick(filterDebounceDelay, func(time.Time) tea.Msg {
		return FilterDebounceMsg{Gen: gen}
	})
}

// cycleSort steps SortBy through Date -> Duration -> Status -> Date and
// reloads immediately (there's no text to debounce).
func (m *Model) cycleSort() tea.Cmd {
	order := []store.RunSortField{store.RunSortDate, store.RunSortDuration, store.RunSortStatus}
	idx := 0
	for i, f := range order {
		if f == m.query.SortBy {
			idx = i
			break
		}
	}
	m.query.SortBy = order[(idx+1)%len(order)]
	return m.reloadQueryPreservingSelection()
}

// toggleDirection flips ascending/descending without chasing the previously
// selected run's ID across the reversal.
func (m *Model) toggleDirection() tea.Cmd {
	if m.query.Direction == store.SortAscending {
		m.query.Direction = store.SortDescending
	} else {
		m.query.Direction = store.SortAscending
	}
	return m.reloadQueryKeepingCursorPosition()
}

// enterStatusFiltering opens the shared filter editor with the Status field
// focused. The existing status shortcut remains a quick way to reach it.
func (m *Model) enterStatusFiltering() tea.Cmd {
	cmd := m.enterFiltering()
	m.nameInput.Blur()
	m.filterFocus = filterFieldStatus
	m.syncTableSize()
	return cmd
}

// statusFilterOptions returns the fixed set of status filter choices: an
// "All" entry ("") followed by every known Jenkins status.
func statusFilterOptions() []buildstatus.PipelineStatus {
	statuses := buildstatus.RunStatuses()
	options := make([]buildstatus.PipelineStatus, 0, len(statuses)+1)
	options = append(options, "")
	return append(options, statuses...)
}

func (m *Model) updateStatusField(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.Up) {
		m.statusCursor = (m.statusCursor - 1 + len(m.statusOptions)) % len(m.statusOptions)
	} else if key.Matches(msg, m.keyMap.Down) {
		m.statusCursor = (m.statusCursor + 1) % len(m.statusOptions)
	} else {
		return nil
	}
	m.query.Status = m.statusOptions[m.statusCursor]
	return m.reloadQueryPreservingSelection()
}

func (m *Model) resetFilter() tea.Cmd {
	m.query = defaultRunQuery()
	return m.reloadQueryPreservingSelection()
}

func (m *Model) openRun(record store.RunRecord) tea.Cmd {
	return util.CmdHandler(build.OpenBuildMsg{JobURL: record.JobURL, BuildID: record.BuildID})
}

func (m *Model) openLog(record store.RunRecord) tea.Cmd {
	return buildaction.OpenLogByURL(record.JobURL, record.BuildID)
}

func (m *Model) openBuildInBrowser(record store.RunRecord) tea.Cmd {
	return buildaction.OpenBuildInBrowser(record.JobURL, record.BuildID)
}

func (m *Model) openJobInBrowser(record store.RunRecord) tea.Cmd {
	return buildaction.OpenJobInBrowser(record.JobURL)
}

// replayRun opens the run's pipeline script in the script view, where it can
// be edited and re-run.
func (m *Model) replayRun(record store.RunRecord) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := m.ctx.RequestContext()
		defer cancel()
		id, parentIds := jobref.ToIDAndParents(record.JobURL)

		job, err := m.ctx.Jenkins.GetJob(ctx, id, parentIds...)
		if err != nil {
			return util.ErrorMsg{
				Error: err,
				Title: "Failed to get job",
			}
		}

		pipelineRun, err := job.GetPipelineRun(ctx, record.BuildID)
		if err != nil {
			return util.ErrorMsg{
				Error: err,
				Title: fmt.Sprintf("Failed to get build #%s", record.BuildID),
			}
		}

		pipelineRun.Job = job
		return build.ReplayMsg{Job: job, PipelineRun: *pipelineRun}
	}
}

// openJobOfRun navigates to the job a run belongs to.
func (m *Model) openJobOfRun(record store.RunRecord) tea.Cmd {
	return buildaction.OpenJobByURL(record.JobURL, record.JobName)
}

// triggerBuildForRun starts the trigger flow for the run's job, showing the
// spinner on the row until its parameters arrive.
func (m *Model) triggerBuildForRun(record store.RunRecord) tea.Cmd {
	wasAnimating := m.shouldAnimate()
	m.triggeringID = record.ID
	cmds := []tea.Cmd{m.paramsRequest.FetchByURL(m.ctx, record.JobURL)}
	if !wasAnimating {
		cmds = append(cmds, m.spinnerModel.Tick)
	}
	return tea.Batch(cmds...)
}

// finishTriggerWait clears the row animation once the fetch has answered.
func (m *Model) finishTriggerWait() {
	m.triggeringID = ""
}

// abortRun stops the selected run. My Runs is mostly build history, so a row
// that already finished is answered directly rather than sent to Jenkins.
func (m *Model) abortRun(record store.RunRecord) tea.Cmd {
	return buildaction.ConfirmAbortByURL(m.ctx, record.JobURL, record.BuildID, record.IsTerminal())
}

func (m *Model) deleteRun(record store.RunRecord) tea.Cmd {
	id := record.ID
	return func() tea.Msg {
		if err := m.ctx.RunStore.DeleteRun(id); err != nil {
			log.Error("Failed to delete run", "id", id, "error", err)
			return util.FooterNotiMsg{
				Message: fmt.Sprintf("Failed to delete run: %s", err),
				Type:    util.NotiError,
			}
		}
		return RunDeletedMsg{ID: id}
	}
}

func (m *Model) handleRunsLoaded(msg RunsLoadedMsg) tea.Cmd {
	var loadNotify tea.Cmd
	if msg.Error != nil {
		log.Error("Failed to load runs from store", "error", msg.Error)
		loadNotify = util.CmdHandler(util.FooterNotiMsg{
			Message: fmt.Sprintf("Failed to load runs: %s", msg.Error),
			Type:    util.NotiError,
		})
		m.loaded = true
	} else {
		m.setRuns(msg.Runs, true)
	}

	wasAnimating := m.shouldAnimate()
	m.hasInProgress = m.checkInProgress()
	cmds := []tea.Cmd{loadNotify}
	// A refresh must not inject an immediate frame into the running tick chain,
	// including one a pending trigger already started.
	if m.shouldAnimate() && !wasAnimating {
		cmds = append(cmds, m.spinnerModel.Tick)
	}
	return tea.Batch(cmds...)
}

// handleRunsQueried applies the result of a filter-apply or poll-driven
// reload. Stale results (an older reload that resolves after a newer one
// was issued) are dropped so they can't overwrite fresher rows.
func (m *Model) handleRunsQueried(msg RunsQueriedMsg) tea.Cmd {
	if m.isStale(msg.ReqID) {
		return nil
	}
	if msg.Error != nil {
		log.Error("Failed to query runs from store", "error", msg.Error)
		return util.CmdHandler(util.FooterNotiMsg{
			Message: fmt.Sprintf("Filter query failed: %s", msg.Error),
			Type:    util.NotiError,
		})
	}

	wasAnimating := m.shouldAnimate()
	m.setRuns(msg.Runs, msg.PreserveSelection)
	m.hasInProgress = m.checkInProgress()

	if m.shouldAnimate() && !wasAnimating {
		return m.spinnerModel.Tick
	}
	return nil
}

// hasActiveFilter reports whether the query differs from the no-filter,
// date-descending default My Runs opens with.
func (m *Model) hasActiveFilter() bool {
	return m.query != defaultRunQuery()
}

// renderFilterSummary renders the "Name: x | Status: y | Order: z ↓" summary
// when a filter or non-default order is active, and "" otherwise.
func (m *Model) renderFilterSummary(t *styles.Theme, contentWidth int) string {
	if !m.hasActiveFilter() {
		return ""
	}
	var parts []string
	if m.query.JobName != "" {
		parts = append(parts, fmt.Sprintf("Name: %s", m.query.JobName))
	}
	if m.query.BuildID != "" {
		parts = append(parts, fmt.Sprintf("Build: %s", m.query.BuildID))
	}
	if m.query.Status != "" {
		parts = append(parts, fmt.Sprintf("Status: %s", m.query.Status.Label()))
	}
	parts = append(parts, fmt.Sprintf("Order: %s %s", sortFieldLabel(m.query.SortBy), directionArrow(m.query.Direction)))

	summary := util.TurncateString(strings.Join(parts, " | "), contentWidth)
	return t.S().Base.Foreground(t.SubtleText).Render(summary)
}

// renderFilterEditor renders the inline name/build/status controls inside the
// framed filter panel while the "/" editor is open.
func (m *Model) renderFilterEditor(t *styles.Theme, innerW, innerH int) string {
	base := t.S().Base
	focusMark := func(focused bool) string {
		if focused {
			return base.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
		}
		return "  "
	}

	status := "All"
	if m.query.Status != "" {
		status = m.query.Status.Label()
	}
	statusStyle := base
	if m.filterFocus == filterFieldStatus {
		statusStyle = statusStyle.Foreground(t.StageFocusedBorder).Bold(true)
	}

	row := lipgloss.JoinHorizontal(lipgloss.Left,
		focusMark(m.filterFocus == filterFieldName), base.Bold(true).Render("Name: "), m.nameInput.View(),
		"  ", focusMark(m.filterFocus == filterFieldBuild), base.Bold(true).Render("Build: "), m.buildInput.View(),
		"  ", focusMark(m.filterFocus == filterFieldStatus), base.Bold(true).Render("Status: "), statusStyle.Render(status),
	)
	if m.filterFocus != filterFieldStatus || innerH <= 2 {
		return row
	}

	div := base.Foreground(t.FaintBorder).Render(strings.Repeat("─", innerW))
	maxOpts := innerH - 2
	start := 0
	if len(m.statusOptions) > maxOpts {
		start = max(0, min(m.statusCursor-maxOpts/2, len(m.statusOptions)-maxOpts))
	}
	end := min(len(m.statusOptions), start+maxOpts)

	lines := make([]string, 0, 2+(end-start))
	lines = append(lines, row, div)
	for i := start; i < end; i++ {
		option := m.statusOptions[i]
		label := "All"
		if option != "" {
			label = option.Label()
		}
		marker := "  "
		style := base
		if i == m.statusCursor {
			marker = base.Foreground(t.StageFocusedBorder).Bold(true).Render("▸ ")
			style = style.Foreground(t.FgBase).Bold(true)
		}
		lines = append(lines, marker+style.Render(label))
	}
	return strings.Join(lines, "\n")
}

func sortFieldLabel(f store.RunSortField) string {
	switch f {
	case store.RunSortDuration:
		return "Duration"
	case store.RunSortStatus:
		return "Status"
	default:
		return "Date"
	}
}

func directionArrow(d store.SortDirection) string {
	if d == store.SortAscending {
		return "↑"
	}
	return "↓"
}

func (m *Model) handleWindowSizeMsg(msg tea.WindowSizeMsg) tea.Cmd {
	m.setSize(msg.Width, msg.Height)
	return nil
}

func (m *Model) handleFilterDebounce(msg FilterDebounceMsg) tea.Cmd {
	if msg.Gen != m.filterGen {
		return nil // a later keystroke superseded this debounce tick
	}
	return m.reloadQueryPreservingSelection()
}

func (m *Model) handleSpinnerTick(msg spinner.TickMsg) tea.Cmd {
	if !m.shouldAnimate() {
		return nil
	}
	var cmd tea.Cmd
	m.spinnerModel, cmd = m.spinnerModel.Update(msg)
	return cmd
}
