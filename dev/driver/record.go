package driver

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

// EventKind categorizes a declarative action, wait, assertion, or lifecycle
// event recorded during a terminal session for replay and failure triage.
type EventKind string

const (
	EventPrecondition EventKind = "precondition"
	EventAction       EventKind = "action"
	EventWait         EventKind = "wait"
	EventAssert       EventKind = "assert"
	EventSnap         EventKind = "snap"
	EventDB           EventKind = "db"
	EventJenkins      EventKind = "jenkins"
	EventNote         EventKind = "note"
	EventLifecycle    EventKind = "lifecycle"
)

// EventOutcome reports the result of a recorded event.
type EventOutcome string

const (
	OutcomeOK       EventOutcome = "ok"
	OutcomeFailed   EventOutcome = "failed"
	OutcomeTimeout  EventOutcome = "timeout"
	OutcomeDead     EventOutcome = "dead"
	OutcomeCanceled EventOutcome = "canceled"
	OutcomeSkipped  EventOutcome = "skipped"
)

// RecordedEvent is one ordered, timestamped declarative step emitted by a
// Session or E2E harness. Input, Expected, Actual, and Error hold raw values
// in memory and must be sanitized before writing to an exported failure bundle.
type RecordedEvent struct {
	Seq        int          `json:"seq"`
	Timestamp  string       `json:"timestamp"`
	DurationMS int64        `json:"duration_ms,omitempty"`
	Kind       EventKind    `json:"kind"`
	Name       string       `json:"name"`
	Target     string       `json:"target,omitempty"`
	Input      string       `json:"input,omitempty"`
	Expected   string       `json:"expected,omitempty"`
	Actual     string       `json:"actual,omitempty"`
	Outcome    EventOutcome `json:"outcome"`
	Error      string       `json:"error,omitempty"`
	Sensitive  bool         `json:"sensitive,omitempty"`
}

// EventRecorder receives recorded session events. Implementations must be safe
// for concurrent use.
type EventRecorder interface {
	Record(ev RecordedEvent)
}

type eventRecorderBox struct {
	r EventRecorder
}

// SetRecorder installs an optional EventRecorder on the session. Pass nil to
// detach the current recorder.
func (s *Session) SetRecorder(r EventRecorder) {
	if r == nil {
		s.recorder.Store(nil)
		return
	}
	s.recorder.Store(&eventRecorderBox{r: r})
}

// Recorder returns the currently attached EventRecorder, or nil if none is set.
func (s *Session) Recorder() EventRecorder {
	box := s.recorder.Load()
	if box == nil {
		return nil
	}
	return box.r
}

func (s *Session) recordEvent(ev RecordedEvent) {
	if ev.Kind == EventAssert || ev.Kind == EventWait {
		s.history.add(string(ev.Kind)+":"+string(ev.Outcome), "")
	}
	box := s.recorder.Load()
	if box == nil || box.r == nil {
		return
	}
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	box.r.Record(ev)
}

// OutcomeForError maps a driver error to an EventOutcome.
func OutcomeForError(err error) EventOutcome {
	switch {
	case err == nil:
		return OutcomeOK
	case errors.Is(err, ErrPaneDead):
		return OutcomeDead
	case errors.Is(err, ErrTimeout):
		return OutcomeTimeout
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return OutcomeCanceled
	default:
		return OutcomeFailed
	}
}

func outcomeForError(err error) EventOutcome {
	return OutcomeForError(err)
}

// MemoryRecorder is a thread-safe, bounded in-memory EventRecorder. When
// maxEvents is exceeded, the oldest events are dropped while preserving
// monotonic sequence numbers.
type MemoryRecorder struct {
	mu      sync.Mutex
	max     int
	nextSeq int
	dropped int
	events  []RecordedEvent
}

// NewMemoryRecorder creates a bounded MemoryRecorder. A non-positive maxEvents
// defaults to 200.
func NewMemoryRecorder(maxEvents int) *MemoryRecorder {
	if maxEvents <= 0 {
		maxEvents = 200
	}
	return &MemoryRecorder{max: maxEvents}
}

// Record assigns a monotonic sequence number and UTC timestamp (if missing)
// and appends ev to the bounded buffer.
func (m *MemoryRecorder) Record(ev RecordedEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	ev.Seq = m.nextSeq
	if ev.Timestamp == "" {
		ev.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if len(m.events) >= m.max {
		copy(m.events, m.events[1:])
		m.events[len(m.events)-1] = ev
		m.dropped++
		return
	}
	m.events = append(m.events, ev)
}

// Events returns a snapshot copy of retained events in chronological order.
func (m *MemoryRecorder) Events() []RecordedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.events)
}

// LastSeq returns the highest sequence number assigned so far, or 0 if empty.
func (m *MemoryRecorder) LastSeq() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nextSeq
}

// Dropped returns how many older events were evicted to stay within bounds.
func (m *MemoryRecorder) Dropped() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dropped
}

// LastPassing returns a copy of the most recent event with OutcomeOK, or nil.
func (m *MemoryRecorder) LastPassing() *RecordedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ev := range slices.Backward(m.events) {
		if ev.Outcome == OutcomeOK {
			copyEv := ev
			return &copyEv
		}
	}
	return nil
}

// FirstFailed returns a copy of the earliest retained non-OK/non-skipped event, or nil.
func (m *MemoryRecorder) FirstFailed() *RecordedEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.events {
		switch m.events[i].Outcome {
		case OutcomeOK, OutcomeSkipped:
			continue
		default:
			ev := m.events[i]
			return &ev
		}
	}
	return nil
}
