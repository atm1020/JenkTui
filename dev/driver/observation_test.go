package driver

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPollObservationBounds(t *testing.T) {
	t.Parallel()
	observations := 0
	if err := PollObservation(t.Context(), time.Second, time.Millisecond, func(ctx context.Context) (bool, error) {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("observation has no deadline")
		}
		observations++
		return observations == 2, nil
	}); err != nil || observations != 2 {
		t.Fatalf("observations=%d err=%v", observations, err)
	}
	for _, timeout := range []time.Duration{0, -time.Second, 3 * time.Minute} {
		if err := PollObservation(t.Context(), timeout, time.Millisecond, func(context.Context) (bool, error) {
			t.Fatal("called observation with invalid timeout")
			return false, nil
		}); !errors.Is(err, ErrInvalidArg) || !strings.Contains(err.Error(), "E2E-WAIT") {
			t.Fatalf("timeout %s: %v", timeout, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := PollObservation(ctx, time.Second, time.Second, func(context.Context) (bool, error) {
		cancel()
		return false, nil
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestObserveDBRejectsWrites(t *testing.T) {
	t.Parallel()
	s := Session{data: t.TempDir(), evid: t.TempDir()}
	db, err := sql.Open("sqlite", s.DBPath())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), "CREATE TABLE sample (n); INSERT INTO sample VALUES (42)"); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{
		"DELETE FROM sample", "SELECT n FROM sample; DELETE FROM sample", "PRAGMA query_only=0",
		"ATTACH DATABASE 'elsewhere.db' AS other", "VACUUM INTO 'elsewhere.db'",
	} {
		if _, err := s.ObserveDB(t.Context(), query); !errors.Is(err, ErrInvalidArg) || !strings.Contains(err.Error(), "E2E-DB") {
			t.Fatalf("%q not rejected by the observation guard: %v", query, err)
		}
	}
	if out, err := s.ObserveDB(t.Context(), " \nselect n FROM sample; "); err != nil || !strings.Contains(out, "42") {
		t.Fatalf("read-only SELECT: %q, %v", out, err)
	}
}

func TestObserveJenkinsRejectsTargetsAndRedirects(t *testing.T) {
	t.Parallel()
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method %s", r.Method)
		}
		if r.URL.Path == "/api/json" {
			http.Redirect(w, r, "/job/shared/build", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("observation"))
	}))
	defer ts.Close()
	s := Session{cfg: Config{JenkinsURL: ts.URL}}
	for _, target := range []string{
		"/job/shared/build", "/job/shared/doDelete", "/scriptText", "//elsewhere/api/json", ts.URL + "/api/json",
		"/job/../api/json", "/job/%2e%2e/api/json", "/job/foo%2fbar/api/json", "/job/shared/1/stop",
		"/job/shared/1/artifact/../consoleText", "/job/shared/1/artifact/%2e%2e/secret", "/job/shared/1/artifact/",
	} {
		if _, err := s.ObserveJenkins(t.Context(), target); !errors.Is(err, ErrInvalidArg) || !strings.Contains(err.Error(), "E2E-JENKINS") {
			t.Fatalf("%q not rejected by the observation guard: %v", target, err)
		}
	}
	if n := requests.Load(); n != 0 {
		t.Fatalf("rejected target made %d HTTP requests", n)
	}
	for _, target := range []string{
		"/queue/api/json", "/job/folder/job/app/api/json?tree=builds[number]", "/job/app/1/consoleText",
		"/job/app/1/wfapi/describe", "/job/DevTeam/job/Backend/job/artifact-generator/1/artifact/build/reports/coverage.csv",
	} {
		if body, err := s.ObserveJenkins(t.Context(), target); err != nil || string(body) != "observation" {
			t.Fatalf("%s: %q, %v", target, body, err)
		}
	}
	if _, err := s.ObserveJenkins(t.Context(), "/api/json"); err == nil || !strings.Contains(err.Error(), "302") || requests.Load() != 6 {
		t.Fatalf("redirect was not stopped: %v, %d requests", err, requests.Load())
	}
}
