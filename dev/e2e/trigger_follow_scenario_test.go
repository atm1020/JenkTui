package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
	"github.com/charmbracelet/x/ansi"
)

const testTriggerURL = "http://127.0.0.1" + favoritesJobURLPath

func TestMyRunsRowRequiresMatchingJobBuildAndStatusOnOneLine(t *testing.T) {
	pattern := myRunsRowPattern(2, "Success")
	name := "DevTeam  Frontend  mobile-app"
	row := func(job, number, status string) string {
		return fmt.Sprintf("│▸ %s   #%s   ✓ %s   29s │", job, number, status)
	}
	if !pattern.MatchString(row(name, "2", "Success")) {
		t.Fatal("did not match the correlated terminal row")
	}
	for name, frame := range map[string]string{
		"stale success beside active run": row(name, "1", "Success") + "\n" + row(name, "2", "In progress"),
		"another job's success":           row("another-job", "2", "Success"),
		"build ID prefix":                 row(name, "20", "Success"),
		"split across rows":               name + "\n   #2   ✓ Success",
	} {
		t.Run(name, func(t *testing.T) {
			if pattern.MatchString(frame) {
				t.Fatalf("accepted false completion: %s", frame)
			}
		})
	}
}

func TestMyRunsTriggerFeedbackRequiresSpinnerOnActedOnRow(t *testing.T) {
	const width = 64
	row := func(build int, status string, selected bool) string {
		text := fmt.Sprintf("  %s  #%d  %s", triggerJobDisplay, build, status)
		text += strings.Repeat(" ", width-ansi.StringWidth(text))
		if selected {
			text = "\x1b[7m" + text + "\x1b[0m"
		}
		return "│" + text + "│\n"
	}
	pane := func(rows ...string) string {
		return "╭─ runs " + strings.Repeat("─", width-7) + "╮\n" + strings.Join(rows, "") + "╰" + strings.Repeat("─", width) + "╯\n"
	}
	good := row(2, "⣾ Triggering", true)
	success := row(2, "✓ Success", true)
	feedback := myRunsTriggerFeedbackSpec(2)
	if got := driver.Evaluate(driver.ParseFrame(pane(good)), feedback); !got.OK {
		t.Fatalf("right selected row did not match: %+v", got)
	}
	for name, frame := range map[string]string{
		"footer match":   pane(success) + "Local │ My Runs " + triggerJobDisplay + "  #2  ⣾ Triggering\n",
		"different pane": strings.Replace(pane(good), "runs", "jobs", 1),
		"wrong build":    pane(row(20, "⣾ Triggering", true), row(2, "✓ Success", false)),
		"unselected":     pane(row(1, "✓ Success", true), row(2, "⣾ Triggering", false)),
		"no spinner":     pane(row(2, "✓ Triggering", true)),
	} {
		t.Run(name, func(t *testing.T) {
			if driver.Evaluate(driver.ParseFrame(frame), feedback).OK {
				t.Fatal("matched feedback outside the acted-on selected row and status")
			}
		})
	}
}

func TestTerminalTriggerPersistence(t *testing.T) {
	build := triggerBuild{Number: 2, QueueID: 10, Result: "SUCCESS"}
	run := observedTriggerRun{Job: "DevTeam  Frontend  mobile-app", URL: testTriggerURL, Server: "local", Build: "2", Status: "SUCCESS", EndTime: 123}
	intent := observedTriggerIntent{URL: testTriggerURL, Server: "local", QueueID: 10, Build: "2", State: "resolved", ResolvedAt: 123}
	if err := validateTriggerPersistence([]observedTriggerRun{run}, []observedTriggerIntent{intent}, testTriggerURL, build); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*observedTriggerRun, *observedTriggerIntent){
		"stale success row":      func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Build = "1" },
		"wrong server":           func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Server = "local-b" },
		"wrong job":              func(r *observedTriggerRun, _ *observedTriggerIntent) { r.URL += "other" },
		"wrong display name":     func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Job = "other" },
		"wrong result":           func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Status = "FAILED" },
		"run lacks terminal end": func(r *observedTriggerRun, _ *observedTriggerIntent) { r.EndTime = 0 },
		"wrong receipt":          func(_ *observedTriggerRun, i *observedTriggerIntent) { i.QueueID++ },
		"wrong resolved build":   func(_ *observedTriggerRun, i *observedTriggerIntent) { i.Build = "1" },
		"unresolved intent":      func(_ *observedTriggerRun, i *observedTriggerIntent) { i.State = "accepted" },
		"no resolution time":     func(_ *observedTriggerRun, i *observedTriggerIntent) { i.ResolvedAt = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			r, i := run, intent
			mutate(&r, &i)
			if err := validateTriggerPersistence([]observedTriggerRun{r}, []observedTriggerIntent{i}, testTriggerURL, build); err == nil {
				t.Fatal("accepted inconsistent Jenkins and SQLite observations")
			}
		})
	}
	if err := validateTriggerPersistence([]observedTriggerRun{run}, []observedTriggerIntent{intent, intent}, testTriggerURL, build); err == nil {
		t.Fatal("accepted duplicate intents at completion")
	}
}

// Only the My Runs open and diagnostic operations are needed to exercise a
// timeout. Any additional user action (including refresh) fails the test.
type triggerTimeoutSession struct {
	DriverSession
	cancel context.CancelFunc
	calls  []string
}

func (s *triggerTimeoutSession) SendKeys(_ context.Context, keys ...string) error {
	s.calls = append(s.calls, keys...)
	return nil
}

func (s *triggerTimeoutSession) WaitAssert(_ context.Context, _ driver.CheckSpec, _ time.Duration) (driver.CheckResult, error) {
	if len(s.calls) == 1 {
		s.calls = append(s.calls, "footer ready")
		return driver.CheckResult{}, nil
	}
	s.cancel()
	return driver.CheckResult{}, context.DeadlineExceeded
}

func (s *triggerTimeoutSession) Snap(ctx context.Context, name string) (driver.SnapResult, error) {
	s.calls = append(s.calls, name)
	return driver.SnapResult{}, ctx.Err()
}

func (s *triggerTimeoutSession) QueryDB(ctx context.Context, query string) (string, error) {
	s.calls = append(s.calls, query)
	return "", ctx.Err()
}

func (s *triggerTimeoutSession) Jenkins(ctx context.Context, path string) ([]byte, error) {
	s.calls = append(s.calls, path)
	return []byte(`{"fullName":"DevTeam/Frontend/mobile-app"}`), ctx.Err()
}

func (s *triggerTimeoutSession) Note(note string) error {
	s.calls = append(s.calls, note)
	return nil
}

func TestTriggerTimeoutCapturesObservations(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sess := &triggerTimeoutSession{cancel: cancel}
	err := followTriggeredRun(ctx, sess, testTriggerURL, triggerJob{NextBuildNumber: 2}, 10)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		t.Fatalf("expected observation deadline, got %v", err)
	}
	want := []string{"m", "footer ready", "my-runs-failure", triggerRunsQuery, triggerIntentsQuery, triggerJobAPI}
	if len(sess.calls) != len(want)+1 || !slices.Equal(sess.calls[:len(want)], want) {
		t.Fatalf("timeout diagnostics = %v, want %v plus Jenkins observation note", sess.calls, want)
	}
}

type triggerFeedbackSession struct {
	DriverSession
	transitionErr error
	calls         []string
	notes         []string
}

func (s *triggerFeedbackSession) WaitAssert(_ context.Context, _ driver.CheckSpec, _ time.Duration) (driver.CheckResult, error) {
	s.calls = append(s.calls, "wait-assert")
	return driver.CheckResult{}, nil
}

func (s *triggerFeedbackSession) ObserveKeyTransition(_ context.Context, key string, _, _ driver.CheckSpec) (driver.TransitionResult, error) {
	s.calls = append(s.calls, "observe:"+key)
	return driver.TransitionResult{Samples: 3, MaxGap: 10 * time.Millisecond}, s.transitionErr
}

func (s *triggerFeedbackSession) Note(note string) error {
	s.notes = append(s.notes, note)
	return nil
}

func (s *triggerFeedbackSession) Snap(_ context.Context, name string) (driver.SnapResult, error) {
	s.calls = append(s.calls, "snap:"+name)
	return driver.SnapResult{}, nil
}

func (s *triggerFeedbackSession) SendKeys(_ context.Context, keys ...string) error {
	s.calls = append(s.calls, "keys:"+strings.Join(keys, ","))
	return nil
}

func (s *triggerFeedbackSession) WaitRegionGone(_ context.Context, _ driver.RegionSpec, _ time.Duration) error {
	s.calls = append(s.calls, "dialog-gone")
	return nil
}

func (s *triggerFeedbackSession) QueryDB(_ context.Context, query string) (string, error) {
	s.calls = append(s.calls, "db")
	if strings.Contains(strings.ToUpper(query), "COUNT(*)") {
		return "count\n---\n1", nil
	}
	return "", nil
}

func (s *triggerFeedbackSession) Jenkins(_ context.Context, path string) ([]byte, error) {
	s.calls = append(s.calls, "jenkins:"+path)
	return []byte(`{"fullName":"DevTeam/Frontend/mobile-app"}`), nil
}

func TestVerifyMyRunsTriggerFeedbackHandlesMissAsInconclusive(t *testing.T) {
	sess := &triggerFeedbackSession{transitionErr: driver.ErrTransitionNotObserved}
	if err := verifyMyRunsTriggerFeedback(t.Context(), sess, 2); err != nil {
		t.Fatalf("missed transient should be inconclusive, got error: %v", err)
	}
	if len(sess.notes) != 1 || !strings.Contains(sess.notes[0], "inconclusive") {
		t.Fatalf("expected inconclusive coverage note, got %v", sess.notes)
	}
	want := []string{"wait-assert", "observe:C-b", "snap:my-runs-trigger-confirmation", "keys:Escape", "dialog-gone", "wait-assert", "db"}
	if !slices.Equal(sess.calls, want) {
		t.Fatalf("calls = %v, want %v", sess.calls, want)
	}
}

func TestVerifyMyRunsTriggerFeedbackFailsAndCapturesOnRealError(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"insufficient window", driver.ErrTimeout},
		{"unfinished dialog", driver.ErrTransitionUnfinishedDialog},
		{"pane dead", driver.ErrPaneDead},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := &triggerFeedbackSession{transitionErr: tc.err}
			err := verifyMyRunsTriggerFeedback(t.Context(), sess, 2)
			if !errors.Is(err, tc.err) {
				t.Fatalf("expected %v, got %v", tc.err, err)
			}
			if !slices.Contains(sess.calls, "snap:my-runs-failure") {
				t.Fatalf("expected failure snapshot capture, got calls=%v", sess.calls)
			}
		})
	}
}
