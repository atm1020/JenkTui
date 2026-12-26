package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"

	"github.com/atm1020/jenktui/dev/driver"
)

func (b *inspectBundle) events() ([]driver.RecordedEvent, error) {
	data, a, err := b.artifact("events.json")
	if err != nil {
		return nil, err
	}
	if a.Truncated {
		return nil, fmt.Errorf("%w: events.json is truncated", errMissingObservation)
	}
	invalid := errors.New("events.json: expected a UTF-8 JSON event array")
	if !utf8.Valid(data) {
		return nil, invalid
	}
	// The v1 collector's generic JSON sanitizer serializes typed event slices
	// to a JSON string. Accept that single wrapper as well as a direct array.
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte(`"`)) {
		var wrapped string
		if json.Unmarshal(data, &wrapped) != nil {
			return nil, invalid
		}
		data = []byte(wrapped)
	}
	var events []driver.RecordedEvent
	if json.Unmarshal(data, &events) != nil || events == nil {
		return nil, invalid
	}
	if len(events) > 200 {
		return nil, errors.New("events.json: exceeds 200 events")
	}
	prev := 0
	for _, ev := range events {
		if ev.Seq <= prev || ev.Name == "" {
			return nil, errors.New("events.json: invalid sequence or event name")
		}
		switch ev.Kind {
		case driver.EventAssert, driver.EventPrecondition, driver.EventAction, driver.EventWait, driver.EventSnap,
			driver.EventDB, driver.EventJenkins, driver.EventNote, driver.EventLifecycle:
		default:
			return nil, fmt.Errorf("events.json: unsupported event kind at #%d", ev.Seq)
		}
		switch ev.Outcome {
		case driver.OutcomeOK, driver.OutcomeFailed, driver.OutcomeTimeout, driver.OutcomeDead, driver.OutcomeCanceled, driver.OutcomeSkipped:
		default:
			return nil, fmt.Errorf("events.json: unsupported outcome at #%d", ev.Seq)
		}
		prev = ev.Seq
	}
	return events, nil
}

func inspectAssertions(out io.Writer, b *inspectBundle, frame string, list bool, seq int) error {
	events, err := b.events()
	if err != nil {
		if !list {
			return fmt.Errorf("no verdict: %w", err)
		}
		return err
	}
	found := false
	for _, ev := range events {
		if ev.Kind != driver.EventAssert {
			continue
		}
		if list {
			found = true
			fmt.Fprintf(out, "#%d %q recorded=%q expected=%q actual=%q\n", ev.Seq, ev.Name, ev.Outcome, ev.Expected, ev.Actual)
		} else if ev.Seq == seq {
			return inspectEvaluate(out, b, frame, ev)
		}
	}
	if list && found {
		return nil
	}
	if list {
		return fmt.Errorf("%w: no assertions in events.json", errMissingObservation)
	}
	return fmt.Errorf("no verdict: %w: assertion #%d is not in events.json", errMissingObservation, seq)
}

func inspectEvaluate(out io.Writer, b *inspectBundle, name string, ev driver.RecordedEvent) error {
	fmt.Fprintf(out, "Assertion #%d %q recorded=%q\nRecorded expected: %q\nRecorded actual:   %q\n", ev.Seq, ev.Name, ev.Outcome, ev.Expected, ev.Actual)
	spec, err := recordedCheck(ev)
	if err != nil {
		return fmt.Errorf("no verdict: %w", err)
	}
	frame, err := b.frame(name)
	if err != nil {
		return fmt.Errorf("no verdict: %w", err)
	}
	if !frame.styled || frame.artifact.Redacted {
		return fmt.Errorf("no verdict: %w: %s has no intact styled observation", errMissingObservation, frame.artifact.Path)
	}
	fmt.Fprintf(out, "Evaluating only %q; the original assertion-time frames and timing are not recorded.\n", frame.artifact.Path)
	result := driver.Evaluate(frame.Frame, spec)
	if result.HasRegion {
		fmt.Fprintf(out, "Observed region: outer=%s inner=%s\n", result.Region.Outer, result.Region.Inner)
	}
	if result.OK {
		fmt.Fprintln(out, "Frame verdict: PASS")
		return nil
	}
	fmt.Fprintln(out, "Frame verdict: FAIL")
	for _, failure := range result.Failures {
		fmt.Fprintf(out, "  Expected: %q\n  Actual:   %q\n", failure.Clause, failure.Reason)
		for _, observed := range failure.Observed {
			fmt.Fprintf(out, "    %q\n", observed)
		}
	}
	return errors.New("selected frame does not satisfy the recorded assertion")
}
