package scriptview

import (
	stdctx "context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/poll"
	"github.com/atm1020/jenktui/src/ui/animation"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

var sgrSequencePattern = regexp.MustCompile(`\x1b\[([0-9;]*)m`)

func findBackgroundSGR(s string) string {
	for _, match := range sgrSequencePattern.FindAllStringSubmatch(s, -1) {
		params := strings.Split(match[1], ";")
		for i := 0; i < len(params); i++ {
			switch params[i] {
			case "38", "58":
				if i+1 < len(params) && params[i+1] == "2" {
					i += 4
				} else if i+1 < len(params) && params[i+1] == "5" {
					i += 2
				}
			case "48", "40", "41", "42", "43", "44", "45", "46", "47",
				"100", "101", "102", "103", "104", "105", "106", "107":
				return match[0]
			}
		}
	}
	return ""
}

func newTestModel(t *testing.T, width, height int, mutateCfg func(*appcontext.Config)) *Model {
	t.Helper()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	cfg := config.GetDefaultConfig()
	if mutateCfg != nil {
		mutateCfg(cfg)
	}
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins.local")
	job := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/DevTeam/job/Backend/job/artifact-generator",
		Raw: &gojenkins.JobResponse{
			Name: "artifact-generator",
			URL:  "http://jenkins.local/job/DevTeam/job/Backend/job/artifact-generator/",
		},
	}
	run := &gojenkins.PipelineRun{
		ID:   "42",
		Base: "/job/DevTeam/job/Backend/job/artifact-generator/42",
		Job:  job,
	}
	ctx := &appcontext.ProgramContext{
		Config:   cfg,
		Jenkins:  jenkins,
		CacheDir: t.TempDir(),
	}
	return NewModel(ctx, width, height, job, run)
}

func assertExactFrameDimensions(t *testing.T, view string, wantW, wantH int) {
	t.Helper()
	lines := strings.Split(view, "\n")
	if len(lines) != wantH {
		t.Fatalf("rendered height = %d, want %d\n%s", len(lines), wantH, ansi.Strip(view))
	}
	for i, line := range lines {
		if gotW := ansi.StringWidth(line); gotW != wantW {
			t.Fatalf("line %d width = %d, want %d: %q", i, gotW, wantW, ansi.Strip(line))
		}
	}
}

func TestReplayEditorUsesPrivateUniqueTemporaryFiles(t *testing.T) {
	model := &Model{ctx: &appcontext.ProgramContext{CacheDir: t.TempDir()}, content: "pipeline {}"}
	_, first, err := model.writeScriptAndEdit()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(first)
	_, second, err := model.writeScriptAndEdit()
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(second)
	if first == second {
		t.Fatal("temporary replay script paths collided")
	}
	info, err := os.Stat(first)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("temporary replay script mode = %o, want 600", info.Mode().Perm())
	}
}

func TestFetchScriptIsCancelledDuringCleanup(t *testing.T) {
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
	job := &gojenkins.Job{Jenkins: jenkins, Base: "/job/demo", Raw: &gojenkins.JobResponse{URL: server.URL + "/job/demo/"}}
	run := &gojenkins.PipelineRun{ID: "42", Base: "/job/demo/42", Job: job}
	model := &Model{ctx: &appcontext.ProgramContext{Config: cfg}, pipelineRun: run, job: job, loading: true}

	result := make(chan tea.Msg, 1)
	go func() { result <- model.fetchScript()() }()
	<-requestStarted
	_ = model.CleanUp()

	select {
	case <-requestCancelled:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not cancel the replay-script request")
	}
	select {
	case msg := <-result:
		fetched, ok := msg.(ScriptFetchedMsg)
		if !ok || !errors.Is(fetched.Error, stdctx.Canceled) {
			t.Fatalf("fetch result = %#v, want cancelled ScriptFetchedMsg", msg)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled replay-script request did not return")
	}
}

func TestScriptViewDropsStaleLoadGeneration(t *testing.T) {
	model := &Model{requestGeneration: 2, loading: true}
	_, cmd := model.Update(ScriptFetchedMsg{Generation: 1, Content: "stale"})
	if cmd != nil {
		t.Fatal("stale result returned a command")
	}
	if model.content != "" || !model.loading {
		t.Fatal("stale result mutated the current page")
	}
}

func TestScriptViewFramedLoadingStateAndTransparentCanvas(t *testing.T) {
	for _, size := range []struct {
		name string
		w, h int
	}{
		{"wide", 120, 24},
		{"narrow", 36, 8},
	} {
		t.Run(size.name, func(t *testing.T) {
			m := newTestModel(t, size.w, size.h, nil)
			view := m.View()
			assertExactFrameDimensions(t, view, size.w, size.h)

			if bg := findBackgroundSGR(view); bg != "" {
				t.Fatalf("loading view painted background SGR cells: %q", bg)
			}

			plain := ansi.Strip(view)
			for _, want := range []string{"╭", "╯", "replay", "loading", "Loading replay script"} {
				if !strings.Contains(plain, want) {
					t.Errorf("loading view missing %q:\n%s", want, plain)
				}
			}
			if size.name == "wide" {
				for _, want := range []string{"artifact-generator #42", "mainScript.groovy"} {
					if !strings.Contains(plain, want) {
						t.Errorf("wide loading view missing identity %q:\n%s", want, plain)
					}
				}
			}
		})
	}
}

func TestScriptViewFramedLoadedLayoutAndScrollReadout(t *testing.T) {
	m := newTestModel(t, 120, 14, nil)
	var scriptLines []string
	for i := 1; i <= 30; i++ {
		scriptLines = append(scriptLines, fmt.Sprintf("echo 'step %02d with pipeline groovy content'", i))
	}
	script := "pipeline {\n" + strings.Join(scriptLines, "\n") + "\n}"

	_, cmd := m.Update(ScriptFetchedMsg{Generation: 0, Content: script})
	if cmd != nil {
		t.Fatalf("successful fetch returned unexpected cmd")
	}

	view := m.View()
	assertExactFrameDimensions(t, view, 120, 14)

	if bg := findBackgroundSGR(view); bg != "" {
		t.Fatalf("loaded view painted background SGR cells: %q", bg)
	}

	plain := ansi.Strip(view)
	for _, want := range []string{
		"╭", "╯",
		"replay",
		jobref.ToDisplayName(m.jobURL()) + " #42 · mainScript.groovy",
		"32 lines",
		"1-12/32 · 0%",
		"1 │ pipeline {",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("loaded view missing %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "edited") {
		t.Fatalf("unedited script unexpectedly shows edited indicator:\n%s", plain)
	}

	// Scrolling down updates the live bottom-right readout.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	scrolled := ansi.Strip(m.View())
	if !strings.Contains(scrolled, "3-14/32") {
		t.Fatalf("expected updated scroll readout after scrolling down:\n%s", scrolled)
	}

	// Pulse bar animation stops after fetch completes.
	_, stepCmd := m.Update(animation.StepMsg{})
	if stepCmd != nil {
		t.Fatal("animation step returned a command after loading finished")
	}
}

func TestScriptViewEditedIndicatorAndEditorRoundTrip(t *testing.T) {
	m := newTestModel(t, 100, 14, nil)
	original := "pipeline {\n    agent any\n}"
	_, _ = m.Update(ScriptFetchedMsg{Generation: 0, Content: original})

	// Simulate external editor round-trip through temp file.
	_, path, err := m.writeScriptAndEdit()
	if err != nil {
		t.Fatal(err)
	}
	updated := "pipeline {\n    agent any\n    stages {\n        stage('Test') {}\n    }\n}"
	if err := os.WriteFile(path, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	msg := m.readEditedFile(path)
	editMsg, ok := msg.(EditScriptMsg)
	if !ok {
		t.Fatalf("readEditedFile returned %#v, want EditScriptMsg", msg)
	}
	if _, statErr := os.Stat(path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("temp file was not cleaned up: %v", statErr)
	}

	_, _ = m.Update(editMsg)
	plain := ansi.Strip(m.View())
	for _, want := range []string{"edited", "6 lines", "stage('Test')"} {
		if !strings.Contains(plain, want) {
			t.Errorf("edited view missing %q:\n%s", want, plain)
		}
	}

	// Reverting to original content clears the edited indicator.
	_, _ = m.Update(EditScriptMsg{Content: original})
	reverted := ansi.Strip(m.View())
	if strings.Contains(reverted, "edited") {
		t.Fatalf("reverted view should not show edited indicator:\n%s", reverted)
	}
	if !strings.Contains(reverted, "3 lines") {
		t.Fatalf("reverted view should show 3 lines:\n%s", reverted)
	}
}

func TestScriptViewHonorsCustomKeybindingsAndIgnoresKeyRelease(t *testing.T) {
	m := newTestModel(t, 44, 10, func(cfg *appcontext.Config) {
		cfg.KeyMapConfig.Scriptview = appcontext.ScriptviewKeyMapConfig{
			Run:   appcontext.KeyBinding{"x"},
			Edit:  appcontext.KeyBinding{"v"},
			Up:    appcontext.KeyBinding{"w"},
			Down:  appcontext.KeyBinding{"s"},
			Left:  appcontext.KeyBinding{"a"},
			Right: appcontext.KeyBinding{"d"},
		}
	})

	longLine := "echo '" + strings.Repeat("abcdefghij", 12) + "'"
	var lines []string
	for i := 1; i <= 25; i++ {
		lines = append(lines, fmt.Sprintf("%s // line %d", longLine, i))
	}
	_, _ = m.Update(ScriptFetchedMsg{Generation: 0, Content: strings.Join(lines, "\n")})

	// KeyReleaseMsg must not trigger scroll or actions.
	_, releaseCmd := m.Update(tea.KeyReleaseMsg{Code: 'x', Text: "x"})
	if releaseCmd != nil {
		t.Fatal("KeyReleaseMsg triggered Run command")
	}
	_, _ = m.Update(tea.KeyReleaseMsg{Code: 's', Text: "s"})
	if m.viewport.YOffset() != 0 {
		t.Fatalf("KeyReleaseMsg scrolled viewport to %d", m.viewport.YOffset())
	}

	// Default keys ('j', 'l', 'r', 'e') should NOT act when remapped.
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	if m.viewport.YOffset() != 0 {
		t.Fatalf("unbound default 'j' scrolled viewport to %d", m.viewport.YOffset())
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"})
	if m.viewport.XOffset() != 0 {
		t.Fatalf("unbound default 'l' scrolled horizontally to %d", m.viewport.XOffset())
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); cmd != nil {
		t.Fatal("unbound default 'r' triggered a command")
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"}); cmd != nil {
		t.Fatal("unbound default 'e' triggered a command")
	}

	// Custom Down/Up/Right/Left bindings work.
	_, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if m.viewport.YOffset() != 1 {
		t.Fatalf("custom Down 's' yOffset = %d, want 1", m.viewport.YOffset())
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'w', Text: "w"})
	if m.viewport.YOffset() != 0 {
		t.Fatalf("custom Up 'w' yOffset = %d, want 0", m.viewport.YOffset())
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if m.viewport.XOffset() <= 0 {
		t.Fatalf("custom Right 'd' did not scroll horizontally (xOffset=%d)", m.viewport.XOffset())
	}
	_, _ = m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	if m.viewport.XOffset() != 0 {
		t.Fatalf("custom Left 'a' xOffset = %d, want 0", m.viewport.XOffset())
	}

	// Custom Edit and Run bindings trigger commands.
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'v', Text: "v"}); cmd == nil {
		t.Fatal("custom Edit 'v' did not return an editor command")
	}
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"}); cmd == nil {
		t.Fatal("custom Run 'x' did not return a replay command")
	}
}

func TestScriptViewResizeAndThemeSwitch(t *testing.T) {
	m := newTestModel(t, 120, 30, nil)
	var lines []string
	for i := 1; i <= 60; i++ {
		lines = append(lines, fmt.Sprintf("println 'line %d'", i))
	}
	_, _ = m.Update(ScriptFetchedMsg{Generation: 0, Content: strings.Join(lines, "\n")})

	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})

	// Resize narrow, then wide.
	_, _ = m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	narrow := m.View()
	assertExactFrameDimensions(t, narrow, 40, 10)
	if !strings.Contains(ansi.Strip(narrow), "4-11/60") {
		t.Fatalf("narrow resize did not preserve/update scroll readout:\n%s", ansi.Strip(narrow))
	}

	_, _ = m.Update(tea.WindowSizeMsg{Width: 160, Height: 45})
	wide := m.View()
	assertExactFrameDimensions(t, wide, 160, 45)

	// Switch theme and verify scroll offset preserved and frame stays valid.
	styles.SwitchTheme(styles.Nord)
	_, _ = m.Update(util.ThemeChangedMsg{ThemeType: styles.Nord})
	if m.viewport.YOffset() != 3 {
		t.Fatalf("theme change reset yOffset to %d, want 3", m.viewport.YOffset())
	}
	afterTheme := m.View()
	assertExactFrameDimensions(t, afterTheme, 160, 45)
	if bg := findBackgroundSGR(afterTheme); bg != "" {
		t.Fatalf("view after theme switch painted background SGR cells: %q", bg)
	}
}

func TestScriptViewLoadFailureStateWithholdsActions(t *testing.T) {
	m := newTestModel(t, 80, 12, nil)
	_, cmd := m.Update(ScriptFetchedMsg{Generation: 0, Error: errors.New("jenkins 500")})
	if cmd == nil {
		t.Fatal("load error did not emit ErrorMsg command")
	}
	if _, ok := cmd().(util.ErrorMsg); !ok {
		t.Fatalf("load error command emitted %#v, want util.ErrorMsg", cmd())
	}

	view := m.View()
	assertExactFrameDimensions(t, view, 80, 12)
	plain := ansi.Strip(view)
	for _, want := range []string{"Failed to fetch replay script.", "Back returns to the previous page"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("load failure view missing %q:\n%s", want, plain)
		}
	}

	// Keys should be withheld in loadFailed state.
	if _, runCmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); runCmd != nil {
		t.Fatal("Run key was not withheld after load failure")
	}
	if _, editCmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"}); editCmd != nil {
		t.Fatal("Edit key was not withheld after load failure")
	}
}

func TestNewModelFromURLFetchesScriptAndJobMetaInParallel(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	var replayHits, metaHits atomic.Int32
	bothArrived := make(chan struct{})
	var arrived atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if arrived.Add(1) == 2 {
			close(bothArrived)
		}
		select {
		case <-bothArrived:
		case <-time.After(time.Second):
			t.Errorf("requests did not run concurrently (path=%s)", r.URL.Path)
		}

		switch r.URL.Path {
		case "/job/DevTeam/job/demo/42/replay/":
			replayHits.Add(1)
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<html><textarea name="mainScript">pipeline { agent any }</textarea></html>`))
		case "/job/DevTeam/job/demo/api/json":
			metaHits.Add(1)
			if r.URL.Query().Get("tree") != replayJobMetaTree {
				t.Errorf("tree = %q, want %q", r.URL.Query().Get("tree"), replayJobMetaTree)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
				"name":            "demo",
				"url":             "http://" + r.Host + "/job/DevTeam/job/demo/",
				"lastBuild":       map[string]any{"number": 45},
				"nextBuildNumber": 46,
			})
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

	m := NewModelFromURL(ctx, 100, 14, server.URL+"/job/DevTeam/job/demo/", "42")
	if replayHits.Load() != 0 || metaHits.Load() != 0 {
		t.Fatal("NewModelFromURL issued HTTP requests before Init")
	}
	loadingPlain := ansi.Strip(m.View())
	for _, want := range []string{"replay", "#42 · mainScript.groovy", "Loading replay script"} {
		if !strings.Contains(loadingPlain, want) {
			t.Fatalf("URL-backed loading view missing %q:\n%s", want, loadingPlain)
		}
	}

	fetched := m.fetchScript()()
	msg, ok := fetched.(ScriptFetchedMsg)
	if !ok || msg.Error != nil {
		t.Fatalf("fetchScript() = %#v, want successful ScriptFetchedMsg", fetched)
	}
	_, _ = m.Update(msg)

	if replayHits.Load() != 1 || metaHits.Load() != 1 {
		t.Fatalf("hits replay=%d meta=%d, want 1 each", replayHits.Load(), metaHits.Load())
	}
	if got := poll.KnownBuildBaseline(m.job); got != 45 {
		t.Fatalf("KnownBuildBaseline = %d, want 45", got)
	}
	if m.job.GetDetails().Class != "org.jenkinsci.plugins.workflow.job.WorkflowJob" {
		t.Fatalf("job class = %q, want WorkflowJob", m.job.GetDetails().Class)
	}
	loadedPlain := ansi.Strip(m.View())
	if !strings.Contains(loadedPlain, "pipeline { agent any }") {
		t.Fatalf("loaded view missing script content:\n%s", loadedPlain)
	}
}

func TestNewModelFromURLFailsLoudlyWhenJobMetadataFails(t *testing.T) {
	for _, tc := range []struct {
		name         string
		metaStatus   int
		replayStatus int
	}{
		{name: "metadata_500_while_script_succeeds", metaStatus: http.StatusInternalServerError, replayStatus: http.StatusOK},
		{name: "deleted_job_404_on_both", metaStatus: http.StatusNotFound, replayStatus: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			styles.SwitchTheme(styles.Github)
			t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/job/DevTeam/job/demo/42/replay/":
					if tc.replayStatus != http.StatusOK {
						http.Error(w, "not found", tc.replayStatus)
						return
					}
					w.Header().Set("Content-Type", "text/html")
					_, _ = w.Write([]byte(`<html><textarea name="mainScript">pipeline { agent any }</textarea></html>`))
				case "/job/DevTeam/job/demo/api/json":
					http.Error(w, "job metadata error", tc.metaStatus)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfg := config.GetDefaultConfig()
			jenkins := gojenkins.CreateJenkins(nil, server.URL)
			ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

			m := NewModelFromURL(ctx, 100, 14, server.URL+"/job/DevTeam/job/demo/", "42")
			fetched := m.fetchScript()()
			msg, ok := fetched.(ScriptFetchedMsg)
			if !ok || msg.Error == nil {
				t.Fatalf("fetchScript() = %#v, want error ScriptFetchedMsg", fetched)
			}
			if msg.ErrorTitle != "Failed to get job" {
				t.Fatalf("ErrorTitle = %q, want %q", msg.ErrorTitle, "Failed to get job")
			}

			_, cmd := m.Update(msg)
			if cmd == nil {
				t.Fatal("expected ErrorMsg command on job metadata failure")
			}
			errMsg, ok := cmd().(util.ErrorMsg)
			if !ok || errMsg.Title != "Failed to get job" {
				t.Fatalf("emitted %#v, want util.ErrorMsg with title %q", errMsg, "Failed to get job")
			}
			if !m.loadFailed || !m.needsJobMeta {
				t.Fatalf("state loadFailed=%v needsJobMeta=%v, want both true", m.loadFailed, m.needsJobMeta)
			}
			plain := ansi.Strip(m.View())
			if !strings.Contains(plain, "Failed to get job.") {
				t.Fatalf("error frame missing job failure title:\n%s", plain)
			}
			if _, runCmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); runCmd != nil {
				t.Fatal("Run key was not withheld after metadata failure")
			}
		})
	}
}

func TestNewModelFromURLScriptFailureReportsScriptTitle(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/job/DevTeam/job/demo/42/replay/":
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
			}
		case "/job/DevTeam/job/demo/api/json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
				"name":            "demo",
				"url":             "http://" + r.Host + "/job/DevTeam/job/demo/",
				"lastBuild":       map[string]any{"number": 45},
				"nextBuildNumber": 46,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

	m := NewModelFromURL(ctx, 100, 14, server.URL+"/job/DevTeam/job/demo/", "42")
	msg, ok := m.fetchScript()().(ScriptFetchedMsg)
	if !ok || msg.Error == nil {
		t.Fatalf("fetchScript() = %#v, want script error", msg)
	}
	if msg.ErrorTitle != "Failed to fetch replay script" {
		t.Fatalf("ErrorTitle = %q, want %q", msg.ErrorTitle, "Failed to fetch replay script")
	}
}

func TestNewModelFromURLDeletedBuildAndMissingReplayFormFailLoudly(t *testing.T) {
	cases := []struct {
		name         string
		replayStatus int
		replayBody   string
	}{
		{
			name:         "deleted_build_404_empty_body",
			replayStatus: http.StatusNotFound,
			replayBody:   "",
		},
		{
			name:         "deleted_build_404_html_page",
			replayStatus: http.StatusNotFound,
			replayBody:   `<!DOCTYPE html><html><head><title>Not Found - Jenkins</title></head><body><h1>404 Not Found</h1></body></html>`,
		},
		{
			name:         "forbidden_403",
			replayStatus: http.StatusForbidden,
			replayBody:   `<html><body>Access Denied</body></html>`,
		},
		{
			name:         "server_error_500",
			replayStatus: http.StatusInternalServerError,
			replayBody:   `<html><body>Internal Error</body></html>`,
		},
		{
			name:         "ok_200_without_textarea",
			replayStatus: http.StatusOK,
			replayBody:   `<html><body><h1>Sign in to Jenkins</h1></body></html>`,
		},
		{
			name:         "ok_200_with_unrelated_textarea",
			replayStatus: http.StatusOK,
			replayBody:   `<html><body><textarea name="description">Job description</textarea></body></html>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			styles.SwitchTheme(styles.Github)
			t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/job/DevTeam/job/demo/42/replay/":
					w.Header().Set("Content-Type", "text/html")
					w.WriteHeader(tc.replayStatus)
					_, _ = w.Write([]byte(tc.replayBody))
				case "/job/DevTeam/job/demo/api/json":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
						"name":            "demo",
						"url":             "http://" + r.Host + "/job/DevTeam/job/demo/",
						"lastBuild":       map[string]any{"number": 45},
						"nextBuildNumber": 46,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfg := config.GetDefaultConfig()
			jenkins := gojenkins.CreateJenkins(nil, server.URL)
			ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

			m := NewModelFromURL(ctx, 100, 14, server.URL+"/job/DevTeam/job/demo/", "42")
			fetched := m.fetchScript()()
			msg, ok := fetched.(ScriptFetchedMsg)
			if !ok || msg.Error == nil {
				t.Fatalf("fetchScript() = %#v, want error ScriptFetchedMsg", fetched)
			}
			if msg.ErrorTitle != "Failed to fetch replay script" {
				t.Fatalf("ErrorTitle = %q, want %q", msg.ErrorTitle, "Failed to fetch replay script")
			}

			_, cmd := m.Update(msg)
			if cmd == nil {
				t.Fatal("expected ErrorMsg command on replay script failure")
			}
			errMsg, ok := cmd().(util.ErrorMsg)
			if !ok || errMsg.Title != "Failed to fetch replay script" {
				t.Fatalf("emitted %#v, want util.ErrorMsg with title %q", errMsg, "Failed to fetch replay script")
			}
			if !m.loadFailed || m.loading || !m.needsJobMeta {
				t.Fatalf("state loadFailed=%v loading=%v needsJobMeta=%v, want true/false/true", m.loadFailed, m.loading, m.needsJobMeta)
			}

			plain := ansi.Strip(m.View())
			if !strings.Contains(plain, "Failed to fetch replay script.") {
				t.Fatalf("error view missing failure title:\n%s", plain)
			}
			if strings.Contains(plain, "Replay script is empty") {
				t.Fatalf("error view falsely rendered empty-script state:\n%s", plain)
			}
			if _, runCmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); runCmd != nil {
				t.Fatal("Run key was not withheld after missing replay build/form")
			}
			if _, editCmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"}); editCmd != nil {
				t.Fatal("Edit key was not withheld after missing replay build/form")
			}
		})
	}
}

func TestFetchReplayScriptDistinguishesValidEmptyTextareaAndMainScriptField(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantContent string
		wantEmpty   bool
	}{
		{
			name:        "empty_jenkins_mainScript_textarea",
			body:        `<html><form action="run"><textarea name="_.mainScript"></textarea></form></html>`,
			wantContent: "",
			wantEmpty:   true,
		},
		{
			name:        "empty_plain_mainScript_textarea",
			body:        `<html><textarea name="mainScript"></textarea></html>`,
			wantContent: "",
			wantEmpty:   true,
		},
		{
			name:        "jenkins_mainScript_with_loaded_scripts",
			body:        `<html><textarea name="_.mainScript">pipeline { agent any }</textarea><textarea name="_.loadedScripts">def helper() {}</textarea></html>`,
			wantContent: "pipeline { agent any }",
		},
		{
			name:        "html_entities_decoded",
			body:        `<html><textarea name="_.mainScript">if (a &lt; b &amp;&amp; c &gt; d) { echo &quot;ok&quot; }</textarea></html>`,
			wantContent: `if (a < b && c > d) { echo "ok" }`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			styles.SwitchTheme(styles.Github)
			t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/job/demo/42/replay/":
					w.Header().Set("Content-Type", "text/html")
					_, _ = w.Write([]byte(tc.body))
				case "/job/demo/api/json":
					_ = json.NewEncoder(w).Encode(map[string]any{
						"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
						"name":            "demo",
						"url":             "http://" + r.Host + "/job/demo/",
						"lastBuild":       map[string]any{"number": 42},
						"nextBuildNumber": 43,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfg := config.GetDefaultConfig()
			jenkins := gojenkins.CreateJenkins(nil, server.URL)
			ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

			m := NewModelFromURL(ctx, 100, 14, server.URL+"/job/demo/", "42")
			msg, ok := m.fetchScript()().(ScriptFetchedMsg)
			if !ok || msg.Error != nil {
				t.Fatalf("fetchScript() = %#v, want successful ScriptFetchedMsg", msg)
			}
			_, cmd := m.Update(msg)
			if cmd != nil {
				t.Fatalf("unexpected cmd on successful replay load: %#v", cmd)
			}
			if m.loadFailed || m.loading {
				t.Fatalf("state loadFailed=%v loading=%v, want false/false", m.loadFailed, m.loading)
			}
			if m.content != tc.wantContent {
				t.Fatalf("content = %q, want %q", m.content, tc.wantContent)
			}
			if tc.wantEmpty {
				plain := ansi.Strip(m.View())
				if !strings.Contains(plain, "Replay script is empty") {
					t.Fatalf("valid empty textarea view missing empty message:\n%s", plain)
				}
				if _, editCmd := m.Update(tea.KeyPressMsg{Code: 'e', Text: "e"}); editCmd == nil {
					t.Fatal("Edit key should be enabled for a valid empty replay textarea")
				}
				if _, runCmd := m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"}); runCmd == nil {
					t.Fatal("Run key should be enabled for a valid empty replay textarea")
				}
			}
		})
	}
}

func TestScriptViewDropsLateCompletionFromPreviousModel(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cancelA bool
	}{
		{name: "late_success_from_previous_model", cancelA: false},
		{name: "late_canceled_error_from_previous_model", cancelA: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			styles.SwitchTheme(styles.Github)
			t.Cleanup(func() { styles.SwitchTheme(styles.Github) })

			aStarted := make(chan struct{})
			bStarted := make(chan struct{})
			releaseB := make(chan struct{})
			var aStartOnce, bStartOnce sync.Once
			var bCanceled atomic.Bool

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/job/job-a/10/replay/":
					if tc.cancelA {
						aStartOnce.Do(func() { close(aStarted) })
						<-r.Context().Done()
						return
					}
					w.Header().Set("Content-Type", "text/html")
					_, _ = w.Write([]byte(`<html><textarea name="_.mainScript">pipeline { /* A */ }</textarea></html>`))
				case "/job/job-a/api/json":
					if tc.cancelA {
						<-r.Context().Done()
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
						"name":            "job-a",
						"url":             "http://" + r.Host + "/job/job-a/",
						"lastBuild":       map[string]any{"number": 10},
						"nextBuildNumber": 11,
					})
				case "/job/job-b/20/replay/":
					bStartOnce.Do(func() { close(bStarted) })
					select {
					case <-releaseB:
					case <-r.Context().Done():
						bCanceled.Store(true)
						return
					}
					w.Header().Set("Content-Type", "text/html")
					_, _ = w.Write([]byte(`<html><textarea name="_.mainScript">pipeline { /* B */ }</textarea></html>`))
				case "/job/job-b/api/json":
					select {
					case <-releaseB:
					case <-r.Context().Done():
						bCanceled.Store(true)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]any{
						"_class":          "org.jenkinsci.plugins.workflow.job.WorkflowJob",
						"name":            "job-b",
						"url":             "http://" + r.Host + "/job/job-b/",
						"lastBuild":       map[string]any{"number": 20},
						"nextBuildNumber": 21,
					})
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			cfg := config.GetDefaultConfig()
			cfg.JenkinsRequestTimeoutSeconds = 30
			jenkins := gojenkins.CreateJenkins(nil, server.URL)
			ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

			jobAURL := server.URL + "/job/job-a/"
			jobBURL := server.URL + "/job/job-b/"

			// Open replay A and start its first request.
			modelA := NewModelFromURL(ctx, 100, 14, jobAURL, "10")
			cmdA := modelA.fetchScript()
			resA := make(chan tea.Msg, 1)
			go func() { resA <- cmdA() }()

			if tc.cancelA {
				<-aStarted
				_ = modelA.CleanUp()
			}
			msgA, ok := (<-resA).(ScriptFetchedMsg)
			if !ok {
				t.Fatalf("modelA fetch returned non-ScriptFetchedMsg")
			}
			if !tc.cancelA {
				// User pressed Back after A's completion was already queued.
				_ = modelA.CleanUp()
			}

			// Open replay B and start its first request before A's completion is delivered.
			modelB := NewModelFromURL(ctx, 100, 14, jobBURL, "20")
			cmdB := modelB.fetchScript()
			resB := make(chan tea.Msg, 1)
			go func() { resB <- cmdB() }()
			<-bStarted

			// Router delivers A's late ScriptFetchedMsg to active model B.
			_, cmd := modelB.Update(msgA)
			if cmd != nil {
				t.Fatalf("modelB returned unexpected cmd for modelA's completion: %#v", cmd)
			}
			if !modelB.loading {
				t.Fatal("modelA's late completion cleared modelB's loading state")
			}
			if modelB.content != "" {
				t.Fatalf("modelA's late completion overwrote modelB's script with %q", modelB.content)
			}
			if got := modelB.job.GetDetails().URL; got != jobBURL {
				t.Fatalf("modelB job URL = %q, want %q (overwritten by modelA)", got, jobBURL)
			}
			if !modelB.needsJobMeta {
				t.Fatal("modelA's late completion cleared modelB.needsJobMeta")
			}
			if bCanceled.Load() {
				t.Fatal("modelA's late completion canceled modelB's in-flight request")
			}

			// Release B's own response and verify B completes normally.
			close(releaseB)
			msgB, ok := (<-resB).(ScriptFetchedMsg)
			if !ok || msgB.Error != nil {
				t.Fatalf("modelB fetch = %#v, want successful ScriptFetchedMsg", msgB)
			}
			_, _ = modelB.Update(msgB)
			if modelB.loading || modelB.loadFailed || modelB.needsJobMeta {
				t.Fatalf("modelB state loading=%v loadFailed=%v needsJobMeta=%v, want all false", modelB.loading, modelB.loadFailed, modelB.needsJobMeta)
			}
			if modelB.content != "pipeline { /* B */ }" {
				t.Fatalf("modelB content = %q, want B's script", modelB.content)
			}
			if got := modelB.job.GetDetails().URL; got != jobBURL {
				t.Fatalf("modelB job URL = %q, want %q", got, jobBURL)
			}
			if got := modelB.pipelineRun.Base; got != "/job/job-b/20" {
				t.Fatalf("modelB pipelineRun.Base = %q, want /job/job-b/20", got)
			}
		})
	}
}

func TestRunScriptRefusesToRunWhileJobMetadataPending(t *testing.T) {
	var replayPosts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		replayPosts.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer server.Close()

	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, server.URL)
	ctx := &appcontext.ProgramContext{Config: cfg, Jenkins: jenkins, CacheDir: t.TempDir()}

	m := NewModelFromURL(ctx, 100, 14, server.URL+"/job/demo/", "42")
	m.content = "pipeline { agent any }"

	msg := m.runScript()()
	errMsg, ok := msg.(util.ErrorMsg)
	if !ok {
		t.Fatalf("runScript() = %#v, want util.ErrorMsg", msg)
	}
	if errMsg.Title != "Failed to prepare replay tracking" {
		t.Fatalf("ErrorMsg.Title = %q, want %q", errMsg.Title, "Failed to prepare replay tracking")
	}
	if replayPosts.Load() != 0 {
		t.Fatalf("replay POSTs = %d, want 0", replayPosts.Load())
	}
}

func TestHandleScriptFetchedMergesPartialJobMeta(t *testing.T) {
	t.Run("preserves_existing_fields_on_partial_meta", func(t *testing.T) {
		m := newTestModel(t, 100, 14, nil)
		m.job.Raw.Class = "org.jenkinsci.plugins.workflow.job.WorkflowJob"
		m.needsJobMeta = true
		origURL := m.job.Raw.URL
		origName := m.job.Raw.Name

		_, _ = m.Update(ScriptFetchedMsg{
			Generation: 0,
			Content:    "pipeline {}",
			JobMeta: &gojenkins.JobResponse{
				LastBuild: gojenkins.JobBuild{Number: 99},
			},
		})

		if m.needsJobMeta {
			t.Fatal("needsJobMeta should be cleared after merge")
		}
		if m.job.Raw.Class != "org.jenkinsci.plugins.workflow.job.WorkflowJob" {
			t.Fatalf("Class = %q, want preserved WorkflowJob", m.job.Raw.Class)
		}
		if m.job.Raw.Name != origName || m.job.Raw.URL != origURL {
			t.Fatalf("Name=%q URL=%q, want preserved Name=%q URL=%q", m.job.Raw.Name, m.job.Raw.URL, origName, origURL)
		}
		if got := poll.KnownBuildBaseline(m.job); got != 99 {
			t.Fatalf("KnownBuildBaseline = %d, want 99", got)
		}
	})

	t.Run("initializes_nil_raw_job_response", func(t *testing.T) {
		m := newTestModel(t, 100, 14, nil)
		m.job.Raw = nil
		m.needsJobMeta = true

		_, _ = m.Update(ScriptFetchedMsg{
			Generation: 0,
			Content:    "pipeline {}",
			JobMeta: &gojenkins.JobResponse{
				Name:            "demo",
				URL:             "http://jenkins.local/job/demo/",
				NextBuildNumber: 12,
			},
		})

		if m.job.Raw == nil || m.job.Raw.Name != "demo" || m.job.Raw.URL != "http://jenkins.local/job/demo/" {
			t.Fatalf("job.Raw = %#v, want merged partial metadata", m.job.Raw)
		}
		if got := poll.KnownBuildBaseline(m.job); got != 11 {
			t.Fatalf("KnownBuildBaseline = %d, want 11 (nextBuildNumber - 1)", got)
		}
	})
}
