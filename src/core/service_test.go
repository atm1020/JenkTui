package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/poll"

	"github.com/atm1020/gojenkins"
)

var errSave = errors.New("database is locked")

// fakeTracker records the saved states; failOn makes saving one state fail.
type fakeTracker struct {
	actors []Actor
	states []poll.TriggerState
	failOn poll.TriggerState
}

func (f *fakeTracker) Track(_ context.Context, intent poll.TriggerIntent) error {
	f.states = append(f.states, intent.State)
	f.actors = append(f.actors, intent.Actor)
	if intent.State == f.failOn {
		return errSave
	}
	return nil
}

func queued(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Location", "http://"+r.Host+"/queue/item/7/")
	w.WriteHeader(http.StatusCreated)
}

// demoJob serves job demo and sends every POST to onPost.
func demoJob(t *testing.T, onPost http.HandlerFunc) (*gojenkins.Job, *atomic.Int32) {
	t.Helper()
	var posts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost:
			posts.Add(1)
			onPost(w, r)
		case r.URL.Path == "/job/demo/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "demo", "url": "http://" + r.Host + "/job/demo/"})
		case r.URL.Path == "/crumbIssuer/api/json":
			_ = json.NewEncoder(w).Encode(map[string]string{})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return &gojenkins.Job{
		Jenkins: gojenkins.CreateJenkins(nil, server.URL),
		Base:    "/job/demo",
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: server.URL + "/job/demo/"},
	}, &posts
}

func TestTrigger(t *testing.T) {
	tests := []struct {
		name        string
		failOn      poll.TriggerState
		onPost      http.HandlerFunc
		wantStates  []poll.TriggerState
		wantPosts   int32
		wantQueueID int64
		wantErr     string
	}{
		{
			name: "accepted", onPost: queued, wantPosts: 1, wantQueueID: 7,
			wantStates: []poll.TriggerState{poll.TriggerPrepared, poll.TriggerAccepted},
		},
		{
			name: "intent cannot be saved", failOn: poll.TriggerPrepared, onPost: queued, wantErr: errSave.Error(),
			wantStates: []poll.TriggerState{poll.TriggerPrepared},
		},
		{
			name:       "rejected",
			onPost:     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			wantStates: []poll.TriggerState{poll.TriggerPrepared, poll.TriggerFailed}, wantPosts: 1, wantErr: "500",
		},
		{
			name:       "no queue location",
			onPost:     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
			wantStates: []poll.TriggerState{poll.TriggerPrepared, poll.TriggerFailed}, wantPosts: 1, wantErr: "Location",
		},
		{
			name: "queued but the receipt cannot be saved", failOn: poll.TriggerAccepted, onPost: queued,
			wantStates: []poll.TriggerState{poll.TriggerPrepared, poll.TriggerAccepted}, wantPosts: 1, wantQueueID: 7, wantErr: errSave.Error(),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job, posts := demoJob(t, tt.onPost)
			tracker := &fakeTracker{failOn: tt.failOn}

			result, err := New(job.Jenkins, tracker, ActorHuman).Trigger(context.Background(), job, nil)

			if tt.wantErr == "" && err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			if tt.wantErr != "" {
				var stepErr *StepError
				if !errors.As(err, &stepErr) || stepErr.Step != StepTrigger || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %#v, want a trigger step error mentioning %q", err, tt.wantErr)
				}
			}
			if !slices.Equal(tracker.states, tt.wantStates) {
				t.Fatalf("saved states = %v, want %v", tracker.states, tt.wantStates)
			}
			if posts.Load() != tt.wantPosts || result.QueueID != tt.wantQueueID {
				t.Fatalf("posts = %d, queue ID = %d; want %d and %d", posts.Load(), result.QueueID, tt.wantPosts, tt.wantQueueID)
			}
			if result.IntentID == "" {
				t.Fatal("intent ID is empty")
			}
		})
	}
}

func TestTriggerLeavesCallerParametersAlone(t *testing.T) {
	job, _ := demoJob(t, queued)
	params := map[string]string{"ENVIRONMENT": "staging"}

	if _, err := New(job.Jenkins, &fakeTracker{}, ActorHuman).Trigger(context.Background(), job, params); err != nil {
		t.Fatal(err)
	}
	if len(params) != 1 || params["ENVIRONMENT"] != "staging" {
		t.Fatalf("caller parameters = %v, want them unchanged", params)
	}
}

func TestTriggerWithoutTrackerDoesNotReachJenkins(t *testing.T) {
	job, posts := demoJob(t, queued)
	if _, err := New(job.Jenkins, nil, ActorHuman).Trigger(context.Background(), job, nil); err == nil {
		t.Fatal("error = nil, want a missing tracker error")
	}
	if posts.Load() != 0 {
		t.Fatalf("posts = %d, want none", posts.Load())
	}
}

func TestNewUntrackedTrigger(t *testing.T) {
	t.Run("invokes jenkins directly with empty intent id", func(t *testing.T) {
		job, posts := demoJob(t, queued)
		result, err := NewUntracked(job.Jenkins, ActorAgent).Trigger(context.Background(), job, map[string]string{"ENV": "ci"})
		if err != nil {
			t.Fatalf("error = %v, want none", err)
		}
		if posts.Load() != 1 || result.QueueID != 7 || result.IntentID != "" {
			t.Fatalf("posts=%d result=%+v, want posts=1 queueID=7 intentID=\"\"", posts.Load(), result)
		}
	})

	t.Run("invalid actor refused before reaching jenkins", func(t *testing.T) {
		job, posts := demoJob(t, queued)
		if _, err := NewUntracked(job.Jenkins, "robot").Trigger(context.Background(), job, nil); err == nil {
			t.Fatal("error = nil, want invalid actor error")
		}
		if posts.Load() != 0 {
			t.Fatalf("posts = %d, want none", posts.Load())
		}
	})

	t.Run("jenkins rejection returns StepTrigger error", func(t *testing.T) {
		job, posts := demoJob(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		})
		result, err := NewUntracked(job.Jenkins, ActorAgent).Trigger(context.Background(), job, nil)
		var stepErr *StepError
		if !errors.As(err, &stepErr) || stepErr.Step != StepTrigger {
			t.Fatalf("error = %#v, want StepTrigger error", err)
		}
		if posts.Load() != 1 || result.IntentID != "" || result.QueueID != 0 {
			t.Fatalf("posts=%d result=%+v", posts.Load(), result)
		}
	})
}

func TestReplay(t *testing.T) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	tests := []struct {
		name       string
		untracked  bool
		failOn     poll.TriggerState
		onPost     http.HandlerFunc
		wantStates []poll.TriggerState
		wantPosts  int32
		wantErr    string
	}{
		{name: "accepted", onPost: ok, wantPosts: 1, wantStates: []poll.TriggerState{poll.TriggerPrepared, poll.TriggerAccepted}},
		{name: "untracked", untracked: true, onPost: ok, wantPosts: 1},
		{
			name: "intent cannot be saved", failOn: poll.TriggerPrepared, onPost: ok, wantErr: errSave.Error(),
			wantStates: []poll.TriggerState{poll.TriggerPrepared},
		},
		{
			name: "rejected", wantPosts: 1, wantErr: "403",
			onPost:     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) },
			wantStates: []poll.TriggerState{poll.TriggerPrepared, poll.TriggerFailed},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			job, posts := demoJob(t, tt.onPost)
			run := &gojenkins.PipelineRun{Job: job, Base: "/job/demo/42", ID: "42"}
			tracker := &fakeTracker{failOn: tt.failOn}
			service := New(job.Jenkins, tracker, ActorHuman)
			if tt.untracked {
				service = New(job.Jenkins, nil, ActorHuman)
			}

			result, err := service.Replay(context.Background(), job, run, "echo 'ok'")

			if tt.wantErr == "" && err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			if tt.wantErr != "" {
				var stepErr *StepError
				if !errors.As(err, &stepErr) || stepErr.Step != StepReplay || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %#v, want a replay step error mentioning %q", err, tt.wantErr)
				}
			}
			if !slices.Equal(tracker.states, tt.wantStates) || posts.Load() != tt.wantPosts {
				t.Fatalf("saved states = %v, posts = %d; want %v and %d", tracker.states, posts.Load(), tt.wantStates, tt.wantPosts)
			}
			if result.IntentID == "" || result.QueueID != 0 {
				t.Fatalf("result = %#v, want an intent without a queue ID", result)
			}
		})
	}
}

func TestServiceLabelsIntentsWithItsActor(t *testing.T) {
	for _, actor := range []Actor{ActorHuman, ActorAgent, "", "robot"} {
		job, posts := demoJob(t, queued)
		tracker := &fakeTracker{}
		service := New(job.Jenkins, tracker, actor)
		run := &gojenkins.PipelineRun{Job: job, Base: "/job/demo/42", ID: "42"}
		_, triggerErr := service.Trigger(context.Background(), job, nil)
		_, replayErr := service.Replay(context.Background(), job, run, "echo 'ok'")
		_, untrackedErr := New(job.Jenkins, nil, actor).Replay(context.Background(), job, run, "echo 'ok'")

		if actor.Validate() != nil {
			if triggerErr == nil || replayErr == nil || untrackedErr == nil || posts.Load() != 0 || len(tracker.actors) != 0 {
				t.Fatalf("actor %q: errors = %v, %v, %v, posts = %d; want refusals before Jenkins", actor, triggerErr, replayErr, untrackedErr, posts.Load())
			}
			continue
		}
		if triggerErr != nil {
			t.Fatal(triggerErr)
		}
		// Prepared and accepted trigger, then the prepared replay.
		if len(tracker.actors) < 3 || slices.ContainsFunc(tracker.actors, func(got Actor) bool { return got != actor }) {
			t.Fatalf("saved actors = %v, want only %q", tracker.actors, actor)
		}
	}
}

func TestAbort(t *testing.T) {
	running := func(w http.ResponseWriter) {
		_ = json.NewEncoder(w).Encode(map[string]any{"number": 42, "building": true})
	}
	tests := []struct {
		name      string
		buildID   string
		onGet     func(w http.ResponseWriter, call int32)
		stop      int
		wantPosts int32
		wantErr   error
		wantStep  Step
	}{
		{name: "running", buildID: "42", onGet: func(w http.ResponseWriter, _ int32) { running(w) }, stop: 200, wantPosts: 1},
		{name: "refused", buildID: "42", onGet: func(w http.ResponseWriter, _ int32) { running(w) }, stop: 500, wantPosts: 1, wantErr: ErrStopRefused},
		{
			name: "already finished", buildID: "42", stop: 200, wantErr: ErrBuildFinished,
			onGet: func(w http.ResponseWriter, _ int32) {
				_ = json.NewEncoder(w).Encode(map[string]any{"number": 42, "building": false})
			},
		},
		{
			// A second status check that fails used to pass for a successful stop.
			name: "status readable only once", buildID: "42", stop: 200, wantPosts: 1,
			onGet: func(w http.ResponseWriter, call int32) {
				if call > 1 {
					_, _ = w.Write([]byte("not json"))
					return
				}
				running(w)
			},
		},
		{name: "unknown build", buildID: "42", onGet: func(w http.ResponseWriter, _ int32) { w.WriteHeader(http.StatusNotFound) }, wantStep: StepGetBuild, wantErr: ErrBuildNotFound},
		{
			name: "unknown build HTML 404", buildID: "42", wantStep: StepGetBuild, wantErr: ErrBuildNotFound,
			onGet: func(w http.ResponseWriter, _ int32) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte("<html><body>Not found</body></html>"))
			},
		},
		{name: "invalid build ID", buildID: "latest", onGet: func(w http.ResponseWriter, _ int32) { running(w) }, wantStep: StepParseBuildID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gets, posts atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/crumbIssuer/api/json":
					_ = json.NewEncoder(w).Encode(map[string]string{})
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/42/stop"):
					posts.Add(1)
					w.WriteHeader(tt.stop)
				default:
					tt.onGet(w, gets.Add(1))
				}
			}))
			defer server.Close()
			job := &gojenkins.Job{
				Jenkins: gojenkins.CreateJenkins(nil, server.URL),
				Base:    "/job/demo",
				Raw:     &gojenkins.JobResponse{Name: "demo", URL: server.URL + "/job/demo/"},
			}

			err := New(job.Jenkins, nil, ActorHuman).Abort(context.Background(), job, tt.buildID)

			var stepErr *StepError
			switch {
			case tt.wantStep != 0:
				if !errors.As(err, &stepErr) || stepErr.Step != tt.wantStep {
					t.Fatalf("error = %#v, want step %d", err, tt.wantStep)
				}
				if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
					t.Fatalf("error = %v, want %v", err, tt.wantErr)
				}
			case !errors.Is(err, tt.wantErr):
				t.Fatalf("error = %v, want %v", err, tt.wantErr)
			}
			if posts.Load() != tt.wantPosts {
				t.Fatalf("stop posts = %d, want %d", posts.Load(), tt.wantPosts)
			}
		})
	}
}

func TestMissingInputsAreReported(t *testing.T) {
	service := New(nil, &fakeTracker{}, ActorHuman)
	if _, err := service.ResolveJob(context.Background(), "http://jenkins/job/demo/"); !errors.Is(err, ErrNoClient) {
		t.Fatalf("resolve error = %v, want %v", err, ErrNoClient)
	}
	if _, err := service.Trigger(context.Background(), nil, nil); !errors.Is(err, ErrNoJob) {
		t.Fatalf("trigger error = %v, want %v", err, ErrNoJob)
	}
	if _, err := service.Replay(context.Background(), nil, nil, ""); !errors.Is(err, ErrNoJob) {
		t.Fatalf("replay error = %v, want %v", err, ErrNoJob)
	}
	if _, err := service.Replay(context.Background(), &gojenkins.Job{}, nil, ""); !errors.Is(err, ErrNoRun) {
		t.Fatalf("replay error = %v, want %v", err, ErrNoRun)
	}
	if err := service.Abort(context.Background(), nil, "42"); !errors.Is(err, ErrNoJob) {
		t.Fatalf("abort error = %v, want %v", err, ErrNoJob)
	}
}
