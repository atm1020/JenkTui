package build

import (
	"bufio"
	stdctx "context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/atm1020/gojenkins"
)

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

	htmlParser  *progressiveHTMLParser
	textPartial strings.Builder
}

func newProgressiveLogStream(cacheDir, filePath string) *progressiveLogStream {
	return &progressiveLogStream{
		cacheDir:   cacheDir,
		filePath:   filePath,
		htmlParser: newProgressiveHTMLParser(),
	}
}

func buildLogFilePath(cacheDir string, run *gojenkins.PipelineRun, generation int) string {
	sanitized := strings.ReplaceAll(run.Base, "/", "_")
	if sanitized == "" {
		sanitized = "build_" + safePathComponent(run.ID)
	}
	if generation <= 1 {
		return filepath.Join(cacheDir, sanitized+".log")
	}
	return filepath.Join(cacheDir, fmt.Sprintf("%s_g%d.log", sanitized, generation))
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
		chunk, _, err := s.fetchProgressiveHTML(ctx, run, stageIDs)
		return chunk, err
	case streamEndpointProgressiveText:
		chunk, _, err := s.fetchProgressiveText(ctx, run, stages)
		return chunk, err
	case streamEndpointConsoleText:
		return s.fetchConsoleText(ctx, run, stages)
	}

	// Auto-detect on first call: progressiveHtml -> progressiveText -> consoleText.
	if chunk, ok, err := s.fetchProgressiveHTML(ctx, run, stageIDs); ok {
		s.endpoint = streamEndpointProgressiveHTML
		return chunk, nil
	} else if err != nil && ctx.Err() != nil {
		return logStreamChunk{}, ctx.Err()
	}

	if chunk, ok, err := s.fetchProgressiveText(ctx, run, stages); ok {
		s.endpoint = streamEndpointProgressiveText
		return chunk, nil
	} else if err != nil && ctx.Err() != nil {
		return logStreamChunk{}, ctx.Err()
	}

	s.endpoint = streamEndpointConsoleText
	return s.fetchConsoleText(ctx, run, stages)
}

func (s *progressiveLogStream) fetchProgressiveHTML(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	stageIDs map[string]struct{},
) (logStreamChunk, bool, error) {
	resp, ok, err := doProgressiveLogRequest(ctx, run, "progressiveHtml", s.offset)
	if !ok {
		return logStreamChunk{}, false, err
	}
	defer resp.Body.Close()

	moreData := strings.EqualFold(strings.TrimSpace(resp.Header.Get("X-More-Data")), "true")
	nextOffset, hasTextSize := parseTextSizeHeader(resp.Header.Get("X-Text-Size"), s.offset)

	// Idle poll: Jenkins confirmed no new bytes since our last offset.
	if s.initialized && hasTextSize && nextOffset == s.offset && moreData {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return logStreamChunk{
			FilePath:   s.filePath,
			Index:      s.htmlParser.BuildIndex(stageIDs),
			TotalLines: s.totalLines,
			MoreData:   true,
			Offset:     s.offset,
		}, true, nil
	}

	newLines, err := s.writeChunk(func(w io.Writer) ([]string, error) {
		return s.htmlParser.Feed(resp.Body, w, !moreData)
	})
	if err != nil {
		return logStreamChunk{}, false, err
	}

	s.offset = nextOffset
	s.totalLines = s.htmlParser.totalLines
	return logStreamChunk{
		FilePath:   s.filePath,
		Index:      s.htmlParser.BuildIndex(stageIDs),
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

	if s.initialized && hasTextSize && nextOffset == s.offset && moreData {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
		return logStreamChunk{
			FilePath:   s.filePath,
			TotalLines: s.totalLines,
			MoreData:   true,
			Offset:     s.offset,
		}, true, nil
	}

	newLines, err := s.writeChunk(func(w io.Writer) ([]string, error) {
		return feedPlainTextChunk(resp.Body, w, &s.textPartial, !moreData)
	})
	if err != nil {
		return logStreamChunk{}, false, err
	}

	s.offset = nextOffset
	s.totalLines += len(newLines)
	idx, _ := indexPlainConsoleLog(s.filePath, stages)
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
	file, err := run.SaveTextLog(ctx, tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return logStreamChunk{}, fmt.Errorf("download failed: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return logStreamChunk{}, fmt.Errorf("failed to close downloaded file: %w", err)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = os.Remove(tmpPath)
		return logStreamChunk{}, fmt.Errorf("failed to secure downloaded file: %w", err)
	}

	allLines, err := readAllLines(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return logStreamChunk{}, err
	}

	var newLines []string
	if !s.initialized {
		if err := os.Rename(tmpPath, s.filePath); err != nil {
			_ = os.Remove(tmpPath)
			return logStreamChunk{}, err
		}
		s.initialized = true
		s.totalLines = len(allLines)
		newLines = allLines
	} else {
		_ = os.Remove(tmpPath)
		if len(allLines) > s.totalLines {
			newLines = allLines[s.totalLines:]
			if err := appendLinesToFile(s.filePath, newLines); err != nil {
				return logStreamChunk{}, err
			}
			s.totalLines = len(allLines)
		}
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

func (s *progressiveLogStream) writeChunk(writeFn func(io.Writer) ([]string, error)) ([]string, error) {
	if !s.initialized {
		tmpPath := s.filePath + ".tmp"
		f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		newLines, writeErr := writeFn(f)
		closeErr := f.Close()
		if writeErr != nil {
			_ = os.Remove(tmpPath)
			return nil, writeErr
		}
		if closeErr != nil {
			_ = os.Remove(tmpPath)
			return nil, closeErr
		}
		if err := os.Chmod(tmpPath, 0o600); err != nil {
			_ = os.Remove(tmpPath)
			return nil, err
		}
		if err := os.Rename(tmpPath, s.filePath); err != nil {
			_ = os.Remove(tmpPath)
			return nil, err
		}
		s.initialized = true
		return newLines, nil
	}

	f, err := os.OpenFile(s.filePath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	newLines, writeErr := writeFn(f)
	closeErr := f.Close()
	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return newLines, nil
}

func doProgressiveLogRequest(
	ctx stdctx.Context,
	run *gojenkins.PipelineRun,
	suffix string,
	offset int64,
) (*http.Response, bool, error) {
	if run == nil || run.Job == nil || run.Job.Jenkins == nil || run.Job.Jenkins.Requester == nil {
		return nil, false, nil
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
		return nil, false, nil
	}
	if !strings.HasPrefix(buildBase, "/") {
		buildBase = "/" + buildBase
	}

	ar := gojenkins.NewAPIRequest(http.MethodGet, buildBase+"/logText", nil)
	ar.Suffix = suffix
	resp, err := jenkins.Requester.Do(ctx, ar, nil, map[string]string{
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
		partial.WriteByte(b)
	}

	if err := bw.Flush(); err != nil {
		return nil, err
	}
	return newLines, nil
}

func readAllLines(filePath string) ([]string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var lines []string
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		lines = append(lines, strings.TrimSuffix(scanner.Text(), "\r"))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return lines, nil
}

func appendLinesToFile(filePath string, lines []string) error {
	if len(lines) == 0 {
		return nil
	}
	f, err := os.OpenFile(filePath, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	bw := bufio.NewWriterSize(f, 32*1024)
	for _, line := range lines {
		if _, err := bw.WriteString(line); err != nil {
			_ = f.Close()
			return err
		}
		if err := bw.WriteByte('\n'); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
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
