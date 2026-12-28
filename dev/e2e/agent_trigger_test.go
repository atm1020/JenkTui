package main

import (
	"context"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestParseAgentTriggerQueueID(t *testing.T) {
	t.Parallel()

	id, err := parseAgentTriggerQueueID("some log line\nqueue_id=42\n")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if id != 42 {
		t.Fatalf("queue_id = %d, want 42", id)
	}

	for _, bad := range []string{"", "no-key-here\n", "queue_id=0\n", "queue_id=-3\n", "queue_id=abc\n"} {
		if _, err := parseAgentTriggerQueueID(bad); err == nil {
			t.Errorf("parseAgentTriggerQueueID(%q) succeeded, want error", bad)
		}
	}
}

func TestTypeDisposableTokenAndResizePane(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sc := &ScenarioContext{}
	if err := sc.TypeDisposableToken(ctx); err == nil {
		t.Fatal("TypeDisposableToken before Start succeeded, want error")
	}
	if err := sc.ResizePane(ctx, minTerminalWidth, minTerminalHeight); err == nil {
		t.Fatal("ResizePane before Start succeeded, want error")
	}

	fake := newFakeDriverSession(driver.Config{
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
	}, "run-01")
	sc.session = fake
	if err := sc.TypeDisposableToken(ctx); err == nil {
		t.Fatal("TypeDisposableToken with empty token succeeded, want error")
	}

	sc.Env.Token = "disposable-smoke-token"
	if err := sc.TypeDisposableToken(ctx); err != nil {
		t.Fatalf("TypeDisposableToken failed: %v", err)
	}
	if len(fake.redactedTypes) != 1 || fake.redactedTypes[0] != "disposable-smoke-token" {
		t.Fatalf("redactedTypes = %q, want [disposable-smoke-token]", fake.redactedTypes)
	}

	if err := sc.ResizePane(ctx, minTerminalWidth, minTerminalHeight); err != nil {
		t.Fatalf("ResizePane failed: %v", err)
	}
	if len(fake.resizes) != 1 || fake.resizes[0] != [2]int{minTerminalWidth, minTerminalHeight} {
		t.Fatalf("resizes = %v, want [[%d %d]]", fake.resizes, minTerminalWidth, minTerminalHeight)
	}
}
