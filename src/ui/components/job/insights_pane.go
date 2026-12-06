package job

import (
	"cmp"
	cc "context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const (
	minBuildsPaneHeight   = 8  // 2 borders + 2 header lines + 4 visible build rows
	minInsightsPaneHeight = 7  // 2 borders + 5 compact insight lines
	minInsightsPaneWidth  = 24 // minimum width to render readable metrics
	builtInNodeName       = "built-in"
	maxInsightsWindowRuns = 50 // cap historical stage-graph scan on long-lived pages

	recentBuildParamsTree = "builds[number,actions[parameters[_class,name,value]]]{0,10}"
	singleBuildParamsTree = "number,actions[parameters[_class,name,value]]"
)

var sparkBlocks = [8]rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}

type insightsPane struct {
	wWidth, wHeight int

	historyOK  bool
	historyRev uint64
	history    jobInsights
}

func newInsightsPane(width, height int) *insightsPane {
	return &insightsPane{
		wWidth:  max(4, width),
		wHeight: max(0, height),
	}
}

func (p *insightsPane) setSize(width, height int) {
	p.wWidth = max(4, width)
	p.wHeight = max(0, height)
}

type sparkPoint struct {
	durationMs int64
	status     buildstatus.PipelineStatus
	endTime    int64
}

type stageFailureStat struct {
	name      string
	failCount int
	runCount  int
	unstable  bool
}

type stageDurationStat struct {
	name          string
	avgDurationMs int64
	samples       int
}

type selectedBuildInsight struct {
	runID          string
	status         buildstatus.PipelineStatus
	endTime        int64
	durationMs     int64
	avgDeltaMs     int64
	hasAvgDelta    bool
	passedStages   int
	failedStages   int
	unstableStages int
	runningStages  int
	skippedStages  int
	totalStages    int
	highlightLabel string
	highlightValue string
	highlightDurMs int64
	highlightKind  stageHighlightKind
	nodes          []string
	hasArtifacts   bool
}

type stageHighlightKind int

const (
	highlightNone stageHighlightKind = iota
	highlightFailed
	highlightUnstable
	highlightRunning
	highlightPaused
	highlightSlowest
)

type jobParamInsight struct {
	name         string
	defaultValue string
	rawValue     string
	isSecret     bool
	isModified   bool
}

type paramsSource int

const (
	paramsSourceNone paramsSource = iota
	paramsSourceRun
	paramsSourceLoading
	paramsSourceDefaults
)

type runParamsState struct {
	byRun        map[string][]jobParamInsight
	loadingBatch bool
	loadingRunID string
}

type jobInsights struct {
	totalRuns     int
	completedRuns int
	passedCount   int
	failedCount   int
	unstableCount int
	abortedCount  int
	activeCount   int
	passRate      int
	hasPassRate   bool

	streakCount   int
	streakOutcome buildstatus.Outcome

	sparkPoints []sparkPoint
	avgDurMs    int64
	minDurMs    int64
	maxDurMs    int64
	durSamples  int

	failingStages []stageFailureStat
	slowestStages []stageDurationStat

	selected     *selectedBuildInsight
	params       []jobParamInsight
	paramsSource paramsSource
	paramsRunID  string
}

func computeJobInsights(
	runs []*gojenkins.PipelineRun,
	selected *gojenkins.PipelineRun,
	job *gojenkins.Job,
	rp runParamsState,
) jobInsights {
	out := computeJobHistory(runs)
	return attachJobSelectionAndParams(out, selected, job, rp)
}

func computeJobHistory(runs []*gojenkins.PipelineRun) jobInsights {
	if len(runs) > maxInsightsWindowRuns {
		runs = runs[:maxInsightsWindowRuns]
	}
	var out jobInsights
	out.totalRuns = len(runs)

	var terminalDurSum int64
	var terminalDurCount int
	var terminalMin int64
	var terminalMax int64

	var anyDurSum int64
	var anyDurCount int
	var anyMin int64
	var anyMax int64

	type stageFailAcc struct {
		failCount int
		runCount  int
		hasFailed bool
	}
	type stageDurAcc struct {
		sumMs   int64
		samples int
	}
	failAcc := make(map[string]*stageFailAcc)
	durAcc := make(map[string]*stageDurAcc)

	streakStarted := false
	streakClosed := false

	// runs are ordered newest-first.
	for _, run := range runs {
		if run == nil {
			continue
		}
		status := buildstatus.PipelineStatus(run.Status).
			NormalizeQueueState(len(run.Stages), run.EndTime)
		isTerminal := status.IsTerminal(run.EndTime)
		outcome := status.Outcome()

		if !isTerminal {
			out.activeCount++
		} else {
			out.completedRuns++
			switch outcome {
			case buildstatus.OutcomeSuccess:
				out.passedCount++
			case buildstatus.OutcomeFailure:
				out.failedCount++
			case buildstatus.OutcomeUnstable:
				out.unstableCount++
			case buildstatus.OutcomeAborted, buildstatus.OutcomeNotBuilt:
				out.abortedCount++
			}

			if !streakClosed && outcome != buildstatus.OutcomeUnknown {
				if !streakStarted {
					streakStarted = true
					out.streakOutcome = outcome
					out.streakCount = 1
				} else if outcome == out.streakOutcome {
					out.streakCount++
				} else {
					streakClosed = true
				}
			}
		}

		if run.Duration > 0 {
			anyDurSum += run.Duration
			anyDurCount++
			if anyMin == 0 || run.Duration < anyMin {
				anyMin = run.Duration
			}
			if run.Duration > anyMax {
				anyMax = run.Duration
			}
			if isTerminal {
				terminalDurSum += run.Duration
				terminalDurCount++
				if terminalMin == 0 || run.Duration < terminalMin {
					terminalMin = run.Duration
				}
				if run.Duration > terminalMax {
					terminalMax = run.Duration
				}
			}
			out.sparkPoints = append(out.sparkPoints, sparkPoint{
				durationMs: run.Duration,
				status:     status,
				endTime:    run.EndTime,
			})
		}

		graph := stagegraph.FromWFAPI(*run)
		seenInRun := make(map[string]bool, len(run.Stages))
		failedInRun := make(map[string]bool, len(run.Stages))
		for i := range graph.Nodes {
			node := graph.Nodes[i]
			leaves := groupLeafStages(node)
			groupFailed := false
			for j := range leaves {
				st := leaves[j]
				name := strings.TrimSpace(util.SanitizeDisplayText(st.Name))
				if name == "" || st.Status == buildstatus.StatusNotExecuted {
					continue
				}
				acc := failAcc[name]
				if acc == nil {
					acc = &stageFailAcc{}
					failAcc[name] = acc
				}
				if !seenInRun[name] {
					seenInRun[name] = true
					acc.runCount++
				}
				stOutcome := st.Status.Outcome()
				if stOutcome == buildstatus.OutcomeFailure {
					groupFailed = true
					acc.hasFailed = true
				}
				if (stOutcome == buildstatus.OutcomeFailure || stOutcome == buildstatus.OutcomeUnstable) && !failedInRun[name] {
					failedInRun[name] = true
					acc.failCount++
				}
				if st.DurationMillis > 0 && st.Status.IsTerminal(0) {
					da := durAcc[name]
					if da == nil {
						da = &stageDurAcc{}
						durAcc[name] = da
					}
					da.sumMs += st.DurationMillis
					da.samples++
				}
			}
			// Stop after the first failing top-level stage or parallel group so
			// downstream stages marked FAILED by Jenkins's Declarative cascade
			// do not pollute failure counts or drag down average durations.
			if groupFailed {
				break
			}
		}
	}

	// Reverse sparkline points so time reads oldest -> newest (left -> right).
	slices.Reverse(out.sparkPoints)

	if out.completedRuns > 0 {
		out.hasPassRate = true
		out.passRate = out.passedCount * 100 / out.completedRuns
	}

	if terminalDurCount > 0 {
		out.avgDurMs = terminalDurSum / int64(terminalDurCount)
		out.minDurMs = terminalMin
		out.maxDurMs = terminalMax
		out.durSamples = terminalDurCount
	} else if anyDurCount > 0 {
		out.avgDurMs = anyDurSum / int64(anyDurCount)
		out.minDurMs = anyMin
		out.maxDurMs = anyMax
		out.durSamples = anyDurCount
	}

	for name, acc := range failAcc {
		if acc.failCount == 0 {
			continue
		}
		out.failingStages = append(out.failingStages, stageFailureStat{
			name:      name,
			failCount: acc.failCount,
			runCount:  acc.runCount,
			unstable:  !acc.hasFailed,
		})
	}
	slices.SortFunc(out.failingStages, func(a, b stageFailureStat) int {
		if c := cmp.Compare(b.failCount, a.failCount); c != 0 {
			return c
		}
		if c := cmp.Compare(b.runCount, a.runCount); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})

	for name, acc := range durAcc {
		if acc.samples == 0 {
			continue
		}
		out.slowestStages = append(out.slowestStages, stageDurationStat{
			name:          name,
			avgDurationMs: acc.sumMs / int64(acc.samples),
			samples:       acc.samples,
		})
	}
	slices.SortFunc(out.slowestStages, func(a, b stageDurationStat) int {
		if c := cmp.Compare(b.avgDurationMs, a.avgDurationMs); c != 0 {
			return c
		}
		return cmp.Compare(a.name, b.name)
	})

	return out
}

func attachJobSelectionAndParams(
	out jobInsights,
	selected *gojenkins.PipelineRun,
	job *gojenkins.Job,
	rp runParamsState,
) jobInsights {
	if selected != nil {
		out.selected = computeSelectedBuildInsight(selected, out.avgDurMs, out.durSamples)
	}
	var jobDefaults []jobParamInsight
	if job != nil && job.GetDetails() != nil {
		jobDefaults = extractJobParams(job.GetDetails())
	}
	out.params, out.paramsSource, out.paramsRunID = resolveDisplayParams(selected, jobDefaults, rp)

	return out
}

func computeSelectedBuildInsight(run *gojenkins.PipelineRun, avgDurMs int64, durSamples int) *selectedBuildInsight {
	status := buildstatus.PipelineStatus(run.Status).
		NormalizeQueueState(len(run.Stages), run.EndTime)
	sel := &selectedBuildInsight{
		runID:        run.ID,
		status:       status,
		endTime:      run.EndTime,
		durationMs:   run.Duration,
		hasArtifacts: runHasArtifacts(run),
	}
	if status.IsTerminal(run.EndTime) && run.Duration > 0 && avgDurMs > 0 && durSamples >= 2 {
		sel.avgDeltaMs = run.Duration - avgDurMs
		sel.hasAvgDelta = true
	}

	leaves := leafStages(run)
	sel.totalStages = len(leaves)

	var firstFailed, firstUnstable, firstRunning, firstPaused string
	var slowestName string
	var slowestDur int64

	for i := range leaves {
		st := leaves[i]
		act := st.Status.Activity(0)
		outcome := st.Status.Outcome()
		switch {
		case act == buildstatus.ActivityRunning:
			sel.runningStages++
			if firstRunning == "" {
				firstRunning = st.Name
			}
		case act == buildstatus.ActivityPaused:
			sel.runningStages++
			if firstPaused == "" {
				firstPaused = st.Name
			}
		case outcome == buildstatus.OutcomeFailure:
			sel.failedStages++
			if firstFailed == "" {
				firstFailed = st.Name
			}
		case outcome == buildstatus.OutcomeUnstable:
			sel.unstableStages++
			if firstUnstable == "" {
				firstUnstable = st.Name
			}
		case outcome == buildstatus.OutcomeSuccess:
			sel.passedStages++
		case outcome == buildstatus.OutcomeNotBuilt || outcome == buildstatus.OutcomeAborted || st.Status == buildstatus.StatusNotExecuted:
			sel.skippedStages++
		}
		if st.DurationMillis > slowestDur && st.Status != buildstatus.StatusNotExecuted {
			slowestDur = st.DurationMillis
			slowestName = st.Name
		}
	}

	switch {
	case firstFailed != "":
		sel.highlightLabel = "Failed at"
		sel.highlightValue = firstFailed
		sel.highlightKind = highlightFailed
	case firstUnstable != "":
		sel.highlightLabel = "Unstable"
		sel.highlightValue = firstUnstable
		sel.highlightKind = highlightUnstable
	case firstRunning != "":
		sel.highlightLabel = "Running"
		sel.highlightValue = firstRunning
		sel.highlightKind = highlightRunning
	case firstPaused != "":
		sel.highlightLabel = "Paused"
		sel.highlightValue = firstPaused
		sel.highlightKind = highlightPaused
	case slowestName != "":
		sel.highlightLabel = "Slowest"
		sel.highlightValue = slowestName
		sel.highlightDurMs = slowestDur
		sel.highlightKind = highlightSlowest
	}

	sel.nodes = distinctStageNodes(run.Stages)
	return sel
}

func leafStages(run *gojenkins.PipelineRun) []stagegraph.StageNode {
	if run == nil || len(run.Stages) == 0 {
		return nil
	}
	rows := stagegraph.Flatten(stagegraph.FromWFAPI(*run))
	leaves := make([]stagegraph.StageNode, 0, len(rows))
	for i := range rows {
		if rows[i].Node.IsGroup() {
			continue
		}
		leaves = append(leaves, rows[i].Node)
	}
	return leaves
}

func groupLeafStages(node stagegraph.StageNode) []stagegraph.StageNode {
	if !node.IsGroup() {
		return []stagegraph.StageNode{node}
	}
	leaves := make([]stagegraph.StageNode, 0, len(node.Children))
	var walk func(nodes []stagegraph.StageNode)
	walk = func(nodes []stagegraph.StageNode) {
		for i := range nodes {
			if nodes[i].IsGroup() {
				walk(nodes[i].Children)
				continue
			}
			leaves = append(leaves, nodes[i])
		}
	}
	walk(node.Children)
	return leaves
}

func distinctStageNodes(stages []gojenkins.PipelineNode) []string {
	if len(stages) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(stages))
	nodes := make([]string, 0, 2)
	for i := range stages {
		name := util.SanitizeDisplayText(stages[i].ExecNode)
		if name == "" {
			status := buildstatus.PipelineStatus(stages[i].Status)
			activity := status.Activity(0)
			if status.Outcome() == buildstatus.OutcomeNotBuilt ||
				activity == buildstatus.ActivityQueued ||
				activity == buildstatus.ActivityPending {
				continue
			}
			name = builtInNodeName
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		nodes = append(nodes, name)
	}
	return nodes
}

func extractJobParams(details *gojenkins.JobResponse) []jobParamInsight {
	if details == nil {
		return nil
	}
	var params []jobParamInsight
	for _, prop := range details.Property {
		for _, def := range prop.ParameterDefinitions {
			name := strings.TrimSpace(util.SanitizeDisplayText(def.Name))
			if name == "" {
				continue
			}
			isSecret := isSecretParamType(def.Type)
			rawVal := rawParamDefault(def, isSecret)
			val := formatParamDefault(def, isSecret)
			params = append(params, jobParamInsight{
				name:         name,
				defaultValue: val,
				rawValue:     rawVal,
				isSecret:     isSecret,
			})
		}
	}
	return params
}

func isSecretParamType(paramType string) bool {
	lower := strings.ToLower(paramType)
	return strings.Contains(lower, "password") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "credential")
}

func rawParamDefault(def gojenkins.ParameterDefinition, isSecret bool) string {
	if isSecret {
		return ""
	}
	if def.DefaultParameterValue.Value != nil {
		return fmt.Sprint(def.DefaultParameterValue.Value)
	}
	if len(def.Choices) > 0 {
		return def.Choices[0]
	}
	return ""
}

func formatParamDefault(def gojenkins.ParameterDefinition, isSecret bool) string {
	if isSecret {
		return "••••"
	}
	if def.DefaultParameterValue.Value != nil {
		raw := formatDisplayParamValue(fmt.Sprint(def.DefaultParameterValue.Value))
		if raw != "" {
			return raw
		}
	}
	if len(def.Choices) > 0 {
		return formatDisplayParamValue(def.Choices[0])
	}
	return ""
}

func formatDisplayParamValue(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", " ")
	raw = strings.ReplaceAll(raw, "\n", " ")
	raw = util.SanitizeDisplayText(raw)
	return strings.TrimSpace(raw)
}

func hasJobParams(job *gojenkins.Job) bool {
	if job == nil || job.GetDetails() == nil {
		return false
	}
	for _, prop := range job.GetDetails().Property {
		for _, def := range prop.ParameterDefinitions {
			if strings.TrimSpace(def.Name) != "" {
				return true
			}
		}
	}
	return false
}

func resolveDisplayParams(
	selected *gojenkins.PipelineRun,
	jobDefaults []jobParamInsight,
	rp runParamsState,
) ([]jobParamInsight, paramsSource, string) {
	if selected != nil && selected.ID != "" && selected.ID != queuedRunID {
		if runParams, ok := rp.byRun[selected.ID]; ok {
			return annotateRunParams(runParams, jobDefaults), paramsSourceRun, selected.ID
		}
		if len(jobDefaults) > 0 && (rp.loadingBatch || rp.loadingRunID == selected.ID) {
			return nil, paramsSourceLoading, selected.ID
		}
	}
	if len(jobDefaults) > 0 {
		return jobDefaults, paramsSourceDefaults, ""
	}
	return nil, paramsSourceNone, ""
}

func annotateRunParams(runParams, jobDefaults []jobParamInsight) []jobParamInsight {
	if len(runParams) == 0 {
		return nil
	}
	defaultsByName := make(map[string]jobParamInsight, len(jobDefaults))
	for _, d := range jobDefaults {
		defaultsByName[d.name] = d
	}
	out := make([]jobParamInsight, len(runParams))
	for i, p := range runParams {
		def, hasDef := defaultsByName[p.name]
		if hasDef && def.isSecret {
			p.isSecret = true
			p.defaultValue = "••••"
		}
		if !p.isSecret && hasDef && p.rawValue != def.rawValue {
			p.isModified = true
		}
		out[i] = p
	}
	return out
}

type buildParamPayload struct {
	Class string `json:"_class"`
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type buildActionPayload struct {
	Parameters []buildParamPayload `json:"parameters"`
}

type singleBuildParamsResponse struct {
	Number  int64                `json:"number"`
	Actions []buildActionPayload `json:"actions"`
}

type recentBuildsParamsResponse struct {
	Builds []singleBuildParamsResponse `json:"builds"`
}

func parseBuildActionParams(actions []buildActionPayload) []jobParamInsight {
	var params []jobParamInsight
	for _, action := range actions {
		for _, p := range action.Parameters {
			name := strings.TrimSpace(util.SanitizeDisplayText(p.Name))
			if name == "" {
				continue
			}
			isSecret := isSecretParamType(p.Class)
			rawVal := ""
			if !isSecret && p.Value != nil {
				rawVal = fmt.Sprint(p.Value)
			}
			val := formatRawParamValue(p.Value, isSecret)
			params = append(params, jobParamInsight{
				name:         name,
				defaultValue: val,
				rawValue:     rawVal,
				isSecret:     isSecret,
			})
		}
	}
	return params
}

func formatRawParamValue(value any, isSecret bool) string {
	if isSecret {
		return "••••"
	}
	if value == nil {
		return ""
	}
	return formatDisplayParamValue(fmt.Sprint(value))
}

func fetchRecentRunParams(ctx cc.Context, jenkins *gojenkins.Jenkins, jobBase string) (map[string][]jobParamInsight, error) {
	if jenkins == nil || jenkins.Requester == nil || jobBase == "" {
		return nil, errors.New("jenkins requester unavailable")
	}
	var payload recentBuildsParamsResponse
	resp, err := jenkins.Requester.GetJSON(ctx, jobBase, &payload, map[string]string{"tree": recentBuildParamsTree})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty response from Jenkins")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(strconv.Itoa(resp.StatusCode))
	}
	out := make(map[string][]jobParamInsight, len(payload.Builds))
	for _, b := range payload.Builds {
		if b.Number <= 0 {
			continue
		}
		out[strconv.FormatInt(b.Number, 10)] = parseBuildActionParams(b.Actions)
	}
	return out, nil
}

func fetchSingleRunParams(ctx cc.Context, jenkins *gojenkins.Jenkins, jobBase, runID string) ([]jobParamInsight, error) {
	if jenkins == nil || jenkins.Requester == nil || jobBase == "" || runID == "" {
		return nil, errors.New("jenkins requester unavailable")
	}
	var payload singleBuildParamsResponse
	endpoint := strings.TrimRight(jobBase, "/") + "/" + runID
	resp, err := jenkins.Requester.GetJSON(ctx, endpoint, &payload, map[string]string{"tree": singleBuildParamsTree})
	if resp != nil {
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			return nil, &httpStatusError{code: resp.StatusCode}
		}
	}
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty response from Jenkins")
	}
	if payload.Number <= 0 || strconv.FormatInt(payload.Number, 10) != runID {
		return nil, errors.New("unexpected build number in Jenkins response")
	}
	return parseBuildActionParams(payload.Actions), nil
}

type httpStatusError struct {
	code int
}

func (e *httpStatusError) Error() string {
	return strconv.Itoa(e.code)
}

func isPermanentParamFetchErr(err error) bool {
	var statusErr *httpStatusError
	if errors.As(err, &statusErr) {
		return statusErr.code == http.StatusNotFound || statusErr.code == http.StatusGone
	}
	return false
}

func (p *insightsPane) render(
	runs []*gojenkins.PipelineRun,
	runsRev uint64,
	selected *gojenkins.PipelineRun,
	job *gojenkins.Job,
	rp runParamsState,
) string {
	if p.wHeight <= 0 {
		return ""
	}
	t := styles.GetTheme()
	width := max(4, p.wWidth)
	innerW := width - 2
	innerH := max(1, p.wHeight-2)
	contentW := max(1, innerW-2) // 1-space left & right margin inside frame

	if !p.historyOK || p.historyRev != runsRev {
		p.history = computeJobHistory(runs)
		p.historyRev = runsRev
		p.historyOK = true
	}
	ins := attachJobSelectionAndParams(p.history, selected, job, rp)

	rightLabel := ""
	if ins.totalRuns > 0 {
		if ins.totalRuns == 1 {
			rightLabel = t.S().Base.Foreground(t.SubtleText).Render("last 1")
		} else {
			rightLabel = t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("last %d", ins.totalRuns))
		}
	}

	lines := renderInsightsLines(ins, contentW, innerH, t)
	for i := range lines {
		lines[i] = " " + ansi.Truncate(lines[i], contentW, "…")
	}

	return block.RenderFrame(block.FrameOpts{
		Title:  "insights",
		Right:  rightLabel,
		Width:  width,
		Height: p.wHeight,
		Active: false,
	}, strings.Join(lines, "\n"))
}

func renderInsightsLines(ins jobInsights, width, height int, t *styles.Theme) []string {
	if height <= 0 {
		return nil
	}
	lines := make([]string, 0, height)
	add := func(line string) {
		if len(lines) < height {
			lines = append(lines, line)
		}
	}
	remaining := func() int {
		return height - len(lines)
	}

	// 1. Overview: Pass rate + Streak, Duration sparkline + avg (+ min/max when room).
	add(renderPassRateLine(ins, width, t))
	if remaining() > 0 {
		add(renderDurationLine(ins, width, t))
	}
	if remaining() >= 14 && ins.durSamples >= 2 && ins.minDurMs != ins.maxDurMs {
		add(renderDurationRangeLine(ins, width, t))
	}

	// 2. Selected build summary.
	if ins.selected != nil && remaining() >= 3 {
		if remaining() >= 4 {
			add("")
		}
		sel := ins.selected
		add(renderSelectedHeaderLine(sel, width, t))

		if sel.highlightKind != highlightNone && remaining() > 0 {
			add(renderSelectedHighlightLine(sel, width, t))
		}
		if remaining() > 0 {
			if durLine := renderSelectedDurationLine(sel, width, t); durLine != "" {
				add(durLine)
			}
		}
		if len(sel.nodes) > 0 && remaining() >= 6 {
			add(renderSelectedNodesLine(sel, width, t))
		}
	}

	// Count how many trailing sections we have so we can budget rows fairly.
	hasFailing := len(ins.failingStages) > 0
	hasSlowest := len(ins.slowestStages) > 0
	hasParams := ins.paramsSource != paramsSourceNone

	// 3. Top failing stages (highest operational signal when failures exist).
	if hasFailing && remaining() >= 3 {
		add("")
		add(renderSectionHeading("Top failing stages", "", width, t))
		laterSections := 0
		if hasSlowest {
			laterSections++
		}
		if hasParams {
			laterSections++
		}
		reserve := trailingSectionReserve(remaining(), laterSections)
		maxRows := clampInt(remaining()-reserve, 1, min(4, len(ins.failingStages)))
		for i := range maxRows {
			add(renderFailingStageLine(ins.failingStages[i], width, t))
		}
	}

	// 4. Slowest stages (avg duration across the window).
	if hasSlowest && remaining() >= 3 {
		add("")
		add(renderSectionHeading("Slowest stages (avg)", "", width, t))
		laterSections := 0
		if hasParams {
			laterSections = 1
		}
		reserve := trailingSectionReserve(remaining(), laterSections)
		maxRows := clampInt(remaining()-reserve, 1, min(4, len(ins.slowestStages)))
		maxAvg := ins.slowestStages[0].avgDurationMs
		for i := range maxRows {
			add(renderSlowestStageLine(ins.slowestStages[i], maxAvg, width, t))
		}
	}

	// 5. Parameters (actual values for the selected run, or job defaults fallback).
	if hasParams && remaining() >= 3 {
		add("")
		heading, rightNote := paramsSectionHeading(ins, t)
		add(renderSectionHeading(heading, rightNote, width, t))
		avail := remaining()
		switch {
		case ins.paramsSource == paramsSourceLoading:
			add(t.S().Base.Foreground(t.SubtleText).Italic(true).Render(" Loading…"))
		case len(ins.params) == 0:
			add(t.S().Base.Foreground(t.SubtleText).Italic(true).Render(" None used"))
		case len(ins.params) <= avail:
			for i := range ins.params {
				add(renderParamLine(ins.params[i], width, t))
			}
		default:
			for _, line := range renderPackedParamsLines(ins.params, width, avail, t) {
				add(line)
			}
		}
	}

	return lines
}

// trailingSectionReserve reserves rows for later trailing sections (each
// needing at least 3 rows: blank line + heading + 1 result) before allocating
// extra rows to the current section.
func trailingSectionReserve(rem, laterSections int) int {
	if laterSections <= 0 {
		return 0
	}
	if rem >= 1+4*laterSections {
		return 4 * laterSections
	}
	if rem >= 1+3*laterSections {
		return 3 * laterSections
	}
	if laterSections > 1 && rem >= 4 {
		return 3
	}
	return 0
}

func renderPassRateLine(ins jobInsights, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)

	var left string
	if !ins.hasPassRate {
		left = subtle.Render("Pass rate ") + t.S().Base.Foreground(t.Grey).Render("—")
	} else {
		pct := t.S().Base.Foreground(healthScoreColor(int64(ins.passRate), t)).Bold(true).
			Render(fmt.Sprintf("%d%%", ins.passRate))
		breakdown := formatOutcomeBreakdown(ins, t)
		label := "Pass rate "
		if width < 30 {
			label = "Pass "
		}
		left = subtle.Render(label) + pct
		if breakdown != "" {
			candidate := left + " " + breakdown
			streakW := 0
			if ins.streakCount > 0 {
				streakW = ansi.StringWidth(renderStreakBadge(ins, t)) + 2
			}
			if ansi.StringWidth(candidate)+streakW <= width {
				left = candidate
			}
		}
	}

	right := renderStreakBadge(ins, t)
	return alignLeftRight(left, right, width)
}

func formatOutcomeBreakdown(ins jobInsights, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	parts := make([]string, 0, 3)
	if ins.passedCount > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Success).Render(fmt.Sprintf("%d✓", ins.passedCount)))
	}
	if ins.failedCount > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Error).Render(fmt.Sprintf("%d✗", ins.failedCount)))
	}
	if ins.unstableCount > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Warning).Render(fmt.Sprintf("%d!", ins.unstableCount)))
	}
	if ins.abortedCount > 0 && len(parts) < 3 {
		parts = append(parts, t.S().Base.Foreground(t.Grey).Render(fmt.Sprintf("%d⊘", ins.abortedCount)))
	}
	if len(parts) == 0 {
		return ""
	}
	return subtle.Render("(") + strings.Join(parts, subtle.Render(" ")) + subtle.Render(")")
}

func renderStreakBadge(ins jobInsights, t *styles.Theme) string {
	if ins.streakCount <= 0 {
		return ""
	}
	subtle := t.S().Base.Foreground(t.SubtleText)
	var val string
	switch ins.streakOutcome {
	case buildstatus.OutcomeSuccess:
		val = t.S().Base.Foreground(t.Success).Bold(true).Render(fmt.Sprintf("%d✓", ins.streakCount))
	case buildstatus.OutcomeFailure:
		val = t.S().Base.Foreground(t.Error).Bold(true).Render(fmt.Sprintf("%d✗", ins.streakCount))
	case buildstatus.OutcomeUnstable:
		val = t.S().Base.Foreground(t.Warning).Bold(true).Render(fmt.Sprintf("%d!", ins.streakCount))
	default:
		val = t.S().Base.Foreground(t.Grey).Render(fmt.Sprintf("%d⊘", ins.streakCount))
	}
	return subtle.Render("Streak ") + val
}

func renderDurationLine(ins jobInsights, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	label := "Duration  "
	if width < 30 {
		label = "Dur "
	}
	if len(ins.sparkPoints) == 0 || ins.avgDurMs <= 0 {
		return subtle.Render(label) + t.S().Base.Foreground(t.Grey).Render("—")
	}

	avgPart := subtle.Render("avg ") + t.S().Base.Foreground(t.FgBase).Render(util.FormatCompactDuration(ins.avgDurMs))
	maxBars := max(3, width-ansi.StringWidth(label)-ansi.StringWidth(avgPart)-2)
	spark := renderSparkline(ins.sparkPoints, maxBars, t)
	return alignLeftRight(subtle.Render(label)+spark, avgPart, width)
}

func renderDurationRangeLine(ins jobInsights, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	fg := t.S().Base.Foreground(t.FgBase)
	left := subtle.Render("Range     ") +
		subtle.Render("min ") + fg.Render(util.FormatCompactDuration(ins.minDurMs)) +
		subtle.Render(" · max ") + fg.Render(util.FormatCompactDuration(ins.maxDurMs))
	return ansi.Truncate(left, width, "…")
}

func renderSparkline(points []sparkPoint, maxBars int, t *styles.Theme) string {
	if len(points) == 0 || maxBars <= 0 {
		return ""
	}
	if len(points) > maxBars {
		points = points[len(points)-maxBars:]
	}
	minD, maxD := points[0].durationMs, points[0].durationMs
	for i := 1; i < len(points); i++ {
		if points[i].durationMs < minD {
			minD = points[i].durationMs
		}
		if points[i].durationMs > maxD {
			maxD = points[i].durationMs
		}
	}

	var b strings.Builder
	for i := range points {
		pt := points[i]
		level := 3 // mid height when all samples have equal duration
		if maxD > minD {
			level = int((pt.durationMs - minD) * int64(len(sparkBlocks)-1) / (maxD - minD))
			level = clampInt(level, 0, len(sparkBlocks)-1)
		}
		glyph := string(sparkBlocks[level])
		b.WriteString(sparkBarStyle(pt.status, pt.endTime, t).Render(glyph))
	}
	return b.String()
}

func sparkBarStyle(status buildstatus.PipelineStatus, endTime int64, t *styles.Theme) interface{ Render(...string) string } {
	activity := status.Activity(endTime)
	outcome := status.Outcome()
	switch {
	case activity == buildstatus.ActivityRunning:
		return t.S().Base.Foreground(t.Running)
	case activity == buildstatus.ActivityPaused, outcome == buildstatus.OutcomeUnstable:
		return t.S().Base.Foreground(t.Warning)
	case outcome == buildstatus.OutcomeFailure:
		return t.S().Base.Foreground(t.Error)
	case outcome == buildstatus.OutcomeSuccess:
		return t.S().Base.Foreground(t.Success)
	default:
		return t.S().Base.Foreground(t.Grey)
	}
}

func renderSectionHeading(title, right string, width int, t *styles.Theme) string {
	heading := t.S().Base.Foreground(t.SubtleText).Bold(true).Render(title)
	if right == "" {
		return ansi.Truncate(heading, width, "…")
	}
	return alignLeftRight(heading, right, width)
}

func renderSelectedHeaderLine(sel *selectedBuildInsight, width int, t *styles.Theme) string {
	idLabel := "#" + sel.runID
	if sel.runID == queuedRunID {
		idLabel = "queued"
	}
	left := t.S().Base.Foreground(t.FgBase).Bold(true).Render("Selected " + idLabel)
	if sel.hasArtifacts {
		left += " " + t.S().Base.Foreground(t.Info).Render(styles.AttachmentIcon)
	}
	right := renderStatusLabel(sel.status, sel.endTime, t)
	return alignLeftRight(left, right, width)
}

func renderStatusLabel(status buildstatus.PipelineStatus, endTime int64, t *styles.Theme) string {
	label := status.Label()
	activity := status.Activity(endTime)
	outcome := status.Outcome()
	switch {
	case activity == buildstatus.ActivityRunning:
		return t.S().Base.Foreground(t.Running).Bold(true).Render(label)
	case activity == buildstatus.ActivityPaused, outcome == buildstatus.OutcomeUnstable:
		return t.S().Base.Foreground(t.Warning).Bold(true).Render(label)
	case outcome == buildstatus.OutcomeFailure:
		return t.S().Base.Foreground(t.Error).Bold(true).Render(label)
	case outcome == buildstatus.OutcomeSuccess:
		return t.S().Base.Foreground(t.Success).Bold(true).Render(label)
	default:
		return t.S().Base.Foreground(t.Grey).Render(label)
	}
}

func renderSelectedHighlightLine(sel *selectedBuildInsight, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	prefix := fmt.Sprintf(" %-9s ", sel.highlightLabel)
	avail := max(1, width-ansi.StringWidth(prefix))
	safeVal := util.SanitizeDisplayText(sel.highlightValue)

	var val string
	switch sel.highlightKind {
	case highlightFailed:
		val = t.S().Base.Foreground(t.Error).Render(ansi.Truncate(safeVal, avail, "…"))
	case highlightUnstable, highlightPaused:
		val = t.S().Base.Foreground(t.Warning).Render(ansi.Truncate(safeVal, avail, "…"))
	case highlightRunning:
		val = t.S().Base.Foreground(t.Running).Render(ansi.Truncate(safeVal, avail, "…"))
	case highlightSlowest:
		durSuffix := ""
		if sel.highlightDurMs > 0 {
			durSuffix = " (" + util.FormatCompactDuration(sel.highlightDurMs) + ")"
		}
		nameAvail := max(1, avail-ansi.StringWidth(durSuffix))
		namePart := t.S().Base.Foreground(t.FgBase).Render(ansi.Truncate(safeVal, nameAvail, "…"))
		val = namePart + subtle.Render(durSuffix)
	}
	return subtle.Render(prefix) + val
}

func renderSelectedDurationLine(sel *selectedBuildInsight, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	right := formatSelectedStageSummary(sel, t)
	var left string
	if sel.durationMs > 0 {
		durStr := t.S().Base.Foreground(t.FgBase).Render(util.FormatCompactDuration(sel.durationMs))
		base := subtle.Render(" Duration  ") + durStr
		left = base
		if sel.hasAvgDelta {
			avgMs := sel.durationMs - sel.avgDeltaMs
			withLabel := base + " " + formatDurationDelta(sel.avgDeltaMs, avgMs, true, t)
			rightReserve := 0
			if right != "" {
				rightReserve = ansi.StringWidth(right) + 1
			}
			if ansi.StringWidth(withLabel)+rightReserve <= width {
				left = withLabel
			} else {
				left = base + " " + formatDurationDelta(sel.avgDeltaMs, avgMs, false, t)
			}
		}
	}

	if left == "" && right == "" {
		return ""
	}
	if left == "" {
		return subtle.Render(" Stages    ") + right
	}
	if right == "" {
		return ansi.Truncate(left, width, "…")
	}
	return alignLeftRight(left, right, width)
}

func formatDurationDelta(deltaMs, avgMs int64, includeVsAvg bool, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	absDelta := deltaMs
	if absDelta < 0 {
		absDelta = -absDelta
	}
	if absDelta < 1000 {
		return subtle.Render("(~avg)")
	}
	sign := "+"
	if deltaMs < 0 {
		sign = "-"
	}
	suffix := ""
	if includeVsAvg {
		suffix = " vs avg"
	}
	text := fmt.Sprintf("(%s%s%s)", sign, util.FormatCompactDuration(absDelta), suffix)
	switch {
	case avgMs > 0 && deltaMs < 0 && absDelta*100/avgMs >= 15:
		return t.S().Base.Foreground(t.Success).Render(text)
	case avgMs > 0 && deltaMs > 0 && absDelta*100/avgMs >= 15:
		return t.S().Base.Foreground(t.Warning).Render(text)
	default:
		return subtle.Render(text)
	}
}

func formatSelectedStageSummary(sel *selectedBuildInsight, t *styles.Theme) string {
	if sel.totalStages == 0 {
		return ""
	}
	parts := make([]string, 0, 3)
	if sel.passedStages > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Success).Render(fmt.Sprintf("%d✓", sel.passedStages)))
	}
	if sel.failedStages > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Error).Render(fmt.Sprintf("%d✗", sel.failedStages)))
	}
	if sel.unstableStages > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Warning).Render(fmt.Sprintf("%d!", sel.unstableStages)))
	}
	if sel.runningStages > 0 {
		parts = append(parts, t.S().Base.Foreground(t.Running).Render(fmt.Sprintf("%d◐", sel.runningStages)))
	}
	if sel.skippedStages > 0 && len(parts) < 3 {
		parts = append(parts, t.S().Base.Foreground(t.Grey).Render(fmt.Sprintf("%d○", sel.skippedStages)))
	}
	return strings.Join(parts, " ")
}

func renderSelectedNodesLine(sel *selectedBuildInsight, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	label := " Node      "
	if len(sel.nodes) > 1 {
		label = " Nodes     "
	}
	joined := util.SanitizeDisplayText(strings.Join(sel.nodes, ", "))
	avail := max(1, width-ansi.StringWidth(label))
	return subtle.Render(label) + t.S().Base.Foreground(t.FgBase).Render(ansi.Truncate(joined, avail, "…"))
}

func renderFailingStageLine(stat stageFailureStat, width int, t *styles.Theme) string {
	icon := t.S().Base.Foreground(t.Error).Render("✗")
	if stat.unstable {
		icon = t.S().Base.Foreground(t.Warning).Render("!")
	}
	right := t.S().Base.Foreground(t.SubtleText).Render(fmt.Sprintf("%d/%d", stat.failCount, stat.runCount))
	rightW := ansi.StringWidth(right)
	nameAvail := max(1, width-3-rightW-1) // " " + icon + " " + name + " " + right
	name := t.S().Base.Foreground(t.FgBase).Render(ansi.Truncate(util.SanitizeDisplayText(stat.name), nameAvail, "…"))
	return alignLeftRight(" "+icon+" "+name, right, width)
}

func renderSlowestStageLine(stat stageDurationStat, maxAvgMs int64, width int, t *styles.Theme) string {
	durStr := util.FormatCompactDuration(stat.avgDurationMs)
	durPadded := strings.Repeat(" ", max(0, 6-ansi.StringWidth(durStr))) + durStr
	durRendered := t.S().Base.Foreground(t.SubtleText).Render(durPadded)

	right := durRendered
	if width >= 30 && maxAvgMs > 0 {
		const barW = 5
		filled := clampInt(int((stat.avgDurationMs*barW+maxAvgMs/2)/maxAvgMs), 1, barW)
		bar := t.S().Base.Foreground(t.Info).Render(strings.Repeat("█", filled)) +
			t.S().Base.Foreground(t.FaintBorder).Render(strings.Repeat("░", barW-filled))
		right = bar + " " + durRendered
	}

	rightW := ansi.StringWidth(right)
	nameAvail := max(1, width-1-rightW-2)
	name := t.S().Base.Foreground(t.FgBase).Render(ansi.Truncate(util.SanitizeDisplayText(stat.name), nameAvail, "…"))
	return alignLeftRight(" "+name, right, width)
}

func paramsSectionHeading(ins jobInsights, t *styles.Theme) (title, right string) {
	subtle := t.S().Base.Foreground(t.SubtleText)
	switch ins.paramsSource {
	case paramsSourceRun:
		if len(ins.params) > 0 {
			right = subtle.Render(fmt.Sprintf("%d", len(ins.params)))
		}
		return fmt.Sprintf("Parameters (#%s)", ins.paramsRunID), right
	case paramsSourceLoading:
		return fmt.Sprintf("Parameters (#%s)", ins.paramsRunID), ""
	default:
		return fmt.Sprintf("Parameters (%d)", len(ins.params)), subtle.Render("defaults")
	}
}

func paramValueStyle(param jobParamInsight, t *styles.Theme) interface{ Render(...string) string } {
	switch {
	case param.isSecret:
		return t.S().Base.Foreground(t.Grey)
	case param.isModified:
		return t.S().Base.Foreground(t.Warning).Bold(true)
	default:
		return t.S().Base.Foreground(t.Info)
	}
}

func renderParamLine(param jobParamInsight, width int, t *styles.Theme) string {
	subtle := t.S().Base.Foreground(t.SubtleText)
	safeName := util.SanitizeDisplayText(param.name)
	safeVal := util.SanitizeDisplayText(param.defaultValue)
	if safeVal == "" && !param.isModified {
		return " " + t.S().Base.Foreground(t.FgBase).Render(ansi.Truncate(safeName, max(1, width-1), "…"))
	}
	if safeVal == "" {
		safeVal = `""`
	}
	nameMax := max(1, width/2)
	namePart := t.S().Base.Foreground(t.FgBase).Render(ansi.Truncate(safeName, nameMax, "…"))
	sep := subtle.Render(" = ")
	valAvail := max(1, width-1-ansi.StringWidth(namePart)-3)
	valPart := paramValueStyle(param, t).Render(ansi.Truncate(safeVal, valAvail, "…"))
	return " " + namePart + sep + valPart
}

func renderPackedParamsLines(params []jobParamInsight, width, maxLines int, t *styles.Theme) []string {
	if len(params) == 0 || maxLines <= 0 {
		return nil
	}
	subtle := t.S().Base.Foreground(t.SubtleText)
	fg := t.S().Base.Foreground(t.FgBase)
	sep := subtle.Render(" · ")
	const sepW = 3

	formatChunk := func(p jobParamInsight) string {
		safeName := util.SanitizeDisplayText(p.name)
		safeVal := util.SanitizeDisplayText(p.defaultValue)
		if safeVal == "" && !p.isModified {
			return fg.Render(safeName)
		}
		if safeVal == "" {
			safeVal = `""`
		}
		return fg.Render(safeName) + subtle.Render("=") + paramValueStyle(p, t).Render(safeVal)
	}

	lines := make([]string, 0, maxLines)
	idx := 0
	for len(lines) < maxLines && idx < len(params) {
		isLastLine := len(lines) == maxLines-1
		var b strings.Builder
		b.WriteString(" ")
		used := 1
		onLine := 0
		for idx < len(params) {
			chunk := formatChunk(params[idx])
			chunkW := ansi.StringWidth(chunk)
			need := chunkW
			if onLine > 0 {
				need += sepW
			}
			// On the last available line, reserve space for " +N" if more params remain.
			moreReserve := 0
			if isLastLine && idx+1 < len(params) {
				moreReserve = len(fmt.Sprintf(" +%d", len(params)-(idx+1)))
			}
			if onLine > 0 && used+need+moreReserve > width {
				break
			}
			if onLine == 0 && isLastLine && moreReserve > 0 && used+chunkW+moreReserve > width {
				maxChunkW := max(1, width-used-moreReserve)
				chunk = ansi.Truncate(chunk, maxChunkW, "…")
				chunkW = ansi.StringWidth(chunk)
			}
			if onLine > 0 {
				b.WriteString(sep)
				used += sepW
			}
			b.WriteString(chunk)
			used += chunkW
			onLine++
			idx++
		}
		if isLastLine && idx < len(params) {
			more := subtle.Render(fmt.Sprintf(" +%d", len(params)-idx))
			if used+ansi.StringWidth(more) <= width {
				b.WriteString(more)
			}
		}
		lines = append(lines, ansi.Truncate(b.String(), width, "…"))
	}
	return lines
}

func alignLeftRight(left, right string, width int) string {
	if right == "" {
		return ansi.Truncate(left, width, "…")
	}
	rightW := ansi.StringWidth(right)
	if rightW >= width {
		return ansi.Truncate(right, width, "…")
	}
	leftMax := max(0, width-rightW-1)
	if ansi.StringWidth(left) > leftMax {
		left = ansi.Truncate(left, leftMax, "…")
	}
	gap := max(1, width-ansi.StringWidth(left)-rightW)
	return left + strings.Repeat(" ", gap) + right
}
