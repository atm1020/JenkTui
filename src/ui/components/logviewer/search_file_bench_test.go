package logviewer

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// SearchFile benchmarks. They call only SearchFile, so the same file compiles
// against the pre-change tree and this one.

// mixedSearchLog is a small synthetic console: mostly ASCII, with a non-ASCII
// line every 32 lines, including both characters that fold to ASCII.
func mixedSearchLog(lines int) []byte {
	var b bytes.Buffer
	for i := range lines {
		switch {
		case i%32 == 0:
			fmt.Fprintf(&b, "[ERROR] line %d: caf\u00e9 failed (\u017F and \u212A)\n", i)
		case i%17 == 0:
			fmt.Fprintf(&b, "[ERROR] line %d: something went wrong\n", i)
		default:
			fmt.Fprintf(&b, "[INFO] line %d: normal log output from the application\n", i)
		}
	}
	return b.Bytes()
}

func benchSearchFile(b *testing.B, name string, body []byte) {
	b.Helper()
	path := filepath.Join(b.TempDir(), name)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		matches, err := SearchFile(path, "error")
		if err != nil {
			b.Fatal(err)
		}
		benchMatches = matches
	}
}

func BenchmarkSearchFileASCII(b *testing.B) {
	var sb strings.Builder
	for i := range 100_000 {
		if i%100 == 0 {
			fmt.Fprintf(&sb, "[ERROR] line %d: something went wrong with the process\n", i)
		} else {
			fmt.Fprintf(&sb, "[INFO] line %d: normal log output from the application\n", i)
		}
	}
	benchSearchFile(b, "ascii.log", []byte(sb.String()))
}

func BenchmarkSearchFileMixed(b *testing.B) {
	benchSearchFile(b, "mixed.log", mixedSearchLog(100_000))
}

func BenchmarkSearchFileManyMatches(b *testing.B) {
	var sb strings.Builder
	for i := range 5_000 {
		fmt.Fprintf(&sb, "error %d ", i)
		sb.WriteString(strings.Repeat("error ", 40))
		sb.WriteByte('\n')
	}
	benchSearchFile(b, "many.log", []byte(sb.String()))
}

func BenchmarkSearchFileLongLine(b *testing.B) {
	const n = 300 * 1024
	line := strings.Repeat("x", n)
	body := line[:10] + "ERROR" + line[15:100000] + "ERROR" + line[100005:] + "\ntail ERROR"
	benchSearchFile(b, "long.log", []byte(body))
}

var benchMatches []MatchPosition
