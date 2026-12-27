package core

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/atm1020/gojenkins"
	"github.com/atm1020/jenktui/src/buildstatus"
)

const (
	// LogSourceProgressiveHTML indicates lines came from Jenkins' node-annotated
	// /logText/progressiveHtml endpoint.
	LogSourceProgressiveHTML = "progressive_html"
	// LogSourceConsoleText indicates lines came from plain /consoleText.
	LogSourceConsoleText = "console_text"

	// OutsideRegionPreStage labels lines before the first pipeline stage.
	OutsideRegionPreStage = "pre_stage"
	// OutsideRegionBetweenStages labels lines outside any stage between the first
	// and last stage lines.
	OutsideRegionBetweenStages = "between_stages"
	// OutsideRegionPostStage labels lines after the last pipeline stage.
	OutsideRegionPostStage = "post_stage"

	// DefaultSearchContext is the default number of lines before and after each match.
	DefaultSearchContext = 2
	// MaxSearchContext bounds --context so JSON output stays manageable.
	MaxSearchContext = 20
	// DefaultMaxMatches is the default cap on returned search matches.
	DefaultMaxMatches = 100
	// MaxSearchMatches bounds --max-matches.
	MaxSearchMatches = 1000

	maxLogResponseBytes = 64 * 1024 * 1024
	maxHTMLTagLen       = 64 * 1024
)

// LogLine is a single plain-text line from a build's full console log.
type LogLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}

// LogSearchOptions configures SearchBuildLog.
type LogSearchOptions struct {
	Query           string
	Regex           bool
	CaseInsensitive bool
	Context         int
	MaxMatches      int
}

// LogSearchMatch is a single matching line with surrounding context and optional
// owning stage metadata.
type LogSearchMatch struct {
	Line      int       `json:"line"`
	Text      string    `json:"text"`
	StageID   string    `json:"stage_id,omitempty"`
	StageName string    `json:"stage_name,omitempty"`
	Before    []LogLine `json:"before,omitempty"`
	After     []LogLine `json:"after,omitempty"`
}

// LogSearchResult holds the full outcome of SearchBuildLog.
type LogSearchResult struct {
	JobName         string           `json:"job"`
	JobURL          string           `json:"job_url,omitempty"`
	BuildID         string           `json:"build_id"`
	Source          string           `json:"source"`
	TotalLines      int              `json:"total_lines"`
	Query           string           `json:"query"`
	Regex           bool             `json:"regex"`
	CaseInsensitive bool             `json:"ignore_case"`
	Context         int              `json:"context"`
	Truncated       bool             `json:"truncated"`
	Matches         []LogSearchMatch `json:"matches"`
}

// StageSummary describes a pipeline stage returned by Jenkins wfapi.
type StageSummary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	StartTime int64  `json:"start_time,omitempty"`
	Duration  int64  `json:"duration,omitempty"`
}

// StageLogResult holds the log lines for a single pipeline stage (commonly the
// failed stage) along with any failed stages reported for the build.
type StageLogResult struct {
	JobName      string         `json:"job"`
	JobURL       string         `json:"job_url,omitempty"`
	BuildID      string         `json:"build_id"`
	BuildStatus  string         `json:"build_status,omitempty"`
	Source       string         `json:"source"`
	TotalLines   int            `json:"total_lines"`
	Stage        StageSummary   `json:"stage"`
	FailedStages []StageSummary `json:"failed_stages,omitempty"`
	Lines        []LogLine      `json:"lines"`
}

// OutsideLogRegion groups contiguous outside-of-stage lines under a region label.
type OutsideLogRegion struct {
	Region    string    `json:"region"`
	StartLine int       `json:"start_line"`
	EndLine   int       `json:"end_line"`
	Lines     []LogLine `json:"lines"`
}

// OutsideLogResult holds all log lines that do not belong to any pipeline stage.
type OutsideLogResult struct {
	JobName      string             `json:"job"`
	JobURL       string             `json:"job_url,omitempty"`
	BuildID      string             `json:"build_id"`
	Source       string             `json:"source"`
	TotalLines   int                `json:"total_lines"`
	OutsideLines int                `json:"outside_lines"`
	Regions      []OutsideLogRegion `json:"regions"`
}

// indexedBuildLog holds plain-text lines plus per-line stage ownership.
type indexedBuildLog struct {
	Source     string
	Lines      []string
	LineStages [][]string // 0-based index corresponding to Lines[i]; holds enclosing stage IDs
}

type buildTarget struct {
	jobName string
	jobURL  string
	buildID string
	base    string
}

func (s *Service) resolveBuildTarget(ctx context.Context, jobURL, buildID string) (buildTarget, error) {
	rawID := strings.TrimPrefix(strings.TrimSpace(buildID), "#")
	number, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil || number <= 0 {
		return buildTarget{}, &StepError{Step: StepParseBuildID, Err: fmt.Errorf("invalid build number %q", buildID)}
	}
	job, err := s.ResolveJob(ctx, jobURL)
	if err != nil {
		return buildTarget{}, &StepError{Step: StepGetJob, Err: err}
	}
	build, err := job.GetBuild(ctx, number)
	if err != nil {
		return buildTarget{}, &StepError{Step: StepGetBuild, Err: err}
	}
	details := job.GetDetails()
	target := buildTarget{
		buildID: strconv.FormatInt(number, 10),
		base:    strings.TrimSuffix(build.Base, "/"),
	}
	if details != nil {
		target.jobName = details.Name
		target.jobURL = details.URL
	}
	return target, nil
}

// SearchBuildLog searches a build's console log for opts.Query and returns
// matching lines with before/after context and stage metadata when available.
func (s *Service) SearchBuildLog(ctx context.Context, jobURL, buildID string, opts LogSearchOptions) (LogSearchResult, error) {
	if opts.Query == "" {
		return LogSearchResult{}, &StepError{Step: StepSearchLog, Err: errors.New("search query cannot be empty")}
	}
	matcher, err := compileLogMatcher(opts)
	if err != nil {
		return LogSearchResult{}, &StepError{Step: StepSearchLog, Err: err}
	}
	ctxLines := min(max(opts.Context, 0), MaxSearchContext)
	maxMatches := opts.MaxMatches
	if maxMatches <= 0 {
		maxMatches = DefaultMaxMatches
	}
	maxMatches = min(maxMatches, MaxSearchMatches)

	target, err := s.resolveBuildTarget(ctx, jobURL, buildID)
	if err != nil {
		return LogSearchResult{}, err
	}

	// Best-effort wfapi stage lookup so matches can include stage names even if
	// the job is a freestyle build without wfapi.
	run, _ := s.fetchPipelineRun(ctx, target.base)
	stages := flattenStages(run)
	stageNames := stageNameMap(stages)

	logData, err := s.fetchIndexedBuildLog(ctx, target.base, stages)
	if err != nil {
		return LogSearchResult{}, &StepError{Step: StepGetLog, Err: err}
	}

	result := LogSearchResult{
		JobName:         target.jobName,
		JobURL:          target.jobURL,
		BuildID:         target.buildID,
		Source:          logData.Source,
		TotalLines:      len(logData.Lines),
		Query:           opts.Query,
		Regex:           opts.Regex,
		CaseInsensitive: opts.CaseInsensitive,
		Context:         ctxLines,
		Matches:         make([]LogSearchMatch, 0),
	}

	for i, lineText := range logData.Lines {
		if !matcher(lineText) {
			continue
		}
		if len(result.Matches) >= maxMatches {
			result.Truncated = true
			break
		}
		match := LogSearchMatch{
			Line: i + 1,
			Text: lineText,
		}
		if i < len(logData.LineStages) && len(logData.LineStages[i]) > 0 {
			stageID := logData.LineStages[i][0]
			match.StageID = stageID
			match.StageName = stageNames[stageID]
		}
		if ctxLines > 0 {
			beforeStart := max(0, i-ctxLines)
			for j := beforeStart; j < i; j++ {
				match.Before = append(match.Before, LogLine{Line: j + 1, Text: logData.Lines[j]})
			}
			afterEnd := min(len(logData.Lines), i+1+ctxLines)
			for j := i + 1; j < afterEnd; j++ {
				match.After = append(match.After, LogLine{Line: j + 1, Text: logData.Lines[j]})
			}
		}
		result.Matches = append(result.Matches, match)
	}
	return result, nil
}

// GetFailedStageLog finds the failed stage of a pipeline build, names it (along
// with all failed stages), and returns its log lines with 1-based line numbers.
func (s *Service) GetFailedStageLog(ctx context.Context, jobURL, buildID string) (StageLogResult, error) {
	target, err := s.resolveBuildTarget(ctx, jobURL, buildID)
	if err != nil {
		return StageLogResult{}, err
	}
	run, err := s.fetchPipelineRun(ctx, target.base)
	if err != nil {
		return StageLogResult{}, &StepError{Step: StepGetStages, Err: err}
	}
	stages := flattenStages(run)
	failed := failedStages(stages)
	if len(failed) == 0 {
		return StageLogResult{}, &StepError{Step: StepGetStages, Err: ErrNoFailedStage}
	}
	selected := failed[0]
	logData, err := s.fetchIndexedBuildLog(ctx, target.base, stages)
	if err != nil {
		return StageLogResult{}, &StepError{Step: StepGetLog, Err: err}
	}
	return StageLogResult{
		JobName:      target.jobName,
		JobURL:       target.jobURL,
		BuildID:      target.buildID,
		BuildStatus:  run.Status,
		Source:       logData.Source,
		TotalLines:   len(logData.Lines),
		Stage:        selected,
		FailedStages: failed,
		Lines:        extractStageLines(logData, selected.ID),
	}, nil
}

// GetStageLog fetches the log lines belonging to the stage matched by selector
// (exact ID, exact name, or case-insensitive name).
func (s *Service) GetStageLog(ctx context.Context, jobURL, buildID, selector string) (StageLogResult, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return StageLogResult{}, &StepError{Step: StepGetStages, Err: ErrStageNotFound}
	}
	target, err := s.resolveBuildTarget(ctx, jobURL, buildID)
	if err != nil {
		return StageLogResult{}, err
	}
	run, err := s.fetchPipelineRun(ctx, target.base)
	if err != nil {
		return StageLogResult{}, &StepError{Step: StepGetStages, Err: err}
	}
	stages := flattenStages(run)
	selected, ok := findStage(stages, selector)
	if !ok {
		return StageLogResult{}, &StepError{Step: StepGetStages, Err: fmt.Errorf("%w: %q", ErrStageNotFound, selector)}
	}
	logData, err := s.fetchIndexedBuildLog(ctx, target.base, stages)
	if err != nil {
		return StageLogResult{}, &StepError{Step: StepGetLog, Err: err}
	}
	return StageLogResult{
		JobName:      target.jobName,
		JobURL:       target.jobURL,
		BuildID:      target.buildID,
		BuildStatus:  run.Status,
		Source:       logData.Source,
		TotalLines:   len(logData.Lines),
		Stage:        selected,
		FailedStages: failedStages(stages),
		Lines:        extractStageLines(logData, selected.ID),
	}, nil
}

// GetOutsideStageLog fetches all log lines that do not belong to any pipeline
// stage, grouped into pre_stage, between_stages, and post_stage regions.
func (s *Service) GetOutsideStageLog(ctx context.Context, jobURL, buildID string) (OutsideLogResult, error) {
	target, err := s.resolveBuildTarget(ctx, jobURL, buildID)
	if err != nil {
		return OutsideLogResult{}, err
	}
	run, _ := s.fetchPipelineRun(ctx, target.base)
	stages := flattenStages(run)
	logData, err := s.fetchIndexedBuildLog(ctx, target.base, stages)
	if err != nil {
		return OutsideLogResult{}, &StepError{Step: StepGetLog, Err: err}
	}
	regions, count := extractOutsideRegions(logData)
	return OutsideLogResult{
		JobName:      target.jobName,
		JobURL:       target.jobURL,
		BuildID:      target.buildID,
		Source:       logData.Source,
		TotalLines:   len(logData.Lines),
		OutsideLines: count,
		Regions:      regions,
	}, nil
}

func compileLogMatcher(opts LogSearchOptions) (func(string) bool, error) {
	if opts.Regex {
		pattern := opts.Query
		if opts.CaseInsensitive {
			pattern = "(?i)" + pattern
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid regex %q: %w", opts.Query, err)
		}
		return re.MatchString, nil
	}
	if opts.CaseInsensitive {
		needle := strings.ToLower(opts.Query)
		return func(line string) bool {
			return strings.Contains(strings.ToLower(line), needle)
		}, nil
	}
	needle := opts.Query
	return func(line string) bool {
		return strings.Contains(line, needle)
	}, nil
}

func (s *Service) fetchPipelineRun(ctx context.Context, buildBase string) (*gojenkins.PipelineRun, error) {
	if s.jenkins == nil || s.jenkins.Requester == nil {
		return nil, ErrNoClient
	}
	body, status, err := s.getBuildEndpoint(ctx, buildBase+"/wfapi", "describe", nil)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("wfapi/describe returned HTTP %d", status)
	}
	var run gojenkins.PipelineRun
	if err := json.Unmarshal(body, &run); err != nil {
		return nil, fmt.Errorf("failed to decode wfapi/describe: %w", err)
	}
	return &run, nil
}

func (s *Service) fetchIndexedBuildLog(ctx context.Context, buildBase string, stages []StageSummary) (indexedBuildLog, error) {
	if s.jenkins == nil || s.jenkins.Requester == nil {
		return indexedBuildLog{}, ErrNoClient
	}
	stageIDs := make(map[string]struct{}, len(stages))
	for _, st := range stages {
		stageIDs[st.ID] = struct{}{}
	}

	if body, status, err := s.getBuildEndpoint(ctx, buildBase+"/logText", "progressiveHtml", map[string]string{"start": "0"}); err == nil && status == http.StatusOK {
		parsed := parseProgressiveHTML(body, stageIDs)
		if parsed.hasNodeTags || len(stages) == 0 {
			return indexedBuildLog{
				Source:     LogSourceProgressiveHTML,
				Lines:      parsed.lines,
				LineStages: parsed.lineStages,
			}, nil
		}
	}

	body, status, err := s.getBuildEndpoint(ctx, buildBase, "consoleText", nil)
	if err != nil {
		return indexedBuildLog{}, err
	}
	if status != http.StatusOK {
		return indexedBuildLog{}, fmt.Errorf("consoleText returned HTTP %d", status)
	}
	lines, lineStages := parsePlainConsoleLog(body, stages)
	return indexedBuildLog{
		Source:     LogSourceConsoleText,
		Lines:      lines,
		LineStages: lineStages,
	}, nil
}

func (s *Service) getBuildEndpoint(ctx context.Context, endpoint, suffix string, query map[string]string) ([]byte, int, error) {
	ar := gojenkins.NewAPIRequest(http.MethodGet, endpoint, nil)
	ar.Suffix = suffix
	ar.SetHeader("Accept", "*/*")
	resp, err := s.jenkins.Requester.Do(ctx, ar, nil, query)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxLogResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(data) > maxLogResponseBytes {
		return nil, resp.StatusCode, fmt.Errorf("response exceeded %d bytes limit", maxLogResponseBytes)
	}
	return data, resp.StatusCode, nil
}

func flattenStages(run *gojenkins.PipelineRun) []StageSummary {
	if run == nil || len(run.Stages) == 0 {
		return nil
	}
	out := make([]StageSummary, 0, len(run.Stages))
	for _, st := range run.Stages {
		out = append(out, StageSummary{
			ID:        st.ID,
			Name:      st.Name,
			Status:    st.Status,
			StartTime: st.StartTime,
			Duration:  st.Duration,
		})
	}
	return out
}

func stageNameMap(stages []StageSummary) map[string]string {
	m := make(map[string]string, len(stages))
	for _, st := range stages {
		m[st.ID] = st.Name
	}
	return m
}

func failedStages(stages []StageSummary) []StageSummary {
	var out []StageSummary
	for _, st := range stages {
		if buildstatus.PipelineStatus(st.Status).Outcome() == buildstatus.OutcomeFailure {
			out = append(out, st)
		}
	}
	return out
}

func findStage(stages []StageSummary, selector string) (StageSummary, bool) {
	for _, st := range stages {
		if st.ID == selector {
			return st, true
		}
	}
	for _, st := range stages {
		if st.Name == selector {
			return st, true
		}
	}
	for _, st := range stages {
		if strings.EqualFold(st.Name, selector) {
			return st, true
		}
	}
	return StageSummary{}, false
}

func extractStageLines(logData indexedBuildLog, stageID string) []LogLine {
	lines := make([]LogLine, 0)
	for i, text := range logData.Lines {
		if i < len(logData.LineStages) && slices.Contains(logData.LineStages[i], stageID) {
			lines = append(lines, LogLine{Line: i + 1, Text: text})
		}
	}
	return lines
}

func extractOutsideRegions(logData indexedBuildLog) ([]OutsideLogRegion, int) {
	firstStage := -1
	lastStage := -1
	for i, stIDs := range logData.LineStages {
		if len(stIDs) > 0 {
			if firstStage < 0 {
				firstStage = i
			}
			lastStage = i
		}
	}

	var pre, mid, post []LogLine
	for i, text := range logData.Lines {
		if i < len(logData.LineStages) && len(logData.LineStages[i]) > 0 {
			continue
		}
		entry := LogLine{Line: i + 1, Text: text}
		switch {
		case firstStage < 0 || i < firstStage:
			pre = append(pre, entry)
		case i > lastStage:
			post = append(post, entry)
		default:
			mid = append(mid, entry)
		}
	}

	regions := make([]OutsideLogRegion, 0, 3)
	appendRegion := func(name string, lines []LogLine) {
		if len(lines) == 0 {
			return
		}
		regions = append(regions, OutsideLogRegion{
			Region:    name,
			StartLine: lines[0].Line,
			EndLine:   lines[len(lines)-1].Line,
			Lines:     lines,
		})
	}
	appendRegion(OutsideRegionPreStage, pre)
	appendRegion(OutsideRegionBetweenStages, mid)
	appendRegion(OutsideRegionPostStage, post)
	return regions, len(pre) + len(mid) + len(post)
}

type htmlNodeMeta struct {
	enclosingID string
	startID     string
	label       string
}

type htmlSpanFrame struct {
	nodeID   string
	isOutput bool
	hidden   bool
}

type parsedHTMLLog struct {
	lines       []string
	lineStages  [][]string
	hasNodeTags bool
}

// parseProgressiveHTML decodes Jenkins /logText/progressiveHtml into plain-text
// lines annotated with enclosing pipeline stage IDs.
func parseProgressiveHTML(body []byte, stageIDs map[string]struct{}) parsedHTMLLog {
	nodes := make(map[string]htmlNodeMeta)
	var stack []htmlSpanFrame
	hiddenDepth := 0
	inTag := false
	hasNodeTags := false
	var tagBuf, lineBuf strings.Builder
	var lineNodeID string
	var lineHasOwner bool
	var lines []string
	var lineNodes []string

	activeSpan := func() string {
		for _, frame := range slices.Backward(stack) {
			if frame.nodeID != "" {
				return frame.nodeID
			}
		}
		return ""
	}

	flushLine := func() {
		plain := strings.TrimSuffix(html.UnescapeString(lineBuf.String()), "\r")
		owner := lineNodeID
		if !lineHasOwner {
			owner = activeSpan()
		}
		lines = append(lines, plain)
		lineNodes = append(lineNodes, owner)
		lineBuf.Reset()
		lineNodeID = ""
		lineHasOwner = false
	}

	processTag := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if len(trimmed) < 2 {
			return
		}
		lower := strings.ToLower(trimmed)
		switch {
		case strings.HasPrefix(lower, "<span"):
			frame := parseSpanTag(trimmed, nodes)
			if frame.nodeID != "" {
				hasNodeTags = true
			}
			if !strings.HasSuffix(trimmed, "/>") {
				stack = append(stack, frame)
				if frame.hidden {
					hiddenDepth++
				}
			}
			if frame.nodeID != "" {
				lineNodeID = frame.nodeID
				lineHasOwner = true
			}
		case strings.HasPrefix(lower, "</span"):
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if top.hidden && hiddenDepth > 0 {
					hiddenDepth--
				}
			}
		}
	}

	for _, b := range body {
		if inTag {
			if tagBuf.Len() < maxHTMLTagLen {
				tagBuf.WriteByte(b)
			}
			if b == '>' {
				processTag(tagBuf.String())
				tagBuf.Reset()
				inTag = false
			}
			continue
		}
		if b == '<' {
			inTag = true
			tagBuf.Reset()
			tagBuf.WriteByte(b)
			continue
		}
		if b == '\n' {
			flushLine()
			continue
		}
		if hiddenDepth == 0 {
			lineBuf.WriteByte(b)
		}
	}
	if lineBuf.Len() > 0 {
		flushLine()
	}

	stagesForNode := make(map[string][]string, len(nodes))
	resolveStages := func(nodeID string) []string {
		if nodeID == "" {
			return nil
		}
		if cached, ok := stagesForNode[nodeID]; ok {
			return cached
		}
		cur := nodeID
		visited := make(map[string]struct{}, 8)
		seen := make(map[string]struct{}, 4)
		var found []string
		addStage := func(id string) {
			if id == "" {
				return
			}
			if _, dup := seen[id]; dup {
				return
			}
			seen[id] = struct{}{}
			found = append(found, id)
		}
		for cur != "" {
			if _, loop := visited[cur]; loop {
				break
			}
			visited[cur] = struct{}{}
			if _, ok := stageIDs[cur]; ok {
				addStage(cur)
			}
			meta, exists := nodes[cur]
			if !exists {
				break
			}
			if len(stageIDs) == 0 && meta.label != "" && !strings.HasPrefix(meta.label, "Branch: ") {
				addStage(cur)
			}
			if meta.startID != "" && meta.startID != cur {
				if _, ok := stageIDs[meta.startID]; ok {
					addStage(meta.startID)
				}
				if meta.enclosingID == "" {
					cur = meta.startID
					continue
				}
			}
			cur = meta.enclosingID
		}
		stagesForNode[nodeID] = found
		return found
	}

	lineStages := make([][]string, len(lineNodes))
	for i, nodeID := range lineNodes {
		lineStages[i] = resolveStages(nodeID)
	}
	return parsedHTMLLog{
		lines:       lines,
		lineStages:  lineStages,
		hasNodeTags: hasNodeTags,
	}
}

func parseSpanTag(tag string, nodes map[string]htmlNodeMeta) htmlSpanFrame {
	hidden := isDisplayNone(extractHTMLAttr(tag, "style"))
	classVal := extractHTMLAttr(tag, "class")
	if classVal == "" {
		return htmlSpanFrame{hidden: hidden}
	}
	if strings.Contains(classVal, "pipeline-new-node") {
		nodeID := extractHTMLAttr(tag, "nodeId")
		if nodeID != "" {
			nodes[nodeID] = htmlNodeMeta{
				enclosingID: extractHTMLAttr(tag, "enclosingId"),
				startID:     extractHTMLAttr(tag, "startId"),
				label:       extractHTMLAttr(tag, "label"),
			}
		}
		return htmlSpanFrame{nodeID: nodeID, isOutput: false, hidden: hidden}
	}
	for cls := range strings.FieldsSeq(classVal) {
		if nodeID, ok := strings.CutPrefix(cls, "pipeline-node-"); ok && nodeID != "" {
			return htmlSpanFrame{nodeID: nodeID, isOutput: true, hidden: hidden}
		}
	}
	return htmlSpanFrame{hidden: hidden}
}

func isDisplayNone(style string) bool {
	if style == "" {
		return false
	}
	for decl := range strings.SplitSeq(style, ";") {
		k, v, ok := strings.Cut(decl, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "display") &&
			strings.EqualFold(strings.TrimSpace(v), "none") {
			return true
		}
	}
	return false
}

func extractHTMLAttr(tag, name string) string {
	lowerTag := strings.ToLower(tag)
	needle := strings.ToLower(name) + "="
	pos := 0
	for {
		i := strings.Index(lowerTag[pos:], needle)
		if i < 0 {
			return ""
		}
		abs := pos + i
		if abs > 0 {
			prev := lowerTag[abs-1]
			if prev != ' ' && prev != '\t' && prev != '\n' && prev != '\r' {
				pos = abs + len(needle)
				continue
			}
		}
		valStart := abs + len(needle)
		if valStart >= len(tag) {
			return ""
		}
		quote := tag[valStart]
		if quote == '"' || quote == '\'' {
			end := strings.IndexByte(tag[valStart+1:], quote)
			if end < 0 {
				return ""
			}
			return html.UnescapeString(tag[valStart+1 : valStart+1+end])
		}
		end := strings.IndexAny(tag[valStart:], " \t\n\r>")
		if end < 0 {
			return html.UnescapeString(tag[valStart:])
		}
		return html.UnescapeString(tag[valStart : valStart+end])
	}
}

// parsePlainConsoleLog is a best-effort fallback that tracks `[Pipeline] { (<Name>)`
// and `[Pipeline] // stage` markers in plain /consoleText.
func parsePlainConsoleLog(body []byte, stages []StageSummary) ([]string, [][]string) {
	nameToIDs := make(map[string][]string, len(stages))
	for _, st := range stages {
		nameToIDs[st.Name] = append(nameToIDs[st.Name], st.ID)
	}
	nameCursor := make(map[string]int, len(stages))

	var lines []string
	var lineStages [][]string
	var stageStack []string

	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		trimmed := strings.TrimSpace(line)

		if rest, ok := strings.CutPrefix(trimmed, "[Pipeline] { ("); ok && strings.HasSuffix(rest, ")") {
			name := strings.TrimSuffix(rest, ")")
			if ids := nameToIDs[name]; len(ids) > 0 {
				idx := nameCursor[name]
				if idx < len(ids) {
					nameCursor[name] = idx + 1
					stageStack = append(stageStack, ids[idx])
				} else {
					stageStack = append(stageStack, ids[len(ids)-1])
				}
			}
			lines = append(lines, line)
			if len(stageStack) > 0 {
				lineStages = append(lineStages, slices.Clone(stageStack))
			} else {
				lineStages = append(lineStages, nil)
			}
			continue
		}

		if strings.HasPrefix(trimmed, "[Pipeline] // stage") {
			lines = append(lines, line)
			if len(stageStack) > 0 {
				lineStages = append(lineStages, slices.Clone(stageStack))
				stageStack = stageStack[:len(stageStack)-1]
			} else {
				lineStages = append(lineStages, nil)
			}
			continue
		}

		lines = append(lines, line)
		if len(stageStack) > 0 {
			lineStages = append(lineStages, slices.Clone(stageStack))
		} else {
			lineStages = append(lineStages, nil)
		}
	}
	return lines, lineStages
}
