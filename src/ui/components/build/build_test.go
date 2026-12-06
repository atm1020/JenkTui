package build

import (
	stdctx "context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/ui/buildaction"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/artifactselector"
	"github.com/atm1020/jenktui/src/ui/stagetimeline"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func TestFetchBuildIsCancelledDuringCleanup(t *testing.T) {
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
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	job := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/demo",
		Raw:     &gojenkins.JobResponse{Name: "demo", URL: server.URL + "/job/demo/"},
	}
	model := &Model{
		ctx:         &appcontext.ProgramContext{Config: cfg},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job, Status: "SUCCESS"},
	}

	result := make(chan tea.Msg, 1)
	cmd := model.fetchBuild()
	go func() { result <- cmd() }()
	<-requestStarted
	_ = model.CleanUp()

	select {
	case <-requestCancelled:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not cancel the build request")
	}
	select {
	case msg := <-result:
		fetched, ok := msg.(BuildFetchedMsg)
		if !ok || !errors.Is(fetched.Error, stdctx.Canceled) {
			t.Fatalf("fetch result = %#v, want cancelled BuildFetchedMsg", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled build request did not return")
	}
}

func TestBuildDropsStaleLoadGeneration(t *testing.T) {
	model := &Model{fetchGeneration: 2}
	if cmd := model.handleBuildFetchMsg(BuildFetchedMsg{model: model, Generation: 1}); cmd != nil {
		t.Fatal("stale result returned a command")
	}
	if model.build != nil {
		t.Fatal("stale result mutated the current page")
	}
}

func TestExactRunWatchIsReleasedDuringCleanup(t *testing.T) {
	var exactRequests atomic.Int32
	firstRequest := make(chan struct{}, 1)
	cadenceRequests := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/demo/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "demo", "url": "http://" + r.Host + "/job/demo/"})
		case "/job/demo/42/wfapi/describe/api/json":
			exactRequests.Add(1)
			select {
			case firstRequest <- struct{}{}:
			default:
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "42", "status": "IN_PROGRESS", "stages": []any{},
				"_links": map[string]any{"self": map[string]string{"href": "/job/demo/42/wfapi/describe"}},
			})
		// A second job polled on the same cadence counts poll cycles, so the
		// test measures scheduler progress instead of waiting on wall time.
		case "/job/cadence/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{"name": "cadence", "url": "http://" + r.Host + "/job/cadence/"})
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

	client := gojenkins.CreateJenkins(nil, server.URL)
	manager := poll.NewManager(client, nil, poll.Config{
		PollInterval:    20 * time.Millisecond,
		MaxParallelJobs: 2,
	})
	manager.Start()
	defer manager.Stop()
	job := &gojenkins.Job{Jenkins: client, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: server.URL + "/job/demo/"}}
	model := &Model{
		ctx:         &appcontext.ProgramContext{PollManager: manager},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job, Base: "/job/demo/42", Status: "IN_PROGRESS"},
	}

	_ = model.watchExactRun()
	select {
	case <-firstRequest:
	case <-time.After(10 * time.Second):
		t.Fatal("exact-run watch did not start polling")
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
	// live watch leave a leaked exact-run poll no room to hide.
	for cycle := range 3 {
		select {
		case <-cadenceRequests:
		case <-time.After(10 * time.Second):
			t.Fatalf("scheduler stalled before cadence poll %d", cycle+1)
		}
	}
	if got := exactRequests.Load(); got != 1 {
		t.Fatalf("exact requests after cleanup = %d, want 1", got)
	}
}

func TestApplyPollSnapshotUpdatesExactRunAndPreservesStageDetails(t *testing.T) {
	job := &gojenkins.Job{Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: "http://jenkins/job/demo/"}}
	model := &Model{pipelineRun: gojenkins.PipelineRun{
		ID: "42", Job: job, Base: "/job/demo/42", Status: "IN_PROGRESS",
		Stages: []gojenkins.PipelineNode{{
			ID: "7", Name: "Build", Status: "IN_PROGRESS", ExecNode: "old-node",
			StageFlowNodes: []gojenkins.PipelineNode{{ID: "step-1", Name: "Compile"}},
		}},
	}}

	_ = model.ApplyPollSnapshot(poll.Snapshot{
		Target: poll.Target{Kind: poll.TargetExactRun, JobURL: job.Raw.URL, BuildNumber: 42},
		Runs: []poll.RunSnapshot{{
			BuildNumber: 42, Status: buildstatus.StatusSuccess, Activity: buildstatus.ActivityFinished,
			Stages: []poll.StageSnapshot{{ID: "7", Name: "Build", Status: buildstatus.StatusSuccess, ExecNode: "linux-1", DurationMillis: 250}},
		}},
	})

	if model.pipelineRun.Status != "SUCCESS" || model.pipelineRun.Stages[0].Duration != 250 || model.pipelineRun.Stages[0].ExecNode != "linux-1" {
		t.Fatalf("updated run = %#v, want successful stage duration 250 on linux-1", model.pipelineRun)
	}
	if len(model.pipelineRun.Stages[0].StageFlowNodes) != 1 || model.pipelineRun.Stages[0].StageFlowNodes[0].ID != "step-1" {
		t.Fatal("typed exact-run update discarded existing stage detail metadata")
	}
}

// TestIsTerminal_QueuedBuildIsNotTerminal covers a freshly-triggered build
// that's still waiting in the Jenkins queue: wfapi/poll.isActiveBuildStatus
// treats QUEUED as an active status, but build.Model.isTerminal only
// excluded RUNNING/IN_PROGRESS/PENDING, so a QUEUED build with no stages yet
// was misclassified as terminal and flashed "No stage data" until the next
// poll tick corrected it.
func TestIsTerminal_QueuedBuildIsNotTerminal(t *testing.T) {
	tests := []struct {
		status  string
		endTime int64
		want    bool
	}{
		{"QUEUED", 0, false},
		{"PENDING", 0, false},
		{"IN_PROGRESS", 0, false},
		{"RUNNING", 0, false},
		{"PAUSED_PENDING_INPUT", 0, false},
		{"SUCCESS", 1000, true},
		{"FAILED", 1000, true},
		{"ABORTED", 1000, true},
		{"NOT_EXECUTED", 0, false},
		{"NOT_EXECUTED", 1000, true},
	}
	for _, tt := range tests {
		m := &Model{pipelineRun: gojenkins.PipelineRun{Status: tt.status, EndTime: tt.endTime}}
		if got := m.isTerminal(); got != tt.want {
			t.Errorf("isTerminal() with status %q = %v, want %v", tt.status, got, tt.want)
		}
	}
}

func TestBuildInfoRendersNodeSummary(t *testing.T) {
	tests := []struct {
		name   string
		stages []gojenkins.PipelineNode
		want   string
	}{
		{name: "unavailable", want: "Node: —"},
		{name: "built-in", stages: []gojenkins.PipelineNode{{Name: "Build"}}, want: "Node: built-in"},
		{name: "named", stages: []gojenkins.PipelineNode{{Name: "Build", ExecNode: "linux-1"}}, want: "Node: linux-1"},
		{name: "multiple", stages: []gojenkins.PipelineNode{{Name: "Build", ExecNode: "linux-1"}, {Name: "Test", ExecNode: "linux-2"}}, want: "Node: multiple (2)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Model{pipelineRun: gojenkins.PipelineRun{Stages: tt.stages}}
			if got := ansi.Strip(m.renderBuildInfo(m.spinnerModel.View())); !strings.Contains(got, tt.want) {
				t.Fatalf("build info = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestBuildInfoUsesFriendlyStatusLabelAndMovesDurationToStagesPanel(t *testing.T) {
	base := int64(1_700_000_000_000)
	m := &Model{
		wWidth:       120,
		wHeight:      40,
		keyMap:       UserKeyMap(config.GetDefaultConfig().KeyMapConfig.Build),
		stagesPane:   stagetimeline.NewPane(120, 6),
		spinnerModel: newSpinnerModel(),
		pipelineRun: gojenkins.PipelineRun{
			ID:        "18",
			Name:      "#18",
			Status:    "IN_PROGRESS",
			StartTime: base,
			Duration:  61_000,
			Stages:    []gojenkins.PipelineNode{{ID: "6", Name: "Build", Status: "IN_PROGRESS", StartTime: base, Duration: 61_000}},
		},
	}

	spinnerView := m.spinnerModel.View()
	header := ansi.Strip(m.renderBuildInfo(spinnerView))
	if !strings.Contains(header, "Status: In progress") {
		t.Errorf("build info does not contain friendly status label: %q", header)
	}
	if strings.Contains(header, "IN_PROGRESS") {
		t.Errorf("build info leaks raw Jenkins status: %q", header)
	}
	if strings.Contains(header, "Duration:") {
		t.Errorf("build info should not repeat Duration once shown in stages panel: %q", header)
	}
	headerTopBorder := strings.Split(header, "\n")[0]
	if strings.Contains(headerTopBorder, "In progress") {
		t.Errorf("build info top border should not duplicate status badge: %q", headerTopBorder)
	}
	spinnerGlyph := strings.TrimSpace(ansi.Strip(spinnerView))
	if spinnerGlyph != "" && strings.Count(header, spinnerGlyph) != 1 {
		t.Errorf("build info rendered spinner %q %d times, want 1:\n%s", spinnerGlyph, strings.Count(header, spinnerGlyph), header)
	}

	stagesTopBorder := strings.Split(ansi.Strip(m.renderStagesPanel()), "\n")[0]
	for _, want := range []string{"[1] stages", "#18 · 1 running", "1m 1s"} {
		if !strings.Contains(stagesTopBorder, want) {
			t.Errorf("stages panel top border missing %q:\n%s", want, stagesTopBorder)
		}
	}
}

func TestPausedPendingInputRendersWaitingForApproval(t *testing.T) {
	m := &Model{
		wWidth: 120,
		pipelineRun: gojenkins.PipelineRun{
			ID:     "42",
			Name:   "#42",
			Status: "PAUSED_PENDING_INPUT",
			Stages: []gojenkins.PipelineNode{{
				ID:     "10",
				Name:   "Deploy",
				Status: "PAUSED_PENDING_INPUT",
			}},
		},
	}

	theme := styles.GetTheme()
	orangeApprovalText := theme.S().Base.Foreground(theme.Warning).Render("Waiting for approval")
	if got := m.renderBuildInfo(m.spinnerModel.View()); !strings.Contains(got, orangeApprovalText) {
		t.Fatalf("build info does not render approval status in warning color: %q", got)
	}
	if got := m.renderStages(); !strings.Contains(got, orangeApprovalText) {
		t.Fatalf("stage does not render approval status in warning color: %q", got)
	}
}

func TestModelHandleWindowSizeMsgPassesAvailableHeightToStageDetails(t *testing.T) {
	m := &Model{
		keyMap:       &KeyMap{},
		stageDetails: NewStageDetails(80, 50, &KeyMap{}),
		logPane:      newLogPane(80, 50),
		stagesPane:   stagetimeline.NewPane(80, 6),
	}

	msg := tea.WindowSizeMsg{Width: 100, Height: 50}
	m.handleWindowSizeMsg(msg)

	expectedHeight := m.availableBottomHeight()
	if got := m.stageDetails.wHeight; got != expectedHeight {
		t.Fatalf("stage details height = %d, want available height %d", got, expectedHeight)
	}
	if got := m.logPane.height; got != expectedHeight {
		t.Fatalf("log pane height = %d, want available height %d", got, expectedHeight)
	}
	if m.stageDetails.wWidth+m.logPane.width != msg.Width {
		t.Fatalf("split widths %d + %d != %d", m.stageDetails.wWidth, m.logPane.width, msg.Width)
	}
}

func TestDownloadArtifactsOpensSelectorWhenBuildHasMultipleArtifacts(t *testing.T) {
	cfg := config.GetDefaultConfig()
	m := &Model{
		ctx:     &appcontext.ProgramContext{Config: cfg},
		build:   buildWithArtifacts(t, "one.zip", "two.zip"),
		keyMap:  UserKeyMap(cfg.KeyMapConfig.Build),
		wWidth:  80,
		wHeight: 24,
	}

	cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if cmd == nil {
		t.Fatal("artifact chooser key returned no command")
	}
	result := cmd()
	msg, ok := result.(util.OpenDialogMsg)
	if !ok {
		t.Fatalf("artifact chooser command produced %T, want OpenDialogMsg", result)
	}
	if _, ok := msg.Dialog.(*artifactselector.Dialog); !ok {
		t.Fatalf("opened dialog = %T, want artifact selector", msg.Dialog)
	}
}

func TestDownloadArtifactsSkipsSelectorForSingleArtifact(t *testing.T) {
	cfg := config.GetDefaultConfig()
	m := &Model{
		ctx:    &appcontext.ProgramContext{Config: cfg, DataArtifactsDir: t.TempDir()},
		build:  buildWithArtifacts(t, "one.zip"),
		keyMap: UserKeyMap(cfg.KeyMapConfig.Build),
		pipelineRun: gojenkins.PipelineRun{
			ID:  "42",
			Job: &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}},
		},
	}

	cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if cmd == nil {
		t.Fatal("single-artifact download returned no command")
	}
	if msg := cmd(); msg == nil {
		t.Fatal("single-artifact download produced no message")
	} else if _, ok := msg.(util.OpenDialogMsg); ok {
		t.Fatal("single-artifact download opened the artifact selector")
	}
}

func TestDownloadAllArtifactsShortcutBypassesSelector(t *testing.T) {
	cfg := config.GetDefaultConfig()
	m := &Model{
		ctx:    &appcontext.ProgramContext{Config: cfg, DataArtifactsDir: t.TempDir()},
		build:  buildWithArtifacts(t, "one.zip", "two.zip"),
		keyMap: UserKeyMap(cfg.KeyMapConfig.Build),
		pipelineRun: gojenkins.PipelineRun{
			ID:  "42",
			Job: &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}},
		},
	}

	cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'D', Text: "D"})
	if cmd == nil {
		t.Fatal("download-all key returned no command")
	}
	if msg := cmd(); msg == nil {
		t.Fatal("download-all command produced no message")
	} else if _, ok := msg.(util.OpenDialogMsg); ok {
		t.Fatal("download-all shortcut opened the artifact selector")
	}
}

func TestArtifactDownloadFailureBecomesVisibleError(t *testing.T) {
	m := &Model{}
	wantErr := os.ErrPermission

	_, cmd := m.Update(ArtifactsDownloadFailedMsg{Error: wantErr})
	if cmd == nil {
		t.Fatal("artifact download failure returned no command")
	}
	result := cmd()
	msg, ok := result.(util.ErrorMsg)
	if !ok {
		t.Fatalf("failure command produced %T, want ErrorMsg", result)
	}
	if msg.Error != wantErr || msg.Title != "Failed to download artifacts" {
		t.Fatalf("error message = %#v", msg)
	}
}

func TestDownloadArtifactsUsesRequestedSubset(t *testing.T) {
	var selectedRequests atomic.Int32
	var skippedRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/artifact/selected.zip/":
			selectedRequests.Add(1)
			_, _ = w.Write([]byte("selected"))
		case r.URL.Path == "/artifact/skipped.zip/":
			skippedRequests.Add(1)
			_, _ = w.Write([]byte("skipped"))
		case strings.HasPrefix(r.URL.Path, "/fingerprint/"):
			hash := md5.Sum([]byte("selected"))
			_ = json.NewEncoder(w).Encode(map[string]string{"hash": hex.EncodeToString(hash[:])})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := gojenkins.CreateJenkins(nil, server.URL)
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}}
	dataDir := t.TempDir()
	build := buildWithArtifacts(t, "selected.zip", "skipped.zip")
	build.Jenkins = client
	build.Job = job
	m := &Model{
		ctx:         &appcontext.ProgramContext{DataArtifactsDir: dataDir},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job},
		build:       build,
	}
	artifacts := m.build.GetArtifacts()

	msg := m.downloadArtifacts(artifacts[:1])()
	completed, ok := msg.(ArtifactsDownloadedMsg)
	if !ok {
		t.Fatalf("download result = %#v, want ArtifactsDownloadedMsg", msg)
	}
	if completed.Count != 1 {
		t.Fatalf("downloaded count = %d, want 1", completed.Count)
	}
	if selectedRequests.Load() != 1 || skippedRequests.Load() != 0 {
		t.Fatalf("requests selected=%d skipped=%d, want 1 and 0", selectedRequests.Load(), skippedRequests.Load())
	}
	artifactPath := filepath.Join(dataDir, "jenkins", "demo", "42", "selected.zip")
	if _, err := os.Stat(artifactPath); err != nil {
		t.Fatalf("selected artifact was not saved: %v", err)
	}
	info, err := os.Stat(artifactPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("artifact mode = %o, want 0600", info.Mode().Perm())
	}
}

func TestDownloadArtifactsReportsUnsuccessfulSave(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer server.Close()

	client := gojenkins.CreateJenkins(nil, server.URL)
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}}
	build := buildWithArtifacts(t, "secret.zip")
	build.Jenkins = client
	build.Job = job
	m := &Model{
		ctx:         &appcontext.ProgramContext{DataArtifactsDir: t.TempDir()},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job},
		build:       build,
	}

	msg := m.downloadArtifacts(m.build.GetArtifacts())()
	if _, ok := msg.(ArtifactsDownloadFailedMsg); !ok {
		t.Fatalf("download result = %#v, want ArtifactsDownloadFailedMsg", msg)
	}
}

func TestDownloadArtifactsReportsWriteFailure(t *testing.T) {
	dataDir := t.TempDir()
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}}
	artifactPath := filepath.Join(dataDir, "jenkins", "demo", "42", "output.zip")
	if err := os.MkdirAll(artifactPath, 0o700); err != nil {
		t.Fatal(err)
	}
	m := &Model{
		ctx:         &appcontext.ProgramContext{DataArtifactsDir: dataDir},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job},
	}

	msg := m.downloadArtifacts([]gojenkins.Artifact{{FileName: "output.zip"}})()
	if _, ok := msg.(ArtifactsDownloadFailedMsg); !ok {
		t.Fatalf("download result = %#v, want ArtifactsDownloadFailedMsg", msg)
	}
}

func TestDownloadArtifactsReportsFingerprintFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/artifact/output.zip/" {
			_, _ = w.Write([]byte("artifact"))
			return
		}
		http.Error(w, "fingerprint unavailable", http.StatusInternalServerError)
	}))
	defer server.Close()

	client := gojenkins.CreateJenkins(nil, server.URL)
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}}
	build := buildWithArtifacts(t, "output.zip")
	build.Jenkins = client
	build.Job = job
	m := &Model{
		ctx:         &appcontext.ProgramContext{DataArtifactsDir: t.TempDir()},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job},
		build:       build,
	}

	msg := m.downloadArtifacts(m.build.GetArtifacts())()
	if _, ok := msg.(ArtifactsDownloadFailedMsg); !ok {
		t.Fatalf("download result = %#v, want ArtifactsDownloadFailedMsg", msg)
	}
}

func TestDownloadArtifactsRejectsUnsafeFilename(t *testing.T) {
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}}
	m := &Model{
		ctx:         &appcontext.ProgramContext{DataArtifactsDir: t.TempDir()},
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job},
	}
	msg := m.downloadArtifacts([]gojenkins.Artifact{{FileName: "../outside"}})()
	if _, ok := msg.(ArtifactsDownloadFailedMsg); !ok {
		t.Fatalf("download result = %#v, want ArtifactsDownloadFailedMsg", msg)
	}
}

func buildWithArtifacts(t *testing.T, names ...string) *gojenkins.Build {
	t.Helper()
	items := make([]map[string]string, len(names))
	for i, name := range names {
		items[i] = map[string]string{
			"fileName":     name,
			"relativePath": name,
		}
	}
	data, err := json.Marshal(map[string]any{"artifacts": items})
	if err != nil {
		t.Fatal(err)
	}
	var raw gojenkins.BuildResponse
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	return &gojenkins.Build{Raw: &raw}
}

// The build view triggers a new run of the job it belongs to, starting the
// same parameter flow the job view uses.
func TestTriggerBuildKeyFetchesJobParams(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/job/demo/api/json" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": "demo",
				"url":  "http://" + request.Host + "/job/demo/",
				"property": []map[string]any{{
					"parameterDefinitions": []map[string]any{{"name": "BRANCH", "type": "StringParameterDefinition"}},
				}},
			})
			return
		}
		http.NotFound(w, request)
	}))
	defer server.Close()

	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	resolved, err := jenkins.GetJob(stdctx.Background(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	m := &Model{
		ctx:    &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins},
		build:  &gojenkins.Build{},
		keyMap: UserKeyMap(cfg.KeyMapConfig.Build),
		pipelineRun: gojenkins.PipelineRun{
			ID:  "42",
			Job: resolved,
		},
	}

	cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl})
	if cmd == nil {
		t.Fatal("trigger build key returned no command")
	}
	msg, ok := cmd().(buildaction.ParamsFetchedMsg)
	if !ok {
		t.Fatalf("trigger result = %T, want the parameter result without a loading popup", cmd())
	}
	if msg.Error != nil {
		t.Fatalf("params fetch error = %v, want nil", msg.Error)
	}
	if len(msg.Params) != 1 || msg.Params[0].Name != "BRANCH" {
		t.Fatalf("fetched params = %#v, want a single BRANCH parameter", msg.Params)
	}
}

func TestCleanupInvalidatesTriggerParamsRequest(t *testing.T) {
	m := &Model{ctx: &appcontext.ProgramContext{Config: config.GetDefaultConfig()}}
	fetch := m.paramsRequest.Fetch(nil)

	_ = m.CleanUp()
	_, cmd := m.Update(fetch())
	if cmd != nil {
		t.Fatal("parameter result survived page cleanup")
	}
}

func TestRunTriggeredNavigatesToJob(t *testing.T) {
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo", URL: "http://jenkins/job/demo/"}}
	m := &Model{
		pipelineRun: gojenkins.PipelineRun{ID: "42", Job: job},
		jobURL:      job.Raw.URL,
	}
	queueID := int64(123)

	for _, msg := range []util.RunTriggeredMsg{
		{Job: job, SourceViewID: m.ID()},
		{Job: job, QueueID: &queueID, Tracked: true, SourceViewID: m.ID()},
	} {
		_, cmd := m.Update(msg)
		if cmd == nil {
			t.Fatal("triggered run returned no navigation command")
		}
		result := cmd()
		open, ok := result.(util.OpenJobComponentMsg)
		if !ok {
			t.Fatalf("trigger navigation = %T, want OpenJobComponentMsg", result)
		}
		if open.Job != job {
			t.Fatalf("job destination = %p, want %p", open.Job, job)
		}
	}
}

func TestRunTriggeredFromAnotherViewDoesNotNavigate(t *testing.T) {
	m := &Model{buildURL: "http://jenkins/job/demo/42"}
	_, cmd := m.Update(util.RunTriggeredMsg{SourceViewID: "build:http://jenkins/job/other/7"})
	if cmd != nil {
		t.Fatal("trigger from another view returned a navigation command")
	}
}

// Aborting must confirm first for a live build, and say plainly that there is
// nothing to stop for one that already finished.
func TestAbortBuildGuardsFinishedRuns(t *testing.T) {
	cfg := config.GetDefaultConfig()
	job := &gojenkins.Job{Raw: &gojenkins.JobResponse{Name: "demo"}}

	for _, tt := range []struct {
		name   string
		status string
		want   string
	}{
		{name: "running build asks for confirmation", status: "IN_PROGRESS", want: "confirm"},
		{name: "finished build warns instead", status: "SUCCESS", want: "warn"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := &Model{
				ctx:         &appcontext.ProgramContext{Config: cfg},
				build:       &gojenkins.Build{},
				keyMap:      UserKeyMap(cfg.KeyMapConfig.Build),
				pipelineRun: gojenkins.PipelineRun{ID: "42", Status: tt.status, Job: job},
			}

			cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'x', Text: "x"})
			if cmd == nil {
				t.Fatal("cancel build key returned no command")
			}

			switch msg := cmd().(type) {
			case util.OpenDialogMsg:
				if tt.want != "confirm" {
					t.Fatalf("opened a confirmation for a %s build, want a warning", tt.status)
				}
			case util.FooterNotiMsg:
				if tt.want != "warn" {
					t.Fatalf("warned instead of confirming for a %s build", tt.status)
				}
				if msg.Type != util.NotiWarning || !strings.Contains(msg.Message, "#42") {
					t.Fatalf("warning = %#v, want a warning naming build #42", msg)
				}
			default:
				t.Fatalf("cancel produced %T, want a dialog or a footer warning", msg)
			}
		})
	}
}

func TestBuildInfoStylesKeysAndValuesDistinctly(t *testing.T) {
	theme := styles.GetTheme()
	base := int64(1_700_000_000_000)

	m := &Model{
		wWidth:           160,
		build:            buildWithArtifacts(t, "release-report.json"),
		startedBy:        "admin",
		startedByDetails: "Started by user admin",
		pipelineRun: gojenkins.PipelineRun{
			ID:        "20",
			Name:      "#20 release/v2.14.0",
			Status:    "SUCCESS",
			StartTime: base,
			EndTime:   base + 10_000,
			Stages:    []gojenkins.PipelineNode{{ID: "6", Name: "Build", Status: "SUCCESS"}},
		},
	}

	got := m.renderBuildInfo("")
	if strings.Contains(got, "[48;") {
		t.Fatalf("build info should stay transparent without background SGR: %q", got)
	}

	keyStyle := theme.S().Base.Foreground(theme.SubtleText)
	valStyle := theme.S().Base.Foreground(theme.FgBase)
	accent := theme.S().Base.Bold(true).Foreground(theme.Primary)

	wantParts := []string{
		accent.Render("Build #20"),
		theme.S().Title.Render("release/v2.14.0"),
		keyStyle.Render("Started:") + " " + valStyle.Render(util.FormatStartTime(base)),
		keyStyle.Render("Status:") + " " + theme.S().Base.Foreground(theme.Success).Render("Success"),
		keyStyle.Render("Started by:") + " " + valStyle.Render("admin"),
		keyStyle.Render("Details:") + " " + valStyle.Render("Started by user admin"),
		keyStyle.Render("Node:") + " " + valStyle.Render("built-in"),
		keyStyle.Render("Artifacts:") + " " + keyStyle.Render("1.") + " " + theme.S().Base.Foreground(theme.Link).Render("release-report.json"),
	}
	for _, want := range wantParts {
		if !strings.Contains(got, want) {
			t.Errorf("build info missing styled segment %q\nfull output: %q", want, got)
		}
	}
}

func TestBuildInfoStylesStatusSemantically(t *testing.T) {
	theme := styles.GetTheme()
	tests := []struct {
		name      string
		status    string
		endTime   int64
		wantLabel string
		wantStyle string
	}{
		{
			name:      "success",
			status:    "SUCCESS",
			endTime:   1000,
			wantLabel: "Success",
			wantStyle: theme.S().Base.Foreground(theme.Success).Render("Success"),
		},
		{
			name:      "failed",
			status:    "FAILED",
			endTime:   1000,
			wantLabel: "Failed",
			wantStyle: theme.S().Base.Foreground(theme.Error).Render("Failed"),
		},
		{
			name:      "in progress",
			status:    "IN_PROGRESS",
			wantLabel: "In progress",
			wantStyle: theme.S().Base.Foreground(theme.Running).Render("In progress"),
		},
		{
			name:      "unstable",
			status:    "UNSTABLE",
			endTime:   1000,
			wantLabel: "Unstable",
			wantStyle: theme.S().Base.Foreground(theme.Warning).Render("Unstable"),
		},
		{
			name:      "aborted",
			status:    "ABORTED",
			endTime:   1000,
			wantLabel: "Aborted",
			wantStyle: theme.S().Base.Foreground(theme.SubtleText).Render("Aborted"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Model{
				wWidth: 120,
				pipelineRun: gojenkins.PipelineRun{
					ID:      "42",
					Name:    "#42",
					Status:  tt.status,
					EndTime: tt.endTime,
					Stages:  []gojenkins.PipelineNode{{ID: "1", Name: "Build", Status: tt.status}},
				},
			}
			if got := m.renderBuildInfo(""); !strings.Contains(got, tt.wantStyle) {
				t.Fatalf("status %s did not render with expected semantic color (%q): %q", tt.wantLabel, tt.wantStyle, got)
			}
		})
	}
}

func TestStagesZoomNavigateEnterFocusesLogAndUnzoomPaths(t *testing.T) {
	cfg := config.GetDefaultConfig()
	stages := make([]gojenkins.PipelineNode, 0, 18)
	base := int64(1_700_000_000_000)
	for i := range 18 {
		stages = append(stages, gojenkins.PipelineNode{
			ID:        strconv.Itoa(i + 1),
			Name:      "Stage " + strconv.Itoa(i+1),
			Status:    "SUCCESS",
			StartTime: base + int64(i)*1000,
			Duration:  1000,
		})
	}
	run := gojenkins.PipelineRun{
		ID:        "55",
		Name:      "#55",
		Status:    "SUCCESS",
		StartTime: base,
		EndTime:   base + 18_000,
		Duration:  18_000,
		Stages:    stages,
	}
	m := NewModel(&appcontext.ProgramContext{Config: cfg}, run, 120, 36)
	m.loading = false
	m.rebuildStageGraph("", false)
	m.syncPaneSizes()

	compactH := m.stagesPane.Height()
	if compactH >= m.wHeight {
		t.Fatalf("expected compact stages panel height (%d) < total height (%d)", compactH, m.wHeight)
	}

	// Unzoomed stages KeyMap advertises zoom stages.
	if got := m.KeyMap().ShortHelp(); !hasHelp(got, "z", "zoom stages") {
		t.Fatalf("unzoomed stages ShortHelp missing 'z zoom stages': %+v", got)
	}

	// Press 'z' on stages pane -> stages zooms full-screen and hides build info / steps / log.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.stagesZoomed || m.logPane.zoomed || m.activePane != paneStages {
		t.Fatalf("after z on stages: stagesZoomed=%v logZoomed=%v pane=%v", m.stagesZoomed, m.logPane.zoomed, m.activePane)
	}
	if m.stagesPane.Height() != m.wHeight {
		t.Fatalf("zoomed stagesPane.Height() = %d, want %d", m.stagesPane.Height(), m.wHeight)
	}
	zoomedView := ansi.Strip(m.View())
	if !strings.Contains(zoomedView, "zoomed") {
		t.Fatalf("zoomed stages view missing 'zoomed' indicator:\n%s", zoomedView)
	}
	if strings.Contains(zoomedView, "Build #55") {
		t.Fatalf("zoomed stages view should hide build summary bar:\n%s", zoomedView)
	}
	if got := m.KeyMap().ShortHelp(); !hasHelp(got, "enter", "focus log") || !hasHelp(got, "z", "unzoom") || !hasHelp(got, "esc", "unzoom") {
		t.Fatalf("zoomed stages ShortHelp missing expected hints: %+v", got)
	}

	// Navigating stages while zoomed stays zoomed and updates focused stage.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if !m.stagesZoomed || m.focusedStageIdx != 1 {
		t.Fatalf("j in zoomed stages: stagesZoomed=%v focusedStageIdx=%d, want true/1", m.stagesZoomed, m.focusedStageIdx)
	}

	// Pressing Enter in zoomed stages unzooms and focuses the log pane.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.stagesZoomed || m.logPane.zoomed || m.activePane != paneLog {
		t.Fatalf("Enter in zoomed stages: stagesZoomed=%v logZoomed=%v pane=%v, want false/false/paneLog",
			m.stagesZoomed, m.logPane.zoomed, m.activePane)
	}
	if m.lastNonLogPane != paneStages {
		t.Fatalf("lastNonLogPane after Enter from zoomed stages = %v, want paneStages", m.lastNonLogPane)
	}
	if m.stagesPane.Height() != compactH {
		t.Fatalf("stagesPane.Height() after unzoom = %d, want %d", m.stagesPane.Height(), compactH)
	}

	// Esc from log returns to stages; re-zooming stages and pressing Esc unzooms back to stages.
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.activePane != paneStages {
		t.Fatalf("Esc from log: pane=%v, want paneStages", m.activePane)
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if !m.stagesZoomed {
		t.Fatal("second z on stages did not zoom stages")
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.stagesZoomed || m.activePane != paneStages {
		t.Fatalf("Esc in zoomed stages: stagesZoomed=%v pane=%v, want false/paneStages", m.stagesZoomed, m.activePane)
	}

	// Resizing while zoomed keeps stages full-screen; Tab unzooms and advances to steps.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'z', Text: "z"})
	_, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 44})
	if m.stagesPane.Height() != 44 {
		t.Fatalf("resized zoomed stagesPane.Height() = %d, want 44", m.stagesPane.Height())
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	if m.stagesZoomed || m.activePane != paneSteps {
		t.Fatalf("Tab in zoomed stages: stagesZoomed=%v pane=%v, want false/paneSteps", m.stagesZoomed, m.activePane)
	}

	// Pressing 'z' on the steps pane does not zoom and emits a footer notice.
	cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: 'z', Text: "z"})
	if m.stagesZoomed || m.logPane.zoomed || m.activePane != paneSteps {
		t.Fatalf("z on steps should not zoom: stagesZoomed=%v logZoomed=%v pane=%v",
			m.stagesZoomed, m.logPane.zoomed, m.activePane)
	}
	if cmd == nil {
		t.Fatal("z on steps returned no notification command")
	}
	noti, ok := cmd().(util.FooterNotiMsg)
	if !ok || noti.Type != util.NotiInfo || !strings.Contains(noti.Message, "steps") {
		t.Fatalf("z on steps notice = %#v, want NotiInfo mentioning steps", cmd())
	}
}

func hasHelp(bindings []key.Binding, keyText, desc string) bool {
	for _, b := range bindings {
		h := b.Help()
		if h.Key == keyText && h.Desc == desc {
			return true
		}
	}
	return false
}

func TestMergeDownloadedNodeDoesNotOverwriteWrongRawStage(t *testing.T) {
	cfg := config.GetDefaultConfig()
	run := gojenkins.PipelineRun{
		ID:     "42",
		Name:   "#42",
		Status: "SUCCESS",
		Stages: []gojenkins.PipelineNode{
			{ID: "10", Name: "Build", Status: "SUCCESS", ExecNode: "agent-a"},
		},
	}
	m := NewModel(&appcontext.ProgramContext{Config: cfg}, run, 120, 36)
	m.loading = false
	m.stageGraph = stagegraph.Graph{
		Source: stagegraph.SourcePluginGraph,
		Nodes: []stagegraph.StageNode{
			{ID: "99", Name: "Branch B", Status: "SUCCESS"},
			{ID: "10", Name: "Build", Status: "SUCCESS"},
		},
	}
	m.syncNavStages("99", true)

	// Merging graph-only branch 99 must update graph node 99 without overwriting raw stage 10.
	m.mergeDownloadedNode(gojenkins.PipelineNode{ID: "99", Name: "Branch B", ExecNode: "agent-b"})
	if m.pipelineRun.Stages[0].ExecNode != "agent-a" {
		t.Fatalf("raw stage 10 ExecNode = %q, want agent-a", m.pipelineRun.Stages[0].ExecNode)
	}
	if m.stageGraph.Nodes[0].ExecNode != "agent-b" {
		t.Fatalf("graph branch 99 ExecNode = %q, want agent-b", m.stageGraph.Nodes[0].ExecNode)
	}
}

func TestDirectLogOpenRetriesMetadataOnUnzoom(t *testing.T) {
	cfg := config.GetDefaultConfig()
	ctx := &appcontext.ProgramContext{Config: cfg}
	m := NewModelForLog(ctx, gojenkins.PipelineRun{ID: "42", Name: "#42", Base: "/job/demo/42"}, 120, 36)
	m.logPane.loading = true

	// Metadata fails while zoomed full log is loading: keep zoomed console usable and record error.
	cmd := m.handleBuildFetchMsg(BuildFetchedMsg{
		model:      m,
		Generation: m.fetchGeneration,
		Error:      errors.New("metadata 500"),
		ErrorTitle: "Failed to fetch build #42",
	})
	if cmd != nil {
		t.Fatalf("expected nil cmd while zoomed in full log, got %v", cmd)
	}
	if m.metadataErr == nil {
		t.Fatal("expected metadataErr to be retained while zoomed")
	}

	// Unzooming ('z') resets loading=true and retries metadata fetch.
	unzoomCmd := m.unzoomLog()
	if !m.loading || m.metadataErr != nil || unzoomCmd == nil {
		t.Fatalf("unzoomLog: loading=%v metadataErr=%v cmd=%v, want loading=true, err=nil, retry cmd", m.loading, m.metadataErr, unzoomCmd)
	}

	// If retry fails while unzoomed, LoadFailedMsg is emitted.
	failCmd := m.handleBuildFetchMsg(BuildFetchedMsg{
		model:      m,
		Generation: m.fetchGeneration,
		Error:      errors.New("still failing"),
		ErrorTitle: "Failed to fetch build #42",
	})
	if failCmd == nil {
		t.Fatal("expected LoadFailedMsg cmd when unzoomed retry fails")
	}
	if _, ok := failCmd().(LoadFailedMsg); !ok {
		t.Fatalf("unzoomed retry failure produced %T, want LoadFailedMsg", failCmd())
	}
}

func TestRebuildStageGraphFallsBackWhenPluginTreeOmitsWFAPIStage(t *testing.T) {
	cfg := config.GetDefaultConfig()
	run := gojenkins.PipelineRun{
		ID:     "42",
		Name:   "#42",
		Status: "SUCCESS",
		Stages: []gojenkins.PipelineNode{
			{ID: "10", Name: "Build", Status: "SUCCESS"},
			{ID: "20", Name: "Deploy", Status: "SUCCESS"},
		},
	}
	m := NewModel(&appcontext.ProgramContext{Config: cfg}, run, 120, 36)
	m.loading = false
	m.pluginTree = &stagegraph.PluginTree{
		Stages: []stagegraph.StageNode{{ID: "10", Name: "Build", Status: "SUCCESS"}},
	}

	m.rebuildStageGraph("10", false)
	if m.stageGraph.Source != stagegraph.SourceWFAPI {
		t.Fatalf("stageGraph.Source = %v, want SourceWFAPI when pluginTree omits stage 20", m.stageGraph.Source)
	}
	if len(m.navStages) != 2 || m.navStages[1].ID != "20" {
		t.Fatalf("navStages = %+v, want both stages 10 and 20", m.navStages)
	}
}

func TestHandleGraphTreeFetchedRefreshesNodeAndStageLogOnFocusChange(t *testing.T) {
	cfg := config.GetDefaultConfig()
	run := gojenkins.PipelineRun{
		ID:     "42",
		Name:   "#42",
		Status: "IN_PROGRESS",
		Stages: []gojenkins.PipelineNode{
			{ID: "10", Name: "Build", Status: "SUCCESS"},
			{ID: "20", Name: "Test", Status: "IN_PROGRESS"},
		},
	}
	m := NewModel(&appcontext.ProgramContext{Config: cfg}, run, 120, 36)
	m.loading = false
	m.rebuildStageGraph("10", true)
	m.userSelectedStage = false
	m.logPane.mode = logModeStage
	m.logPane.fullLogPath = "/tmp/fake.log"
	m.logPane.fullLogIndex = &LogIndex{
		StageRanges: map[string][]LineRange{
			"10": {{Start: 1, End: 2}},
			"20": {{Start: 3, End: 4}},
		},
	}
	prevNodeGen := m.nodeGeneration
	prevScopeGen := m.logPane.generation

	m.graphGeneration = 1
	cmd := m.handleGraphTreeFetched(GraphTreeFetchedMsg{
		model:      m,
		Generation: 1,
		Tree: &stagegraph.PluginTree{
			Stages: []stagegraph.StageNode{
				{ID: "10", Name: "Build", Status: "SUCCESS"},
				{ID: "20", Name: "Test", Status: "IN_PROGRESS"},
			},
		},
	})
	if m.focusedStageID() != "20" {
		t.Fatalf("focusedStageID = %q, want 20", m.focusedStageID())
	}
	if m.nodeGeneration == prevNodeGen {
		t.Fatal("expected handleGraphTreeFetched to schedule a new node fetch when focus moved")
	}
	if m.logPane.generation == prevScopeGen {
		t.Fatal("expected handleGraphTreeFetched to refresh stage-scoped log when focus moved")
	}
	if cmd == nil {
		t.Fatal("expected non-nil batch cmd when graph refresh moves focus")
	}
}
