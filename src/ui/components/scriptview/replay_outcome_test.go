package scriptview

import (
	stdctx "context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
)

// replayFixture opens build 42 of job demo in the script view with an edited
// script, and answers the replay request with status.
func replayFixture(t *testing.T, status int) (model *Model, runStore *store.Store, posted *atomic.Value) {
	t.Helper()
	posted = new(atomic.Value)
	posted.Store("")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/crumbIssuer/api/json":
			_ = json.NewEncoder(w).Encode(map[string]string{})
		case r.Method == http.MethodPost && r.URL.Path == "/job/demo/42/replay/run":
			_ = r.ParseForm()
			posted.Store(r.PostFormValue("json"))
			w.WriteHeader(status)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	runStore = store.NewForServer(t.TempDir(), "server-a")
	t.Cleanup(func() { _ = runStore.Close() })
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	manager := poll.NewManager(jenkins, runStore, poll.Config{})
	t.Cleanup(manager.Stop)
	job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{Name: "demo", URL: server.URL + "/job/demo/", NextBuildNumber: 43}}
	return &Model{
		ctx:         &appcontext.ProgramContext{Config: config.GetDefaultConfig(), PollManager: manager},
		job:         job,
		pipelineRun: &gojenkins.PipelineRun{Job: job, Base: "/job/demo/42", ID: "42"},
		content:     "echo 'edited'",
	}, runStore, posted
}

func unresolved(t *testing.T, runStore *store.Store) []store.TriggerIntentRecord {
	t.Helper()
	intents, err := runStore.UnresolvedTriggerIntents(stdctx.Background())
	if err != nil {
		t.Fatal(err)
	}
	return intents
}

// Jenkins returns no queue ID for a replay, so the saved intent must keep it
// unknown and carry the build baseline that later identifies the run.
func TestReplaySendsScriptAndSavesQueuelessIntent(t *testing.T) {
	model, runStore, posted := replayFixture(t, http.StatusOK)

	msg := model.runScript()()

	triggered, ok := msg.(util.RunTriggeredMsg)
	if !ok || !triggered.Tracked || triggered.Job != model.job {
		t.Fatalf("replay result = %#v, want a tracked run of the job", msg)
	}
	if got := posted.Load().(string); !strings.Contains(got, "edited") {
		t.Fatalf("posted form = %q, want the edited script", got)
	}
	intents := unresolved(t, runStore)
	if len(intents) != 1 {
		t.Fatalf("unresolved intents = %#v, want one", intents)
	}
	saved := intents[0]
	if saved.IntentID != triggered.IntentID || saved.State != store.TriggerAccepted || saved.QueueID != nil || saved.BaselineBuild != 42 || saved.Actor != store.ActorHuman {
		t.Fatalf("saved intent = %#v, want a human's, accepted, no queue ID, baseline 42", saved)
	}
}

// A replay Jenkins refused must leave nothing a later poll could attach to
// somebody else's build.
func TestRejectedReplayLeavesNoPendingIntent(t *testing.T) {
	model, runStore, _ := replayFixture(t, http.StatusForbidden)

	msg := model.runScript()()

	errMsg, ok := msg.(util.ErrorMsg)
	if !ok || errMsg.Title != "Failed to invoke script job" || errMsg.Error == nil || errMsg.Error.Error() != "403" {
		t.Fatalf("replay result = %#v, want the refusal", msg)
	}
	if intents := unresolved(t, runStore); len(intents) != 0 {
		t.Fatalf("unresolved intents = %#v, want none", intents)
	}
}

func TestReplayDoesNotReachJenkinsWhenIntentCannotBeSaved(t *testing.T) {
	model, runStore, posted := replayFixture(t, http.StatusOK)
	if err := runStore.Close(); err != nil {
		t.Fatal(err)
	}

	msg := model.runScript()()

	if errMsg, ok := msg.(util.ErrorMsg); !ok || errMsg.Title != "Failed to invoke script job" {
		t.Fatalf("replay result = %#v, want a replay error", msg)
	}
	if got := posted.Load().(string); got != "" {
		t.Fatalf("posted form = %q, want no request", got)
	}
}

// Before polling is ready a replay still runs; it is just not followed.
func TestReplayWithoutPollManagerIsUntracked(t *testing.T) {
	model, runStore, posted := replayFixture(t, http.StatusOK)
	model.ctx.PollManager = nil

	msg := model.runScript()()

	triggered, ok := msg.(util.RunTriggeredMsg)
	if !ok || triggered.Tracked {
		t.Fatalf("replay result = %#v, want an untracked run", msg)
	}
	if posted.Load().(string) == "" {
		t.Fatal("replay never reached Jenkins")
	}
	if intents := unresolved(t, runStore); len(intents) != 0 {
		t.Fatalf("unresolved intents = %#v, want none", intents)
	}
}
