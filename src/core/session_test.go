package core

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/serverconfig"
	"github.com/atm1020/jenktui/src/store"
)

func TestOpenTriggerJobContract(t *testing.T) {
	t.Parallel()

	t.Run("plain and parameterized triggers persist agent intent and never ack completions", func(t *testing.T) {
		t.Parallel()

		var mu sync.Mutex
		var gotPaths []string
		var gotParams []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				_ = r.ParseForm()
				mu.Lock()
				gotPaths = append(gotPaths, r.URL.Path)
				gotParams = append(gotParams, r.Form.Get("ENV"))
				mu.Unlock()
				w.Header().Set("Location", "http://"+r.Host+"/queue/item/42/")
				w.WriteHeader(http.StatusCreated)
			case r.URL.Path == "/job/Team/job/plain/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":            "plain",
					"url":             "http://" + r.Host + "/job/Team/job/plain/",
					"nextBuildNumber": 10,
				})
			case r.URL.Path == "/job/Team/job/param/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":            "param",
					"url":             "http://" + r.Host + "/job/Team/job/param/",
					"nextBuildNumber": 10,
					"property": []map[string]any{
						{
							"_class": "hudson.model.ParametersDefinitionProperty",
							"parameterDefinitions": []map[string]any{
								{"name": "ENV", "type": "StringParameterDefinition"},
							},
						},
					},
				})
			case r.URL.Path == "/crumbIssuer/api/json":
				_ = json.NewEncoder(w).Encode(map[string]string{})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		dataDir := t.TempDir()
		cfg := serverconfig.ServerConfig{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: server.URL,
			Username:   "testuser",
			APIToken:   "test-token",
		}
		sess, err := Open(cfg, dataDir, ActorAgent)
		if err != nil {
			t.Fatalf("Open error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		// Plain trigger
		plain, err := sess.Service.TriggerJob(context.Background(), "Team/plain", nil)
		if err != nil {
			t.Fatalf("plain TriggerJob error: %v", err)
		}
		if plain.QueueID != 42 || plain.IntentID == "" || plain.JobName != "plain" {
			t.Fatalf("unexpected plain outcome: %+v", plain)
		}

		// Parameterized trigger
		param, err := sess.Service.TriggerJob(context.Background(), "Team/param", map[string]string{"ENV": "staging"})
		if err != nil {
			t.Fatalf("param TriggerJob error: %v", err)
		}
		if param.QueueID != 42 || param.IntentID == "" || param.JobName != "param" {
			t.Fatalf("unexpected param outcome: %+v", param)
		}

		mu.Lock()
		defer mu.Unlock()
		if len(gotPaths) != 2 {
			t.Fatalf("POST count = %d, want 2", len(gotPaths))
		}
		if gotPaths[0] != "/job/Team/job/plain/build" {
			t.Fatalf("plain POST path = %q, want /job/Team/job/plain/build", gotPaths[0])
		}
		if gotPaths[1] != "/job/Team/job/param/buildWithParameters" {
			t.Fatalf("param POST path = %q, want /job/Team/job/param/buildWithParameters", gotPaths[1])
		}
		if gotParams[1] != "staging" {
			t.Fatalf("param ENV = %q, want staging", gotParams[1])
		}

		// Verify store contents: both intents are accepted, labelled agent, and no completions were acked.
		st := store.NewForServer(dataDir, "local")
		defer func() { _ = st.Close() }()
		intents, err := st.UnresolvedTriggerIntents(context.Background())
		if err != nil {
			t.Fatalf("UnresolvedTriggerIntents error: %v", err)
		}
		if len(intents) != 2 {
			t.Fatalf("intents count = %d, want 2", len(intents))
		}
		for _, intent := range intents {
			if intent.Actor != store.ActorAgent {
				t.Fatalf("intent actor = %q, want %q", intent.Actor, store.ActorAgent)
			}
			if intent.State != store.TriggerAccepted {
				t.Fatalf("intent state = %q, want %q", intent.State, store.TriggerAccepted)
			}
			if intent.QueueID == nil || *intent.QueueID != 42 {
				t.Fatalf("intent queueID = %v, want 42", intent.QueueID)
			}
		}
	})

	t.Run("timeout during trigger leaves intent in prepared state", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				time.Sleep(150 * time.Millisecond)
				w.Header().Set("Location", "http://"+r.Host+"/queue/item/99/")
				w.WriteHeader(http.StatusCreated)
			case r.URL.Path == "/job/slow/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":            "slow",
					"url":             "http://" + r.Host + "/job/slow/",
					"nextBuildNumber": 1,
				})
			case r.URL.Path == "/crumbIssuer/api/json":
				_ = json.NewEncoder(w).Encode(map[string]string{})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		dataDir := t.TempDir()
		cfg := serverconfig.ServerConfig{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: server.URL,
			Username:   "testuser",
			APIToken:   "test-token",
		}
		sess, err := Open(cfg, dataDir, ActorAgent)
		if err != nil {
			t.Fatalf("Open error: %v", err)
		}
		defer func() { _ = sess.Close() }()

		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()

		outcome, err := sess.Service.TriggerJob(ctx, "slow", nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want context.DeadlineExceeded", err)
		}
		var stepErr *StepError
		if !errors.As(err, &stepErr) || stepErr.Step != StepTrigger {
			t.Fatalf("err = %#v, want StepTrigger error", err)
		}
		if outcome.IntentID == "" {
			t.Fatalf("expected non-empty IntentID on timeout outcome: %+v", outcome)
		}

		st := store.NewForServer(dataDir, "local")
		defer func() { _ = st.Close() }()
		intents, err := st.UnresolvedTriggerIntents(context.Background())
		if err != nil {
			t.Fatalf("UnresolvedTriggerIntents error: %v", err)
		}
		if len(intents) != 1 || intents[0].State != store.TriggerPrepared || intents[0].Actor != store.ActorAgent {
			t.Fatalf("intents = %+v, want 1 prepared agent intent", intents)
		}
	})

	t.Run("OpenWithoutStore triggers without creating a store or intent id", func(t *testing.T) {
		t.Parallel()

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost:
				w.Header().Set("Location", "http://"+r.Host+"/queue/item/55/")
				w.WriteHeader(http.StatusCreated)
			case r.URL.Path == "/job/Team/job/nodb/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"name":            "nodb",
					"url":             "http://" + r.Host + "/job/Team/job/nodb/",
					"nextBuildNumber": 3,
				})
			case r.URL.Path == "/crumbIssuer/api/json":
				_ = json.NewEncoder(w).Encode(map[string]string{})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		cfg := serverconfig.ServerConfig{
			ID:         "local",
			Name:       "Local",
			JenkinsURL: server.URL,
			Username:   "testuser",
			APIToken:   "test-token",
		}
		sess, err := OpenWithoutStore(cfg, ActorAgent)
		if err != nil {
			t.Fatalf("OpenWithoutStore error: %v", err)
		}
		defer func() { _ = sess.Close() }()
		if sess.store != nil {
			t.Fatalf("expected nil store in OpenWithoutStore session")
		}

		outcome, err := sess.Service.TriggerJob(context.Background(), "Team/nodb", nil)
		if err != nil {
			t.Fatalf("TriggerJob error: %v", err)
		}
		if outcome.QueueID != 55 || outcome.IntentID != "" || outcome.JobName != "nodb" {
			t.Fatalf("unexpected outcome: %+v", outcome)
		}
	})
}
