package build

import (
	"bufio"
	"bytes"
	stdctx "context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/atm1020/gojenkins"
	"github.com/atm1020/jenktui/src/buildstatus"
)

type localStreamError struct {
	err error
}

func (e *localStreamError) Error() string { return e.err.Error() }
func (e *localStreamError) Unwrap() error { return e.err }

func isLocalStreamError(err error) bool {
	var le *localStreamError
	return errors.As(err, &le)
}

type logStreamEndpoint uint8

const (
	streamEndpointAuto logStreamEndpoint = iota
	streamEndpointProgressiveHTML
	streamEndpointProgressiveText
	streamEndpointConsoleText
)

// logStreamChunk holds the result of one progressive log poll.
type logStreamChunk struct {
	FilePath   string
	Index      *LogIndex
	NewLines   []string
	TotalLines int
	MoreData   bool
	Offset     int64
}

// progressiveLogStream streams a build's console output incrementally into a
// local append-only plain-text log file while maintaining an up-to-date
// stage/step/outside LogIndex. It prefers Jenkins' `/logText/progressiveHtml`,
// falls back to `/logText/progressiveText`, and finally `/consoleText`.
//
// Each stream instance is mutated by at most one in-flight fetch command at a
// time; forced refreshes allocate a fresh stream instead of racing with a
// cancelled request.
type progressiveLogStream struct {
	cacheDir    string
	filePath    string
	endpoint    logStreamEndpoint
	offset      int64
	totalLines  int
	initialized bool

	htmlParser       *progressiveHTMLParser
	textPartial      strings.Builder
	lastTextIndex    *LogIndex
	lastTextStageSig string
}

func newProgressiveLogStream(cacheDir, filePath string) *progressiveLogStream {
	return &progressiveLogStream{
		cacheDir:   cacheDir,
		filePath:   filePath,
		htmlParser: newProgressiveHTMLParser(),
	}
}

func buildLogFilePath(cacheDir string, run *gojenkins.PipelineRun, generation int) string {
	key := buildLogCacheKey(run)
	if generation <= 1 {
		return filepath.Join(cacheDir, key+".log")
	}
	return filepath.Join(cacheDir, fmt.Sprintf("%s_g%d.log", key, generation))
}

// FetchNext pulls the next incremental chunk from Jenkins and appends completed
// plain-text lines to the local log file.
func (s *progressiveLogStream) FetchNext(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	stages []gojenkins.PipelineNode,
) (logStreamChunk, error) {
	if err := os.MkdirAll(s.cacheDir, 0o700); err != nil {
		return logStreamChunk{}, fmt.Errorf("failed to prepare log cache directory: %w", err)
	}

	stageIDs := collectStageIDSet(stages, run.Stages)

	switch s.endpoint {
	case streamEndpointProgressiveHTML:
		chunk, _, err := s.fetchProgressiveHTML(ctx, run, stages, stageIDs)
		return chunk, err
	case streamEndpointProgressiveText:
		chunk, _, err := s.fetchProgressiveText(ctx, run, stages)
		return chunk, err
	case streamEndpointConsoleText:
		return s.fetchConsoleText(ctx, run, stages)
	}

	// Auto-detect on first call: progressiveHtml -> progressiveText -> consoleText.
	if chunk, ok, err := s.fetchProgressiveHTML(ctx, run, stages, stageIDs); ok {
		s.endpoint = streamEndpointProgressiveHTML
		return chunk, nil
	} else if err != nil && (ctx.Err() != nil || isLocalStreamError(err)) {
		return logStreamChunk{}, err
	}

	if chunk, ok, err := s.fetchProgressiveText(ctx, run, stages); ok {
		s.endpoint = streamEndpointProgressiveText
		return chunk, nil
	} else if err != nil && (ctx.Err() != nil || isLocalStreamError(err)) {
		return logStreamChunk{}, err
	}

	chunk, err := s.fetchConsoleText(ctx, run, stages)
	if err != nil {
		return logStreamChunk{}, err
	}
	s.endpoint = streamEndpointConsoleText
	return chunk, nil
}

func (s *progressiveLogStream) buildHTMLOrMarkerIndex(
	stages []gojenkins.PipelineNode,
	stageIDs map[string]struct{},
) *LogIndex {
	idx := s.htmlParser.BuildIndex(stageIDs)
	if idx != nil && !idx.HasNodeTags {
		if fallback, err := indexPlainConsoleLog(s.filePath, stages); err == nil {
			return fallback
		}
	}
	return idx
}

func (s *progressiveLogStream) fetchProgressiveHTML(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	stages []gojenkins.PipelineNode,
	stageIDs map[string]struct{},
) (logStreamChunk, bool, error) {
	resp, ok, err := doProgressiveLogRequest(ctx, run, "progressiveHtml", s.offset)
	if !ok {
		return logStreamChunk{}, false, err
	}
	defer resp.Body.Close()

	moreData := strings.EqualFold(strings.TrimSpace(resp.Header.Get("X-More-Data")), "true")
	nextOffset, hasTextSize := parseTextSizeHeader(resp.Header.Get("X-Text-Size"), s.offset)
	if !hasTextSize {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return logStreamChunk{}, false, fmt.Errorf("progressiveHtml missing or invalid X-Text-Size header")
	}

	// Idle poll: Jenkins confirmed no new bytes since our last offset.
	if s.initialized && nextOffset == s.offset && moreData {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return logStreamChunk{
			FilePath:   s.filePath,
			Index:      s.buildHTMLOrMarkerIndex(stages, stageIDs),
			TotalLines: s.totalLines,
			MoreData:   true,
			Offset:     s.offset,
		}, true, nil
	}

	snap := s.htmlParser.snapshot()
	var buf bytes.Buffer
	newLines, err := s.htmlParser.Feed(resp.Body, &buf, !moreData)
	if err != nil {
		s.htmlParser.restore(snap)
		return logStreamChunk{}, false, err
	}
	if err := s.writeBufferedChunk(buf.Bytes()); err != nil {
		s.htmlParser.restore(snap)
		return logStreamChunk{}, false, &localStreamError{err: err}
	}

	s.offset = nextOffset
	s.totalLines = s.htmlParser.totalLines
	return logStreamChunk{
		FilePath:   s.filePath,
		Index:      s.buildHTMLOrMarkerIndex(stages, stageIDs),
		NewLines:   newLines,
		TotalLines: s.totalLines,
		MoreData:   moreData,
		Offset:     s.offset,
	}, true, nil
}

func (s *progressiveLogStream) fetchProgressiveText(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	stages []gojenkins.PipelineNode,
) (logStreamChunk, bool, error) {
	resp, ok, err := doProgressiveLogRequest(ctx, run, "progressiveText", s.offset)
	if !ok {
		return logStreamChunk{}, false, err
	}
	defer resp.Body.Close()

	moreData := strings.EqualFold(strings.TrimSpace(resp.Header.Get("X-More-Data")), "true")
	nextOffset, hasTextSize := parseTextSizeHeader(resp.Header.Get("X-Text-Size"), s.offset)
	if !hasTextSize {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return logStreamChunk{}, false, fmt.Errorf("progressiveText missing or invalid X-Text-Size header")
	}

	if s.initialized && nextOffset == s.offset && moreData {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		sig := stageMetadataSignature(stages)
		if s.lastTextIndex == nil || sig != s.lastTextStageSig {
			if rebuilt, rerr := indexPlainConsoleLog(s.filePath, stages); rerr == nil {
				s.lastTextIndex = rebuilt
				s.lastTextStageSig = sig
			}
		}
		return logStreamChunk{
			FilePath:   s.filePath,
			Index:      s.lastTextIndex,
			TotalLines: s.totalLines,
			MoreData:   true,
			Offset:     s.offset,
		}, true, nil
	}

	var nextPartial strings.Builder
	nextPartial.WriteString(s.textPartial.String())
	var buf bytes.Buffer
	newLines, err := feedPlainTextChunk(resp.Body, &buf, &nextPartial, !moreData)
	if err != nil {
		return logStreamChunk{}, false, err
	}
	if err := s.writeBufferedChunk(buf.Bytes()); err != nil {
		return logStreamChunk{}, false, &localStreamError{err: err}
	}

	s.textPartial = nextPartial
	s.offset = nextOffset
	s.totalLines += len(newLines)
	idx, _ := indexPlainConsoleLog(s.filePath, stages)
	s.lastTextIndex = idx
	s.lastTextStageSig = stageMetadataSignature(stages)
	return logStreamChunk{
		FilePath:   s.filePath,
		Index:      idx,
		NewLines:   newLines,
		TotalLines: s.totalLines,
		MoreData:   moreData,
		Offset:     s.offset,
	}, true, nil
}

func (s *progressiveLogStream) fetchConsoleText(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	stages []gojenkins.PipelineNode,
) (logStreamChunk, error) {
	tmpPath := s.filePath + ".console.tmp"
	if err := downloadConsoleTextToFile(ctx, run, tmpPath); err != nil {
		_ = os.Remove(tmpPath)
		return logStreamChunk{}, err
	}
	defer func() { _ = os.Remove(tmpPath) }()

	allLines, err := readCompletedLines(tmpPath, isTerminalRun(run))
	if err != nil {
		return logStreamChunk{}, err
	}

	var newLines []string
	if !s.initialized {
		if err := writeLinesAtomically(s.filePath, allLines); err != nil {
			return logStreamChunk{}, err
		}
		s.initialized = true
		s.totalLines = len(allLines)
		newLines = allLines
	} else if len(allLines) > s.totalLines {
		newLines = allLines[s.totalLines:]
		if rolledBack, err := appendLinesToFile(s.filePath, newLines); err != nil {
			if !rolledBack {
				// Force the next poll to atomically rebuild the file from a
				// fresh snapshot rather than retrying an append against a
				// partially written file.
				s.initialized = false
				s.totalLines = 0
			}
			return logStreamChunk{}, err
		}
		s.totalLines = len(allLines)
	}

	idx, _ := indexPlainConsoleLog(s.filePath, stages)
	return logStreamChunk{
		FilePath:   s.filePath,
		Index:      idx,
		NewLines:   newLines,
		TotalLines: s.totalLines,
		MoreData:   false,
	}, nil
}

func (s *progressiveLogStream) writeBufferedChunk(data []byte) error {
	if !s.initialized {
		tmpPath := s.filePath + ".tmp"
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(tmpPath)
			return writeErr
		}
		if closeErr != nil {
			_ = os.Remove(tmpPath)
			return closeErr
		}
		if err := os.Chmod(tmpPath, 0o600); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		if err := os.Rename(tmpPath, s.filePath); err != nil {
			_ = os.Remove(tmpPath)
			return err
		}
		s.initialized = true
		return nil
	}

	if len(data) == 0 {
		return nil
	}

	f, err := os.OpenFile(s.filePath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	info, statErr := f.Stat()
	var origSize int64
	if statErr == nil {
		origSize = info.Size()
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		if statErr == nil {
			_ = os.Truncate(s.filePath, origSize)
		}
		return writeErr
	}
	if closeErr != nil {
		if statErr == nil {
			_ = os.Truncate(s.filePath, origSize)
		}
		return closeErr
	}
	return nil
}

func doProgressiveLogRequest(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	suffix string,
	offset int64,
) (*http.Response, bool, error) {
	buildBase, ok := buildBasePath(run)
	if !ok {
		return nil, false, nil
	}

	ar := gojenkins.NewAPIRequest(http.MethodGet, buildBase+"/logText", nil)
	ar.Suffix = suffix
	resp, err := run.Job.Jenkins.Requester.Do(ctx, ar, nil, map[string]string{
		"start": strconv.FormatInt(offset, 10),
	})
	if err != nil {
		return nil, false, err
	}
	if resp == nil {
		return nil, false, fmt.Errorf("empty %s response", suffix)
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		_ = resp.Body.Close()
		return nil, false, fmt.Errorf("%s status %d", suffix, resp.StatusCode)
	}
	return resp, true, nil
}

func parseTextSizeHeader(raw string, current int64) (int64, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return current, false
	}
	parsed, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || parsed < current {
		return current, false
	}
	return parsed, true
}

func feedPlainTextChunk(r io.Reader, out io.Writer, partial *strings.Builder, flushEOF bool) ([]string, error) {
	br := bufio.NewReaderSize(r, 64*1024)
	bw := bufio.NewWriterSize(out, 64*1024)
	var newLines []string

	flushLine := func() error {
		line := strings.TrimSuffix(partial.String(), "\r")
		if _, err := bw.WriteString(line); err != nil {
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			return err
		}
		newLines = append(newLines, line)
		partial.Reset()
		return nil
	}

	for {
		b, err := br.ReadByte()
		if err != nil {
			if err == io.EOF {
				if flushEOF && partial.Len() > 0 {
					if ferr := flushLine(); ferr != nil {
						return nil, ferr
					}
				}
				break
			}
			return nil, err
		}
		if b == '\n' {
			if ferr := flushLine(); ferr != nil {
				return nil, ferr
			}
			continue
		}
		if partial.Len() >= maxLogLineBytes {
			return nil, fmt.Errorf("log line exceeds %d bytes", maxLogLineBytes)
		}
		partial.WriteByte(b)
	}

	if err := bw.Flush(); err != nil {
		return nil, err
	}
	return newLines, nil
}

func readCompletedLines(filePath string, includeTrailingPartial bool) ([]string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	br := bufio.NewReaderSize(f, 64*1024)
	for {
		line, err := br.ReadString('\n')
		if err == nil {
			line = strings.TrimSuffix(line, "\n")
			line = strings.TrimSuffix(line, "\r")
			lines = append(lines, line)
			continue
		}
		if err == io.EOF {
			if includeTrailingPartial && len(line) > 0 {
				lines = append(lines, strings.TrimSuffix(line, "\r"))
			}
			break
		}
		return nil, err
	}
	return lines, nil
}

func writeLinesAtomically(filePath string, lines []string) error {
	tmpPath := filePath + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 32*1024)
	for _, line := range lines {
		if _, err := bw.WriteString(line); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = f.Close()
			_ = os.Remove(tmpPath)
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func isTerminalRun(run *gojenkins.PipelineRun) bool {
	if run == nil {
		return false
	}
	return buildstatus.PipelineStatus(run.Status).IsTerminal(run.EndTime)
}

func stageMetadataSignature(stages []gojenkins.PipelineNode) string {
	if len(stages) == 0 {
		return ""
	}
	var b strings.Builder
	for _, st := range stages {
		b.WriteString(st.ID)
		b.WriteByte(':')
		b.WriteString(st.Name)
		b.WriteByte(0)
	}
	return b.String()
}

func appendLinesToFile(filePath string, lines []string) (bool, error) {
	if len(lines) == 0 {
		return true, nil
	}
	f, err := os.OpenFile(filePath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return true, err
	}
	info, statErr := f.Stat()
	var origSize int64
	if statErr == nil {
		origSize = info.Size()
	}
	rollback := func() bool {
		if statErr != nil {
			return false
		}
		return os.Truncate(filePath, origSize) == nil
	}
	bw := bufio.NewWriterSize(f, 32*1024)
	for _, line := range lines {
		if _, err := bw.WriteString(line); err != nil {
			_ = f.Close()
			return rollback(), err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = f.Close()
			return rollback(), err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return rollback(), err
	}
	if err := f.Close(); err != nil {
		return rollback(), err
	}
	return true, nil
}

// sliceNewLinesForRanges extracts only the lines from newLines (whose 1-based
// full-log line numbers are [oldTotal+1 .. oldTotal+len(newLines)]) that fall
// inside ranges.
func sliceNewLinesForRanges(ranges []LineRange, oldTotal int, newLines []string) []string {
	if len(ranges) == 0 || len(newLines) == 0 {
		return nil
	}
	minLine := oldTotal + 1
	maxLine := oldTotal + len(newLines)
	var out []string
	for _, r := range ranges {
		if r.End < minLine {
			continue
		}
		if r.Start > maxLine {
			break
		}
		lo := max(r.Start, minLine)
		hi := min(r.End, maxLine)
		for line := lo; line <= hi; line++ {
			out = append(out, newLines[line-minLine])
		}
	}
	return out
}

func collectStageIDSet(groups ...[]gojenkins.PipelineNode) map[string]struct{} {
	stageIDs := make(map[string]struct{})
	for _, stages := range groups {
		for _, st := range stages {
			if st.ID != "" {
				stageIDs[st.ID] = struct{}{}
			}
		}
	}
	return stageIDs
}
