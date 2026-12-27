package main

import "testing"

func TestVerifyCompletionToastANSI(t *testing.T) {
	t.Parallel()
	const toast = "Build #42 completed: Success"

	if err := verifyCompletionToastANSI("header\n\x1b[42;30m "+toast+" \x1b[0m ? help\n", toast); err != nil {
		t.Fatalf("expected styled toast to pass: %v", err)
	}
	if err := verifyCompletionToastANSI("header\n"+toast+" ? help\n", toast); err == nil {
		t.Fatal("expected unstyled toast to fail")
	}
	if err := verifyCompletionToastANSI("header\nno toast here\n", toast); err == nil {
		t.Fatal("expected missing toast to fail")
	}
}
