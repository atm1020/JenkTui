package logviewer

import (
	"bufio"
	"io"
	"os"
	"regexp"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
)

// MatchPosition identifies one search-match occurrence: the 1-based line it
// was found on, and the column (byte offset, which equals display column for
// the plain-ASCII file content this is computed from) where it starts on
// that line — used to scroll horizontally into view when jumping to it.
type MatchPosition struct {
	Line int
	Col  int
}

// searchReaderSize is the bufio size SearchFile has always used. Lines longer
// than this are still returned whole; the size only changes how many reads
// that takes.
const searchReaderSize = 256 * 1024

// SearchFile searches for pattern in file and returns every match
// occurrence. A line containing the pattern N times contributes N entries
// (not one), so the match count and n/N navigation reflect actual
// occurrences rather than collapsing a multi-match line into a single stop.
// An empty pattern matches every line once, at column 0, including the extra
// empty record ReadString yields after a trailing newline.
//
// The regexp is compiled once per call. An ASCII pattern on an ASCII line is
// matched in place, with the same non-overlapping byte columns as
// (?i)+QuoteMeta. Any other line uses that regexp: only U+017F and U+212A
// fold to ASCII letters, so a non-ASCII line can still match an ASCII "s" or
// "k".
func SearchFile(filename, pattern string) ([]MatchPosition, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	query := compileLiteral(pattern)

	reader := bufio.NewReaderSize(file, searchReaderSize)
	lineNum := 0
	matches := []MatchPosition{}

	for {
		line, err := readSearchLine(reader)
		if err != nil && err != io.EOF {
			return nil, err
		}

		lineNum++
		matches = query.appendMatches(matches, lineNum, line)

		if err == io.EOF {
			break
		}
	}

	return matches, nil
}

// readSearchLine returns the next line including its trailing newline, matching
// bufio.Reader.ReadString. The slice aliases the reader buffer unless the line
// was longer than that buffer, and is only valid until the next call.
func readSearchLine(r *bufio.Reader) ([]byte, error) {
	frag, err := r.ReadSlice('\n')
	if err != bufio.ErrBufferFull {
		return frag, err
	}
	// ReadSlice reuses its buffer, so a long line has to be copied out.
	full := append([]byte(nil), frag...)
	for err == bufio.ErrBufferFull {
		frag, err = r.ReadSlice('\n')
		full = append(full, frag...)
	}
	return full, err
}

// isASCII reports whether every byte is below RuneSelf. Patterns and lines
// share one check: only U+017F and U+212A fold onto ASCII letters.
func isASCII[T ~string | ~[]byte](s T) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiFold(s string) []byte {
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}

func asciiEqAt(line []byte, at int, foldedPat []byte) bool {
	for i, want := range foldedPat {
		c := line[at+i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != want {
			return false
		}
	}
	return true
}

// literalPattern is a case-insensitive literal query, compiled once and reused
// across lines. A nil re represents an empty pattern, which matches every line
// at column 0.
type literalPattern struct {
	re     *regexp.Regexp
	folded []byte
}

func compileLiteral(pattern string) literalPattern {
	if pattern == "" {
		return literalPattern{}
	}
	p := literalPattern{re: highlightPattern(pattern)}
	if isASCII(pattern) {
		p.folded = asciiFold(pattern)
	}
	return p
}

func (p literalPattern) appendMatches(dst []MatchPosition, lineNum int, line []byte) []MatchPosition {
	if p.re == nil {
		return append(dst, MatchPosition{Line: lineNum, Col: 0})
	}
	if len(p.folded) > 0 && isASCII(line) {
		return appendASCIIMatches(dst, lineNum, line, p.folded)
	}
	for _, loc := range p.re.FindAllIndex(line, -1) {
		dst = append(dst, MatchPosition{Line: lineNum, Col: loc[0]})
	}
	return dst
}

func appendASCIIMatches(dst []MatchPosition, lineNum int, line, folded []byte) []MatchPosition {
	n := len(folded)
	if len(line) < n {
		return dst
	}
	limit := len(line) - n
	for i := 0; i <= limit; {
		if asciiEqAt(line, i, folded) {
			dst = append(dst, MatchPosition{Line: lineNum, Col: i})
			i += n
			continue
		}
		i++
	}
	return dst
}

// HighlightMatches highlights all occurrences of pattern in line.
// Callers that style many lines should compile once with highlightPattern
// and reuse that regexp via applyHighlight. Compiling per line produces the
// same output, just slower and with more allocations.
func HighlightMatches(line, pattern string, style lipgloss.Style) string {
	return applyHighlight(line, highlightPattern(pattern), style)
}

// highlightPattern compiles pattern the way HighlightMatches always has.
// An empty pattern returns nil, which applyHighlight leaves unchanged.
// The regexp is safe to share with the chunk-load goroutine; it is not mutated.
func highlightPattern(pattern string) *regexp.Regexp {
	if pattern == "" {
		return nil
	}
	return regexp.MustCompile(`(?i)` + regexp.QuoteMeta(pattern))
}

func applyHighlight(line string, re *regexp.Regexp, style lipgloss.Style) string {
	if re == nil {
		return line
	}
	return re.ReplaceAllStringFunc(line, func(match string) string {
		return style.Render(match)
	})
}
