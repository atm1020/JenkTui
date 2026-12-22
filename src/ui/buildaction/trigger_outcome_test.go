package buildaction

import (
	stdctx "context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
)

// triggerFixture serves job demo and hands the trigger POST to onTrigger. The
// poll manager is not started, so only the trigger itself touches the store.
func triggerFixture(t *testing.T, jobJSON map[string]any, onTrigger http.HandlerFunc) (*context.ProgramContext, *gojenkins.Job, *store.Store) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/job/demo/api/json":
			body := map[string]any{"name": "demo", "url": "http://" + r.Host + "/job/demo/"}
			for key, value := range jobJSON {
				body[key] = value
			}
			_ = json.NewEncoder(w).Encode(body)
		case r.URL.Path == "/crumbIssuer/api/json":
			_ = json.NewEncoder(w).Encode(map[string]string{})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/job/demo/build"):
			onTrigger(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	runStore := store.NewForServer(t.TempDir(), "server-a")
	t.Cleanup(func() { _ = runStore.Close() })
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	manager := poll.NewManager(jenkins, runStore, poll.Config{})
	t.Cleanup(manager.Stop)
	ctx := &context.ProgramContext{Config: config.GetDefaultConfig(), Jenkins: jenkins, PollManager: manager}
	return ctx, demoJob(jenkins, server.URL), runStore
}

func unresolvedIntents(t *testing.T, runStore *store.Store) []store.TriggerIntentRecord {
	t.Helper()
	intents, err := runStore.UnresolvedTriggerIntents(stdctx.Background())
	if err != nil {
		t.Fatal(err)
	}
	return intents
}

// A trigger Jenkins did not queue must be reported and must leave nothing
// behind that a later poll could attach to somebody else's build.
func TestTriggerFailureLeavesNoPendingIntent(t *testing.T) {
	tests := []struct {
		name      string
		job       map[string]any
		respond   http.HandlerFunc
		wantError string
		wantPosts int32
	}{
		{
			name:      "rejected",
			respond:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
			wantError: "500", wantPosts: 1,
		},
		{
			name:      "accepted without a queue location",
			respond:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
			wantError: "Location", wantPosts: 1,
		},
		{
			name: "accepted with an invalid queue ID",
			respond: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "http://"+r.Host+"/queue/item/0/")
				w.WriteHeader(http.StatusCreated)
			},
			wantError: "valid queue ID", wantPosts: 1,
		},
		{
			name:      "already queued",
			job:       map[string]any{"inQueue": true},
			respond:   func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) },
			wantError: "already running", wantPosts: 0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var posts atomic.Int32
			ctx, job, runStore := triggerFixture(t, tt.job, func(w http.ResponseWriter, r *http.Request) {
				posts.Add(1)
				tt.respond(w, r)
			})

			msg := Trigger(ctx, job, nil)()

			errMsg, ok := msg.(util.ErrorMsg)
			if !ok {
				t.Fatalf("trigger result = %#v, want util.ErrorMsg", msg)
			}
			if errMsg.Title != "Failed to trigger build" || errMsg.Error == nil || !strings.Contains(errMsg.Error.Error(), tt.wantError) {
				t.Fatalf("trigger error = %q: %v, want it to mention %q", errMsg.Title, errMsg.Error, tt.wantError)
			}
			if posts.Load() != tt.wantPosts {
				t.Fatalf("trigger posts = %d, want %d", posts.Load(), tt.wantPosts)
			}
			if intents := unresolvedIntents(t, runStore); len(intents) != 0 {
				t.Fatalf("unresolved intents = %#v, want none", intents)
			}
		})
	}
}

// Without a saved intent the build could never be followed, so Jenkins must
// not be asked for one.
func TestTriggerDoesNotReachJenkinsWhenIntentCannotBeSaved(t *testing.T) {
	var posts atomic.Int32
	ctx, job, runStore := triggerFixture(t, nil, func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusCreated)
	})
	if err := runStore.Close(); err != nil {
		t.Fatal(err)
	}

	msg := Trigger(ctx, job, nil)()

	if errMsg, ok := msg.(util.ErrorMsg); !ok || errMsg.Title != "Failed to trigger build" {
		t.Fatalf("trigger result = %#v, want a trigger error", msg)
	}
	if posts.Load() != 0 {
		t.Fatalf("trigger posts = %d, want none", posts.Load())
	}
}

func TestTriggerSendsParametersAndSavesQueueID(t *testing.T) {
	var path, environment, delay string
	parameterised := map[string]any{"property": []any{map[string]any{
		"parameterDefinitions": []any{map[string]any{"name": "ENVIRONMENT", "type": "StringParameterDefinition"}},
	}}}
	ctx, job, runStore := triggerFixture(t, parameterised, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		path, environment, delay = r.URL.Path, r.PostFormValue("ENVIRONMENT"), r.PostFormValue("delay")
		w.Header().Set("Location", "http://"+r.Host+"/queue/item/123/")
		w.WriteHeader(http.StatusCreated)
	})

	msg := Trigger(ctx, job, map[string]string{"ENVIRONMENT": "staging"})()

	triggered, ok := msg.(util.RunTriggeredMsg)
	if !ok {
		t.Fatalf("trigger result = %#v, want util.RunTriggeredMsg", msg)
	}
	if path != "/job/demo/buildWithParameters" || environment != "staging" || delay != "0sec" {
		t.Fatalf("posted path=%q ENVIRONMENT=%q delay=%q", path, environment, delay)
	}
	intents := unresolvedIntents(t, runStore)
	if len(intents) != 1 {
		t.Fatalf("unresolved intents = %#v, want one", intents)
	}
	saved := intents[0]
	if saved.IntentID != triggered.IntentID || saved.State != store.TriggerAccepted || saved.QueueID == nil || *saved.QueueID != 123 || saved.Actor != store.ActorHuman {
		t.Fatalf("saved intent = %#v, want a human's accepted queue 123", saved)
	}
}

func TestAbortReportsWhichStepFailed(t *testing.T) {
	tests := []struct {
		name      string
		build     http.HandlerFunc
		wantTitle string
	}{
		{
			name:      "build cannot be loaded",
			build:     http.NotFound,
			wantTitle: "Failed to get build",
		},
		{
			name: "stop request breaks",
			build: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					// Drops the connection without logging a panic.
					panic(http.ErrAbortHandler)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"number": 42, "building": true})
			},
			wantTitle: "Failed to cancel build",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/crumbIssuer/api/json" {
					_ = json.NewEncoder(w).Encode(map[string]string{})
					return
				}
				tt.build(w, r)
			}))
			defer server.Close()
			ctx, job := abortContext(server)

			msg := Abort(ctx, job, "42")()

			errMsg, ok := msg.(util.ErrorMsg)
			if !ok {
				t.Fatalf("abort result = %#v, want util.ErrorMsg", msg)
			}
			if errMsg.Title != tt.wantTitle || errMsg.Error == nil {
				t.Fatalf("abort error = %q: %v, want title %q", errMsg.Title, errMsg.Error, tt.wantTitle)
			}
		})
	}
}
