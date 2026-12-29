package logviewer

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/lipgloss/v2"
)

// --- SearchFile tests ---

func writeTestFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.log")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSearchFile(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		pattern   string
		wantLines []int
		wantErr   bool
	}{
		{
			name:      "finds matching lines",
			content:   "hello world\nfoo bar\nhello again\n",
			pattern:   "hello",
			wantLines: []int{1, 3},
		},
		{
			name:      "case insensitive",
			content:   "ERROR occurred\ninfo line\nerror again\n",
			pattern:   "error",
			wantLines: []int{1, 3},
		},
		{
			name:      "no matches returns empty slice",
			content:   "line one\nline two\n",
			pattern:   "zzz",
			wantLines: []int{},
		},
		{
			name:      "empty pattern matches all lines",
			content:   "a\nb\nc",
			pattern:   "",
			wantLines: []int{1, 2, 3},
		},
		{
			name:      "single line without trailing newline",
			content:   "only line",
			pattern:   "only",
			wantLines: []int{1},
		},
		{
			name:      "empty file",
			content:   "",
			pattern:   "test",
			wantLines: []int{},
		},
		{
			// A line with the pattern multiple times must contribute one
			// entry per occurrence, not collapse into a single match — this
			// is what makes "Matches: X/Y" and n/N navigation count actual
			// occurrences instead of distinct lines.
			name:      "multiple occurrences on one line",
			content:   "no match here\nerror then error then error\nlast line\n",
			pattern:   "error",
			wantLines: []int{2, 2, 2},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeTestFile(t, tt.content)

			got, err := SearchFile(path, tt.pattern)
			if (err != nil) != tt.wantErr {
				t.Fatalf("SearchFile() error = %v, wantErr %v", err, tt.wantErr)
			}

			if len(got) != len(tt.wantLines) {
				t.Fatalf("SearchFile() returned %d matches, want %d: got %v", len(got), len(tt.wantLines), got)
			}
			for i, m := range got {
				if m.Line != tt.wantLines[i] {
					t.Errorf("match[%d].Line = %d, want %d", i, m.Line, tt.wantLines[i])
				}
			}
		})
	}
}

// Col must be the exact byte/display-column offset where each occurrence
// starts on its line — this is what lets a search jump scroll the viewport
// horizontally to the match instead of only jumping to the right line.
func TestSearchFile_MatchColumns(t *testing.T) {
	path := writeTestFile(t, "prefix error middle error suffix\n")

	got, err := SearchFile(path, "error")
	if err != nil {
		t.Fatal(err)
	}

	want := []MatchPosition{
		{Line: 1, Col: 7},
		{Line: 1, Col: 20},
	}
	if len(got) != len(want) {
		t.Fatalf("SearchFile() returned %d matches, want %d: got %v", len(got), len(want), got)
	}
	for i, m := range got {
		if m != want[i] {
			t.Errorf("match[%d] = %+v, want %+v", i, m, want[i])
		}
	}
}

func TestSearchFile_NonexistentFile(t *testing.T) {
	_, err := SearchFile("/nonexistent/path/file.log", "test")
	if err == nil {
		t.Error("expected error for nonexistent file, got nil")
	}
}

// --- HighlightMatches tests ---

func TestHighlightMatches(t *testing.T) {
	// Use a simple style that wraps matches in markers we can detect
	style := lipgloss.NewStyle().Bold(true)

	tests := []struct {
		name    string
		line    string
		pattern string
	}{
		{
			name:    "empty pattern returns line unchanged",
			line:    "hello world",
			pattern: "",
		},
		{
			name:    "no match returns line unchanged",
			line:    "hello world",
			pattern: "zzz",
		},
		{
			name:    "single match",
			line:    "an ERROR occurred",
			pattern: "ERROR",
		},
		{
			name:    "multiple matches",
			line:    "error then error again",
			pattern: "error",
		},
		{
			name:    "case insensitive match",
			line:    "ERROR and error",
			pattern: "error",
		},
		{
			name:    "regex special characters in pattern",
			line:    "value is [Pipeline] test",
			pattern: "[Pipeline]",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := HighlightMatches(tt.line, tt.pattern, style)

			if tt.pattern == "" {
				if result != tt.line {
					t.Errorf("empty pattern: got %q, want %q", result, tt.line)
				}
				return
			}

			if !strings.Contains(strings.ToLower(tt.line), strings.ToLower(tt.pattern)) {
				// No match expected — result should equal input
				if result != tt.line {
					t.Errorf("no match: got %q, want %q", result, tt.line)
				}
				return
			}

			// Match expected — result should differ from input (styled)
			if result == tt.line {
				t.Errorf("expected styled output to differ from input for pattern %q", tt.pattern)
			}
		})
	}
}

// refHighlightMatches is the previous HighlightMatches: compile on every call.
func refHighlightMatches(line, pattern string, style lipgloss.Style) string {
	if pattern == "" {
		return line
	}
	re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(pattern))
	return re.ReplaceAllStringFunc(line, func(match string) string {
		return style.Render(match)
	})
}

func TestHighlightMatches_MatchesRegexpOracle(t *testing.T) {
	style := lipgloss.NewStyle().Bold(true)
	lines := []string{
		"",
		"plain ascii line with no hit",
		"error then ERROR again",
		"value is [Pipeline] test",
		"aaaa",
		"caf\u00e9 and \u017f and \u212a",
		DefaultLogStyle("[ERROR] already styled line"),
		"unterminated",
	}
	patterns := []string{"", "zzz", "error", "[Pipeline]", "aa", "s", "k", "caf\u00e9", "\u017f", "\u212a"}

	for _, pattern := range patterns {
		re := highlightPattern(pattern)
		for _, line := range lines {
			want := refHighlightMatches(line, pattern, style)
			if got := HighlightMatches(line, pattern, style); got != want {
				t.Fatalf("HighlightMatches(%q, %q) differs from regexp", line, pattern)
			}
			if got := applyHighlight(line, re, style); got != want {
				t.Fatalf("applyHighlight(%q, %q) differs from regexp", line, pattern)
			}
		}
	}
}

// --- DefaultLogStyle tests ---

func TestDefaultLogStyle(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	tests := []struct {
		name        string
		line        string
		wantChanged bool
	}{
		{
			name:        "pipeline line gets styled",
			line:        "[Pipeline] stage 'Build'",
			wantChanged: true,
		},
		{
			name:        "indented pipeline line gets styled",
			line:        "   [Pipeline] // stage",
			wantChanged: true,
		},
		{
			// Build output that merely mentions the marker is the build's own
			// text, not Jenkins scaffolding — only the prefix counts. It still
			// gets the ordinary foreground, just not the dimmed one.
			name:        "pipeline mentioned mid-line is not dimmed",
			line:        "[INFO] parsing [Pipeline] section",
			wantChanged: true,
		},
		{
			name:        "normal line gets the theme foreground",
			line:        "[INFO] building project",
			wantChanged: true,
		},
		{
			name:        "empty line unchanged",
			line:        "",
			wantChanged: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := DefaultLogStyle(tt.line)
			changed := result != tt.line
			if changed != tt.wantChanged {
				t.Errorf("DefaultLogStyle(%q) changed=%v, want changed=%v", tt.line, changed, tt.wantChanged)
			}
		})
	}
}

// The whole point of the two levels is that they don't look the same: the
// scaffolding must render dimmer than the build's own output.
func TestDefaultLogStyle_PipelineDiffersFromOutput(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	const text = "same text either way"
	pipeline := DefaultLogStyle("[Pipeline] " + text)
	output := DefaultLogStyle("[INFO] " + text)

	pipelineSGR, _, _ := strings.Cut(pipeline, "[Pipeline]")
	outputSGR, _, _ := strings.Cut(output, "[INFO]")
	if pipelineSGR == outputSGR {
		t.Errorf("pipeline and output lines share the same styling %q", pipelineSGR)
	}
	if outputSGR == "" {
		t.Error("expected ordinary log lines to carry the theme foreground")
	}
}

// --- SearchFile with large content ---

// refSearchFile is the previous SearchFile: one regexp, ReadString, and
// FindAllStringIndex. Tests compare every position against it.
func refSearchFile(filename, pattern string) ([]MatchPosition, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var re *regexp.Regexp
	if pattern != "" {
		re = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(pattern))
	}
	reader := bufio.NewReaderSize(file, 256*1024)
	lineNum := 0
	matches := []MatchPosition{}
	for {
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return nil, err
		}
		lineNum++
		if pattern == "" {
			matches = append(matches, MatchPosition{Line: lineNum, Col: 0})
		} else {
			for _, loc := range re.FindAllStringIndex(line, -1) {
				matches = append(matches, MatchPosition{Line: lineNum, Col: loc[0]})
			}
		}
		if err == io.EOF {
			break
		}
	}
	return matches, nil
}

func mustMatchRegexpOracle(t *testing.T, path, pattern string) {
	t.Helper()
	got, err := SearchFile(path, pattern)
	if err != nil {
		t.Fatalf("SearchFile(%q): %v", pattern, err)
	}
	want, err := refSearchFile(path, pattern)
	if err != nil {
		t.Fatalf("oracle(%q): %v", pattern, err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("pattern %q: got %d matches %#v, want %d %#v", pattern, len(got), got, len(want), want)
	}
}

func TestSearchFile_MatchesRegexpOracle(t *testing.T) {
	var body bytes.Buffer
	body.WriteString("alpha ERROR beta error\n")
	body.WriteString("no hit here\n")
	body.WriteString("ERROR at end\n")
	body.WriteString("a.b and axb and a.b\n")
	body.WriteString("aaaa\n")
	body.WriteString("aaa\n")
	body.WriteString("AbC\n")
	body.WriteString("foo\r\nbar\r\n")
	body.WriteString("end") // unterminated last line
	path := writeTestFile(t, body.String())

	patterns := []string{
		"", "error", "ERROR", "a.b", "aa", "aaa", "abc", "end", "missing",
		"\x00", "a", "foo", "bar", "\r", "\n", "[x]", "*", ".",
	}
	for _, pat := range patterns {
		mustMatchRegexpOracle(t, path, pat)
	}

	got, err := SearchFile(path, "aa")
	if err != nil {
		t.Fatal(err)
	}
	// aaaa -> two non-overlapping matches; aaa -> one. Columns are bytes.
	wantAA := []MatchPosition{{Line: 5, Col: 0}, {Line: 5, Col: 2}, {Line: 6, Col: 0}}
	if !slices.Equal(got, wantAA) {
		t.Fatalf("aa positions = %#v, want %#v", got, wantAA)
	}

	empty, err := SearchFile(path, "")
	if err != nil {
		t.Fatal(err)
	}
	// Seven lines, then foo\r\n and bar\r\n, then the unterminated tail.
	// The file does not end in a newline, so there is no extra record.
	if len(empty) != 10 {
		t.Fatalf("empty pattern lines = %d, want 10", len(empty))
	}
}

func TestSearchFile_EmptyPatternTrailingNewline(t *testing.T) {
	path := writeTestFile(t, "a\nb\n")
	got, err := SearchFile(path, "")
	if err != nil {
		t.Fatal(err)
	}
	// ReadString yields a final empty record after the trailing newline.
	want := []MatchPosition{{Line: 1, Col: 0}, {Line: 2, Col: 0}, {Line: 3, Col: 0}}
	if !slices.Equal(got, want) {
		t.Fatalf("empty pattern = %#v, want %#v", got, want)
	}
	mustMatchRegexpOracle(t, path, "")
	mustMatchRegexpOracle(t, path, "a")
}

func TestSearchFile_EmptyFile(t *testing.T) {
	path := writeTestFile(t, "")
	got, err := SearchFile(path, "")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, []MatchPosition{{Line: 1, Col: 0}}) {
		t.Fatalf("empty file, empty pattern = %#v", got)
	}
	none, err := SearchFile(path, "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(none) != 0 {
		t.Fatalf("empty file pattern = %#v, want none", none)
	}
	mustMatchRegexpOracle(t, path, "")
	mustMatchRegexpOracle(t, path, "x")
}

func TestSearchFile_UnicodeCaseFold(t *testing.T) {
	// U+0130 does not fold to ASCII i. U+017F folds to s, U+212A folds to k.
	// A non-ASCII pattern stays on the regexp even when the line is ASCII.
	line := "start \u0130 mid \u017F end \u212A tail i s k\nplain ASCII\nunterminated \u0130"
	path := writeTestFile(t, line)
	for _, pat := range []string{"i", "I", "\u0130", "s", "S", "\u017F", "k", "K", "\u212A", "plain", "tail", "missing"} {
		mustMatchRegexpOracle(t, path, pat)
	}

	got, err := SearchFile(path, "s")
	if err != nil {
		t.Fatal(err)
	}
	longS := strings.Index(line, "\u017F")
	foundLongS := false
	for _, m := range got {
		if m.Line == 1 && m.Col == longS {
			foundLongS = true
		}
	}
	if !foundLongS {
		t.Fatalf("long-s fold positions = %#v, want a match at col %d", got, longS)
	}
}

func TestSearchFile_LongLine(t *testing.T) {
	const n = 300 * 1024
	line := bytes.Repeat([]byte("x"), n)
	copy(line[0:5], []byte("ERROR"))
	copy(line[100000:100005], []byte("ERROR"))
	copy(line[n-5:], []byte("ERROR"))
	data := append(append([]byte{}, line...), '\n')
	data = append(data, []byte("tail ERROR")...)
	path := writeTestFile(t, string(data))

	mustMatchRegexpOracle(t, path, "error")
	mustMatchRegexpOracle(t, path, "")
	got, err := SearchFile(path, "ERROR")
	if err != nil {
		t.Fatal(err)
	}
	want := []MatchPosition{{Line: 1, Col: 0}, {Line: 1, Col: 100000}, {Line: 1, Col: n - 5}, {Line: 2, Col: 5}}
	if !slices.Equal(got, want) {
		t.Fatalf("long-line positions = %#v, want %#v", got, want)
	}
}

func TestSearchFile_MixedASCIILog(t *testing.T) {
	path := writeTestFile(t, string(mixedSearchLog(2000)))
	for _, pat := range []string{"", "error", "ERROR", "café", "s", "k", "\u017F", "pipeline", "missing"} {
		mustMatchRegexpOracle(t, path, pat)
	}
}

func TestSearchFile_LargeFile(t *testing.T) {
	var sb strings.Builder
	matchCount := 0
	for i := range 1000 {
		if i%100 == 0 {
			fmt.Fprintf(&sb, "[ERROR] line %d\n", i)
			matchCount++
		} else {
			fmt.Fprintf(&sb, "[INFO] line %d\n", i)
		}
	}

	path := writeTestFile(t, sb.String())
	got, err := SearchFile(path, "error")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != matchCount {
		t.Errorf("got %d matches, want %d", len(got), matchCount)
	}
}
