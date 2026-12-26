package driver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// AssertOptions configures timing for Session.Assert.
//
// Timing modes:
//   - Immediate: Timeout == 0 && StableFor == 0 (evaluate a single capture).
//   - Readiness polling: Timeout > 0 && StableFor == 0 (poll until one frame
//     satisfies all clauses simultaneously or Timeout expires).
//   - Immediate stability: Timeout == 0 && StableFor > 0 (must pass immediately
//     and remain continuously passing for StableFor).
//   - Ready-then-stable: Timeout > 0 && StableFor > 0 (wait up to Timeout for
//     the assertion to pass and hold continuously for StableFor).
type AssertOptions struct {
	Timeout      time.Duration
	StableFor    time.Duration
	PollInterval time.Duration
}

// Validate checks that opts has non-negative durations and that StableFor does
// not exceed a non-zero Timeout.
func (opts AssertOptions) Validate() error {
	if opts.Timeout < 0 {
		return fmt.Errorf("%w: timeout must not be negative", ErrInvalidArg)
	}
	if opts.StableFor < 0 {
		return fmt.Errorf("%w: stability window must not be negative", ErrInvalidArg)
	}
	if opts.PollInterval < 0 {
		return fmt.Errorf("%w: poll interval must not be negative", ErrInvalidArg)
	}
	if opts.Timeout > 0 && opts.StableFor > opts.Timeout {
		return fmt.Errorf("%w: stability window (%s) must not exceed timeout (%s)", ErrInvalidArg, opts.StableFor, opts.Timeout)
	}
	return nil
}

func (opts AssertOptions) mode() string {
	switch {
	case opts.Timeout == 0 && opts.StableFor == 0:
		return "immediate"
	case opts.Timeout > 0 && opts.StableFor == 0:
		return "wait"
	case opts.Timeout == 0 && opts.StableFor > 0:
		return "stable"
	default:
		return "wait+stable"
	}
}

// AssertError describes why a terminal assertion failed or timed out, including
// the requested region, resolved rectangle (when found), expected clauses,
// observed rows/cells, and timing details.
type AssertError struct {
	Err           error
	SecondaryErr  error
	Spec          CheckSpec
	ResolvedRect  *Rect
	Mode          string
	Timeout       time.Duration
	StableFor     time.Duration
	Elapsed       time.Duration
	FramesChecked int
	Failures      []ClauseFailure
	LastFrame     *Frame
	CaptureErr    error
}

// Unwrap exposes underlying sentinel/capture errors for errors.Is / errors.As.
func (e *AssertError) Unwrap() []error {
	var errs []error
	if e.Err != nil {
		errs = append(errs, e.Err)
	}
	if e.SecondaryErr != nil && e.SecondaryErr != e.Err {
		errs = append(errs, e.SecondaryErr)
	}
	if e.CaptureErr != nil && e.CaptureErr != e.Err && e.CaptureErr != e.SecondaryErr {
		errs = append(errs, e.CaptureErr)
	}
	return errs
}

// Error formats a multi-line diagnostic showing region, expected condition,
// observed rows/cells, and timeout/timing information.
func (e *AssertError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "assertion failed (mode=%s timeout=%s", e.Mode, e.Timeout)
	if e.StableFor > 0 {
		fmt.Fprintf(&b, " stable=%s", e.StableFor)
	}
	fmt.Fprintf(&b, " elapsed=%s frames=%d): region=%s", e.Elapsed.Round(time.Millisecond), e.FramesChecked, e.Spec.Region)
	if e.ResolvedRect != nil {
		fmt.Fprintf(&b, " rect=%s", *e.ResolvedRect)
	}
	if errors.Is(e.Err, ErrPaneDead) {
		b.WriteString("\n  cause:    app process exited")
	}
	if e.CaptureErr != nil {
		fmt.Fprintf(&b, "\n  capture:  %v", e.CaptureErr)
	}
	for _, f := range e.Failures {
		fmt.Fprintf(&b, "\n  expected: %s", f.Clause)
		fmt.Fprintf(&b, "\n  reason:   %s", f.Reason)
		if len(f.Observed) > 0 {
			b.WriteString("\n  observed:")
			for _, line := range f.Observed {
				fmt.Fprintf(&b, "\n    %s", line)
			}
		}
	}
	return b.String()
}

type frameSource interface {
	captureANSI(ctx context.Context) (string, error)
	paneDead(ctx context.Context) bool
	pollInterval() time.Duration
}

type sessionFrameSource struct {
	s *Session
}

func (sf sessionFrameSource) captureANSI(ctx context.Context) (string, error) {
	return sf.s.tmux(ctx, "capture-pane", "-p", "-e", "-t", "jt")
}

func (sf sessionFrameSource) paneDead(ctx context.Context) bool {
	return sf.s.PaneDead(ctx)
}

func (sf sessionFrameSource) pollInterval() time.Duration {
	if sf.s.cfg.PollInterval > 0 {
		return sf.s.cfg.PollInterval
	}
	return DefaultPollInterval
}

// Frame captures the current ANSI screen from the live session and parses it
// into a display-cell Frame.
func (s *Session) Frame(ctx context.Context) (*Frame, error) {
	raw, err := s.ScreenANSI(ctx)
	if err != nil {
		return nil, err
	}
	return ParseFrame(raw), nil
}

// Assert evaluates spec against the live session using the timing policy in opts.
// All clauses in spec are evaluated simultaneously against each captured frame.
// Capture errors, dead panes, and missing or ambiguous regions never count as
// passing negative assertions.
func (s *Session) Assert(ctx context.Context, spec CheckSpec, opts AssertOptions) (CheckResult, error) {
	start := time.Now()
	if err := spec.Validate(); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAssert, Name: "assert", Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return CheckResult{}, err
	}
	if err := opts.Validate(); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAssert, Name: "assert", Expected: spec.Summary(), Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return CheckResult{}, err
	}
	if err := s.needAlive(ctx); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAssert, Name: "assert", Target: spec.Region.String(), Expected: spec.Summary(), Outcome: outcomeForError(err), Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return CheckResult{}, err
	}

	res, err := runAssert(ctx, sessionFrameSource{s: s}, spec, opts)
	if err != nil {
		var tErr error
		switch {
		case errors.Is(err, ErrPaneDead):
			tErr = s.transcriptf("assert DEAD: %s", spec.Summary())
		case errors.Is(err, ErrTimeout):
			tErr = s.transcriptf("assert TIMEOUT (%s): %s", opts.Timeout, spec.Summary())
		case errors.Is(err, context.Canceled):
			tErr = s.transcriptf("assert CANCELED: %s", spec.Summary())
		case errors.Is(err, context.DeadlineExceeded):
			tErr = s.transcriptf("assert DEADLINE EXCEEDED: %s", spec.Summary())
		default:
			tErr = s.transcriptf("assert FAIL: %s", spec.Summary())
		}
		joined := errors.Join(err, tErr)
		var actual string
		var ae *AssertError
		if errors.As(err, &ae) && len(ae.Failures) > 0 {
			actual = ae.Failures[0].Reason
		}
		s.recordEvent(RecordedEvent{
			Kind:       EventAssert,
			Name:       "assert",
			Target:     spec.Region.String(),
			Expected:   spec.Summary(),
			Actual:     actual,
			Outcome:    outcomeForError(err),
			Error:      joined.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return res, joined
	}
	if err := s.transcriptf("assert ok: %s", spec.Summary()); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAssert, Name: "assert", Target: spec.Region.String(), Expected: spec.Summary(), Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return res, err
	}
	s.recordEvent(RecordedEvent{Kind: EventAssert, Name: "assert", Target: spec.Region.String(), Expected: spec.Summary(), Outcome: OutcomeOK, DurationMS: time.Since(start).Milliseconds()})
	return res, nil
}

// AssertNow evaluates spec immediately against one ANSI screen capture.
func (s *Session) AssertNow(ctx context.Context, spec CheckSpec) (CheckResult, error) {
	return s.Assert(ctx, spec, AssertOptions{})
}

// WaitAssert polls until spec passes on a single frame or timeout expires.
func (s *Session) WaitAssert(ctx context.Context, spec CheckSpec, timeout time.Duration) (CheckResult, error) {
	if timeout <= 0 {
		return CheckResult{}, fmt.Errorf("%w: timeout must be positive", ErrInvalidArg)
	}
	return s.Assert(ctx, spec, AssertOptions{Timeout: timeout})
}

// WaitRegionGone polls until the specified framed dialog or pane is absent from
// the live screen, failing on capture errors, dead panes, or timeout.
func (s *Session) WaitRegionGone(ctx context.Context, region RegionSpec, timeout time.Duration) error {
	if timeout <= 0 {
		return fmt.Errorf("%w: timeout must be positive", ErrInvalidArg)
	}
	_, err := s.Assert(ctx, CheckSpec{Region: region, RegionGone: true}, AssertOptions{Timeout: timeout})
	return err
}

func runAssert(ctx context.Context, src frameSource, spec CheckSpec, opts AssertOptions) (CheckResult, error) {
	if err := spec.Validate(); err != nil {
		return CheckResult{}, err
	}
	if err := opts.Validate(); err != nil {
		return CheckResult{}, err
	}

	start := time.Now()
	mode := opts.mode()
	interval := resolvePollInterval(src, opts)

	makeErr := func(baseErr, secondaryErr, capErr error, frames int, lastFrame *Frame, lastRes CheckResult, extraFailure *ClauseFailure) *AssertError {
		ae := &AssertError{
			Err:           baseErr,
			SecondaryErr:  secondaryErr,
			Spec:          spec,
			Mode:          mode,
			Timeout:       opts.Timeout,
			StableFor:     opts.StableFor,
			Elapsed:       time.Since(start),
			FramesChecked: frames,
			Failures:      lastRes.Failures,
			LastFrame:     lastFrame,
			CaptureErr:    capErr,
		}
		if lastRes.HasRegion {
			rect := lastRes.Region.Outer
			ae.ResolvedRect = &rect
		}
		if extraFailure != nil {
			ae.Failures = append([]ClauseFailure{*extraFailure}, ae.Failures...)
		}
		if len(ae.Failures) == 0 {
			switch {
			case capErr != nil:
				ae.Failures = []ClauseFailure{{
					Clause: spec.Summary(),
					Reason: fmt.Sprintf("capture error: %v", capErr),
				}}
			case errors.Is(baseErr, ErrPaneDead):
				ae.Failures = []ClauseFailure{{
					Clause: spec.Summary(),
					Reason: "app process exited",
				}}
			}
		}
		return ae
	}

	// Mode 1: immediate single-frame evaluation.
	if opts.Timeout == 0 && opts.StableFor == 0 {
		if err := ctx.Err(); err != nil {
			return CheckResult{}, err
		}
		if src.paneDead(ctx) {
			if err := ctx.Err(); err != nil {
				return CheckResult{}, err
			}
			raw, capErr := src.captureANSI(ctx)
			var f *Frame
			var res CheckResult
			if capErr == nil {
				f = ParseFrame(raw)
				res = Evaluate(f, spec)
			}
			return res, makeErr(ErrPaneDead, res.RegionErr, capErr, boolToInt(f != nil), f, res, nil)
		}
		raw, capErr := src.captureANSI(ctx)
		if capErr != nil {
			if err := ctx.Err(); err != nil {
				return CheckResult{}, err
			}
			return CheckResult{}, makeErr(capErr, nil, capErr, 0, nil, CheckResult{}, nil)
		}
		f := ParseFrame(raw)
		res := Evaluate(f, spec)
		if err := ctx.Err(); err != nil {
			return CheckResult{}, err
		}
		if src.paneDead(ctx) {
			if err := ctx.Err(); err != nil {
				return CheckResult{}, err
			}
			return res, makeErr(ErrPaneDead, res.RegionErr, nil, 1, f, res, nil)
		}
		if res.OK {
			return res, nil
		}
		baseErr := ErrAssertionFailed
		if res.RegionErr != nil {
			baseErr = res.RegionErr
		}
		return res, makeErr(baseErr, nil, nil, 1, f, res, nil)
	}

	// Mode 2: immediate stability window (must pass on frame 1 and stay passing
	// continuously for StableFor).
	if opts.Timeout == 0 && opts.StableFor > 0 {
		var stableStart time.Time
		frames := 0
		timer := time.NewTimer(interval)
		defer timer.Stop()

		for {
			if err := ctx.Err(); err != nil {
				return CheckResult{}, err
			}
			if src.paneDead(ctx) {
				if err := ctx.Err(); err != nil {
					return CheckResult{}, err
				}
				raw, capErr := src.captureANSI(ctx)
				var f *Frame
				var res CheckResult
				if capErr == nil {
					f = ParseFrame(raw)
					res = Evaluate(f, spec)
				}
				return res, makeErr(ErrPaneDead, res.RegionErr, capErr, frames, f, res, nil)
			}
			raw, capErr := src.captureANSI(ctx)
			if capErr != nil {
				if err := ctx.Err(); err != nil {
					return CheckResult{}, err
				}
				return CheckResult{}, makeErr(capErr, nil, capErr, frames, nil, CheckResult{}, nil)
			}
			frames++
			f := ParseFrame(raw)
			res := Evaluate(f, spec)
			if err := ctx.Err(); err != nil {
				return CheckResult{}, err
			}
			if src.paneDead(ctx) {
				if err := ctx.Err(); err != nil {
					return CheckResult{}, err
				}
				return res, makeErr(ErrPaneDead, res.RegionErr, nil, frames, f, res, nil)
			}
			if !res.OK {
				baseErr := ErrAssertionFailed
				if res.RegionErr != nil {
					baseErr = res.RegionErr
				}
				var extra *ClauseFailure
				if !stableStart.IsZero() {
					extra = &ClauseFailure{
						Clause: spec.Summary(),
						Reason: fmt.Sprintf("stability broken after %s (required %s)", time.Since(stableStart).Round(time.Millisecond), opts.StableFor),
					}
				}
				return res, makeErr(baseErr, nil, nil, frames, f, res, extra)
			}
			now := time.Now()
			if stableStart.IsZero() {
				stableStart = now
			} else if now.Sub(stableStart) >= opts.StableFor {
				return res, nil
			}
			wait := min(interval, max(time.Millisecond, opts.StableFor-now.Sub(stableStart)))
			timer.Reset(wait)
			select {
			case <-ctx.Done():
				return CheckResult{}, ctx.Err()
			case <-timer.C:
			}
		}
	}

	// Mode 3 & 4: bounded readiness polling (with optional StableFor streak).
	deadline := start.Add(opts.Timeout)
	timer := time.NewTimer(interval)
	defer timer.Stop()

	var (
		stableStart time.Time
		frames      int
		lastFrame   *Frame
		lastRes     CheckResult
		lastCapErr  error
	)

	for {
		if err := ctx.Err(); err != nil {
			return CheckResult{}, err
		}

		raw, capErr := src.captureANSI(ctx)
		if capErr != nil {
			stableStart = time.Time{}
			lastCapErr = capErr
		} else {
			lastCapErr = nil
			frames++
			lastFrame = ParseFrame(raw)
			lastRes = Evaluate(lastFrame, spec)
			if lastRes.OK {
				if err := ctx.Err(); err != nil {
					return CheckResult{}, err
				}
				if src.paneDead(ctx) {
					if err := ctx.Err(); err != nil {
						return CheckResult{}, err
					}
					return lastRes, makeErr(ErrPaneDead, lastRes.RegionErr, nil, frames, lastFrame, lastRes, nil)
				}
				if opts.StableFor == 0 {
					return lastRes, nil
				}
				now := time.Now()
				if stableStart.IsZero() {
					stableStart = now
				} else if now.Sub(stableStart) >= opts.StableFor {
					return lastRes, nil
				}
				if now.After(deadline) {
					extra := &ClauseFailure{
						Clause: spec.Summary(),
						Reason: fmt.Sprintf("condition held for only %s before timeout (required stable %s)", now.Sub(stableStart).Round(time.Millisecond), opts.StableFor),
					}
					return lastRes, makeErr(ErrTimeout, nil, nil, frames, lastFrame, lastRes, extra)
				}
				remStable := max(time.Millisecond, opts.StableFor-now.Sub(stableStart))
				remDeadline := max(time.Millisecond, deadline.Sub(now))
				wait := min(interval, min(remStable, remDeadline))
				timer.Reset(wait)
				select {
				case <-ctx.Done():
					return CheckResult{}, ctx.Err()
				case <-timer.C:
				}
				continue
			}
			stableStart = time.Time{}
		}

		if err := ctx.Err(); err != nil {
			return CheckResult{}, err
		}
		if src.paneDead(ctx) {
			if err := ctx.Err(); err != nil {
				return CheckResult{}, err
			}
			return lastRes, makeErr(ErrPaneDead, lastRes.RegionErr, lastCapErr, frames, lastFrame, lastRes, nil)
		}
		if time.Now().After(deadline) {
			return lastRes, makeErr(ErrTimeout, lastRes.RegionErr, lastCapErr, frames, lastFrame, lastRes, nil)
		}

		wait := min(interval, max(time.Millisecond, time.Until(deadline)))
		timer.Reset(wait)
		select {
		case <-ctx.Done():
			return CheckResult{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func resolvePollInterval(src frameSource, opts AssertOptions) time.Duration {
	interval := opts.PollInterval
	if interval <= 0 {
		interval = src.pollInterval()
	}
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	if opts.StableFor > 0 && opts.PollInterval == 0 && interval > opts.StableFor/2 {
		interval = max(10*time.Millisecond, opts.StableFor/2)
	}
	return interval
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
