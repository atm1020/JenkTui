package scriptview

import (
	c "context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/highlight"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/atm1020/gojenkins"
)

const (
	minFrameWidth        = 4
	minFrameHeight       = 3
	horizontalScrollStep = 6
	scriptFileName       = "mainScript.groovy"
	// replayJobMetaTree fetches only the fields needed for replay trigger
	// baseline correlation and target classification when opened by URL.
	replayJobMetaTree = "_class,name,url,lastBuild[number],nextBuildNumber"
)

type RawLines *[]string

type RunScriptMsg struct {
	Url string
}

type EditScriptMsg struct {
	Content string
}

// scriptFetchSequence allocates globally unique request tokens across all
// scriptview models so a late ScriptFetchedMsg from a previously closed page
// can never match a newly opened replay view.
var scriptFetchSequence atomic.Uint64

func nextScriptFetchGeneration() uint64 {
	return scriptFetchSequence.Add(1)
}

type ScriptFetchedMsg struct {
	Generation uint64
	Content    string
	JobMeta    *gojenkins.JobResponse
	Error      error
	ErrorTitle string
}

// chromeKey is everything the loaded script's border chrome is drawn from,
// apart from the scroll readout in its bottom border. The theme pointer
// changes on a theme switch and while a dialog dims the focus accent.
type chromeKey struct {
	theme     *styles.Theme
	note      string
	lineCount int
	edited    bool
	width     int
}

type Model struct {
	ctx     *context.ProgramContext
	wWidth  int
	wHeight int

	viewport      viewport.Model
	viewportReady bool
	keyMap        KeyMap

	originalContent string
	content         string
	edited          bool
	lineCount       int

	// lines are the highlighted script lines. fitted holds those already cut
	// to fittedX and padded to fittedWidth, filled as they scroll into view
	// ("" until then), so it never outgrows the script.
	lines       []string
	fitted      []string
	fittedWidth int
	fittedX     int

	chrome        block.FrameChrome
	chromeKey     chromeKey
	chromeReadout string

	loading      bool
	loadFailed   bool
	loadErrTitle string
	pulseBar     *animation.PulseBar

	pipelineRun       *gojenkins.PipelineRun
	job               *gojenkins.Job
	needsJobMeta      bool
	requestGeneration uint64
	cancelRequest     c.CancelFunc
}

func NewModel(ctx *context.ProgramContext, width, height int, job *gojenkins.Job, run *gojenkins.PipelineRun) *Model {
	return &Model{
		ctx:         ctx,
		wWidth:      width,
		wHeight:     height,
		keyMap:      UserKeyMap(util.UserKeyMap(ctx.Config.KeyMapConfig), ctx.Config.KeyMapConfig.Scriptview),
		job:         job,
		pipelineRun: run,
		loading:     true,
		pulseBar:    animation.New(animation.Settings{Width: 32, FPS: 10}),
	}
}

// NewModelFromURL opens the replay script view immediately from a stored job
// URL and build ID without contacting Jenkins before navigation. Init fetches
// the replay script and lightweight job metadata concurrently.
func NewModelFromURL(ctx *context.ProgramContext, width, height int, jobURL, buildID string) *Model {
	absURL := jobref.ToAbsolute(ctx.Jenkins.Server, jobURL)
	jobID, parentIDs := jobref.ToIDAndParents(absURL)
	job := ctx.Jenkins.JobRef(jobID, parentIDs...)
	job.Raw.URL = absURL
	job.Raw.Name = jobref.DecodeName(jobID)
	run := &gojenkins.PipelineRun{
		ID:   buildID,
		Base: strings.TrimRight(job.Base, "/") + "/" + buildID,
		Job:  job,
	}
	m := NewModel(ctx, width, height, job, run)
	m.needsJobMeta = true
	return m
}

func formatScriptLines(content string) []string {
	if content == "" {
		return nil
	}

	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	highlighted := highlight.SyntaxHighlight(normalized, scriptFileName)

	// Expand tabs as lipgloss would draw them, so that widths, truncation and
	// horizontal scrolling count the cells the terminal shows.
	lines := strings.Split(strings.ReplaceAll(highlighted, "\t", "    "), "\n")
	t := styles.GetTheme()
	numStyle := t.S().LineNumber
	sep := t.S().Gutter.Separator.Render("│")
	numWidth := max(2, len(strconv.Itoa(len(lines))))

	for i, line := range lines {
		lines[i] = numStyle.Render(fmt.Sprintf(" %*d ", numWidth, i+1)) + sep + " " + line
	}

	return lines
}

func (m *Model) Init() tea.Cmd {
	m.loading = true
	m.loadFailed = false
	m.loadErrTitle = ""
	if m.pulseBar == nil {
		m.pulseBar = animation.New(animation.Settings{Width: 32, FPS: 10})
	}
	return tea.Batch(m.pulseBar.Init(), m.fetchScript())
}

func (m *Model) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m, m.handleWindowSizeMsg(msg)
	case tea.KeyPressMsg:
		return m, m.handleKeyPressUpdate(msg)
	case ScriptFetchedMsg:
		return m, m.handleScriptFetched(msg)
	case animation.StepMsg:
		return m, m.handleAnimationStep(msg)
	case EditScriptMsg:
		return m, m.handleEditScript(msg)
	case util.ThemeChangedMsg:
		return m, m.handleThemeChanged()
	default:
		return m, m.updateViewport(msg)
	}
}

func (m *Model) View() string {
	iw, ih := m.innerSize()

	switch {
	case m.loading:
		return block.RenderFrame(m.frameOpts(), m.renderLoadingBody(iw, ih))
	case m.loadFailed:
		return block.RenderFrame(m.frameOpts(), m.renderLoadErrorBody(iw, ih))
	case m.lineCount == 0:
		t := styles.GetTheme()
		msg := t.S().Base.Foreground(t.Grey).Italic(true).Render(ansi.Truncate("Replay script is empty", iw, "…"))
		return block.RenderFrame(m.frameOpts(), lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, msg))
	default:
		return m.frameChrome().Join(m.visibleRows(iw, ih))
	}
}

func (m *Model) ID() string {
	return "script:" + jobref.ToDisplayName(m.jobURL()) + "/" + m.runID()
}

func (m *Model) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl(fmt.Sprintf("%s%s", m.jobURL(), scriptFileName))
}

func (m *Model) CleanUp() tea.Cmd {
	m.cancelInFlightRequest()
	m.loading = false
	m.requestGeneration = nextScriptFetchGeneration()
	if m.pulseBar != nil {
		m.pulseBar.Stop()
	}
	return nil
}

func (m *Model) KeyMap() help.KeyMap {
	return m.keyMap
}

func (m *Model) outerSize() (w, h int) {
	return max(minFrameWidth, m.wWidth), max(minFrameHeight, m.wHeight)
}

func (m *Model) innerSize() (w, h int) {
	ow, oh := m.outerSize()
	return ow - 2, oh - 2
}

func (m *Model) jobURL() string {
	if m.job == nil {
		return ""
	}
	if details := m.job.GetDetails(); details != nil {
		return details.URL
	}
	return ""
}

func (m *Model) runID() string {
	if m.pipelineRun == nil {
		return ""
	}
	return m.pipelineRun.ID
}

func (m *Model) scriptIdentity() string {
	display := jobref.ToDisplayName(m.jobURL())
	runID := m.runID()

	var contextPart string
	switch {
	case display != "" && runID != "":
		contextPart = fmt.Sprintf("%s #%s", display, runID)
	case display != "":
		contextPart = display
	case runID != "":
		contextPart = "#" + runID
	}

	if contextPart == "" {
		return scriptFileName
	}
	return contextPart + " · " + scriptFileName
}

func (m *Model) frameOpts() block.FrameOpts {
	ow, oh := m.outerSize()
	return block.FrameOpts{
		Title:       "replay",
		Note:        m.scriptIdentity(),
		Right:       m.headerRight(),
		BottomRight: m.scrollReadout(),
		Width:       ow,
		Height:      oh,
		Active:      true,
	}
}

// frameChrome returns the loaded script's border chrome, redrawing only the
// parts whose inputs changed since the last frame.
func (m *Model) frameChrome() block.FrameChrome {
	opts := m.frameOpts()
	key := chromeKey{
		theme:     styles.GetTheme(),
		note:      opts.Note,
		lineCount: m.lineCount,
		edited:    m.edited,
		width:     opts.Width,
	}
	switch {
	case key != m.chromeKey:
		m.chrome, m.chromeKey = block.BuildFrameChrome(opts), key
	case opts.BottomRight != m.chromeReadout:
		m.chrome.Bot = block.BuildFrameBottom(opts)
	}
	m.chromeReadout = opts.BottomRight
	return m.chrome
}

// visibleRows returns the ih rows at the current scroll position, each exactly
// iw cells wide.
func (m *Model) visibleRows(iw, ih int) []string {
	x := m.viewport.XOffset()
	if m.fitted == nil || iw != m.fittedWidth || x != m.fittedX {
		m.fitted, m.fittedWidth, m.fittedX = make([]string, len(m.lines)), iw, x
	}
	rows := make([]string, ih)
	top := m.viewport.YOffset()
	var blank string
	for i := range rows {
		n := top + i
		if n >= len(m.lines) {
			if blank == "" {
				blank = strings.Repeat(" ", iw)
			}
			rows[i] = blank
			continue
		}
		if m.fitted[n] == "" {
			m.fitted[n] = fitLine(m.lines[n], x, iw)
		}
		rows[i] = m.fitted[n]
	}
	return rows
}

// fitLine returns the width cells of line that start at column x, padded with
// spaces.
func fitLine(line string, x, width int) string {
	if x > 0 {
		line = ansi.Cut(line, x, x+width)
	}
	w := ansi.StringWidth(line)
	if w > width {
		// A wide rune straddling an edge can leave the cut a cell too wide.
		line = ansi.Truncate(line, width, "")
		w = ansi.StringWidth(line)
	}
	return line + strings.Repeat(" ", width-w)
}

func (m *Model) headerRight() string {
	t := styles.GetTheme()
	subtle := t.S().Base.Foreground(t.SubtleText)

	if m.loading {
		return subtle.Render("loading")
	}
	if m.loadFailed {
		return ""
	}

	parts := make([]string, 0, 2)
	if m.edited {
		parts = append(parts, t.S().Base.Foreground(t.Warning).Bold(true).Render("edited"))
	}
	parts = append(parts, subtle.Render(lineCountLabel(m.lineCount)))

	sep := t.S().Base.Foreground(t.FaintBorder).Render(" · ")
	return strings.Join(parts, sep)
}

func (m *Model) scrollReadout() string {
	if m.loading || m.loadFailed || m.lineCount == 0 || !m.viewportReady {
		return ""
	}
	first := min(m.lineCount, m.viewport.YOffset()+1)
	// Not viewport.VisibleLineCount, which cuts and measures every visible line.
	visible := min(m.viewport.Height(), m.lineCount-m.viewport.YOffset())
	if visible <= 0 {
		_, visible = m.innerSize()
	}
	last := min(m.lineCount, first+visible-1)
	pct := int(math.Round(m.viewport.ScrollPercent() * 100))

	t := styles.GetTheme()
	return t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("%d-%d/%d · %d%%", first, last, m.lineCount, pct))
}

func lineCountLabel(n int) string {
	if n == 1 {
		return "1 line"
	}
	return fmt.Sprintf("%d lines", n)
}

func (m *Model) renderLoadingBody(iw, ih int) string {
	t := styles.GetTheme()
	label := t.S().Base.Foreground(t.SubtleText).Render(ansi.Truncate("Loading replay script…", iw, "…"))

	content := label
	if m.pulseBar != nil && ih >= 2 {
		bar := t.S().Base.Foreground(t.Primary).Render(ansi.Truncate(m.pulseBar.View(), iw, ""))
		if ih >= 3 {
			content = lipgloss.JoinVertical(lipgloss.Center, label, "", bar)
		} else {
			content = lipgloss.JoinVertical(lipgloss.Center, label, bar)
		}
	}

	return lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, content)
}

func (m *Model) renderLoadErrorBody(iw, ih int) string {
	t := styles.GetTheme()
	headline := "Could not load replay script."
	if m.loadErrTitle != "" {
		headline = m.loadErrTitle + "."
	}
	errLine := t.S().Base.Foreground(t.Error).Render(ansi.Truncate(headline, iw, "…"))
	content := errLine
	if back := m.keyMap.Back.Help().Key; back != "" && ih >= 2 {
		hint := t.S().Base.Foreground(t.SubtleText).Render(ansi.Truncate(back+": Back returns to the previous page", iw, "…"))
		if ih >= 3 {
			content = lipgloss.JoinVertical(lipgloss.Center, errLine, "", hint)
		} else {
			content = lipgloss.JoinVertical(lipgloss.Center, errLine, hint)
		}
	}
	return lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, content)
}

func (m *Model) initViewport() {
	iw, ih := m.innerSize()
	m.viewport = viewport.New(
		viewport.WithWidth(iw),
		viewport.WithHeight(ih),
	)
	// Restrict viewport's built-in keys to non-letter paging chords; all
	// configured Scriptview directional bindings are dispatched in
	// handleKeyPressUpdate so custom letter bindings (e.g. w/a/s/d) are never
	// shadowed by viewport defaults like "d" (half-page down) or "u".
	m.viewport.KeyMap = viewport.KeyMap{
		PageDown:     key.NewBinding(key.WithKeys("pgdown", "space")),
		PageUp:       key.NewBinding(key.WithKeys("pgup")),
		HalfPageDown: key.NewBinding(key.WithKeys("ctrl+d")),
		HalfPageUp:   key.NewBinding(key.WithKeys("ctrl+u")),
	}
	m.viewport.SetHorizontalStep(horizontalScrollStep)
	m.viewport.Style = lipgloss.NewStyle()
	m.viewportReady = true
}

func (m *Model) syncViewportSize() {
	if !m.viewportReady {
		return
	}
	iw, ih := m.innerSize()
	m.viewport.SetWidth(iw)
	m.viewport.SetHeight(ih)
}

func (m *Model) setScriptContent(content string, preserveScroll bool) {
	if !m.viewportReady {
		m.initViewport()
	}
	yOff, xOff := 0, 0
	if preserveScroll {
		yOff = m.viewport.YOffset()
		xOff = m.viewport.XOffset()
	}

	m.lines, m.fitted = formatScriptLines(content), nil
	m.lineCount = len(m.lines)
	m.viewport.SetContentLines(m.lines)
	m.viewport.SetYOffset(yOff)
	m.viewport.SetXOffset(xOff)
}

func fetchReplayJobMeta(ctx c.Context, job *gojenkins.Job) (*gojenkins.JobResponse, error) {
	if job == nil || job.Jenkins == nil || job.Jenkins.Requester == nil {
		return nil, errors.New("jenkins client is unavailable")
	}
	var meta gojenkins.JobResponse
	resp, err := job.Jenkins.Requester.GetJSON(ctx, job.Base, &meta, map[string]string{"tree": replayJobMetaTree})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty response from Jenkins")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}
	return &meta, nil
}

func (m *Model) fetchScript() tea.Cmd {
	m.cancelInFlightRequest()
	requestCtx, cancel := m.ctx.RequestContext()
	m.cancelRequest = cancel
	m.requestGeneration = nextScriptFetchGeneration()
	generation := m.requestGeneration
	run := m.pipelineRun
	job := m.job
	fetchMeta := m.needsJobMeta

	return func() tea.Msg {
		// Cancel the script fetch immediately if job metadata fails, while
		// letting lightweight job metadata finish so a deleted job always
		// reports "Failed to get job" deterministically instead of racing with
		// the build replay 404.
		scriptCtx, cancelScript := c.WithCancel(requestCtx)
		defer cancelScript()

		var (
			scriptContent string
			scriptErr     error
			jobMeta       *gojenkins.JobResponse
			metaErr       error
		)

		var wg sync.WaitGroup
		wg.Go(func() {
			scriptContent, scriptErr = run.GetReplayScript(scriptCtx)
		})

		if fetchMeta {
			wg.Go(func() {
				meta, err := fetchReplayJobMeta(requestCtx, job)
				if err != nil {
					metaErr = err
					cancelScript()
					return
				}
				jobMeta = meta
			})
		}

		wg.Wait()

		if errors.Is(requestCtx.Err(), c.Canceled) {
			return ScriptFetchedMsg{Generation: generation, Error: requestCtx.Err()}
		}
		if metaErr != nil {
			return ScriptFetchedMsg{Generation: generation, Error: metaErr, ErrorTitle: "Failed to get job"}
		}
		if scriptErr != nil {
			return ScriptFetchedMsg{Generation: generation, Error: scriptErr, ErrorTitle: "Failed to fetch replay script"}
		}

		return ScriptFetchedMsg{
			Generation: generation,
			Content:    scriptContent,
			JobMeta:    jobMeta,
		}
	}
}

func (m *Model) cancelInFlightRequest() {
	if m.cancelRequest != nil {
		m.cancelRequest()
		m.cancelRequest = nil
	}
}

func (m *Model) runScript() tea.Cmd {
	if m.needsJobMeta {
		return util.CmdHandler(util.ErrorMsg{
			Error: errors.New("job metadata is unavailable"),
			Title: "Failed to prepare replay tracking",
		})
	}
	return buildaction.Replay(m.ctx, m.job, m.pipelineRun, m.content)
}

func (m *Model) writeScriptAndEdit() (*exec.Cmd, string, error) {
	file, err := os.CreateTemp(m.ctx.CacheDir, "jenktui-replay-*.groovy")
	if err != nil {
		return nil, "", err
	}
	path := file.Name()
	if _, err := file.WriteString(m.content); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return nil, "", err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return nil, "", err
	}
	return editorCmd(path), path, nil
}

func (m *Model) readEditedFile(path string) tea.Msg {
	defer os.Remove(path)
	bytes, err := os.ReadFile(path)
	if err != nil {
		return util.ErrorMsg{
			Error: err,
			Title: "Failed to read edited script file",
		}
	}
	return EditScriptMsg{
		Content: string(bytes),
	}
}

func (m *Model) editScript() tea.Cmd {
	cmd, path, err := m.writeScriptAndEdit()
	if err != nil {
		return util.CmdHandler(util.ErrorMsg{
			Error: err,
			Title: "Failed to write script file",
		})
	}
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if err != nil {
			_ = os.Remove(path)
			return util.ErrorMsg{Error: err, Title: "Editor failed"}
		}
		return m.readEditedFile(path)
	})
}

func (m *Model) handleKeyPressUpdate(msg tea.KeyPressMsg) tea.Cmd {
	if m.loading || m.loadFailed {
		return nil
	}
	switch {
	case key.Matches(msg, m.keyMap.Run):
		return tea.Batch(
			m.runScript(),
			util.CmdHandler(util.OpenJobTargetMsg{Target: util.TargetFromJob(m.ctx.Jenkins, m.job)}),
		)
	case key.Matches(msg, m.keyMap.Edit):
		return m.editScript()
	case key.Matches(msg, m.keyMap.Up):
		m.viewport.ScrollUp(1)
		return nil
	case key.Matches(msg, m.keyMap.Down):
		m.viewport.ScrollDown(1)
		return nil
	case key.Matches(msg, m.keyMap.Left):
		m.viewport.ScrollLeft(horizontalScrollStep)
		return nil
	case key.Matches(msg, m.keyMap.Right):
		m.viewport.ScrollRight(horizontalScrollStep)
		return nil
	}
	m.viewport, _ = m.viewport.Update(msg)
	return nil
}

func (m *Model) handleWindowSizeMsg(msg tea.WindowSizeMsg) tea.Cmd {
	m.wWidth, m.wHeight = msg.Width, msg.Height
	m.syncViewportSize()
	return nil
}

func (m *Model) handleScriptFetched(msg ScriptFetchedMsg) tea.Cmd {
	if msg.Generation != m.requestGeneration {
		return nil
	}
	m.cancelInFlightRequest()
	if m.pulseBar != nil {
		m.pulseBar.Stop()
	}
	if msg.Error != nil {
		m.loading = false
		if errors.Is(msg.Error, c.Canceled) {
			return nil
		}
		m.loadFailed = true
		title := msg.ErrorTitle
		if title == "" {
			title = "Failed to fetch replay script"
		}
		m.loadErrTitle = title
		return util.CmdHandler(util.ErrorMsg{Error: msg.Error, Title: title})
	}
	m.loading = false
	m.loadFailed = false
	m.loadErrTitle = ""
	if msg.JobMeta != nil && m.job != nil {
		if m.job.Raw == nil {
			m.job.Raw = new(gojenkins.JobResponse)
		}
		if msg.JobMeta.Class != "" {
			m.job.Raw.Class = msg.JobMeta.Class
		}
		if msg.JobMeta.Name != "" {
			m.job.Raw.Name = msg.JobMeta.Name
		}
		if msg.JobMeta.URL != "" {
			m.job.Raw.URL = msg.JobMeta.URL
		}
		if msg.JobMeta.LastBuild.Number > 0 {
			m.job.Raw.LastBuild = msg.JobMeta.LastBuild
		}
		if msg.JobMeta.NextBuildNumber > 0 {
			m.job.Raw.NextBuildNumber = msg.JobMeta.NextBuildNumber
		}
		m.needsJobMeta = false
	}
	m.originalContent = msg.Content
	m.content = msg.Content
	m.edited = false
	m.initViewport()
	m.setScriptContent(m.content, false)
	return nil
}

func (m *Model) handleAnimationStep(msg animation.StepMsg) tea.Cmd {
	if m.loading && m.pulseBar != nil {
		return m.pulseBar.Update(msg)
	}
	return nil
}

func (m *Model) handleEditScript(msg EditScriptMsg) tea.Cmd {
	m.content = msg.Content
	m.edited = m.content != m.originalContent
	m.setScriptContent(m.content, true)
	return nil
}

func (m *Model) handleThemeChanged() tea.Cmd {
	if !m.loading && !m.loadFailed && m.viewportReady {
		m.setScriptContent(m.content, true)
	}
	return nil
}

func (m *Model) updateViewport(msg tea.Msg) tea.Cmd {
	if !m.loading && !m.loadFailed && m.viewportReady {
		m.viewport, _ = m.viewport.Update(msg)
	}
	return nil
}
