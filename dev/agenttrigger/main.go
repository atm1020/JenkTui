// Command agenttrigger is a disposable E2E helper that runs as a separate OS
// process to trigger one build as core.ActorAgent against an isolated runs.db.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atm1020/gojenkins"
	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/jenkinshttp"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "agenttrigger: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	dataDir := os.Getenv("AGENT_TRIGGER_DATA_DIR")
	serverID := os.Getenv("AGENT_TRIGGER_SERVER_ID")
	jenkinsURL := strings.TrimRight(os.Getenv("AGENT_TRIGGER_JENKINS_URL"), "/")
	jobURLPath := os.Getenv("AGENT_TRIGGER_JOB_PATH")
	user := os.Getenv("AGENT_TRIGGER_USER")
	token := os.Getenv("AGENT_TRIGGER_TOKEN")
	required := []struct {
		name string
		val  string
	}{
		{"AGENT_TRIGGER_DATA_DIR", dataDir},
		{"AGENT_TRIGGER_SERVER_ID", serverID},
		{"AGENT_TRIGGER_JENKINS_URL", jenkinsURL},
		{"AGENT_TRIGGER_JOB_PATH", jobURLPath},
		{"AGENT_TRIGGER_USER", user},
		{"AGENT_TRIGGER_TOKEN", token},
	}
	for _, r := range required {
		if r.val == "" {
			return fmt.Errorf("missing required environment variable %s", r.name)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	runStore := store.NewForServer(dataDir, serverID)
	defer func() { _ = runStore.Close() }()

	client, err := jenkinshttp.New(jenkinshttp.Options{})
	if err != nil {
		return fmt.Errorf("creating HTTP client: %w", err)
	}
	jenkins := gojenkins.CreateJenkins(client, jenkinsURL, user, token)
	if _, err := jenkins.Init(ctx); err != nil {
		return fmt.Errorf("initializing Jenkins client: %w", err)
	}

	manager := poll.NewManager(jenkins, runStore, poll.Config{})
	svc := core.New(jenkins, manager, core.ActorAgent)

	jobURL := jenkinsURL + "/" + strings.TrimLeft(jobURLPath, "/")
	job, err := svc.ResolveJob(ctx, jobURL)
	if err != nil {
		return fmt.Errorf("resolving job %s: %w", jobURL, err)
	}
	res, err := svc.Trigger(ctx, job, nil)
	if err != nil {
		return fmt.Errorf("triggering job %s: %w", jobURL, err)
	}
	fmt.Printf("queue_id=%d\n", res.QueueID)
	return nil
}
