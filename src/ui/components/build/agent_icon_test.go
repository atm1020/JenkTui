package build

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"

	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func TestBuildInfoRendersAgentIconAndRefreshesOnPollRunsChanged(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	runStore := store.NewForServer(t.TempDir(), "local")
	defer func() { _ = runStore.Close() }()

	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins.invalid")
	jobURL := "http://jenkins.invalid/job/QA/job/smoke-tests/"
	j := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/QA/job/smoke-tests",
		Raw:     &gojenkins.JobResponse{Name: "smoke-tests", URL: jobURL},
	}
	run := gojenkins.PipelineRun{
		ID:        "26",
		Name:      "#26",
		Status:    "SUCCESS",
		StartTime: 1_700_000_000_000,
		EndTime:   1_700_000_005_000,
		Duration:  5000,
		Job:       j,
		Base:      j.Base + "/26",
	}

	ctx := &appcontext.ProgramContext{
		Config:   config.GetDefaultConfig(),
		Jenkins:  jenkins,
		RunStore: runStore,
	}
	m := NewModel(ctx, run, 120, 32)
	defer func() { _ = m.CleanUp() }()
	m.loading = false
	m.startedBy = "admin"

	// Human build renders no agent icon.
	humanView := ansi.Strip(m.renderBuildInfo(""))
	if strings.Contains(humanView, styles.AgentIcon) {
		t.Fatalf("human build header must not render agent icon:\n%s", humanView)
	}

	// Persist as agent run and trigger PollRunsChanged.
	if err := runStore.AddRun(store.RunRecord{
		ID: jobURL + "#26", JobURL: jobURL, BuildID: "26", Status: "SUCCESS", Actor: store.ActorAgent,
	}); err != nil {
		t.Fatal(err)
	}
	cmd := m.PollRunsChanged()
	if cmd == nil {
		t.Fatal("PollRunsChanged returned nil cmd")
	}
	_, _ = m.Update(cmd())

	agentView := ansi.Strip(m.renderBuildInfo(""))
	wantStartedBy := "Started by: admin " + styles.AgentIcon
	if !strings.Contains(agentView, wantStartedBy) {
		t.Fatalf("expected build header to contain %q, got:\n%s", wantStartedBy, agentView)
	}

	// When Jenkins provides no startedBy user, agent icon still renders cleanly.
	m.startedBy = ""
	noUserView := ansi.Strip(m.renderBuildInfo(""))
	if !strings.Contains(noUserView, "Started by: "+styles.AgentIcon) {
		t.Fatalf("expected build header without user to contain agent icon, got:\n%s", noUserView)
	}

	// Stale generation must be ignored.
	_, _ = m.Update(BuildActorLoadedMsg{model: m, Generation: m.fetchGeneration + 1, Actor: store.ActorHuman})
	if m.actor != store.ActorAgent {
		t.Fatalf("stale BuildActorLoadedMsg changed actor to %q", m.actor)
	}
}
