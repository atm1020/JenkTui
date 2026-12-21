package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/components/scriptview"
	"github.com/atm1020/jenktui/src/ui/router"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

func buildNavigationApp(t *testing.T) *App {
	t.Helper()
	r := router.NewRouter()
	r.SetInitialView(testViewModel{})
	t.Cleanup(r.CleanUp)
	cfg := config.GetDefaultConfig()
	return &App{
		ctx: &context.ProgramContext{
			Config: cfg, Jenkins: gojenkins.CreateJenkins(nil, "http://jenkins"),
		},
		keyMap: util.UserKeyMap(cfg.KeyMapConfig),
		router: r, wWidth: 100, wHeight: 30,
	}
}

func TestOpenBuildNavigatesImmediatelyFromBothSources(t *testing.T) {
	for _, source := range []string{"my runs", "job"} {
		t.Run(source, func(t *testing.T) {
			app := buildNavigationApp(t)
			msg := build.OpenBuildMsg{JobURL: "http://jenkins/job/demo/", BuildID: "42"}
			if source == "job" {
				msg = build.OpenBuildMsg{PipelineRun: gojenkins.PipelineRun{
					ID: "42", Base: "/job/demo/42", Status: "SUCCESS",
					Job: &gojenkins.Job{
						Jenkins: app.ctx.Jenkins, Base: "/job/demo",
						Raw: &gojenkins.JobResponse{URL: "http://jenkins/job/demo/"},
					},
				}}
			}
			_, cmd := app.Update(msg)
			nav, ok := cmd().(router.NavigateMsg)
			if !ok {
				t.Fatal("opening a build did not immediately emit navigation")
			}
			// Enter the route but do not execute any fetching commands.
			_, _ = app.Update(nav)
			current := app.router.CurrentView()
			if current.ID() != "build:http://jenkins/job/demo/42" || !strings.Contains(current.View(), "Loading") {
				t.Fatalf("destination = %s, want loading Build page", current.ID())
			}
			_, _ = app.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
			if app.router.CurrentView().ID() != "test" {
				t.Fatal("Back was not usable while loading")
			}
			_ = app.router.Forward()
			if app.router.CurrentView() != current {
				t.Fatal("loading introduced an extra history entry")
			}
		})
	}
}

func TestOpenStoredLogNavigatesImmediatelyToLoadingPage(t *testing.T) {
	app := buildNavigationApp(t)
	app.ctx.CacheDir = t.TempDir()

	_, cmd := app.Update(buildaction.OpenLogMsg{JobURL: "http://jenkins/job/demo/", BuildID: "42"})
	nav, ok := cmd().(router.NavigateMsg)
	if !ok {
		t.Fatal("opening a stored log did not immediately emit navigation")
	}
	// Enter the route but do not execute the download command.
	_, _ = app.Update(nav)
	current := app.router.CurrentView()
	if current.ID() != "build:http://jenkins/job/demo/42" || !strings.Contains(current.View(), "Fetching full console log #42") {
		t.Fatalf("destination = %s, view = %q; want unified Build page fetching full console log #42", current.ID(), current.View())
	}
}

func TestReplayByURLNavigatesImmediatelyToLoadingPage(t *testing.T) {
	app := buildNavigationApp(t)

	_, cmd := app.Update(build.ReplayMsg{JobURL: "http://jenkins/job/demo/", BuildID: "42"})
	nav, ok := cmd().(router.NavigateMsg)
	if !ok {
		t.Fatal("opening replay by URL did not immediately emit navigation")
	}
	// Enter the route without executing the fetch command.
	_, _ = app.Update(nav)
	current := app.router.CurrentView()
	if current.ID() != "script:demo/42" || !strings.Contains(current.View(), "Loading replay script") {
		t.Fatalf("destination = %s, view = %q; want loading Replay Script page", current.ID(), current.View())
	}
	_, _ = app.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	if app.router.CurrentView().ID() != "test" {
		t.Fatal("Back was not usable while Replay Script was loading")
	}
}

func TestLateReplayCompletionFromPreviousModelDoesNotOverwriteActiveReplay(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/job-a/1/replay/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><textarea name="_.mainScript">pipeline { /* from A */ }</textarea></html>`))
		case "/job/job-a/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
				"name":            "job-a",
				"url":             "http://" + r.Host + "/job/job-a/",
				"lastBuild":       map[string]any{"number": 1},
				"nextBuildNumber": 2,
			})
		case "/job/job-b/2/replay/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><textarea name="_.mainScript">pipeline { /* from B */ }</textarea></html>`))
		case "/job/job-b/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
				"name":            "job-b",
				"url":             "http://" + r.Host + "/job/job-b/",
				"lastBuild":       map[string]any{"number": 2},
				"nextBuildNumber": 3,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	app := buildNavigationApp(t)
	app.ctx.Jenkins = gojenkins.CreateJenkins(nil, server.URL)

	extractFetched := func(cmd tea.Cmd) scriptview.ScriptFetchedMsg {
		t.Helper()
		var (
			got   scriptview.ScriptFetchedMsg
			found bool
			walk  func(tea.Cmd)
		)
		walk = func(c tea.Cmd) {
			if c == nil || found {
				return
			}
			switch out := c().(type) {
			case tea.BatchMsg:
				for _, child := range out {
					walk(child)
				}
			case scriptview.ScriptFetchedMsg:
				got = out
				found = true
			}
		}
		walk(cmd)
		if !found {
			t.Fatal("Init did not produce ScriptFetchedMsg")
		}
		return got
	}

	// Open replay A and resolve its completion before navigating Back.
	_, cmdA := app.Update(build.ReplayMsg{JobURL: server.URL + "/job/job-a/", BuildID: "1"})
	navA := cmdA().(router.NavigateMsg)
	_, initA := app.Update(navA)
	msgA := extractFetched(initA)

	// Go Back from replay A and open replay B before A's completion is delivered.
	_, _ = app.Update(tea.KeyPressMsg{Code: 'b', Text: "b"})
	_, cmdB := app.Update(build.ReplayMsg{JobURL: server.URL + "/job/job-b/", BuildID: "2"})
	navB := cmdB().(router.NavigateMsg)
	_, initB := app.Update(navB)

	// Deliver A's late completion through the app/router while B is active.
	_, _ = app.Update(msgA)
	active := app.router.CurrentView()
	if active.ID() != "script:job-b/2" {
		t.Fatalf("active view = %q, want script:job-b/2", active.ID())
	}
	viewAfterA := active.View()
	if !strings.Contains(viewAfterA, "Loading replay script") {
		t.Fatalf("late completion from A stopped B's loading state:\n%s", viewAfterA)
	}
	if strings.Contains(viewAfterA, "from A") {
		t.Fatalf("late completion from A overwrote B's script:\n%s", viewAfterA)
	}

	// Deliver B's own completion and verify B renders its own script.
	msgB := extractFetched(initB)
	_, _ = app.Update(msgB)
	viewAfterB := app.router.CurrentView().View()
	if !strings.Contains(viewAfterB, "from B") {
		t.Fatalf("B did not render its own script:\n%s", viewAfterB)
	}
}

// An invalid ID fails locally, so these navigation/error tests never contact
// Jenkins. Only the finite fetch command is run; spinner loops stay stopped.
func openFailingBuild(t *testing.T, app *App) (*build.Model, build.LoadFailedMsg) {
	t.Helper()
	_, cmd := app.Update(build.OpenBuildMsg{JobURL: "http://jenkins/job/demo/", BuildID: "invalid"})
	nav := cmd().(router.NavigateMsg)
	model := nav.Model.(*build.Model)
	_, initCmd := app.Update(nav)
	var failure build.LoadFailedMsg
	var execute func(tea.Cmd)
	execute = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, child := range msg {
				execute(child)
			}
		case build.BuildFetchedMsg:
			_, next := model.Update(msg)
			execute(next)
		case build.LoadFailedMsg:
			failure = msg
		case util.CloseDialogMsg:
			t.Fatal("navigation must not schedule a delayed dialog close")
		case spinner.TickMsg:
			// Do not start an animation loop.
		}
	}
	execute(initCmd)
	if failure.Error == nil {
		t.Fatal("invalid build did not produce a load failure")
	}
	return model, failure
}

func TestBuildLoadFailureReturnsToSourceWithErrorDialog(t *testing.T) {
	app := buildNavigationApp(t)
	_, failure := openFailingBuild(t, app)
	_, _ = app.Update(failure)
	if app.router.CurrentView().ID() != "test" {
		t.Fatal("failed load did not return to its source page")
	}
	if app.dialog == nil || !strings.Contains(app.dialog.View(), "Could not load build details") {
		t.Fatal("failed load did not show the existing error dialog")
	}
}

func TestLateBuildFailureDoesNotNavigateOrShowError(t *testing.T) {
	for _, destination := range []string{"source", "same build reentered", "another instance"} {
		t.Run(destination, func(t *testing.T) {
			app := buildNavigationApp(t)
			model, failure := openFailingBuild(t, app)
			_ = app.router.Back()
			switch destination {
			case "same build reentered":
				_ = app.router.Forward()
			case "another instance":
				other := build.NewModelFromURL(app.ctx, "http://jenkins/job/demo/", "invalid", 100, 30)
				if model.ID() != other.ID() {
					t.Fatal("test requires the same route identity")
				}
				app.router.RegisterView(other)
				_ = app.router.NavigateTo(other.ID())
			}
			before := app.router.CurrentView()
			if _, cmd := app.Update(failure); cmd != nil {
				t.Fatal("late failure emitted a command")
			}
			if app.router.CurrentView() != before || app.dialog != nil {
				t.Fatal("late failure changed navigation or opened an error")
			}
		})
	}
}
