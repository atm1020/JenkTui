package driver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Transition outcome errors distinguish why a transient check did not succeed.
// Only ErrTransitionNotObserved means the destination was sampled without seeing
// the transient; none of these errors prove that the transient never rendered.
var (
	// ErrTransitionNotObserved means the destination was sampled but no prior
	// transient matched. Sampling cannot prove that the transient never rendered.
	ErrTransitionNotObserved = errors.New("transient not observed before destination")
	// ErrTransitionBaselineDirty means the pre-key screen was not clear of the
	// transient or destination dialog, so no key was sent.
	ErrTransitionBaselineDirty = errors.New("transition baseline is not clear of the transient and destination dialog; key not sent")
	// ErrTransitionUnfinishedDialog means the destination dialog appeared before
	// satisfying the finished check.
	ErrTransitionUnfinishedDialog = errors.New("destination dialog was not absent but did not satisfy the finished check")
)

const (
	transitionInterval = 10 * time.Millisecond
	transitionTimeout  = 2 * time.Second
)

// TransitionResult reports capture coverage, not continuous terminal coverage.
// Samples includes the pre-key baseline. Timing measures the tmux round trip,
// including command startup, but not parsing or assertion evaluation.
// MaxGap is the longest interval between consecutive samples; it is reported as
// diagnostic telemetry rather than a failure threshold because a transient shorter
// than any gap can slip between discrete captures, while an exhausted window
// (ErrTimeout) means the destination itself was never sampled.
type TransitionResult struct {
	Samples      int
	CaptureTotal time.Duration
	CaptureMax   time.Duration
	MaxGap       time.Duration
	InterimAt    time.Time
	FinishedAt   time.Time
}

// ObserveKeyTransition captures a baseline before sending key once, then looks
// for interim (while the destination dialog is absent) followed by finished.
// It never starts a persistent sampler or leaves the key sender running.
func (s *Session) ObserveKeyTransition(ctx context.Context, key string, interim, finished CheckSpec) (TransitionResult, error) {
	if key == "" || finished.Region.Kind != RegionDialog || finished.RegionGone {
		return TransitionResult{}, fmt.Errorf("%w: transition requires one key and an interior destination dialog check", ErrInvalidArg)
	}
	if err := interim.Validate(); err != nil {
		return TransitionResult{}, err
	}
	if err := finished.Validate(); err != nil {
		return TransitionResult{}, err
	}
	start := time.Now()
	res, err := observeTransition(ctx, s.captureTransitionFrame, func(ctx context.Context) error {
		return s.SendKeys(ctx, key)
	}, interim, finished, func(kind string) { s.history.add(kind, "") })
	s.recordEvent(RecordedEvent{
		Kind: EventAssert, Name: "key transition", Target: finished.Region.String(),
		Expected: interim.Summary() + " before " + finished.Summary(),
		Outcome:  outcomeForError(err), Error: errString(err), DurationMS: time.Since(start).Milliseconds(),
	})
	return res, err
}

func (s *Session) captureTransitionFrame(ctx context.Context) (string, error) {
	// Use one command queue for capture and pane status. A dead pane's retained
	// screen is evidence, but must never satisfy a transition check.
	out, err := s.tmux(ctx, "display-message", "-p", "-t", "jt", "#{pane_dead}", ";", "capture-pane", "-p", "-e", "-t", "jt")
	if err != nil {
		return "", err
	}
	status, raw, ok := strings.Cut(out, "\n")
	if !ok || (status != "0" && status != "1") {
		return "", errors.New("missing pane status during transition capture")
	}
	s.history.add(HistoryKindFrame, raw)
	if status == "1" {
		return "", ErrPaneDead
	}
	return raw, nil
}

func observeTransition(ctx context.Context, capture func(context.Context) (string, error), send func(context.Context) error, interim, finished CheckSpec, mark func(string)) (TransitionResult, error) {
	return observeTransitionWithTimeout(ctx, transitionTimeout, capture, send, interim, finished, mark)
}

func observeTransitionWithTimeout(ctx context.Context, timeout time.Duration, capture func(context.Context) (string, error), send func(context.Context) error, interim, finished CheckSpec, mark func(string)) (TransitionResult, error) {
	window, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var result TransitionResult
	var last time.Time
	sample := func() (*Frame, error) {
		start := time.Now()
		var raw string
		var err error
		if window.Err() == nil {
			raw, err = capture(window)
		}
		if window.Err() != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("%w: insufficient observation window: destination not sampled", ErrTimeout)
		}
		if err != nil {
			return nil, err
		}
		at := time.Now()
		cost := at.Sub(start)
		result.Samples++
		result.CaptureTotal += cost
		result.CaptureMax = max(result.CaptureMax, cost)
		if !last.IsZero() {
			result.MaxGap = max(result.MaxGap, at.Sub(last))
		}
		last = at
		return ParseFrame(raw), nil
	}
	dialogGone := CheckSpec{Region: finished.Region, RegionGone: true}
	before, err := sample()
	if err != nil {
		return result, err
	}
	if !Evaluate(before, dialogGone).OK || Evaluate(before, interim).OK {
		return result, ErrTransitionBaselineDirty
	}

	action := make(chan error, 1)
	go func() { action <- send(window) }()
	defer func() {
		cancel()
		if action != nil {
			<-action
		}
	}()
	ticker := time.NewTicker(transitionInterval)
	defer ticker.Stop()
	for {
		select {
		case err := <-action:
			action = nil
			if err != nil {
				return result, err
			}
		default:
		}
		frame, err := sample()
		if err != nil {
			return result, err
		}
		if Evaluate(frame, finished).OK {
			result.FinishedAt = last
			mark("transition:finished")
			if action != nil {
				err := <-action
				action = nil
				if err != nil {
					return result, err
				}
			}
			if result.InterimAt.IsZero() {
				return result, ErrTransitionNotObserved
			}
			return result, nil
		}
		if !Evaluate(frame, dialogGone).OK {
			return result, ErrTransitionUnfinishedDialog
		}
		if result.InterimAt.IsZero() && Evaluate(frame, interim).OK {
			result.InterimAt = last
			mark("transition:interim")
		}
		select {
		case <-window.Done():
		case <-ticker.C:
		}
	}
}
