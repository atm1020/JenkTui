package main

import "testing"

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
