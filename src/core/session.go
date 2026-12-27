package core

import (
	"context"
	"io"
	stdlog "log"
	"net/http"

	"github.com/atm1020/jenktui/src/jenkinshttp"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/serverconfig"
	"github.com/atm1020/jenktui/src/store"

	"github.com/atm1020/gojenkins"
)

// Session owns the Jenkins client and durable run store for a headless front
// end such as jenktui-cli. Unlike the TUI's poll.Manager, it starts no
// background polling loop and never acknowledges build completions as seen.
type Session struct {
	Service    *Service
	store      *store.Store
	httpClient *http.Client
}

// Open connects a Service to server and the SQLite store at dataDir/runs.db.
// Call Close when finished.
func Open(server serverconfig.ServerConfig, dataDir string, actor Actor) (*Session, error) {
	if err := actor.Validate(); err != nil {
		return nil, err
	}
	httpClient, err := jenkinshttp.New(jenkinshttp.Options{CACertPath: server.CACertPath})
	if err != nil {
		return nil, err
	}
	jenkins := gojenkins.CreateJenkins(httpClient, server.JenkinsURL, server.Username, server.APIToken)
	jenkins.SetLogger(stdlog.New(io.Discard, "", 0))

	runStore := store.NewForServer(dataDir, server.ID)
	tracker := storeTracker{store: runStore}
	return &Session{
		Service:    New(jenkins, tracker, actor),
		store:      runStore,
		httpClient: httpClient,
	}, nil
}

// Close releases pooled HTTP connections and closes the underlying SQLite store.
func (s *Session) Close() error {
	if s == nil {
		return nil
	}
	jenkinshttp.CloseIdle(s.httpClient)
	if s.store != nil {
		return s.store.Close()
	}
	return nil
}

type storeTracker struct {
	store *store.Store
}

func (t storeTracker) Track(ctx context.Context, intent poll.TriggerIntent) error {
	var buildID string
	if intent.BuildNumber > 0 {
		buildID = intent.BuildNumber.BuildID()
	}
	var createdAt, acceptedAt, expiresAt, resolvedAt int64
	if !intent.CreatedAt.IsZero() {
		createdAt = intent.CreatedAt.UnixMilli()
	}
	if !intent.AcceptedAt.IsZero() {
		acceptedAt = intent.AcceptedAt.UnixMilli()
	}
	if !intent.ExpiresAt.IsZero() {
		expiresAt = intent.ExpiresAt.UnixMilli()
	}
	if !intent.ResolvedAt.IsZero() {
		resolvedAt = intent.ResolvedAt.UnixMilli()
	}
	return t.store.TrackTriggerIntent(ctx, store.TriggerIntentRecord{
		IntentID:      intent.IntentID,
		Actor:         intent.Actor,
		JobURL:        intent.JobURL,
		BaselineBuild: int64(intent.BaselineBuild),
		QueueID:       intent.QueueID,
		BuildID:       buildID,
		State:         store.TriggerState(intent.State),
		CreatedAt:     createdAt,
		AcceptedAt:    acceptedAt,
		ExpiresAt:     expiresAt,
		ResolvedAt:    resolvedAt,
	})
}
