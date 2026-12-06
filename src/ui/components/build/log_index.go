package build

import (
	"bufio"
	stdctx "context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/log/v2"
	"github.com/atm1020/gojenkins"
	"github.com/atm1020/jenktui/src/ui/components/logviewer"
)

const (
	// maxLogLineBytes bounds unfinished line buffers during progressive log
	// ingestion so an external stream without newlines cannot grow memory
	// without limit.
	maxLogLineBytes = 4 * 1024 * 1024
	// maxHTMLTagBytes bounds an unfinished HTML tag buffer during progressive
	// HTML parsing.
	maxHTMLTagBytes = 64 * 1024
)

// LineRange is an inclusive 1-based line interval [Start, End] in the plain-text
// full console log file.
type LineRange struct {
	Start int
	End   int
}

// LogIndex maps Jenkins wfapi stage IDs, step (flow node) IDs, and outside-of-stage
// regions (pre-stage setup and post-stage errors/summary) to exact 1-based line
// ranges inside the full plain-text console log.
//
// Built in a single streaming pass over Jenkins' core `/logText/progressiveHtml`
// endpoint (which annotates every pipeline line with `nodeId`, `enclosingId`,
// `startId`, and `pipeline-node-<id>` spans — even across interleaved parallel
// branches), with an automatic fallback to plain `/consoleText` `[Pipeline]`
// marker scanning when HTML annotations are unavailable.
type LogIndex struct {
	TotalLines  int
	HasNodeTags bool

	// StageRanges maps a wfapi stage ID to all 1-based line ranges belonging to
	// that stage (including all nested flow nodes, cleanly de-interleaved across
	// concurrent parallel branches).
	StageRanges map[string][]LineRange
	// StageStartLine records the 1-based line where a stage opens (`{ (Stage)`).
	StageStartLine map[string]int

	// StepRanges maps a wfapi flow-node (step) ID to its 1-based line ranges.
	StepRanges map[string][]LineRange
	// StepOutputStart records the first 1-based output line of a step (skipping
	// the `[Pipeline] sh` header when output exists), falling back to its header.
	StepOutputStart map[string]int

	// Outside-of-stage regions: lines whose owning node is not enclosed by any
	// stage (e.g. `Started by user`, `Running on Jenkins`, `End of Pipeline`,
	// uncaught Groovy stacktraces, and `Finished: ...`).
	PreStage  []LineRange
	PostStage []LineRange
	MidOut    []LineRange
}

func newLogIndex() *LogIndex {
	return &LogIndex{
		StageRanges:     make(map[string][]LineRange),
		StageStartLine:  make(map[string]int),
		StepRanges:      make(map[string][]LineRange),
		StepOutputStart: make(map[string]int),
	}
}

// JumpLineForStep returns the best 1-based line in the full console log for a
// step, preferring its actual output over the `[Pipeline]` header line.
func (idx *LogIndex) JumpLineForStep(stepID string) (int, bool) {
	if idx == nil || stepID == "" {
		return 0, false
	}
	if line, ok := idx.StepOutputStart[stepID]; ok && line > 0 {
		return line, true
	}
	if ranges := idx.StepRanges[stepID]; len(ranges) > 0 {
		return ranges[0].Start, true
	}
	return 0, false
}

// JumpLineForStage returns the 1-based line where a stage starts in the full log.
func (idx *LogIndex) JumpLineForStage(stageID string) (int, bool) {
	if idx == nil || stageID == "" {
		return 0, false
	}
	if line, ok := idx.StageStartLine[stageID]; ok && line > 0 {
		return line, true
	}
	if ranges := idx.StageRanges[stageID]; len(ranges) > 0 {
		return ranges[0].Start, true
	}
	return 0, false
}

// JumpLineForPostStage returns the first 1-based line after the last stage
// (useful for jumping directly to post-pipeline errors/stacktraces).
func (idx *LogIndex) JumpLineForPostStage() (int, bool) {
	if idx == nil || len(idx.PostStage) == 0 {
		return 0, false
	}
	return idx.PostStage[0].Start, true
}

// OutsideLineCount reports how many lines sit outside any pipeline stage.
func (idx *LogIndex) OutsideLineCount() int {
	if idx == nil {
		return 0
	}
	return countRanges(idx.PreStage) + countRanges(idx.MidOut) + countRanges(idx.PostStage)
}

func countRanges(ranges []LineRange) int {
	total := 0
	for _, r := range ranges {
		if r.End >= r.Start {
			total += r.End - r.Start + 1
		}
	}
	return total
}

func appendRange(ranges []LineRange, line int) []LineRange {
	if n := len(ranges); n > 0 && ranges[n-1].End+1 == line {
		ranges[n-1].End = line
		return ranges
	}
	return append(ranges, LineRange{Start: line, End: line})
}

type htmlNodeMeta struct {
	enclosingID string
	startID     string
	label       string
}

type spanFrame struct {
	nodeID   string
	isOutput bool
	hidden   bool
}

type htmlLineTag struct {
	nodeID   string
	isOutput bool
}

// progressiveHTMLParser incrementally decodes Jenkins `/logText/progressiveHtml`
// chunks into clean plain-text lines while tracking per-line pipeline node
// ownership across chunk boundaries.
type progressiveHTMLParser struct {
	nodes            map[string]htmlNodeMeta
	stack            []spanFrame
	hiddenDepth      int
	tags             []htmlLineTag
	hasNodeTags      bool
	inTag            bool
	tagBuf           strings.Builder
	lineBuf          strings.Builder
	lineNodeID       string
	lineIsOutput     bool
	lineHasOwner     bool
	lastOutputNodeID string
	continuedNodeID  string
	totalLines       int
}

func newProgressiveHTMLParser() *progressiveHTMLParser {
	return &progressiveHTMLParser{
		nodes: make(map[string]htmlNodeMeta),
	}
}

type progressiveHTMLSnapshot struct {
	nodes            map[string]htmlNodeMeta
	stack            []spanFrame
	hiddenDepth      int
	tagsLen          int
	hasNodeTags      bool
	inTag            bool
	tagBuf           string
	lineBuf          string
	lineNodeID       string
	lineIsOutput     bool
	lineHasOwner     bool
	lastOutputNodeID string
	continuedNodeID  string
	totalLines       int
}

func (p *progressiveHTMLParser) snapshot() progressiveHTMLSnapshot {
	return progressiveHTMLSnapshot{
		nodes:            maps.Clone(p.nodes),
		stack:            slices.Clone(p.stack),
		hiddenDepth:      p.hiddenDepth,
		tagsLen:          len(p.tags),
		hasNodeTags:      p.hasNodeTags,
		inTag:            p.inTag,
		tagBuf:           p.tagBuf.String(),
		lineBuf:          p.lineBuf.String(),
		lineNodeID:       p.lineNodeID,
		lineIsOutput:     p.lineIsOutput,
		lineHasOwner:     p.lineHasOwner,
		lastOutputNodeID: p.lastOutputNodeID,
		continuedNodeID:  p.continuedNodeID,
		totalLines:       p.totalLines,
	}
}

func (p *progressiveHTMLParser) restore(s progressiveHTMLSnapshot) {
	p.nodes = s.nodes
	p.stack = s.stack
	p.hiddenDepth = s.hiddenDepth
	p.tags = p.tags[:s.tagsLen]
	p.hasNodeTags = s.hasNodeTags
	p.inTag = s.inTag
	p.tagBuf.Reset()
	p.tagBuf.WriteString(s.tagBuf)
	p.lineBuf.Reset()
	p.lineBuf.WriteString(s.lineBuf)
	p.lineNodeID = s.lineNodeID
	p.lineIsOutput = s.lineIsOutput
	p.lineHasOwner = s.lineHasOwner
	p.lastOutputNodeID = s.lastOutputNodeID
	p.continuedNodeID = s.continuedNodeID
	p.totalLines = s.totalLines
}

func (p *progressiveHTMLParser) activeSpan() (string, bool) {
	for i := len(p.stack) - 1; i >= 0; i-- {
		if p.stack[i].nodeID != "" {
			return p.stack[i].nodeID, p.stack[i].isOutput
		}
	}
	return "", false
}

func (p *progressiveHTMLParser) processTag(raw string) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 {
		return
	}
	lower := strings.ToLower(trimmed)
	switch {
	case strings.HasPrefix(lower, "<span"):
		frame := parseSpanOpenTag(trimmed, p.nodes)
		if frame.nodeID != "" {
			p.hasNodeTags = true
			p.continuedNodeID = ""
			if frame.isOutput {
				p.lastOutputNodeID = frame.nodeID
			} else {
				p.lastOutputNodeID = ""
			}
		}
		if !strings.HasSuffix(trimmed, "/>") {
			p.stack = append(p.stack, frame)
			if frame.hidden {
				p.hiddenDepth++
			}
		}
		if frame.nodeID != "" {
			p.lineNodeID = frame.nodeID
			p.lineIsOutput = frame.isOutput
			p.lineHasOwner = true
		}
	case strings.HasPrefix(lower, "</span"):
		if len(p.stack) > 0 {
			top := p.stack[len(p.stack)-1]
			p.stack = p.stack[:len(p.stack)-1]
			if top.hidden && p.hiddenDepth > 0 {
				p.hiddenDepth--
			}
		}
	}
}

// Feed decodes one HTML chunk from r, writing completed plain-text lines to out
// and returning those newly completed lines. When flushEOF is true (stream end),
// any trailing unterminated line is flushed as well.
func (p *progressiveHTMLParser) Feed(r io.Reader, out io.Writer, flushEOF bool) ([]string, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	bw := bufio.NewWriterSize(out, 64*1024)
	var newLines []string

	// Jenkins FileLogStorage closes open pipeline-node spans at the end of each
	// progressiveHtml response. Carry the last active output node across response
	// boundaries so plain-text continuation lines remain attributed to that step
	// until the next node span opens.
	p.continuedNodeID = p.lastOutputNodeID

	flushLine := func() error {
		plain := html.UnescapeString(p.lineBuf.String())
		plain = strings.TrimSuffix(plain, "\r")
		if _, err := bw.WriteString(plain); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
		p.totalLines++
		owner := p.lineNodeID
		isOut := p.lineIsOutput
		if !p.lineHasOwner {
			owner, isOut = p.activeSpan()
			if owner == "" && p.continuedNodeID != "" {
				owner = p.continuedNodeID
				isOut = true
			}
		}
		p.tags = append(p.tags, htmlLineTag{nodeID: owner, isOutput: isOut})
		newLines = append(newLines, plain)

		p.lineBuf.Reset()
		p.lineNodeID = ""
		p.lineIsOutput = false
		p.lineHasOwner = false
		return nil
	}

	for {
		b, err := br.ReadByte()
		if err != nil {
			if err == io.EOF {
				if flushEOF && p.lineBuf.Len() > 0 {
					if ferr := flushLine(); ferr != nil {
						return nil, ferr
					}
				}
				break
			}
			return nil, err
		}

		if p.inTag {
			if p.tagBuf.Len() >= maxHTMLTagBytes {
				return nil, fmt.Errorf("HTML tag exceeds %d bytes", maxHTMLTagBytes)
			}
			p.tagBuf.WriteByte(b)
			if b == '>' {
				p.inTag = false
				p.processTag(p.tagBuf.String())
				p.tagBuf.Reset()
			}
			continue
		}

		if b == '<' {
			p.inTag = true
			p.tagBuf.Reset()
			p.tagBuf.WriteByte(b)
			continue
		}

		if b == '\n' {
			if ferr := flushLine(); ferr != nil {
				return nil, ferr
			}
			continue
		}

		if !p.lineHasOwner {
			if nid, isOut := p.activeSpan(); nid != "" {
				p.lineNodeID = nid
				p.lineIsOutput = isOut
				p.lineHasOwner = true
			}
		}
		if p.hiddenDepth > 0 {
			continue
		}
		if p.lineBuf.Len() >= maxLogLineBytes {
			return nil, fmt.Errorf("log line exceeds %d bytes", maxLogLineBytes)
		}
		p.lineBuf.WriteByte(b)
	}

	if err := bw.Flush(); err != nil {
		return nil, err
	}
	return newLines, nil
}

// BuildIndex resolves all parsed lines into stage, step, and outside-of-stage
// line ranges against the latest known wfapi stage IDs.
func (p *progressiveHTMLParser) BuildIndex(stageIDs map[string]struct{}) *LogIndex {
	idx := newLogIndex()
	idx.TotalLines = p.totalLines
	idx.HasNodeTags = p.hasNodeTags

	// Build transitive node -> enclosing stages mapping using wfapi stage IDs
	// (and labelled stage nodes if stageIDs was empty, e.g. while metadata is
	// still loading). A line inside a nested stage belongs to that stage and
	// every enclosing stage, but not sibling stages.
	stagesForNode := make(map[string][]string, len(p.nodes))
	resolveStages := func(nodeID string) []string {
		if nodeID == "" {
			return nil
		}
		if cached, ok := stagesForNode[nodeID]; ok {
			return cached
		}
		cur := nodeID
		visited := make(map[string]struct{}, 8)
		seenStage := make(map[string]struct{}, 4)
		var found []string
		addStage := func(id string) {
			if id == "" {
				return
			}
			if _, dup := seenStage[id]; dup {
				return
			}
			seenStage[id] = struct{}{}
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
			meta, exists := p.nodes[cur]
			if !exists {
				break
			}
			if len(stageIDs) == 0 && meta.label != "" && !strings.HasPrefix(meta.label, "Branch: ") {
				addStage(cur)
			}
			// Closing braces like `[Pipeline] }` have startId=<stageID> and no enclosingId.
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

	firstStageLine := 0
	lastStageLine := 0
	lineHasStage := make([]bool, len(p.tags))
	for i, tag := range p.tags {
		lineNum := i + 1
		stages := resolveStages(tag.nodeID)
		if len(stages) > 0 {
			lineHasStage[i] = true
			if firstStageLine == 0 {
				firstStageLine = lineNum
			}
			lastStageLine = lineNum
			for _, st := range stages {
				idx.StageRanges[st] = appendRange(idx.StageRanges[st], lineNum)
				if _, ok := idx.StageStartLine[st]; !ok {
					idx.StageStartLine[st] = lineNum
				}
			}
		}
		if tag.nodeID != "" {
			idx.StepRanges[tag.nodeID] = appendRange(idx.StepRanges[tag.nodeID], lineNum)
			if tag.isOutput {
				if _, ok := idx.StepOutputStart[tag.nodeID]; !ok {
					idx.StepOutputStart[tag.nodeID] = lineNum
				}
			}
		}
	}

	for i, inStage := range lineHasStage {
		if inStage {
			continue
		}
		lineNum := i + 1
		switch {
		case firstStageLine == 0 || lineNum < firstStageLine:
			idx.PreStage = appendRange(idx.PreStage, lineNum)
		case lineNum > lastStageLine:
			idx.PostStage = appendRange(idx.PostStage, lineNum)
		default:
			idx.MidOut = appendRange(idx.MidOut, lineNum)
		}
	}

	return idx
}

// parseProgressiveHTML streams Jenkins' `/logText/progressiveHtml` body, writes
// clean plain-text lines to out, and returns a LogIndex joined against stageIDs.
func parseProgressiveHTML(r io.Reader, out io.Writer, stageIDs map[string]struct{}) (*LogIndex, error) {
	p := newProgressiveHTMLParser()
	if _, err := p.Feed(r, out, true); err != nil {
		return nil, err
	}
	return p.BuildIndex(stageIDs), nil
}

func parseSpanOpenTag(tag string, nodes map[string]htmlNodeMeta) spanFrame {
	hidden := isDisplayNoneStyle(extractHTMLAttr(tag, "style"))
	classVal := extractHTMLAttr(tag, "class")
	if classVal == "" {
		return spanFrame{hidden: hidden}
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
		return spanFrame{nodeID: nodeID, isOutput: false, hidden: hidden}
	}
	for _, cls := range strings.Fields(classVal) {
		if strings.HasPrefix(cls, "pipeline-node-") {
			nodeID := strings.TrimPrefix(cls, "pipeline-node-")
			if nodeID != "" {
				return spanFrame{nodeID: nodeID, isOutput: true, hidden: hidden}
			}
		}
	}
	return spanFrame{hidden: hidden}
}

func isDisplayNoneStyle(style string) bool {
	if style == "" {
		return false
	}
	for _, decl := range strings.Split(style, ";") {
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

// indexPlainConsoleLog builds a best-effort LogIndex from plain `/consoleText`
// using `[Pipeline] { (<StageName>)` and `[Pipeline] // stage` markers. Used
// as a graceful fallback when `/logText/progressiveHtml` is unavailable.
func indexPlainConsoleLog(filePath string, stages []gojenkins.PipelineNode) (*LogIndex, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	nameToIDs := make(map[string][]string, len(stages))
	for _, st := range stages {
		nameToIDs[st.Name] = append(nameToIDs[st.Name], st.ID)
	}
	nameCursor := make(map[string]int, len(stages))

	idx := newLogIndex()
	br := bufio.NewReaderSize(f, 64*1024)

	var stageStack []string
	var lineHasStage []bool
	firstStageLine := 0
	lastStageLine := 0

	for {
		rawLine, ok, err := readLineForMarkerScan(br, 4096)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		idx.TotalLines++
		lineNum := idx.TotalLines
		line := strings.TrimSpace(logviewer.StripLeadingTimestamps(strings.TrimSpace(rawLine)))

		if strings.HasPrefix(line, "[Pipeline] { (") && strings.HasSuffix(line, ")") {
			name := strings.TrimSuffix(strings.TrimPrefix(line, "[Pipeline] { ("), ")")
			if !strings.HasPrefix(name, "Branch: ") {
				stageID := ""
				if ids := nameToIDs[name]; len(ids) > 0 {
					c := nameCursor[name]
					if c >= len(ids) {
						c = len(ids) - 1
					}
					stageID = ids[c]
					nameCursor[name] = c + 1
					if _, ok := idx.StageStartLine[stageID]; !ok {
						idx.StageStartLine[stageID] = lineNum
					}
				}
				stageStack = append(stageStack, stageID)
			}
		}

		inStage := false
		for i := len(stageStack) - 1; i >= 0; i-- {
			st := stageStack[i]
			if st == "" {
				continue
			}
			// Avoid duplicate entries if the same stage ID appears twice on the stack.
			dup := false
			for j := i + 1; j < len(stageStack); j++ {
				if stageStack[j] == st {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
			if !inStage {
				inStage = true
				if firstStageLine == 0 {
					firstStageLine = lineNum
				}
				lastStageLine = lineNum
			}
			idx.StageRanges[st] = appendRange(idx.StageRanges[st], lineNum)
		}
		lineHasStage = append(lineHasStage, inStage)

		if line == "[Pipeline] // stage" && len(stageStack) > 0 {
			stageStack = stageStack[:len(stageStack)-1]
		}
	}

	for i, inStage := range lineHasStage {
		if inStage {
			continue
		}
		lineNum := i + 1
		switch {
		case firstStageLine == 0 || lineNum < firstStageLine:
			idx.PreStage = appendRange(idx.PreStage, lineNum)
		case lineNum > lastStageLine:
			idx.PostStage = appendRange(idx.PostStage, lineNum)
		default:
			idx.MidOut = appendRange(idx.MidOut, lineNum)
		}
	}

	return idx, nil
}

// readLineForMarkerScan reads one newline-delimited line from br, returning up
// to maxPrefix bytes of the line (stripping trailing \r/\n) while draining any
// remainder of arbitrarily long lines without failing or allocating large buffers.
func readLineForMarkerScan(br *bufio.Reader, maxPrefix int) (string, bool, error) {
	var prefix strings.Builder
	readAny := false
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			readAny = true
			if remaining := maxPrefix - prefix.Len(); remaining > 0 {
				if len(chunk) > remaining {
					prefix.Write(chunk[:remaining])
				} else {
					prefix.Write(chunk)
				}
			}
		}
		if err == nil {
			s := strings.TrimSuffix(prefix.String(), "\n")
			return strings.TrimSuffix(s, "\r"), true, nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if !readAny {
				return "", false, nil
			}
			s := strings.TrimSuffix(prefix.String(), "\n")
			return strings.TrimSuffix(s, "\r"), true, nil
		}
		return "", false, err
	}
}

// streamLineFromReader reads one line from br, either copying it to dst (when
// copyTo is non-nil) or discarding it, handling arbitrarily long lines in
// bounded memory. Returns (ok=false, nil) on clean EOF before any byte is read.
func streamLineFromReader(br *bufio.Reader, copyTo *bufio.Writer) (bool, error) {
	readAny := false
	wroteNewline := false
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			readAny = true
			if copyTo != nil {
				toWrite := chunk
				if toWrite[len(toWrite)-1] == '\n' {
					wroteNewline = true
					if len(toWrite) >= 2 && toWrite[len(toWrite)-2] == '\r' {
						toWrite = append(toWrite[:len(toWrite)-2:len(toWrite)-2], '\n')
					}
				}
				if _, werr := copyTo.Write(toWrite); werr != nil {
					return false, werr
				}
			}
		}
		if err == nil {
			return true, nil
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err == io.EOF {
			if !readAny {
				return false, nil
			}
			if copyTo != nil && !wroteNewline {
				if werr := copyTo.WriteByte('\n'); werr != nil {
					return false, werr
				}
			}
			return true, nil
		}
		return false, err
	}
}

// buildLogCacheKey returns a Windows-safe, collision-resistant filename stem
// preserving Jenkins server and build identity.
func buildLogCacheKey(run *gojenkins.PipelineRun) string {
	var parts []string
	if run != nil {
		server := ""
		if run.Job != nil && run.Job.Jenkins != nil {
			server = strings.TrimRight(strings.TrimSpace(run.Job.Jenkins.Server), "/")
		}
		base := strings.TrimSpace(run.Base)
		if base == "" && run.Job != nil && run.Job.Base != "" && run.ID != "" {
			base = strings.TrimRight(run.Job.Base, "/") + "/" + run.ID
		}
		if server != "" && !strings.HasPrefix(base, server) {
			parts = append(parts, server)
		}
		if base != "" {
			parts = append(parts, base)
		} else if run.ID != "" {
			parts = append(parts, "build_"+run.ID)
		}
	}
	raw := strings.Join(parts, "|")
	if raw == "" {
		return "build_unknown"
	}
	sum := sha256.Sum256([]byte(raw))
	suffix := hex.EncodeToString(sum[:6])
	prefix := safePathComponent(raw)
	const maxPrefixLen = 120
	if len(prefix) > maxPrefixLen {
		prefix = strings.TrimRight(prefix[:maxPrefixLen], "_.")
		if prefix == "" {
			prefix = "build"
		}
	}
	return prefix + "_" + suffix
}

// downloadAndIndexFullLog fetches `/logText/progressiveHtml?start=0` (yielding
// both the plain-text full log file and exact per-node/per-stage/outside line
// index in one round-trip), falling back to `/consoleText` if unavailable.
func downloadAndIndexFullLog(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	cacheDir string,
) (string, *LogIndex, error) {
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", nil, fmt.Errorf("failed to prepare log cache directory: %w", err)
	}
	filePath := buildLogFilePath(cacheDir, run, 1)

	stageIDs := make(map[string]struct{}, len(run.Stages))
	for _, st := range run.Stages {
		if st.ID != "" {
			stageIDs[st.ID] = struct{}{}
		}
	}

	if idx, ok, err := tryFetchProgressiveHTML(ctx, run, filePath, stageIDs); ok {
		if idx != nil && !idx.HasNodeTags {
			if fallbackIdx, ferr := indexPlainConsoleLog(filePath, run.Stages); ferr == nil {
				return filePath, fallbackIdx, nil
			}
		}
		return filePath, idx, nil
	} else if err != nil && ctx.Err() != nil {
		return "", nil, ctx.Err()
	}

	// Fallback: classic plain consoleText + [Pipeline] marker indexing.
	plainPath, err := downloadFullConsoleLog(ctx, run, cacheDir)
	if err != nil {
		return "", nil, err
	}
	idx, err := indexPlainConsoleLog(plainPath, run.Stages)
	if err != nil {
		return plainPath, nil, nil
	}
	return plainPath, idx, nil
}

func buildBasePath(run *gojenkins.PipelineRun) (string, bool) {
	if run == nil || run.Job == nil || run.Job.Jenkins == nil || run.Job.Jenkins.Requester == nil {
		return "", false
	}
	jenkins := run.Job.Jenkins
	buildBase := strings.TrimSpace(run.Base)
	if buildBase == "" && run.Job.Base != "" && run.ID != "" {
		buildBase = strings.TrimRight(run.Job.Base, "/") + "/" + run.ID
	}
	server := strings.TrimRight(strings.TrimSpace(jenkins.Server), "/")
	if server != "" && strings.HasPrefix(buildBase, server) {
		buildBase = strings.TrimPrefix(buildBase, server)
	}
	buildBase = strings.TrimRight(buildBase, "/")
	if buildBase == "" {
		return "", false
	}
	if !strings.HasPrefix(buildBase, "/") {
		buildBase = "/" + buildBase
	}
	return buildBase, true
}

func tryFetchProgressiveHTML(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	filePath string,
	stageIDs map[string]struct{},
) (*LogIndex, bool, error) {
	buildBase, ok := buildBasePath(run)
	if !ok {
		return nil, false, nil
	}
	jenkins := run.Job.Jenkins

	ar := gojenkins.NewAPIRequest(http.MethodGet, buildBase+"/logText", nil)
	ar.Suffix = "progressiveHtml"
	resp, err := jenkins.Requester.Do(ctx, ar, nil, map[string]string{"start": "0"})
	if err != nil {
		return nil, false, err
	}
	if resp == nil {
		return nil, false, fmt.Errorf("empty progressiveHtml response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return nil, false, fmt.Errorf("progressiveHtml status %d", resp.StatusCode)
	}

	tmpPath := filePath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, false, err
	}
	idx, parseErr := parseProgressiveHTML(resp.Body, f, stageIDs)
	closeErr := f.Close()
	if parseErr != nil {
		_ = os.Remove(tmpPath)
		return nil, false, parseErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return nil, false, closeErr
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return nil, false, err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, false, err
	}
	return idx, true, nil
}

// extractLogRanges copies only the lines falling inside ranges (in ascending
// order) from fullLogPath into outPath. Used to build instant, zero-HTTP scoped
// views for a single stage (de-interleaved across parallel branches) or step.
func extractLogRanges(fullLogPath string, ranges []LineRange, outPath string) (int, error) {
	if len(ranges) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return 0, err
	}
	src, err := os.Open(fullLogPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	tmpPath := outPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriterSize(dst, 32*1024)

	br := bufio.NewReaderSize(src, 64*1024)
	rIdx := 0
	lineNum := 0
	written := 0
	for rIdx < len(ranges) {
		lineNum++
		for rIdx < len(ranges) && lineNum > ranges[rIdx].End {
			rIdx++
		}
		if rIdx >= len(ranges) {
			break
		}
		var dstWriter *bufio.Writer
		inRange := lineNum >= ranges[rIdx].Start && lineNum <= ranges[rIdx].End
		if inRange {
			dstWriter = bw
		}
		ok, err := streamLineFromReader(br, dstWriter)
		if err != nil {
			_ = dst.Close()
			_ = os.Remove(tmpPath)
			return 0, err
		}
		if !ok {
			break
		}
		if inRange {
			written++
			if lineNum == ranges[rIdx].End {
				rIdx++
			}
		}
	}
	if err := bw.Flush(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	return written, nil
}

// extractOutsideStageLog writes Pre-stage, between-stage, and Post-stage lines
// from fullLogPath into outPath with clear section headers referencing their
// original line numbers in the full console log.
func extractOutsideStageLog(fullLogPath string, idx *LogIndex, outPath string) (int, error) {
	if idx == nil || idx.OutsideLineCount() == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o700); err != nil {
		return 0, err
	}
	src, err := os.Open(fullLogPath)
	if err != nil {
		return 0, err
	}
	defer src.Close()

	type section struct {
		label  string
		ranges []LineRange
	}
	var sections []section
	if len(idx.PreStage) > 0 {
		sections = append(sections, section{label: "Pre-stage", ranges: idx.PreStage})
	}
	if len(idx.MidOut) > 0 {
		sections = append(sections, section{label: "Between stages", ranges: idx.MidOut})
	}
	if len(idx.PostStage) > 0 {
		sections = append(sections, section{label: "Post-stage", ranges: idx.PostStage})
	}

	// Flatten into ordered range entries with section headers.
	type taggedRange struct {
		LineRange
		header string
	}
	var ordered []taggedRange
	for _, sec := range sections {
		first := sec.ranges[0].Start
		last := sec.ranges[len(sec.ranges)-1].End
		header := fmt.Sprintf("── %s (lines %d-%d) ──────────────────────────────────", sec.label, first, last)
		for i, r := range sec.ranges {
			h := ""
			if i == 0 {
				h = header
			}
			ordered = append(ordered, taggedRange{LineRange: r, header: h})
		}
	}

	tmpPath := outPath + ".tmp"
	dst, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	bw := bufio.NewWriterSize(dst, 32*1024)

	br := bufio.NewReaderSize(src, 64*1024)
	rIdx := 0
	lineNum := 0
	written := 0
	headerPrinted := false
	for rIdx < len(ordered) {
		lineNum++
		for rIdx < len(ordered) && lineNum > ordered[rIdx].End {
			rIdx++
			headerPrinted = false
		}
		if rIdx >= len(ordered) {
			break
		}
		inRange := lineNum >= ordered[rIdx].Start && lineNum <= ordered[rIdx].End
		if !inRange {
			ok, err := streamLineFromReader(br, nil)
			if err != nil {
				_ = dst.Close()
				_ = os.Remove(tmpPath)
				return 0, err
			}
			if !ok {
				break
			}
			continue
		}
		// Peek one byte so we do not emit a section header if EOF was reached before this range.
		if _, err := br.Peek(1); err != nil {
			if err == io.EOF {
				break
			}
			_ = dst.Close()
			_ = os.Remove(tmpPath)
			return 0, err
		}
		if ordered[rIdx].header != "" && !headerPrinted {
			if written > 0 {
				if err := bw.WriteByte('\n'); err != nil {
					_ = dst.Close()
					_ = os.Remove(tmpPath)
					return 0, err
				}
				written++
			}
			if _, err := bw.WriteString(ordered[rIdx].header + "\n"); err != nil {
				_ = dst.Close()
				_ = os.Remove(tmpPath)
				return 0, err
			}
			written++
			headerPrinted = true
		}
		ok, err := streamLineFromReader(br, bw)
		if err != nil {
			_ = dst.Close()
			_ = os.Remove(tmpPath)
			return 0, err
		}
		if !ok {
			break
		}
		written++
		if lineNum == ordered[rIdx].End {
			rIdx++
			headerPrinted = false
		}
	}
	if err := bw.Flush(); err != nil {
		_ = dst.Close()
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return 0, err
	}
	return written, nil
}

func downloadConsoleTextToFile(ctx stdctx.Context, run *gojenkins.PipelineRun, destPath string) error {
	buildBase, ok := buildBasePath(run)
	if !ok {
		return fmt.Errorf("missing Jenkins client or build path")
	}

	ar := gojenkins.NewAPIRequest(http.MethodGet, buildBase+"/consoleText", nil)
	ar.Suffix = ""
	resp, err := run.Job.Jenkins.Requester.Do(ctx, ar, nil, nil)
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	if resp == nil {
		return fmt.Errorf("empty consoleText response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return fmt.Errorf("consoleText status %d", resp.StatusCode)
	}

	tmpPath := destPath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("failed to create temp log file: %w", err)
	}
	_, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("download failed: %w", copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to close downloaded file: %w", closeErr)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to secure downloaded file: %w", err)
	}
	if err := os.Rename(tmpPath, destPath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to publish downloaded file: %w", err)
	}
	return nil
}

func downloadFullConsoleLog(ctx stdctx.Context, run *gojenkins.PipelineRun, cacheDir string) (string, error) {
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", fmt.Errorf("failed to prepare log cache directory: %w", err)
	}
	filePath := buildLogFilePath(cacheDir, run, 1)
	log.Info("Downloading full console log", "cacheDir", cacheDir, "fileName", filePath)

	if err := downloadConsoleTextToFile(ctx, run, filePath); err != nil {
		return "", err
	}
	return filePath, nil
}
