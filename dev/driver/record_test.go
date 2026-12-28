package driver

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestMemoryRecorderOrderingBoundsAndLookups(t *testing.T) {
	t.Parallel()

	rec := NewMemoryRecorder(3)
	rec.Record(RecordedEvent{Kind: EventPrecondition, Name: "baseline", Outcome: OutcomeOK})
	rec.Record(RecordedEvent{Kind: EventAction, Name: "keys", Input: "C-p", Outcome: OutcomeOK})
	rec.Record(RecordedEvent{Kind: EventWait, Name: "wait", Expected: "/Global Search/", Outcome: OutcomeOK})
	rec.Record(RecordedEvent{Kind: EventAssert, Name: "assert", Expected: "selected=foo", Actual: "none", Outcome: OutcomeFailed, Error: "mismatch"})

	if rec.Dropped() != 1 {
		t.Fatalf("Dropped()=%d, want 1", rec.Dropped())
	}
	events := rec.Events()
	if len(events) != 3 {
		t.Fatalf("len(Events())=%d, want 3", len(events))
	}
	if events[0].Seq != 2 || events[1].Seq != 3 || events[2].Seq != 4 {
		t.Fatalf("unexpected seq numbers: %d, %d, %d", events[0].Seq, events[1].Seq, events[2].Seq)
	}
	for i, ev := range events {
		if ev.Timestamp == "" {
			t.Errorf("event[%d] missing timestamp", i)
		}
	}
	lastOK := rec.LastPassing()
	if lastOK == nil || lastOK.Seq != 3 || lastOK.Name != "wait" {
		t.Fatalf("LastPassing()=%+v, want seq=3 wait", lastOK)
	}
	firstFail := rec.FirstFailed()
	if firstFail == nil || firstFail.Seq != 4 || firstFail.Outcome != OutcomeFailed {
		t.Fatalf("FirstFailed()=%+v, want seq=4 failed", firstFail)
	}
}

func TestMemoryRecorderConcurrentSafe(t *testing.T) {
	t.Parallel()

	rec := NewMemoryRecorder(50)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for range 20 {
				rec.Record(RecordedEvent{Kind: EventNote, Name: "note", Input: string(rune('a' + id)), Outcome: OutcomeOK})
				_ = rec.LastPassing()
				_ = rec.FirstFailed()
			}
		}(i)
	}
	wg.Wait()
	if len(rec.Events()) != 50 {
		t.Fatalf("len(Events())=%d, want 50", len(rec.Events()))
	}
	if rec.Dropped() != 110 {
		t.Fatalf("Dropped()=%d, want 110", rec.Dropped())
	}
}

func TestSessionRecordsDriverActionsAndFailures(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	cfg := Config{
		StateRoot:    filepath.Join(tmp, "state"),
		EvidenceRoot: filepath.Join(tmp, "evid"),
		JenkinsURL:   "http://127.0.0.1:18080",
	}
	sess, err := NewSession(cfg, "rec-test")
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	rec := NewMemoryRecorder(20)
	sess.SetRecorder(rec)
	if sess.Recorder() != rec {
		t.Fatal("Recorder() did not return attached recorder")
	}

	_ = sess.Note("starting check")
	_ = sess.SendKeys(context.Background())                                      // invalid arg
	_ = sess.SendKeysSensitive(context.Background(), "s", "e", "c")              // not running
	_ = sess.Type(context.Background(), "hello")                                 // not running
	_, _ = sess.Wait(context.Background(), regexp.MustCompile("x"), time.Second) // not running
	_, _ = sess.Assert(context.Background(), CheckSpec{Region: RegionSpec{Kind: RegionScreen}, Clauses: []Clause{Present("x")}}, AssertOptions{})

	events := rec.Events()
	if len(events) != 6 {
		t.Fatalf("got %d events, want 6: %+v", len(events), events)
	}
	if rec.LastSeq() != 6 {
		t.Errorf("LastSeq()=%d, want 6", rec.LastSeq())
	}
	if events[0].Kind != EventNote || events[0].Outcome != OutcomeOK {
		t.Errorf("event[0]=%+v, want note ok", events[0])
	}
	if events[1].Kind != EventAction || events[1].Name != "keys" || events[1].Outcome != OutcomeFailed || events[1].Sensitive {
		t.Errorf("event[1]=%+v, want non-sensitive failed keys", events[1])
	}
	if events[2].Kind != EventAction || events[2].Name != "keys" || !events[2].Sensitive {
		t.Errorf("event[2]=%+v, want sensitive keys", events[2])
	}
	if events[3].Kind != EventAction || events[3].Name != "type" || events[3].Input != "hello" || !events[3].Sensitive {
		t.Errorf("event[3]=%+v, want sensitive type hello", events[3])
	}
	if events[4].Kind != EventWait || events[4].Name != "wait" {
		t.Errorf("event[4]=%+v, want wait", events[4])
	}
	if events[5].Kind != EventAssert || events[5].Name != "assert" {
		t.Errorf("event[5]=%+v, want assert", events[5])
	}

	sess.SetRecorder(nil)
	if sess.Recorder() != nil {
		t.Fatal("expected nil recorder after detach")
	}
}

func TestSensitiveInputStaysOutOfTmuxErrors(t *testing.T) {
	tmp := t.TempDir()
	const script = `#!/bin/sh
case "$3" in
    has-session) exit 0 ;;
    display) echo 0 ;;
    send-keys)
        case "$*" in
            *private-failure*) echo "invalid input: $*" >&2; exit 1 ;;
        esac ;;
esac
`
	if err := os.WriteFile(filepath.Join(tmp, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", tmp+string(os.PathListSeparator)+os.Getenv("PATH"))
	sess, err := NewSession(Config{
		StateRoot: filepath.Join(tmp, "state"), EvidenceRoot: filepath.Join(tmp, "evidence"),
		JenkinsURL: "http://127.0.0.1:18080",
	}, "sensitive-input")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, send := range []func(string) error{
		func(value string) error { return sess.Type(ctx, value) },
		func(value string) error { return sess.SendKeysSensitive(ctx, value) },
	} {
		if err := send("private-failure"); err == nil || strings.Contains(err.Error(), "private-failure") {
			t.Fatal("expected a tmux failure without its sensitive input")
		}
	}
}
