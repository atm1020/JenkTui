package driver

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestFrameHistoryWrapsInOrderAndExpires(t *testing.T) {
	var h frameHistory
	start := time.Now()
	for i := range historyEntries + 3 {
		h.push(HistoryEntry{At: start.Add(time.Duration(i) * time.Millisecond), Kind: "frame", Text: fmt.Sprint(i)})
	}
	now := start.Add(time.Second)
	h.push(HistoryEntry{At: now, Kind: "assert"})
	got := h.recent(now)
	if got.DroppedFrames != 4 || got.DroppedMarkers != 0 || len(got.Entries) != historyEntries {
		t.Fatalf("bad bounds: %d frames dropped, %d markers dropped, %d entries", got.DroppedFrames, got.DroppedMarkers, len(got.Entries))
	}
	for i, entry := range got.Entries[:historyEntries-1] {
		if entry.Text != fmt.Sprint(i+4) || !entry.At.Before(got.Entries[i+1].At) {
			t.Fatalf("out of order at %d: %+v", i, entry)
		}
	}
	if got.Entries[historyEntries-1].Kind != "assert" {
		t.Fatal("missing assertion marker")
	}
	if expired := h.recent(now.Add(historyAge + time.Nanosecond)); len(expired.Entries) != 0 || expired.DroppedFrames != historyEntries+3 || expired.DroppedMarkers != 1 || h.bytes != 0 {
		t.Fatalf("bad expiry: %+v", expired)
	}
	if got.Entries[0].Text != "4" {
		t.Fatal("snapshot changed after expiry")
	}
}

func TestFrameHistoryByteOverflowKeepsNewestWholeFrame(t *testing.T) {
	var h frameHistory
	h.add("keys", "")
	h.add("frame", "older")
	h.add("frame", strings.Repeat("x", historyBytes))
	h.add("frame", strings.Repeat("y", historyBytes+1))
	h.add("assert", "")
	got := h.snapshot()
	if len(got.Entries) != 2 || got.DroppedFrames != 2 || got.DroppedMarkers != 1 ||
		len(got.Entries[0].Text) != historyBytes || got.Entries[0].Text[0] != 'x' || got.Entries[1].Kind != "assert" {
		t.Fatalf("bad byte retention: %d entries, %d frames dropped, %d markers dropped", len(got.Entries), got.DroppedFrames, got.DroppedMarkers)
	}
}
