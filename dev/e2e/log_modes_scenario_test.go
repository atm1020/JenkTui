package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

type finalTailStubSession struct {
	DriverSession
	waits     []string
	notes     []string
	snaps     []string
	failMatch string
}

func (s *finalTailStubSession) WaitAssert(_ context.Context, spec driver.CheckSpec, _ time.Duration) (driver.CheckResult, error) {
	var desc []string
	for _, c := range spec.Clauses {
		desc = append(desc, c.Description())
	}
	joined := strings.Join(desc, ", ")
	s.waits = append(s.waits, joined)
	if s.failMatch != "" && strings.Contains(joined, s.failMatch) {
		return driver.CheckResult{}, errors.New("simulated wait failure: " + joined)
	}
	return driver.CheckResult{}, nil
}

func (s *finalTailStubSession) Note(text string) error {
	s.notes = append(s.notes, text)
	return nil
}

func (s *finalTailStubSession) Snap(_ context.Context, name string) (driver.SnapResult, error) {
	s.snaps = append(s.snaps, name)
	return driver.SnapResult{}, nil
}

func TestVerifyLiveLogFinalTailSkipScope(t *testing.T) {
	logPane := driver.PaneRegion("[3] log")
	skip := []SkippedCheck{{Check: logLiveTailTrackCheckID, Issue: "ATM-76", Reason: "race"}}

	t.Run("skipped tail still checks marker, notes, and snaps", func(t *testing.T) {
		sc := &ScenarioContext{Scenario: Scenario{ID: "log-live-follow-and-my-runs", SkippedChecks: skip}}
		sess := &finalTailStubSession{}
		if err := verifyLiveLogFinalTail(t.Context(), sc, sess, logPane, 73, "Finished: SUCCESS", "partial", "verified"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(sess.waits) != 1 || !strings.Contains(sess.waits[0], "Finished: SUCCESS") {
			t.Fatalf("waits = %v, want only Finished: SUCCESS wait", sess.waits)
		}
		if len(sess.notes) != 1 || sess.notes[0] != "partial" {
			t.Fatalf("notes = %v, want [partial]", sess.notes)
		}
		if len(sess.snaps) != 1 || sess.snaps[0] != "log-live-03-drained" {
			t.Fatalf("snaps = %v, want [log-live-03-drained]", sess.snaps)
		}
		if len(sc.skippedChecks) != 1 || sc.skippedChecks[0].Check != logLiveTailTrackCheckID {
			t.Fatalf("skippedChecks = %+v, want %s", sc.skippedChecks, logLiveTailTrackCheckID)
		}
	})

	t.Run("skipped tail still fails if marker wait fails", func(t *testing.T) {
		sc := &ScenarioContext{Scenario: Scenario{ID: "log-live-follow-and-my-runs", SkippedChecks: skip}}
		sess := &finalTailStubSession{failMatch: "Finished: SUCCESS"}
		err := verifyLiveLogFinalTail(t.Context(), sc, sess, logPane, 73, "Finished: SUCCESS", "partial", "verified")
		if err == nil || !strings.Contains(err.Error(), "Finished: SUCCESS") {
			t.Fatalf("err = %v, want Finished: SUCCESS failure", err)
		}
		if len(sess.snaps) != 0 {
			t.Fatalf("snaps = %v, want none on failure", sess.snaps)
		}
	})

	t.Run("unskipped tail runs both waits", func(t *testing.T) {
		sc := &ScenarioContext{Scenario: Scenario{ID: "log-live-follow-and-my-runs"}}
		sess := &finalTailStubSession{}
		if err := verifyLiveLogFinalTail(t.Context(), sc, sess, logPane, 73, "Finished: SUCCESS", "partial", "verified"); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(sess.waits) != 2 || !strings.Contains(sess.waits[0], "Line:") || !strings.Contains(sess.waits[1], "Finished: SUCCESS") {
			t.Fatalf("waits = %v, want Line: then Finished: SUCCESS", sess.waits)
		}
		if len(sess.notes) != 1 || sess.notes[0] != "verified" {
			t.Fatalf("notes = %v, want [verified]", sess.notes)
		}
		if len(sess.snaps) != 1 || sess.snaps[0] != "log-live-03-drained" {
			t.Fatalf("snaps = %v, want [log-live-03-drained]", sess.snaps)
		}
	})
}

func TestLogModesRegexes(t *testing.T) {
	if !tsCompactLineRe.MatchString("09:13:47 INFO  [ci-runner] Starting build") {
		t.Fatal("tsCompactLineRe should match compact timestamp line")
	}
	if !tsRawISOLineRe.MatchString("2026-12-05T09:13:47Z INFO  [ci-runner] Starting build") {
		t.Fatal("tsRawISOLineRe should match raw ISO timestamp line")
	}
	if !liveBadgeRe.MatchString("● LIVE") || !pausedBadgeRe.MatchString("○ PAUSED") {
		t.Fatal("live/paused badge regexes failed")
	}
	if !followOnHintRe.MatchString("[F] ■ follow") || !followOffHintRe.MatchString("[F] □ follow") {
		t.Fatal("follow hint regexes failed")
	}
	if !visualBadgeRe.MatchString(" VISUAL  [y] yank  [esc] exit") {
		t.Fatal("visualBadgeRe failed")
	}
}
