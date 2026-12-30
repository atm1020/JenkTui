package job

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"

	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func TestBuildsPaneRendersAgentIconAndRefreshesOnPollRunsChanged(t *testing.T) {
	run16 := parallelWebappRun("16", "SUCCESS", [3]string{"SUCCESS", "SUCCESS", "SUCCESS"})
	run15 := parallelWebappRun("15", "SUCCESS", [3]string{"SUCCESS", "SUCCESS", "SUCCESS"})

	m := newLoadedTestJobModel(t, 140, 32, []gojenkins.PipelineRun{run16, run15})
	defer func() { _ = m.CleanUp() }()

	runStore := store.NewForServer(t.TempDir(), "local")
	defer func() { _ = runStore.Close() }()
	m.ctx.RunStore = runStore

	jobURL := m.job.GetDetails().URL
	if err := runStore.AddRun(store.RunRecord{
		ID: jobURL + "#16", JobURL: jobURL, BuildID: "16", Status: "SUCCESS", Actor: store.ActorAgent,
	}); err != nil {
		t.Fatal(err)
	}
	if err := runStore.AddRun(store.RunRecord{
		ID: jobURL + "#15", JobURL: jobURL, BuildID: "15", Status: "SUCCESS", Actor: store.ActorHuman,
	}); err != nil {
		t.Fatal(err)
	}

	// Initially no agent icon is loaded; PollRunsChanged refreshes from runs.db.
	before := ansi.Strip(m.View())
	if strings.Contains(before, styles.AgentIcon) {
		t.Fatalf("expected no agent icon before store load, got:\n%s", before)
	}

	cmd := m.PollRunsChanged()
	if cmd == nil {
		t.Fatal("PollRunsChanged returned nil cmd")
	}
	msg := cmd()
	_, _ = m.Update(msg)

	plain := ansi.Strip(m.View())
	wantAgent := "#16 " + styles.AgentIcon
	if !strings.Contains(plain, wantAgent) {
		t.Fatalf("expected builds pane to contain %q, got:\n%s", wantAgent, plain)
	}
	if strings.Contains(plain, "#15 "+styles.AgentIcon) {
		t.Fatalf("human build #15 must not show agent icon, got:\n%s", plain)
	}

	// Stale generation must not overwrite current agent state.
	_, _ = m.Update(AgentRunsLoadedMsg{Generation: m.requestGeneration + 1, RunIDs: nil})
	if !strings.Contains(ansi.Strip(m.View()), wantAgent) {
		t.Fatal("stale AgentRunsLoadedMsg cleared current agent icon")
	}
}
