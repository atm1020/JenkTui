package main

import "testing"

func TestLogScopeHelpers(t *testing.T) {
	tests := []struct {
		name string
		text string
		want int
	}{
		{"empty", "", 0},
		{"single line no newline", "hello", 1},
		{"single line trailing newline", "hello\n", 1},
		{"two lines crlf", "a\r\nb\r\n", 2},
		{"three lines", "a\nb\nc", 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := countLogicalLines(tc.text); got != tc.want {
				t.Fatalf("countLogicalLines(%q) = %d, want %d", tc.text, got, tc.want)
			}
		})
	}

	if !withinLineTolerance(1505, 1506, 2) {
		t.Fatal("expected 1505 vs 1506 to be within ±2")
	}
	if withinLineTolerance(1505, 1510, 2) {
		t.Fatal("expected 1505 vs 1510 to exceed ±2")
	}
	if m := loadedTotalRe.FindStringSubmatch("Loaded: 1-250/1523 | Line: 1 | Scroll: 0%"); len(m) != 2 || m[1] != "1523" {
		t.Fatalf("loadedTotalRe failed to parse total: %v", m)
	}
}
