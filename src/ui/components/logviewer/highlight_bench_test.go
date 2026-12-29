package logviewer

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
)

// highlightBenchLines is a chunk-sized batch. The benchmark compiles the
// pattern once and reuses it across these lines.
func highlightBenchLines() []string {
	lines := make([]string, 250)
	for i := range lines {
		if i%5 == 0 {
			lines[i] = "[ERROR] line " + strings.Repeat("x", 40) + " failed in the process"
		} else {
			lines[i] = "[INFO] line " + strings.Repeat("y", 40) + " normal log output"
		}
	}
	return lines
}

func BenchmarkHighlightBatch(b *testing.B) {
	style := lipgloss.NewStyle().Bold(true)
	lines := highlightBenchLines()
	cases := []struct {
		name    string
		pattern string
	}{
		{name: "match", pattern: "error"},
		{name: "no_match", pattern: "zzzzz"},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				re := highlightPattern(tc.pattern)
				for _, line := range lines {
					highlightSink = applyHighlight(line, re, style)
				}
			}
		})
	}
}

var highlightSink string

func BenchmarkASCIICheck(b *testing.B) {
	line := []byte(strings.Repeat("[INFO] line 1: normal log output from the application\n", 64))
	var sink bool
	b.ReportAllocs()
	b.SetBytes(int64(len(line)))
	for b.Loop() {
		sink = isASCII(line)
	}
	if !sink {
		b.Fatal("expected ASCII")
	}
}
