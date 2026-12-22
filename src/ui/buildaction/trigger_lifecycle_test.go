package buildaction

import (
	stdctx "context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
)

// lifecycleServer plays one build of job demo: it waits in the queue, runs as
// build 42, then succeeds. Each stage is visible to at least one poll.
func lifecycleServer(t *testing.T) *httptest.Server {
	t.Helper()
	var queuePolls, runPolls atomic.Int32
	run := func() map[string]any {
		status, end := "IN_PROGRESS", 0
		if runPolls.Add(1) > 1 {
			status, end = "SUCCESS", 2000
		}
		return map[string]any{
			"id": "42", "name": "#42", "status": status, "startTimeMillis": 1000, "endTimeMillis": end, "durationMillis": 1000,
			"stages": []any{map[string]any{"id": "1", "name": "Build", "status": status}},
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reply := func(body any) { _ = json.NewEncoder(w).Encode(body) }
		switch path := strings.ReplaceAll(r.URL.Path, "//", "/"); {
		case path == "/crumbIssuer/api/json":
			reply(map[string]string{})
		case path == "/job/demo/api/json":
			reply(map[string]any{"name": "demo", "url": "http://" + r.Host + "/job/demo/", "nextBuildNumber": 42})
		case r.Method == http.MethodPost && path == "/job/demo/build":
			w.Header().Set("Location", "http://"+r.Host+"/queue/item/7/")
			w.WriteHeader(http.StatusCreated)
		case strings.HasPrefix(path, "/queue/item/7/"):
			if queuePolls.Add(1) == 1 {
				reply(map[string]any{})
				return
			}
			reply(map[string]any{"executable": map[string]any{"number": 42}})
		case strings.HasPrefix(path, "/job/demo/wfapi/runs"):
			if queuePolls.Load() < 2 {
				reply([]any{})
				return
			}
			reply([]any{run()})
		case strings.HasPrefix(path, "/job/demo/42/wfapi/describe"):
			reply(run())
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// The whole path a user relies on: a trigger becomes a tracked run, the run
// finishes, and its completion is announced once. It must also hold when the
// app exits right after triggering and a new process picks the run up.
func TestTriggeredBuildIsFollowedToOneCompletion(t *testing.T) {
	for _, restart := range []bool{false, true} {
		name := "same process"
		if restart {
			name = "after a restart"
		}
		t.Run(name, func(t *testing.T) {
			server := lifecycleServer(t)
			dataDir := t.TempDir()
			jenkins := gojenkins.CreateJenkins(nil, server.URL)
			pollConfig := poll.Config{PollInterval: 10 * time.Millisecond, RetryBase: 10 * time.Millisecond}

			runStore := store.NewForServer(dataDir, "server-a")
			manager := poll.NewManager(jenkins, runStore, pollConfig)
			if !restart {
				manager.Start()
			}
			ctx := &context.ProgramContext{Config: config.GetDefaultConfig(), Jenkins: jenkins, PollManager: manager}
			msg := Trigger(ctx, demoJob(jenkins, server.URL), nil)()
			if _, ok := msg.(util.RunTriggeredMsg); !ok {
				t.Fatalf("trigger result = %#v, want util.RunTriggeredMsg", msg)
			}
			if restart {
				manager.Stop()
				if err := runStore.Close(); err != nil {
					t.Fatal(err)
				}
				runStore = store.NewForServer(dataDir, "server-a")
				manager = poll.NewManager(jenkins, runStore, pollConfig)
				manager.Start()
			}
			t.Cleanup(func() {
				manager.Stop()
				_ = runStore.Close()
			})

			completion := awaitCompletion(t, manager)
			if completion.Key.BuildNumber != 42 || completion.Status != buildstatus.StatusSuccess {
				t.Fatalf("completion = %#v, want successful build 42", completion)
			}

			runs, err := runStore.GetAll()
			if err != nil {
				t.Fatal(err)
			}
			if len(runs) != 1 || runs[0].BuildID != "42" || runs[0].Status != buildstatus.StatusSuccess {
				t.Fatalf("My Runs records = %#v, want one successful build 42", runs)
			}
			if intents := unresolvedIntents(t, runStore); len(intents) != 0 {
				t.Fatalf("unresolved intents = %#v, want none", intents)
			}
			if pending, err := runStore.PendingCompletionCount(stdctx.Background()); err != nil || pending != 0 {
				t.Fatalf("pending completions = %d, %v, want none", pending, err)
			}
			assertNoCompletion(t, manager, 100*time.Millisecond)
		})
	}
}

func awaitCompletion(t *testing.T, manager *poll.Manager) poll.Completion {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case delivery := <-manager.Results():
			completions := delivery.Batch.Completions
			keys := make([]poll.CompletionKey, len(completions))
			for i, completion := range completions {
				keys[i] = completion.Key
			}
			if err := delivery.Ack(stdctx.Background(), keys); err != nil {
				t.Fatal(err)
			}
			if len(completions) > 1 {
				t.Fatalf("completions = %#v, want one", completions)
			}
			if len(completions) == 1 {
				return completions[0]
			}
		case <-deadline:
			t.Fatal("timed out waiting for the build to complete")
		}
	}
}

func assertNoCompletion(t *testing.T, manager *poll.Manager, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case delivery := <-manager.Results():
			if len(delivery.Batch.Completions) != 0 {
				t.Fatalf("completion announced again: %#v", delivery.Batch.Completions)
			}
		case <-deadline:
			return
		}
	}
}
