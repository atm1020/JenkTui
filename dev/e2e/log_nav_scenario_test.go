package main

import "testing"

func TestLogNavHelpers(t *testing.T) {
	n, ok := parseLogLineNumber("Loaded: 1-250/1523 | Line: 42 | Scroll: 3%")
	if !ok || n != 42 {
		t.Fatalf("parseLogLineNumber got (%d, %v), want (42, true)", n, ok)
	}
	if _, ok := parseLogLineNumber("no line status here"); ok {
		t.Fatal("expected parseLogLineNumber to return ok=false when status line absent")
	}
	if !logMatchOne500Re.MatchString("Matches: 1/500 |") {
		t.Fatal("logMatchOne500Re should match 1/500")
	}
	if !logWrapOnHintRe.MatchString("[w] ■ wrap") {
		t.Fatal("logWrapOnHintRe should match [w] ■ wrap")
	}
	if !logWrapOffHintRe.MatchString("[w] □ wrap") {
		t.Fatal("logWrapOffHintRe should match [w] □ wrap")
	}
}
