package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/store"
)

const testTriggerURL = "http://127.0.0.1" + favoritesJobURLPath

func TestMyRunsRowRequiresMatchingJobBuildAndStatusOnOneLine(t *testing.T) {
	pattern := myRunsRowPattern(testTriggerURL, 2, buildstatus.StatusSuccess)
	name := jobref.ToDisplayName(testTriggerURL)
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

func TestTerminalTriggerPersistence(t *testing.T) {
	build := triggerBuild{Number: 2, QueueID: 10, Result: "SUCCESS"}
	run := observedTriggerRun{Job: jobref.ToDisplayName(testTriggerURL), URL: testTriggerURL, Server: "local", Build: "2", Status: buildstatus.StatusSuccess, EndTime: 123}
	intent := observedTriggerIntent{URL: testTriggerURL, Server: "local", QueueID: 10, Build: "2", State: store.TriggerResolved, ResolvedAt: 123}
	if err := validateTriggerPersistence([]observedTriggerRun{run}, []observedTriggerIntent{intent}, testTriggerURL, build); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*observedTriggerRun, *observedTriggerIntent){
		"stale success row":      func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Build = "1" },
		"wrong server":           func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Server = "local-b" },
		"wrong job":              func(r *observedTriggerRun, _ *observedTriggerIntent) { r.URL += "other" },
		"wrong display name":     func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Job = "other" },
		"wrong result":           func(r *observedTriggerRun, _ *observedTriggerIntent) { r.Status = buildstatus.StatusFailed },
		"run lacks terminal end": func(r *observedTriggerRun, _ *observedTriggerIntent) { r.EndTime = 0 },
		"wrong receipt":          func(_ *observedTriggerRun, i *observedTriggerIntent) { i.QueueID++ },
		"wrong resolved build":   func(_ *observedTriggerRun, i *observedTriggerIntent) { i.Build = "1" },
		"unresolved intent":      func(_ *observedTriggerRun, i *observedTriggerIntent) { i.State = store.TriggerAccepted },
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
