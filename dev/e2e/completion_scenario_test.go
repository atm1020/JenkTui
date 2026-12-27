package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestVerifyCompletionToastANSI(t *testing.T) {
	t.Parallel()
	const toast = "Build #42 completed: Success"

	styled := "header\n\x1b[1m\x1b[38;2;13;17;23m" + completionToastSuccessBgSGR + " " + toast + " \x1b[0m \x1b[38;2;88;166;255m?\x1b[0m help\n"
	if err := verifyCompletionToastANSI(styled, toast); err != nil {
		t.Fatalf("expected semantic success-styled toast to pass: %v", err)
	}
	// Unrelated ANSI styling on the same footer line (? help or wrong background) must fail.
	otherStyled := "header\n\x1b[41m other \x1b[0m " + toast + " \x1b[38;2;88;166;255m?\x1b[0m help\n"
	if err := verifyCompletionToastANSI(otherStyled, toast); err == nil {
		t.Fatal("expected toast with unrelated footer ANSI to fail")
	}
	if err := verifyCompletionToastANSI("header\n"+toast+" ? help\n", toast); err == nil {
		t.Fatal("expected unstyled toast to fail")
	}
	if err := verifyCompletionToastANSI("header\nno toast here\n", toast); err == nil {
		t.Fatal("expected missing toast to fail")
	}
}

func TestValidateCompletionOutbox(t *testing.T) {
	t.Parallel()
	valid := []observedCompletionOutbox{{Server: favoritesServerID, Build: "2", Status: "SUCCESS", Delivered: 0}}
	if err := validateCompletionOutbox(valid, 2); err != nil {
		t.Fatalf("expected valid outbox row to pass: %v", err)
	}
	for _, tc := range []struct {
		name string
		rows []observedCompletionOutbox
	}{
		{name: "empty", rows: nil},
		{name: "duplicate rows", rows: []observedCompletionOutbox{valid[0], valid[0]}},
		{name: "wrong status", rows: []observedCompletionOutbox{{Server: favoritesServerID, Build: "2", Status: "FAILURE", Delivered: 0}}},
		{name: "wrong build", rows: []observedCompletionOutbox{{Server: favoritesServerID, Build: "3", Status: "SUCCESS", Delivered: 0}}},
		{name: "unexpectedly acknowledged", rows: []observedCompletionOutbox{{Server: favoritesServerID, Build: "2", Status: "SUCCESS", Delivered: 12345}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := validateCompletionOutbox(tc.rows, 2); err == nil {
				t.Fatalf("expected %s to fail", tc.name)
			}
		})
	}
}

type stubLogSession struct {
	DriverSession
	tail string
	err  error
}

func (s stubLogSession) LogTail(int) (string, error) { return s.tail, s.err }

func TestObserveCompletionRetryLog(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	count, err := observeCompletionRetryLog(ctx, stubLogSession{
		tail: completionRetryLogNeedle + "\n" + completionRetryLogNeedle + "\n",
	}, time.Second, 2)
	if err != nil || count != 2 {
		t.Fatalf("expected 2 retry warnings, got count=%d err=%v", count, err)
	}

	if _, err := observeCompletionRetryLog(ctx, stubLogSession{
		tail: completionRetryLogNeedle + "\n",
	}, 100*time.Millisecond, 2); err == nil {
		t.Fatal("expected single warning to fail when 2 required")
	}

	boom := errors.New("log unreadable")
	if _, err := observeCompletionRetryLog(ctx, stubLogSession{err: boom}, time.Second, 2); !errors.Is(err, boom) {
		t.Fatalf("expected LogTail error to propagate, got %v", err)
	}
	if _, err := observeCompletionRetryLog(ctx, stubLogSession{tail: "nothing"}, 100*time.Millisecond, 2); err == nil || !strings.Contains(err.Error(), "saw 0/2") {
		t.Fatalf("expected informative retry timeout error, got %v", err)
	}
}
