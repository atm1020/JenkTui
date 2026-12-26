package poll

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/store"
)

// recordingTracker logs every persisted state alongside the Jenkins call, so a
// test can assert their order. failOn makes persisting one state fail.
type recordingTracker struct {
	events  *[]string
	intents []TriggerIntent
	failOn  TriggerState
}

var errTrack = errors.New("database is locked")

func (r *recordingTracker) Track(ctx context.Context, intent TriggerIntent) error {
	// The real store refuses work on a finished context.
	if err := ctx.Err(); err != nil {
		return err
	}
	*r.events = append(*r.events, string(intent.State))
	if intent.State == r.failOn {
		return errTrack
	}
	r.intents = append(r.intents, intent)
	return nil
}

func TestCoordinateTriggerOrderAndFailures(t *testing.T) {
	errInvoke := errors.New("jenkins refused the build")
	tests := []struct {
		name        string
		failOn      TriggerState
		queueID     int64
		invokeErr   error
		wantEvents  []string
		wantQueueID int64
		wantErrs    []error
	}{
		{
			name: "accepted", queueID: 7, wantQueueID: 7,
			wantEvents: []string{"prepared", "invoke", "accepted"},
		},
		{
			name: "accepted without a queue receipt",
			// Replay reports success only, so the receipt stays unknown.
			wantEvents: []string{"prepared", "invoke", "accepted"},
		},
		{
			name: "prepare fails before Jenkins is called", failOn: TriggerPrepared, queueID: 7,
			wantEvents: []string{"prepared"}, wantErrs: []error{errTrack},
		},
		{
			name: "Jenkins refuses", invokeErr: errInvoke,
			wantEvents: []string{"prepared", "invoke", "failed"}, wantErrs: []error{errInvoke},
		},
		{
			name: "Jenkins refuses and the failure cannot be saved", invokeErr: errInvoke, failOn: TriggerFailed,
			wantEvents: []string{"prepared", "invoke", "failed"}, wantErrs: []error{errInvoke, errTrack},
		},
		{
			name: "queued build whose receipt cannot be saved", queueID: 7, failOn: TriggerAccepted, wantQueueID: 7,
			wantEvents: []string{"prepared", "invoke", "accepted"}, wantErrs: []error{errTrack},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var events []string
			tracker := &recordingTracker{events: &events, failOn: tt.failOn}
			intent, err := NewTriggerIntent(store.ActorHuman, "http://jenkins/job/demo/", 41, time.Now())
			if err != nil {
				t.Fatal(err)
			}

			queueID, err := CoordinateTrigger(context.Background(), tracker, intent, func(context.Context) (int64, error) {
				events = append(events, "invoke")
				return tt.queueID, tt.invokeErr
			})

			if !slices.Equal(events, tt.wantEvents) {
				t.Fatalf("events = %v, want %v", events, tt.wantEvents)
			}
			if queueID != tt.wantQueueID {
				t.Fatalf("queue ID = %d, want %d", queueID, tt.wantQueueID)
			}
			if len(tt.wantErrs) == 0 && err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			for _, want := range tt.wantErrs {
				if !errors.Is(err, want) {
					t.Fatalf("error = %v, want it to wrap %v", err, want)
				}
			}
			for _, saved := range tracker.intents {
				if saved.IntentID != intent.IntentID || saved.BaselineBuild != 41 {
					t.Fatalf("saved intent = %#v, want the original identity", saved)
				}
			}
			if tt.name == "accepted" {
				saved := tracker.intents[1]
				if saved.QueueID == nil || *saved.QueueID != 7 || saved.AcceptedAt.IsZero() {
					t.Fatalf("accepted intent = %#v, want queue 7 and an accept time", saved)
				}
			}
			if tt.name == "accepted without a queue receipt" && tracker.intents[1].QueueID != nil {
				t.Fatalf("queue ID = %d, want unknown", *tracker.intents[1].QueueID)
			}
		})
	}
}

// When the deadline passes during the Jenkins call, both the timeout and the
// failure to record it must reach the caller.
func TestCoordinateTriggerReportsTimeout(t *testing.T) {
	var events []string
	tracker := &recordingTracker{events: &events}
	intent, err := NewTriggerIntent(store.ActorHuman, "http://jenkins/job/demo/", 0, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err = CoordinateTrigger(ctx, tracker, intent, func(invokeCtx context.Context) (int64, error) {
		cancel()
		return 0, context.DeadlineExceeded
	})

	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the timeout and the failed write", err)
	}
	if !slices.Equal(events, []string{"prepared"}) {
		t.Fatalf("saved states = %v, want only prepared", events)
	}
}

func TestCoordinateTriggerRequiresManager(t *testing.T) {
	_, err := CoordinateTrigger(context.Background(), nil, TriggerIntent{}, func(context.Context) (int64, error) {
		t.Fatal("Jenkins was called without tracking")
		return 0, nil
	})
	if err == nil {
		t.Fatal("error = nil, want a missing manager error")
	}
}
