package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	stdlog "log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/gojenkins"
)

func newWaitTestService(t *testing.T, handler http.HandlerFunc) *Service {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	j := gojenkins.CreateJenkins(srv.Client(), srv.URL, "user", "token")
	j.SetLogger(stdlog.New(io.Discard, "", 0))
	return New(j, nil, ActorAgent)
}

func TestWaitForBuild(t *testing.T) {
	t.Parallel()

	t.Run("waits through queue to terminal success", func(t *testing.T) {
		t.Parallel()
		var queueCalls atomic.Int32
		var buildCalls atomic.Int32
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/queue/item/42/api/json":
				if queueCalls.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"cancelled": false})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"executable": map[string]any{"number": 7, "url": srvURL + "/job/QA/job/smoke/7/"},
				})
			case "/job/QA/job/smoke/7/api/json":
				if buildCalls.Add(1) == 1 {
					_ = json.NewEncoder(w).Encode(map[string]any{"url": srvURL + "/job/QA/job/smoke/7/", "building": true, "result": nil})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"url": srvURL + "/job/QA/job/smoke/7/", "building": false, "result": "SUCCESS"})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		srvURL = srv.URL

		j := gojenkins.CreateJenkins(srv.Client(), srv.URL, "user", "token")
		j.SetLogger(stdlog.New(io.Discard, "", 0))
		svc := New(j, nil, ActorAgent)

		got, err := svc.WaitForBuild(context.Background(), TriggerOutcome{
			JobName:  "smoke",
			JobURL:   srv.URL + "/job/QA/job/smoke/",
			IntentID: "intent-1",
			QueueID:  42,
		}, WaitOptions{PollInterval: 5 * time.Millisecond})
		if err != nil {
			t.Fatalf("WaitForBuild() error = %v", err)
		}
		if got.BuildNumber != 7 || got.Result != "SUCCESS" || got.Building {
			t.Fatalf("unexpected WaitOutcome: %+v", got)
		}
	})

	t.Run("reports canceled queue item as ABORTED", func(t *testing.T) {
		t.Parallel()
		svc := newWaitTestService(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if r.URL.Path == "/queue/item/9/api/json" {
				_ = json.NewEncoder(w).Encode(map[string]any{"cancelled": true})
				return
			}
			http.NotFound(w, r)
		})

		got, err := svc.WaitForBuild(context.Background(), TriggerOutcome{QueueID: 9}, WaitOptions{PollInterval: 5 * time.Millisecond})
		if err != nil {
			t.Fatalf("WaitForBuild() error = %v", err)
		}
		if got.Result != "ABORTED" || got.BuildNumber != 0 {
			t.Fatalf("unexpected WaitOutcome: %+v", got)
		}
	})

	t.Run("timeout leaves running build un-aborted and returns build identity", func(t *testing.T) {
		t.Parallel()
		var stopCalled atomic.Bool
		var srvURL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/stop") {
				stopCalled.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/queue/item/12/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"executable": map[string]any{"number": 5, "url": srvURL + "/job/slow/5/"},
				})
			case "/job/slow/5/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{"url": srvURL + "/job/slow/5/", "building": true, "result": nil})
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		srvURL = srv.URL

		j := gojenkins.CreateJenkins(srv.Client(), srv.URL, "user", "token")
		j.SetLogger(stdlog.New(io.Discard, "", 0))
		svc := New(j, nil, ActorAgent)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()

		got, err := svc.WaitForBuild(ctx, TriggerOutcome{
			JobName: "slow",
			JobURL:  srv.URL + "/job/slow/",
			QueueID: 12,
		}, WaitOptions{PollInterval: 5 * time.Millisecond})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want DeadlineExceeded", err)
		}
		if stopCalled.Load() {
			t.Fatalf("WaitForBuild must never call /stop on timeout")
		}
		if got.BuildNumber != 5 || !got.Building || got.BuildURL != srv.URL+"/job/slow/5/" {
			t.Fatalf("expected running build #5 in WaitOutcome, got %+v", got)
		}
	})

	t.Run("interrupt leaves running build un-aborted and returns build identity", func(t *testing.T) {
		t.Parallel()
		var stopCalled atomic.Bool
		var srvURL string
		ctx, cancel := context.WithCancel(context.Background())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/stop") {
				stopCalled.Store(true)
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/queue/item/13/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"executable": map[string]any{"number": 8, "url": srvURL + "/job/slow/8/"},
				})
			case "/job/slow/8/api/json":
				_ = json.NewEncoder(w).Encode(map[string]any{"url": srvURL + "/job/slow/8/", "building": true, "result": nil})
				cancel()
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		srvURL = srv.URL

		j := gojenkins.CreateJenkins(srv.Client(), srv.URL, "user", "token")
		j.SetLogger(stdlog.New(io.Discard, "", 0))
		svc := New(j, nil, ActorAgent)

		got, err := svc.WaitForBuild(ctx, TriggerOutcome{
			JobName: "slow",
			JobURL:  srv.URL + "/job/slow/",
			QueueID: 13,
		}, WaitOptions{PollInterval: 5 * time.Millisecond})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want Canceled", err)
		}
		if stopCalled.Load() {
			t.Fatalf("WaitForBuild must never call /stop on interrupt")
		}
		if got.BuildNumber != 8 || !got.Building {
			t.Fatalf("expected running build #8 in WaitOutcome, got %+v", got)
		}
	})
}
