package driver

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

const syntheticConfirm = "╭─ Confirm ─╮\n│ Ready     │\n╰───────────╯\n"

func syntheticTransitionSpecs() (CheckSpec, CheckSpec) {
	return CheckSpec{Region: ScreenRegion(), Clauses: []Clause{Present("Waiting")}},
		CheckSpec{Region: DialogRegion("Confirm"), Clauses: []Clause{Present("Ready")}}
}

func TestObserveTransitionSamplesOneTickBeforeConfirmation(t *testing.T) {
	interim, finished := syntheticTransitionSpecs()
	for _, tc := range []struct {
		name   string
		frames []string
		want   error
		marks  []string
	}{
		{"single transient sample", []string{"idle", "Waiting", syntheticConfirm}, nil, []string{"transition:interim", "transition:finished"}},
		{"background under dialog is not a prior transient", []string{"idle", syntheticConfirm + "Waiting"}, ErrTransitionNotObserved, []string{"transition:finished"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent := make(chan struct{})
			i := 0
			capture := func(ctx context.Context) (string, error) {
				if i == 0 {
					select {
					case <-sent:
						t.Fatal("key sent before baseline")
					default:
					}
				} else {
					select {
					case <-sent:
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
				raw := tc.frames[i]
				i++
				return raw, nil
			}
			var marks []string
			got, err := observeTransition(context.Background(), capture, func(context.Context) error {
				close(sent)
				return nil
			}, interim, finished, func(kind string) { marks = append(marks, kind) })
			if !errors.Is(err, tc.want) || got.Samples != len(tc.frames) || got.FinishedAt.IsZero() || !slices.Equal(marks, tc.marks) {
				t.Fatalf("result=%+v err=%v marks=%v", got, err, marks)
			}
			if tc.want == nil && (got.InterimAt.IsZero() || !got.InterimAt.Before(got.FinishedAt)) {
				t.Fatalf("transient did not precede confirmation: %+v", got)
			}
		})
	}
}

func TestObserveTransitionCancelsAndJoinsSender(t *testing.T) {
	interim, finished := syntheticTransitionSpecs()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started, stopped := make(chan struct{}), make(chan struct{})
	captures := 0
	got, err := observeTransition(ctx, func(ctx context.Context) (string, error) {
		captures++
		if captures == 1 {
			return "idle", nil
		}
		select {
		case <-started:
		case <-ctx.Done():
		}
		cancel()
		<-ctx.Done()
		return "", ctx.Err()
	}, func(ctx context.Context) error {
		close(started)
		defer close(stopped)
		<-ctx.Done()
		return ctx.Err()
	}, interim, finished, func(string) { t.Fatal("unexpected match") })
	if !errors.Is(err, context.Canceled) || captures != 2 || got.Samples != 1 {
		t.Fatalf("result=%+v captures=%d err=%v", got, captures, err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("returned while sender was still running")
	}
}

func TestObserveTransitionStopsOnPaneExit(t *testing.T) {
	interim, finished := syntheticTransitionSpecs()
	captures := 0
	got, err := observeTransition(context.Background(), func(context.Context) (string, error) {
		captures++
		if captures == 1 {
			return "idle", nil
		}
		return syntheticConfirm, ErrPaneDead
	}, func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}, interim, finished, func(string) { t.Fatal("dead pane matched") })
	if !errors.Is(err, ErrPaneDead) || captures != 2 || got.Samples != 1 || !got.FinishedAt.IsZero() {
		t.Fatalf("result=%+v captures=%d err=%v", got, captures, err)
	}
}

func TestTransitionIntervalTargetsSubPollStates(t *testing.T) {
	if transitionInterval >= DefaultPollInterval || transitionTimeout > historyAge || transitionTimeout <= time.Duration(2)*transitionInterval {
		t.Fatalf("bad transition settings: interval=%s timeout=%s", transitionInterval, transitionTimeout)
	}
}
