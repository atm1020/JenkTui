package driver

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSessionTypeRedactedDoesNotRecordSecret(t *testing.T) {
	t.Parallel()

	s, err := NewSession(Config{
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
	}, "redact-01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	rec := NewMemoryRecorder(10)
	s.SetRecorder(rec)

	const secret = "super-secret-disposable-token"
	if err := s.TypeRedacted(context.Background(), secret); err == nil {
		t.Fatal("TypeRedacted without running session succeeded, want error")
	}
	events := rec.Events()
	if len(events) != 1 {
		t.Fatalf("recorded %d events, want 1", len(events))
	}
	if events[0].Input != "<redacted>" {
		t.Fatalf("recorded Input = %q, want <redacted>", events[0].Input)
	}
	if !events[0].Sensitive {
		t.Fatal("recorded event Sensitive = false, want true")
	}
	if strings.Contains(events[0].Input, secret) || strings.Contains(events[0].Error, secret) {
		t.Fatalf("secret leaked into recorded event: %+v", events[0])
	}
}

func TestSessionResizeValidatesDimensions(t *testing.T) {
	t.Parallel()

	s, err := NewSession(Config{
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
	}, "resize-01")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	for _, dims := range [][2]int{{0, 24}, {80, 0}, {-10, 20}} {
		err := s.Resize(context.Background(), dims[0], dims[1])
		if !errors.Is(err, ErrInvalidArg) {
			t.Errorf("Resize(%d, %d) error = %v, want ErrInvalidArg", dims[0], dims[1], err)
		}
	}
}
