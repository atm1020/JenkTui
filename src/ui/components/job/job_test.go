package job

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/build"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

func TestFetchJobIsCancelledDuringCleanup(t *testing.T) {
	requestStarted := make(chan struct{})
	requestCancelled := make(chan struct{})
	var startOnce, cancelOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		startOnce.Do(func() { close(requestStarted) })
		<-request.Context().Done()
		cancelOnce.Do(func() { close(requestCancelled) })
	}))
	defer server.Close()

	cfg := config.GetDefaultConfig()
	cfg.JenkinsRequestTimeoutSeconds = 60
	runStore := store.New(t.TempDir())
	defer runStore.Close()
	model := NewModelFromUrl(&context.ProgramContext{
		Config: cfg, Jenkins: gojenkins.CreateJenkins(nil, server.URL), RunStore: runStore,
	}, 100, 30, server.URL+"/job/demo/")

	result := make(chan tea.Msg, 1)
	go func() { result <- model.fetchJob()() }()
	<-requestStarted
	_ = model.CleanUp()

	select {
	case <-requestCancelled:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not cancel the job request")
	}
	select {
	case msg := <-result:
		loaded, ok := msg.(JobLoadedMsg)
		if !ok || !errors.Is(loaded.Error, stdctx.Canceled) {
			t.Fatalf("fetch result = %#v, want cancelled JobLoadedMsg", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled job request did not return")
	}
}

func TestJobDropsStaleLoadGeneration(t *testing.T) {
	model := &Model{requestGeneration: 2, loading: true}
	if cmd := model.handleJobLoadedMsg(JobLoadedMsg{Generation: 1, Job: &gojenkins.Job{}}); cmd != nil {
		t.Fatal("stale result returned a command")
	}
	if model.job != nil || !model.loading {
		t.Fatal("stale result mutated the current page")
	}
}

func TestKnownJobShowsAnimatedLoadersInBothPanels(t *testing.T) {
	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins")
	loadedJob := &gojenkins.Job{
		Jenkins: jenkins,
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: "http://jenkins/job/demo/"},
	}
	model := NewModel(&context.ProgramContext{Config: cfg, Jenkins: jenkins}, 100, 30, loadedJob)

	view := model.View()
	if got := strings.Count(view, "Loading..."); got != 2 {
		t.Fatalf("loading placeholders = %d, want one in each panel:\n%s", got, view)
	}
	before := model.loadingSpinner.View()
	model.entered = true
	start := model.ensureAnimation()
	if start == nil {
		t.Fatal("loading page did not start its frame clock")
	}
	if _, cmd := model.Update(start()); cmd == nil {
		t.Fatal("loading frame did not schedule the next frame")
	}
	if after := model.loadingSpinner.View(); after == before {
		t.Fatalf("loading spinner frame did not advance: %q", after)
	}

	_ = model.handleJobLoadedMsg(JobLoadedMsg{Job: loadedJob})
	if model.loading {
		t.Fatal("job should no longer be loading after JobLoadedMsg")
	}
	if view := model.View(); strings.Contains(view, "Loading...") {
		t.Fatalf("loaded panels still show loading placeholders:\n%s", view)
	}
}

func TestCleanupInvalidatesTriggerParamsRequest(t *testing.T) {
	model := &Model{ctx: &context.ProgramContext{Config: config.GetDefaultConfig()}}
	fetch := model.paramsRequest.Fetch(nil)

	_ = model.CleanUp()
	_, cmd := model.Update(fetch())
	if cmd != nil {
		t.Fatal("parameter result survived page cleanup")
	}
}

func TestCancelBuildGuardsUnavailableAndFinishedRuns(t *testing.T) {
	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins")
	job := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/demo",
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: "http://jenkins/job/demo/"},
	}

	for _, tt := range []struct {
		name string
		run  *gojenkins.PipelineRun
		want string
	}{
		{name: "no build warns", want: "warn"},
		{name: "running build confirms", run: &gojenkins.PipelineRun{ID: "42", Status: "IN_PROGRESS", Job: job}, want: "confirm"},
		{name: "finished build warns", run: &gojenkins.PipelineRun{ID: "42", Status: "SUCCESS", Job: job}, want: "warn"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			model := NewModel(&context.ProgramContext{Config: cfg, Jenkins: jenkins}, 100, 30, job)
			if tt.run != nil {
				model.setRuns([]gojenkins.PipelineRun{*tt.run})
			}

			cmd := model.handleCancelBuild()
			if cmd == nil {
				t.Fatal("cancel returned no command")
			}
			switch msg := cmd().(type) {
			case util.OpenDialogMsg:
				if tt.want != "confirm" {
					t.Fatalf("cancel opened a confirmation, want %s", tt.want)
				}
			case util.FooterNotiMsg:
				if tt.want != "warn" || msg.Type != util.NotiWarning {
					t.Fatalf("cancel warning = %#v, want %s", msg, tt.want)
				}
			default:
				t.Fatalf("cancel produced %T, want confirmation or warning", msg)
			}
		})
	}
}

func TestCleanupDoesNotCancelInFlightTrigger(t *testing.T) {
	postStarted := make(chan struct{})
	postContext := make(chan stdctx.Context, 1)
	releasePost := make(chan struct{})
	var postOnce sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		switch {
		case request.URL.Path == "/job/demo/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "demo", "url": "http://" + request.Host + "/job/demo/"})
		case request.URL.Path == "/crumbIssuer/api/json":
			_ = json.NewEncoder(w).Encode(map[string]string{})
		case request.Method == http.MethodPost && request.URL.Path == "/job/demo/build":
			postOnce.Do(func() {
				postContext <- request.Context()
				close(postStarted)
			})
			<-releasePost
			w.Header().Set("Location", "http://"+request.Host+"/queue/item/123/")
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, request)
		}
	}))
	defer server.Close()

	cfg := config.GetDefaultConfig()
	runStore := store.New(t.TempDir())
	defer runStore.Close()
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	manager := poll.NewManager(jenkins, runStore, poll.Config{})
	defer manager.Stop()
	job := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/demo",
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: server.URL + "/job/demo/"},
	}
	model := &Model{ctx: &context.ProgramContext{Config: cfg, PollManager: manager}, job: job}

	result := make(chan tea.Msg, 1)
	go func() { result <- buildaction.Trigger(model.ctx, model.job, nil)() }()
	<-postStarted
	requestContext := <-postContext
	_ = model.CleanUp()
	select {
	case <-requestContext.Done():
		t.Fatalf("cleanup cancelled trigger context: %v", requestContext.Err())
	default:
	}
	close(releasePost)
	select {
	case msg := <-result:
		if _, ok := msg.(util.RunTriggeredMsg); !ok {
			t.Fatalf("trigger result = %#v, want RunTriggeredMsg", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("trigger did not finish after Jenkins responded")
	}
}

func TestJobWindowWatchIsReleasedDuringCleanup(t *testing.T) {
	var runRequests atomic.Int32
	firstRequest := make(chan struct{}, 1)
	cadenceRequests := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "demo", "url": serverURL(r) + "/job/demo/"})
		case "/job/demo/wfapi/runs/api/json":
			runRequests.Add(1)
			select {
			case firstRequest <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`[]`))
		// A second job polled on the same cadence counts poll cycles, so the
		// test measures scheduler progress instead of waiting on wall time.
		case "/job/cadence/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "cadence", "url": serverURL(r) + "/job/cadence/"})
		case "/job/cadence/wfapi/runs/api/json":
			select {
			case cadenceRequests <- struct{}{}:
			default:
			}
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	manager := poll.NewManager(gojenkins.CreateJenkins(nil, server.URL), nil, poll.Config{
		PollInterval:    20 * time.Millisecond,
		MaxParallelJobs: 2,
	})
	manager.Start()
	defer manager.Stop()

	model := &Model{
		ctx:    &context.ProgramContext{PollManager: manager},
		jobUrl: server.URL + "/job/demo/",
	}
	_ = model.watchJobWindow()
	select {
	case <-firstRequest:
	case <-time.After(10 * time.Second):
		t.Fatal("job watch did not start polling")
	}

	_ = model.CleanUp()

	cadence, _, err := manager.Watch(poll.WatchSpec{Target: poll.Target{
		Kind: poll.TargetJobWindow, JobURL: server.URL + "/job/cadence/",
	}})
	if err != nil {
		t.Fatalf("watch cadence job: %v", err)
	}
	defer cadence.Release()
	// A released watch is due again within one interval, so three cycles of a
	// live watch leave a leaked job-window poll no room to hide.
	for cycle := range 3 {
		select {
		case <-cadenceRequests:
		case <-time.After(10 * time.Second):
			t.Fatalf("scheduler stalled before cadence poll %d", cycle+1)
		}
	}
	if got := runRequests.Load(); got != 1 {
		t.Fatalf("run requests after cleanup = %d, want 1", got)
	}
}

func serverURL(r *http.Request) string {
	return "http://" + r.Host
}

func TestPollingSnapshotReplacesLiveState(t *testing.T) {
	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins")
	job := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/demo",
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: "http://jenkins/job/demo/"},
	}
	model := NewModel(&context.ProgramContext{Config: cfg, Jenkins: jenkins}, 100, 30, job)
	model.setRuns([]gojenkins.PipelineRun{{
		ID: "42", Job: job, Base: "/job/demo/42", Status: "IN_PROGRESS",
		Stages: []gojenkins.PipelineNode{{
			ID: "7", Name: "Build", Status: "IN_PROGRESS",
			StageFlowNodes: []gojenkins.PipelineNode{{ID: "step-1", Name: "Compile"}},
		}},
	}})

	snapshots := []poll.RunSnapshot{{
		BuildNumber: 42, Status: "SUCCESS", Activity: buildstatus.ActivityFinished,
		Stages: []poll.StageSnapshot{{ID: "7", Name: "Build", Status: "SUCCESS", ExecNode: "linux-1", DurationMillis: 250}},
	}}
	_ = model.applySnapshotData(model.pipelineRunsFromSnapshots(snapshots), false)

	if len(model.buildsPane.allRuns) != 1 {
		t.Fatalf("pipeline run count = %d, want 1", len(model.buildsPane.allRuns))
	}
	run := model.buildsPane.allRuns[0]
	if run.Status != "SUCCESS" || run.Stages[0].Duration != 250 || run.Stages[0].ExecNode != "linux-1" {
		t.Fatalf("updated run = %#v, want successful stage duration 250 on linux-1", run)
	}
	if len(run.Stages[0].StageFlowNodes) != 0 {
		t.Fatal("polling update retained stage details outside the job snapshot contract")
	}
	if run.Job != job || run.Base != "/job/demo/42" {
		t.Fatalf("run identity = (%p, %q), want job and build URL", run.Job, run.Base)
	}
	if model.isBuildInProgress {
		t.Fatal("finished aggregate snapshot left build progress active")
	}
}

func TestRunHistoryQuery_FiltersByCurrentJobName(t *testing.T) {
	m := &Model{
		job: &gojenkins.Job{Raw: &gojenkins.JobResponse{URL: "http://a/job/team/job/deploy/"}},
	}

	query := m.RunHistoryQuery()

	if query.JobName != jobref.ToDisplayName("http://a/job/team/job/deploy/") {
		t.Errorf("JobName = %q, want current job display name", query.JobName)
	}
	if query.SortBy != store.RunSortDate || query.Direction != store.SortDescending {
		t.Errorf("sort = (%q, %q), want date descending", query.SortBy, query.Direction)
	}
}

func TestEnterOnBuildListOpensSelectedBuild(t *testing.T) {
	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins")
	loadedJob := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/demo",
		Raw: &gojenkins.JobResponse{
			Name: "demo", URL: "http://jenkins/job/demo/",
		},
	}
	model := NewModel(&context.ProgramContext{Config: cfg, Jenkins: jenkins}, 100, 30, loadedJob)
	model.loading = false
	model.activeView = JobListView
	model.setRuns([]gojenkins.PipelineRun{
		{ID: "42", Job: loadedJob, Base: "/job/demo/42"},
		{ID: "41", Job: loadedJob, Base: "/job/demo/41"},
	})

	assertOpensBuild := func(wantID string) {
		t.Helper()
		cmd := model.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("enter on selected build returned no command")
		}
		result := cmd()
		msg, ok := result.(build.OpenBuildMsg)
		if !ok {
			t.Fatalf("enter command emitted %T, want build.OpenBuildMsg", result)
		}
		if msg.PipelineRun.ID != wantID {
			t.Fatalf("opened build ID = %q, want selected build %s", msg.PipelineRun.ID, wantID)
		}
	}

	_ = model.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyDown})
	assertOpensBuild("41")

	model.buildsPane.setFilterText("41")
	model.syncSelectedRun()
	assertOpensBuild("41")
}

func TestBuildListSearchUsesConfiguredKeyAndCapturesQuery(t *testing.T) {
	cfg := config.GetDefaultConfig()
	cfg.KeyMapConfig.Job.Search = context.KeyBinding{"s"}
	model := NewModel(
		&context.ProgramContext{Config: cfg, Jenkins: gojenkins.CreateJenkins(nil, "http://jenkins")},
		100,
		30,
		&gojenkins.Job{Raw: &gojenkins.JobResponse{URL: "http://jenkins/job/demo/"}},
	)
	model.loading = false
	model.activeView = JobListView
	model.setRuns([]gojenkins.PipelineRun{{ID: "42"}, {ID: "41"}})

	_ = model.handleKeyPressMsg(tea.KeyPressMsg{Code: 's', Text: "s"})
	if !model.buildsPane.isFiltering() {
		t.Fatal("configured search key did not start filtering")
	}

	for _, r := range "41" {
		_ = model.handleKeyPressMsg(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	if got := model.buildsPane.filterInput.Value(); got != "41" {
		t.Fatalf("filter input value = %q, want %q", got, "41")
	}
	if len(model.buildsPane.filtered) != 1 || model.buildsPane.filtered[0].ID != "41" {
		t.Fatalf("filtered builds = %+v, want [#41]", model.buildsPane.filtered)
	}
}

func TestJobIsCapturingInputWhileBuildListFilters(t *testing.T) {
	bp := newBuildsPane(40, 20, UserCommonKeyMap(config.GetDefaultConfig().KeyMapConfig.Job))
	bp.setRuns([]gojenkins.PipelineRun{{ID: "14"}, {ID: "13"}})
	m := &Model{buildsPane: bp, activeView: JobListView}

	if m.IsCapturingInput() {
		t.Fatal("should not capture input before filtering starts")
	}

	_ = bp.startFilter()
	if !bp.isFiltering() {
		t.Fatal("precondition: builds pane should be filtering")
	}

	if !m.IsCapturingInput() {
		t.Fatal("should capture input while the builds pane filters")
	}

	// The gate only applies while the builds pane is the active pane.
	m.activeView = StageView
	if m.IsCapturingInput() {
		t.Fatal("stages pane is active; builds filter should not capture global keys")
	}
}

func TestHasInProgressRun(t *testing.T) {
	m := Model{}

	tests := []struct {
		name     string
		runs     []gojenkins.PipelineRun
		expected bool
	}{
		{
			name:     "empty runs returns false",
			runs:     []gojenkins.PipelineRun{},
			expected: false,
		},
		{
			name: "nil stages returns false",
			runs: []gojenkins.PipelineRun{
				{ID: "1", Status: "SUCCESS"},
			},
			expected: false,
		},
		{
			name: "all stages SUCCESS returns false",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "SUCCESS",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "SUCCESS"},
						{ID: "2", Name: "Test", Status: "SUCCESS"},
					},
				},
			},
			expected: false,
		},
		{
			name: "stage with IN_PROGRESS returns true",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "IN_PROGRESS",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "SUCCESS"},
						{ID: "2", Name: "Test", Status: "IN_PROGRESS"},
					},
				},
			},
			expected: true,
		},
		{
			name: "stage with RUNNING returns true",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "RUNNING",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "RUNNING"},
					},
				},
			},
			expected: true,
		},
		{
			name: "mixed runs second has in-progress stage",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "SUCCESS",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "SUCCESS"},
					},
				},
				{
					ID:     "2",
					Status: "IN_PROGRESS",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "IN_PROGRESS"},
					},
				},
			},
			expected: true,
		},
		{
			name: "FAILED stages return false",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "FAILED",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "FAILED"},
					},
				},
			},
			expected: false,
		},
		{
			name: "PENDING stages remain active",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "PENDING",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "PENDING"},
					},
				},
			},
			expected: true,
		},
		{
			name: "paused input run returns true",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "PAUSED_PENDING_INPUT",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Approve", Status: "PAUSED_PENDING_INPUT"},
					},
				},
			},
			expected: true,
		},
		{
			name: "ABORTED stages return false",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "ABORTED",
					Stages: []gojenkins.PipelineNode{
						{ID: "1", Name: "Build", Status: "ABORTED"},
					},
				},
			},
			expected: false,
		},
		{
			name: "queued run with IN_PROGRESS status but no stages returns true",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "IN_PROGRESS",
					Stages: []gojenkins.PipelineNode{},
				},
			},
			expected: true,
		},
		{
			name: "run with RUNNING status but no stages returns true",
			runs: []gojenkins.PipelineRun{
				{
					ID:     "1",
					Status: "RUNNING",
				},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := m.hasInProgressRun(tt.runs)
			if result != tt.expected {
				t.Errorf("hasInProgressRun() = %v, want %v", result, tt.expected)
			}
		})
	}
}

func TestApplySnapshotData_UpdatesInProgressState(t *testing.T) {
	tests := []struct {
		name              string
		initialInProgress bool
		msgInProgress     bool
		expectedChanged   bool
	}{
		{
			name:              "no change when both false",
			initialInProgress: false,
			msgInProgress:     false,
		},
		{
			name:              "no change when both true",
			initialInProgress: true,
			msgInProgress:     true,
		},
		{
			name:              "transitions from false to true",
			initialInProgress: false,
			msgInProgress:     true,
			expectedChanged:   true,
		},
		{
			name:              "transitions from true to false",
			initialInProgress: true,
			msgInProgress:     false,
			expectedChanged:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			km := UserCommonKeyMap(config.GetDefaultConfig().KeyMapConfig.Job)
			m := &Model{
				ctx:               &context.ProgramContext{},
				isBuildInProgress: tt.initialInProgress,
				buildsPane:        newBuildsPane(40, 20, km),
				stagesPane:        newStagesPane(80, 20, km),
			}

			m.applySnapshotData([]gojenkins.PipelineRun{}, tt.msgInProgress)

			if m.isBuildInProgress != tt.msgInProgress {
				t.Errorf("isBuildInProgress = %v, want %v", m.isBuildInProgress, tt.msgInProgress)
			}
		})
	}
}

func TestApplySnapshotData_UpdatesBuildsAndStagesPreview(t *testing.T) {
	km := UserCommonKeyMap(config.GetDefaultConfig().KeyMapConfig.Job)
	m := &Model{
		ctx:        &context.ProgramContext{},
		buildsPane: newBuildsPane(40, 20, km),
		stagesPane: newStagesPane(80, 20, km),
	}

	m.applySnapshotData([]gojenkins.PipelineRun{
		{ID: "2", Base: "/job/test/2", Status: "IN_PROGRESS", Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: "IN_PROGRESS"}}},
		{ID: "1", Base: "/job/test/1", Status: "SUCCESS", Stages: []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: "SUCCESS"}}},
	}, true)

	if len(m.buildsPane.allRuns) != 2 {
		t.Fatalf("buildsPane runs = %d, want 2", len(m.buildsPane.allRuns))
	}
	if got := m.buildsPane.allRuns[0].ID; got != "2" {
		t.Fatalf("first run = %q, want 2", got)
	}
	if m.stagesPane.run == nil || m.stagesPane.run.ID != "2" {
		t.Fatalf("stagesPane preview run = %+v, want #2", m.stagesPane.run)
	}

	m.applySnapshotData([]gojenkins.PipelineRun{
		{ID: "3", Base: "/job/test/3", Status: "IN_PROGRESS"},
		{ID: "2", Base: "/job/test/2", Status: "SUCCESS"},
		{ID: "1", Base: "/job/test/1", Status: "SUCCESS"},
	}, true)
	if got := m.buildsPane.allRuns[0].ID; got != "3" {
		t.Fatalf("newest run = %q, want 3", got)
	}
	// Selection stays pinned to run #2 by ID when a newer build arrives.
	if run, ok := m.buildsPane.selectedRun(); !ok || run.ID != "2" {
		t.Fatalf("selected run = (%+v, %v), want pinned #2", run, ok)
	}
}

func newTestBuildsPane() *buildsPane {
	return newBuildsPane(40, 20, UserCommonKeyMap(config.GetDefaultConfig().KeyMapConfig.Job))
}

func TestSetPipelineRun_InitialSet(t *testing.T) {
	bp := newTestBuildsPane()

	runs := []gojenkins.PipelineRun{
		{ID: "1", Status: "SUCCESS"},
		{ID: "2", Status: "IN_PROGRESS"},
	}

	bp.setRuns(runs)

	if len(bp.allRuns) != 2 {
		t.Errorf("allRuns length = %d, want 2", len(bp.allRuns))
	}
	if bp.allRuns[0].ID != "1" {
		t.Errorf("first run ID = %s, want '1'", bp.allRuns[0].ID)
	}
	if bp.allRuns[1].ID != "2" {
		t.Errorf("second run ID = %s, want '2'", bp.allRuns[1].ID)
	}
}

func TestSetPipelineRun_UpdatesExistingRuns(t *testing.T) {
	bp := newTestBuildsPane()

	initial := []gojenkins.PipelineRun{
		{ID: "1", Status: "IN_PROGRESS"},
		{ID: "2", Status: "PENDING"},
	}
	bp.setRuns(initial)

	updated := []gojenkins.PipelineRun{
		{ID: "1", Status: "SUCCESS"},
		{ID: "2", Status: "FAILED"},
		{ID: "3", Status: "PENDING"},
	}
	bp.setRuns(updated)

	if len(bp.allRuns) != 3 {
		t.Errorf("allRuns length = %d, want 3", len(bp.allRuns))
	}
	if bp.allRuns[0].Status != "SUCCESS" {
		t.Errorf("run 1 status = %s, want SUCCESS", bp.allRuns[0].Status)
	}
	if bp.allRuns[1].Status != "FAILED" {
		t.Errorf("run 2 status = %s, want FAILED", bp.allRuns[1].Status)
	}
}

func TestSetPipelineRun_WithEmpty(t *testing.T) {
	bp := newTestBuildsPane()

	initial := []gojenkins.PipelineRun{
		{ID: "1", Status: "SUCCESS"},
		{ID: "2", Status: "FAILED"},
	}
	bp.setRuns(initial)

	bp.setRuns([]gojenkins.PipelineRun{})

	if len(bp.allRuns) != 2 {
		t.Errorf("allRuns length = %d, want 2 (no duplicates)", len(bp.allRuns))
	}
}

func TestSetPipelineRun_MixedNewAndExisting(t *testing.T) {
	bp := newTestBuildsPane()

	bp.setRuns([]gojenkins.PipelineRun{{ID: "1", Status: "SUCCESS"}})
	bp.setRuns([]gojenkins.PipelineRun{{ID: "1", Status: "SUCCESS"}, {ID: "2", Status: "RUNNING"}})

	if len(bp.allRuns) != 2 {
		t.Errorf("allRuns length = %d, want 2", len(bp.allRuns))
	}
}

func TestSetPipelineRun_EmptySlice(t *testing.T) {
	bp := newTestBuildsPane()
	bp.setRuns([]gojenkins.PipelineRun{})

	if len(bp.allRuns) != 0 {
		t.Errorf("allRuns length = %d, want 0", len(bp.allRuns))
	}
}

func TestSetPipelineRun_PartialPayloadKeepsExistingRuns(t *testing.T) {
	bp := newTestBuildsPane()

	bp.setRuns([]gojenkins.PipelineRun{
		{ID: "5", Status: "IN_PROGRESS"},
		{ID: "4", Status: "SUCCESS"},
		{ID: "3", Status: "SUCCESS"},
	})
	bp.setRuns([]gojenkins.PipelineRun{
		{ID: "5", Status: "SUCCESS"},
		{ID: "4", Status: "SUCCESS"},
	})

	if len(bp.allRuns) != 3 {
		t.Fatalf("allRuns length = %d, want 3", len(bp.allRuns))
	}
	if bp.allRuns[0].ID != "5" || bp.allRuns[0].Status != "SUCCESS" {
		t.Fatalf("run[0] = (%s,%s), want (5,SUCCESS)", bp.allRuns[0].ID, bp.allRuns[0].Status)
	}
	if bp.allRuns[1].ID != "4" {
		t.Fatalf("run[1] id = %s, want 4", bp.allRuns[1].ID)
	}
	if bp.allRuns[2].ID != "3" {
		t.Fatalf("run[2] id = %s, want 3 (retained from previous snapshot)", bp.allRuns[2].ID)
	}
}

func TestSetPipelineRun_DropsQueuedShadowWhenNewRunAppears(t *testing.T) {
	bp := newTestBuildsPane()

	bp.setRuns([]gojenkins.PipelineRun{
		{ID: "queued", Status: "QUEUED"},
		{ID: "7", Status: "IN_PROGRESS"},
	})
	bp.setRuns([]gojenkins.PipelineRun{
		{ID: "8", Status: "RUNNING"},
		{ID: "7", Status: "SUCCESS"},
	})

	if len(bp.allRuns) != 2 {
		t.Fatalf("allRuns length = %d, want 2", len(bp.allRuns))
	}
	if bp.allRuns[0].ID != "8" || bp.allRuns[1].ID != "7" {
		t.Fatalf("runs = (%s, %s), want (8, 7)", bp.allRuns[0].ID, bp.allRuns[1].ID)
	}
	for i := range bp.allRuns {
		if bp.allRuns[i].ID == "queued" {
			t.Fatal("queued shadow run should be removed when new real run appears")
		}
	}
}

func TestSetPipelineRun_DropsQueuedShadowOnAnyIncomingPayload(t *testing.T) {
	bp := newTestBuildsPane()

	bp.setRuns([]gojenkins.PipelineRun{
		{ID: "queued", Status: "QUEUED"},
		{ID: "7", Status: "IN_PROGRESS"},
	})
	bp.setRuns([]gojenkins.PipelineRun{
		{ID: "7", Status: "IN_PROGRESS"},
	})

	if len(bp.allRuns) != 1 || bp.allRuns[0].ID != "7" {
		t.Fatalf("allRuns = %+v, want [#7]", bp.allRuns)
	}
}

func TestToggleFavorite_TogglesIsFavoriteAndPersists(t *testing.T) {
	runStore := store.New(t.TempDir())
	m := &Model{
		ctx:    &context.ProgramContext{RunStore: runStore},
		job:    &gojenkins.Job{Raw: &gojenkins.JobResponse{URL: "http://a/job/x/"}},
		jobUrl: "http://a/job/x/",
	}

	cmd := m.toggleFavorite()
	msg := cmd()
	toggled, ok := msg.(FavoriteToggledMsg)
	if !ok || !toggled.Favorited {
		t.Fatalf("first toggle = %+v, want FavoriteToggledMsg{Favorited: true}", msg)
	}
	is, err := runStore.IsFavorite("http://a/job/x/")
	if err != nil || !is {
		t.Fatalf("IsFavorite after toggle = (%v, %v), want (true, nil)", is, err)
	}

	m.isFavorite = true // Update's FavoriteToggledMsg handler would normally set this
	cmd = m.toggleFavorite()
	msg = cmd()
	toggled, ok = msg.(FavoriteToggledMsg)
	if !ok || toggled.Favorited {
		t.Fatalf("second toggle = %+v, want FavoriteToggledMsg{Favorited: false}", msg)
	}
	is, err = runStore.IsFavorite("http://a/job/x/")
	if err != nil || is {
		t.Fatalf("IsFavorite after second toggle = (%v, %v), want (false, nil)", is, err)
	}
}
