package driver

import (
	"sync"
	"time"
)

const (
	historyEntries = 96
	historyBytes   = 192 << 10
	historyAge     = 5 * time.Second
)

// History entry kinds recorded in FrameHistory.
const (
	HistoryKindFrame        = "frame"
	HistoryKindKeys         = "keys"
	HistoryKindAssertFailed = "assert:failed"
)

// HistoryEntry is either a terminal capture or a marker. Markers carry no
// action inputs or assertion arguments; those belong in the event stream.
// Frame text is raw in memory and must be sanitized before export.
type HistoryEntry struct {
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`
	Text string    `json:"text,omitempty"`
}

// FrameHistory is an ordered snapshot, not a live view of the session.
type FrameHistory struct {
	Entries        []HistoryEntry `json:"entries"`
	DroppedFrames  int            `json:"dropped_frames"`
	DroppedMarkers int            `json:"dropped_markers"`
}

// frameHistory holds up to historyBytes of frame payload, plus fixed-size
// metadata. Its zero value is usable. Entries are timestamped under the lock
// so concurrent markers and captures have a single order.
type frameHistory struct {
	mu      sync.Mutex
	entries [historyEntries]HistoryEntry
	head    int
	size    int
	bytes   int
	frames  int
	markers int
}

func (h *frameHistory) add(kind, text string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.push(HistoryEntry{At: time.Now(), Kind: kind, Text: text})
}

func (h *frameHistory) push(entry HistoryEntry) {
	h.expire(entry.At)
	if len(entry.Text) > historyBytes {
		h.countDrop(entry)
		return
	}
	for h.size == len(h.entries) || h.bytes+len(entry.Text) > historyBytes {
		h.evict()
	}
	h.entries[(h.head+h.size)%len(h.entries)] = entry
	h.size++
	h.bytes += len(entry.Text)
}

func (h *frameHistory) expire(now time.Time) {
	for h.size > 0 && now.Sub(h.entries[h.head].At) > historyAge {
		h.evict()
	}
}

func (h *frameHistory) evict() {
	e := &h.entries[h.head]
	h.countDrop(*e)
	h.bytes -= len(e.Text)
	*e = HistoryEntry{}
	h.head = (h.head + 1) % len(h.entries)
	h.size--
}

func (h *frameHistory) countDrop(e HistoryEntry) {
	if e.Kind == HistoryKindFrame {
		h.frames++
	} else {
		h.markers++
	}
}

func (h *frameHistory) snapshot() FrameHistory {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.recent(time.Now())
}

func (h *frameHistory) recent(now time.Time) FrameHistory {
	h.expire(now)
	entries := make([]HistoryEntry, h.size)
	for i := range entries {
		entries[i] = h.entries[(h.head+i)%len(h.entries)]
	}
	return FrameHistory{Entries: entries, DroppedFrames: h.frames, DroppedMarkers: h.markers}
}
