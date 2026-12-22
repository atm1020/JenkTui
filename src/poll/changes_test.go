package poll

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/store"
)

const sharedJobURL = "http://jenkins/job/demo/"

// sharedStores opens one database the way two processes do.
func sharedStores(t *testing.T) (dir string, own, other *store.Store) {
	t.Helper()
	dir = t.TempDir()
	own, other = store.NewForServer(dir, "server-a"), store.NewForServer(dir, "server-a")
	t.Cleanup(func() { _ = own.Close(); _ = other.Close() })
	return dir, own, other
}

func agentIntent(id string, queueID *int64) store.TriggerIntentRecord {
	now := time.Now()
	return store.TriggerIntentRecord{
		IntentID: id, Actor: store.ActorAgent, JobURL: sharedJobURL, BaselineBuild: 41, QueueID: queueID,
		State: store.TriggerAccepted, CreatedAt: now.UnixMilli(), AcceptedAt: now.UnixMilli(),
		ExpiresAt: now.Add(time.Hour).UnixMilli(),
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// tickUntil advances one poll interval at a time until check passes. The change
// loop and the scheduler share the clock, so one advance may return before the
// change loop has finished its pass.
func tickUntil(t *testing.T, clock *fakeClock, interval time.Duration, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		clock.advance(t, interval)
		time.Sleep(time.Millisecond)
	}
}

func runsChanged(m *Manager) func() bool {
	return func() bool {
		select {
		case delivery := <-m.Results():
			return delivery.Batch.RunsChanged
		default:
			return false
		}
	}
}

func hasDemand(m *Manager, target Target) func() bool {
	return func() bool {
		_, ok := m.watches.demand(target)
		return ok
	}
}

func TestRunningManagerFollowsAnotherProcess(t *testing.T) {
	_, own, other := sharedStores(t)
	clock := newFakeClock()
	manager := newManager(Config{PollInterval: time.Second}, noopExecutor{})
	manager.repo, manager.clock = storeRepository{store: own}, clock
	manager.Start()
	t.Cleanup(manager.Stop)

	window := Target{Kind: TargetJobWindow, JobURL: sharedJobURL}
	exact := Target{Kind: TargetExactRun, JobURL: sharedJobURL, BuildNumber: 42}

	must(t, other.TrackTriggerIntent(t.Context(), agentIntent("agent", store.QueueID(7))))
	tickUntil(t, clock, time.Second, "the new trigger to be polled", hasDemand(manager, window))
	tickUntil(t, clock, time.Second, "the new trigger to be announced", runsChanged(manager))

	// Resolved elsewhere: its job window is no longer needed, its run is.
	must(t, other.FinishTriggerIntent(t.Context(), "agent", store.TriggerResolved, "42", 1))
	tickUntil(t, clock, time.Second, "the resolved run to be polled", hasDemand(manager, exact))
	tickUntil(t, clock, time.Second, "the job window to be released", func() bool { return !hasDemand(manager, window)() })
	tickUntil(t, clock, time.Second, "the new run to be announced", runsChanged(manager))

	// Only an existing row changes here; there is no trigger to notice.
	must(t, other.UpdateRun(sharedJobURL+"#42", buildstatus.StatusSuccess, 20, 10, 10))
	tickUntil(t, clock, time.Second, "the changed run to be announced", runsChanged(manager))
	tickUntil(t, clock, time.Second, "the finished run to be released", func() bool { return !hasDemand(manager, exact)() })
}

func TestOwnWritesAreNotForeignChanges(t *testing.T) {
	_, own, _ := sharedStores(t)
	manager := newManager(Config{}, noopExecutor{})
	manager.repo = storeRepository{store: own}
	defer manager.Stop()
	if changed, err := manager.loadDurableChanges(); err != nil || !changed {
		t.Fatalf("first load = %v, %v, want a load", changed, err)
	}
	must(t, own.AddRun(store.RunRecord{ID: "a", JobURL: sharedJobURL, BuildID: "1", Status: "SUCCESS"}))
	if changed, err := manager.loadDurableChanges(); err != nil || changed {
		t.Fatalf("load after own write = %v, %v, want no change", changed, err)
	}
}

// failingRepository fails the reads that follow a detected change.
type failingRepository struct {
	repository
	activeErr, triggerErr error
}

func (r *failingRepository) activeRuns(ctx context.Context) ([]Target, error) {
	if r.activeErr != nil {
		return nil, r.activeErr
	}
	return r.repository.activeRuns(ctx)
}

func (r *failingRepository) unresolvedTriggers(ctx context.Context) ([]TriggerIntent, error) {
	if r.triggerErr != nil {
		return nil, r.triggerErr
	}
	return r.repository.unresolvedTriggers(ctx)
}

func TestChangeSurvivesFailedReload(t *testing.T) {
	errBusy := errors.New("database is locked")
	for name, repo := range map[string]*failingRepository{
		"active runs": {activeErr: errBusy},
		"triggers":    {triggerErr: errBusy},
	} {
		t.Run(name, func(t *testing.T) {
			_, own, other := sharedStores(t)
			manager := newManager(Config{}, noopExecutor{})
			defer manager.Stop()
			manager.repo = storeRepository{store: own}
			if _, err := manager.loadDurableChanges(); err != nil {
				t.Fatal(err)
			}
			must(t, other.TrackTriggerIntent(t.Context(), agentIntent("agent", nil)))

			repo.repository, manager.repo = manager.repo, repo
			if changed, err := manager.loadDurableChanges(); !errors.Is(err, errBusy) || changed {
				t.Fatalf("load = %v, %v, want the read error", changed, err)
			}
			repo.activeErr, repo.triggerErr = nil, nil
			if changed, err := manager.loadDurableChanges(); err != nil || !changed {
				t.Fatalf("retry = %v, %v, want the missed change", changed, err)
			}
			if !hasDemand(manager, Target{Kind: TargetJobWindow, JobURL: sharedJobURL})() {
				t.Fatal("the missed trigger is not polled")
			}
		})
	}
}

// scriptedQueue answers each lookup with the next receipt, then repeats the last.
type scriptedQueue struct{ receipts []queueReceipt }

func (q *scriptedQueue) resolve(context.Context, int64) (queueReceipt, error) {
	receipt := q.receipts[0]
	if len(q.receipts) > 1 {
		q.receipts = q.receipts[1:]
	}
	return receipt, nil
}

// A human trigger leaves the queue between the receipt check and the window
// request, while an agent's replay still waits for its build. The replay must
// not take the human's build.
func TestReplayDoesNotTakeBuildThatJustLeftTheQueue(t *testing.T) {
	_, own, _ := sharedStores(t)
	manager := newManager(Config{}, noopExecutor{})
	defer manager.Stop()
	manager.repo = storeRepository{store: own}
	manager.queue = &scriptedQueue{receipts: []queueReceipt{{state: queueWaiting}, {state: queueExecutable, number: 42}}}
	must(t, own.TrackTriggerIntent(t.Context(), agentIntent("a-replay", nil)))
	human := agentIntent("b-trigger", store.QueueID(7))
	human.Actor = store.ActorHuman
	must(t, own.TrackTriggerIntent(t.Context(), human))
	if _, err := manager.loadDurableChanges(); err != nil {
		t.Fatal(err)
	}

	running := func(number BuildNumber) RunSnapshot {
		return RunSnapshot{BuildNumber: number, Status: buildstatus.StatusInProgress, Activity: buildstatus.ActivityRunning}
	}
	source := &countingObservationSource{window: Observation{
		Target: Target{Kind: TargetJobWindow, JobURL: sharedJobURL}, Runs: []RunSnapshot{running(42), running(43)},
	}}
	work := jobWork{jobURL: sharedJobURL, demands: manager.watches.demandsSnapshot()}
	must(t, pollingExecutor{manager: manager, source: source}.execute(t.Context(), work))

	runs, err := own.GetAll()
	must(t, err)
	got := map[string]store.Actor{}
	for _, run := range runs {
		got[run.BuildID] = run.Actor
	}
	if len(got) != 2 || got["42"] != store.ActorHuman || got["43"] != store.ActorAgent {
		t.Fatalf("actors = %v, want human 42 and agent 43", got)
	}
}

func TestTwoManagersResolveOneTriggerOnce(t *testing.T) {
	_, own, other := sharedStores(t)
	must(t, other.TrackTriggerIntent(t.Context(), agentIntent("agent", store.QueueID(7))))
	stale, err := storeRepository{store: own}.unresolvedTriggers(t.Context())
	must(t, err)

	for _, runStore := range []*store.Store{other, own} {
		manager := newManager(Config{}, noopExecutor{})
		defer manager.Stop()
		manager.repo = storeRepository{store: runStore}
		// own resolves from a list it read before other finished the trigger.
		must(t, manager.resolveTrigger(t.Context(), stale[0], 42, time.Now()))
		if !hasDemand(manager, Target{Kind: TargetExactRun, JobURL: sharedJobURL, BuildNumber: 42})() {
			t.Fatal("the resolved run is not polled")
		}
	}
	runs, err := own.GetAll()
	if err != nil || len(runs) != 1 || runs[0].Actor != store.ActorAgent {
		t.Fatalf("runs = %#v, %v, want one agent run", runs, err)
	}
}

// Track, reconcile, and the change loop share the demand lock while another
// process keeps writing. Run with -race; a lock-order mistake would hang here.
func TestDemandLockUnderConcurrentUse(t *testing.T) {
	_, own, other := sharedStores(t)
	manager := newManager(Config{PollInterval: time.Millisecond}, noopExecutor{})
	manager.repo = storeRepository{store: own}
	manager.queue = &lockedQueue{}
	manager.Start()

	done := make(chan error, 2)
	go func() {
		for i := range 40 {
			intent := agentIntent(string(rune('A'+i)), store.QueueID(int64(i+1)))
			if err := other.TrackTriggerIntent(context.Background(), intent); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	go func() {
		for range 40 {
			intent, err := NewTriggerIntent(store.ActorHuman, sharedJobURL, 41, time.Now())
			if err == nil {
				err = manager.Track(context.Background(), intent)
			}
			if err == nil {
				err = manager.reconcileTriggers(context.Background(), sharedJobURL)
			}
			if err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for range 2 {
		select {
		case err := <-done:
			must(t, err)
		case <-time.After(30 * time.Second):
			t.Fatal("deadlock")
		}
	}
	stopWithin(t, manager, time.Second)
}

type lockedQueue struct{}

func (*lockedQueue) resolve(_ context.Context, id int64) (queueReceipt, error) {
	return queueReceipt{state: queueExecutable, number: BuildNumber(100 + id)}, nil
}

func stopWithin(t *testing.T, manager *Manager, limit time.Duration) {
	t.Helper()
	stopped := make(chan struct{})
	go func() {
		manager.Stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(limit):
		t.Fatalf("Stop did not return within %s", limit)
	}
}

// SQLite's busy wait ignores cancellation for up to five seconds. A trigger
// stuck in it holds the demand lock and the only connection, and the change
// loop waiting behind it must still let Stop return.
func TestStopReturnsWhileDatabaseIsLocked(t *testing.T) {
	dir, own, other := sharedStores(t)
	clock := newFakeClock()
	manager := newManager(Config{PollInterval: time.Second}, noopExecutor{})
	manager.repo, manager.clock = storeRepository{store: own}, clock
	manager.Start()

	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "runs.db")+"?_txlock=immediate")
	must(t, err)
	defer func() { _ = db.Close() }()
	must(t, other.TrackTriggerIntent(t.Context(), agentIntent("agent", nil)))
	tx, err := db.BeginTx(t.Context(), nil)
	must(t, err)

	tracked := make(chan error, 1)
	go func() {
		intent, err := NewTriggerIntent(store.ActorHuman, sharedJobURL, 41, time.Now())
		if err == nil {
			err = manager.Track(context.Background(), intent)
		}
		tracked <- err
	}()
	for len(manager.demandLock) == 0 {
		time.Sleep(time.Millisecond)
	}
	clock.mu.Lock()
	for _, timer := range clock.timers {
		select {
		case timer.c <- clock.current:
		default:
		}
	}
	clock.mu.Unlock()

	stopWithin(t, manager, time.Second)
	must(t, tx.Rollback())
	must(t, <-tracked)
}
