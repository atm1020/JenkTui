package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atm1020/gojenkins"
)

func TestSelectSmokeFixturesExactSelection(t *testing.T) {
	sel, err := selectSmokeFixtures(allFolders(), allJobs())
	if err != nil {
		t.Fatalf("selectSmokeFixtures failed: %v", err)
	}

	gotFolders := make([]string, 0, len(sel.folders))
	for _, f := range sel.folders {
		gotFolders = append(gotFolders, folderPath(f))
	}
	wantFolders := []string{"DevTeam", "DevTeam/Frontend", "QA", "DevTeam/Backend", "Dynamic", "Ops", "Ops/Monitoring"}
	if !slices.Equal(gotFolders, wantFolders) {
		t.Fatalf("smoke folders = %v, want %v", gotFolders, wantFolders)
	}

	if len(sel.jobs) != 11 {
		t.Fatalf("smoke jobs count = %d, want 11", len(sel.jobs))
	}

	mobile := sel.jobs[0]
	if got := jobPath(mobile.def); got != smokeMobileAppPath {
		t.Fatalf("first smoke job = %q, want %s", got, smokeMobileAppPath)
	}
	if len(mobile.def.builds) != 1 {
		t.Fatalf("mobile-app smoke builds = %d, want 1", len(mobile.def.builds))
	}

	smoke := sel.jobs[1]
	if got := jobPath(smoke.def); got != smokeTestsPath {
		t.Fatalf("second smoke job = %q, want %s", got, smokeTestsPath)
	}
	if len(smoke.def.builds) != 0 {
		t.Fatalf("smoke-tests smoke builds = %d, want 0", len(smoke.def.builds))
	}

	backend := sel.jobs[2]
	if got := jobPath(backend.def); got != smokeBackendAPIServicePath {
		t.Fatalf("third smoke job = %q, want %s", got, smokeBackendAPIServicePath)
	}
	if len(backend.def.builds) != 0 {
		t.Fatalf("api-service smoke builds = %d, want 0", len(backend.def.builds))
	}

	webapp := sel.jobs[3]
	if got := jobPath(webapp.def); got != smokeWebappBuildPath {
		t.Fatalf("fourth smoke job = %q, want %s", got, smokeWebappBuildPath)
	}
	if len(webapp.def.builds) != 2 {
		t.Fatalf("webapp-build smoke builds = %d, want 2", len(webapp.def.builds))
	}

	health := sel.jobs[4]
	if got := jobPath(health.def); got != smokeQuickHealthCheckPath {
		t.Fatalf("fifth smoke job = %q, want %s", got, smokeQuickHealthCheckPath)
	}
	if len(health.def.builds) != 0 {
		t.Fatalf("quick-health-check smoke builds = %d, want 0", len(health.def.builds))
	}

	logHeavy := sel.jobs[5]
	if got := jobPath(logHeavy.def); got != smokeLogHeavyPath {
		t.Fatalf("sixth smoke job = %q, want %s", got, smokeLogHeavyPath)
	}
	if len(logHeavy.def.builds) != 1 {
		t.Fatalf("log-heavy-job smoke builds = %d, want 1", len(logHeavy.def.builds))
	}

	tsFormats := sel.jobs[6]
	if got := jobPath(tsFormats.def); got != smokeTimestampFormatsLogPath {
		t.Fatalf("seventh smoke job = %q, want %s", got, smokeTimestampFormatsLogPath)
	}
	if len(tsFormats.def.builds) != 1 {
		t.Fatalf("timestamp-formats-log smoke builds = %d, want 1", len(tsFormats.def.builds))
	}

	allParam := sel.jobs[7]
	if got := jobPath(allParam.def); got != smokeAllParamTypesPath {
		t.Fatalf("eighth smoke job = %q, want %s", got, smokeAllParamTypesPath)
	}
	if len(allParam.def.builds) != 0 {
		t.Fatalf("all-param-types smoke builds = %d, want 0", len(allParam.def.builds))
	}

	dynRef := sel.jobs[8]
	if got := jobPath(dynRef.def); got != smokeDynamicRefSummaryPath {
		t.Fatalf("ninth smoke job = %q, want %s", got, smokeDynamicRefSummaryPath)
	}
	if len(dynRef.def.builds) != 0 {
		t.Fatalf("dynamic-reference-summary smoke builds = %d, want 0", len(dynRef.def.builds))
	}

	artifact := sel.jobs[9]
	if got := jobPath(artifact.def); got != smokeArtifactGeneratorPath {
		t.Fatalf("tenth smoke job = %q, want %s", got, smokeArtifactGeneratorPath)
	}
	if len(artifact.def.builds) != 1 {
		t.Fatalf("artifact-generator smoke builds = %d, want 1", len(artifact.def.builds))
	}

	longScan := sel.jobs[10]
	if got := jobPath(longScan.def); got != smokeLongRunningScanPath {
		t.Fatalf("eleventh smoke job = %q, want %s", got, smokeLongRunningScanPath)
	}
	if len(longScan.def.builds) != 0 {
		t.Fatalf("long-running-scan smoke builds = %d, want 0", len(longScan.def.builds))
	}
}

func TestSelectSmokeFixturesReusesCatalogDefinitions(t *testing.T) {
	catalog := allJobs()
	sel, err := selectSmokeFixtures(allFolders(), catalog)
	if err != nil {
		t.Fatalf("selectSmokeFixtures failed: %v", err)
	}

	byPath := make(map[string]jobDef, len(catalog))
	for _, j := range catalog {
		byPath[jobPath(j)] = j
	}

	for _, selected := range sel.jobs {
		path := jobPath(selected.def)
		orig, ok := byPath[path]
		if !ok {
			t.Fatalf("selected job %q missing from catalog", path)
		}
		if selected.def.config != orig.config {
			t.Fatalf("job %q config diverged from catalog definition", path)
		}

		if path == smokeQuickHealthCheckPath {
			var project struct {
				XMLName xml.Name `xml:"project"`
			}
			if err := xml.Unmarshal([]byte(selected.def.config), &project); err != nil {
				t.Fatalf("job %q freestyle config is invalid XML: %v", path, err)
			}
			continue
		}

		var flow struct {
			XMLName    xml.Name `xml:"flow-definition"`
			Definition struct {
				Script string `xml:"script"`
			} `xml:"definition"`
		}
		if err := xml.Unmarshal([]byte(selected.def.config), &flow); err != nil {
			t.Fatalf("job %q config is invalid XML: %v", path, err)
		}
		for _, stage := range selected.spec.expectedStages {
			if !strings.Contains(flow.Definition.Script, fmt.Sprintf("stage('%s')", stage)) {
				t.Fatalf("job %q script missing expected stage %q", path, stage)
			}
		}
		for _, marker := range selected.spec.expectedLogs {
			if !strings.Contains(flow.Definition.Script, marker) {
				t.Fatalf("job %q script missing expected log text %q", path, marker)
			}
		}
	}
}

func TestSelectSmokeFixturesIgnoresUnrelatedMobileApp(t *testing.T) {
	folders := append(allFolders(), folderDef{name: "frontend"})
	jobs := append(allJobs(),
		jobDef{
			name:    "mobile-app",
			parents: []string{"frontend"},
			config:  pipelineXML("startup demo", "pipeline { agent any; stages { stage('Build') { steps { echo 'demo' } } } }"),
			builds:  []map[string]string{nil},
		},
		jobDef{
			name:   "mobile-app",
			config: pipelineXML("root demo", "pipeline { agent any; stages { stage('Build') { steps { echo 'root' } } } }"),
			builds: []map[string]string{nil},
		},
		jobDef{
			name:    "mobile-app-extra",
			parents: []string{"DevTeam", "Frontend"},
			config:  pipelineXML("extra", "pipeline { agent any; stages { stage('Build') { steps { echo 'extra' } } } }"),
			builds:  []map[string]string{nil},
		},
	)

	sel, err := selectSmokeFixtures(folders, jobs)
	if err != nil {
		t.Fatalf("selectSmokeFixtures failed with unrelated mobile-app jobs: %v", err)
	}
	if len(sel.jobs) != 11 {
		t.Fatalf("selected %d jobs, want 11", len(sel.jobs))
	}
	if got := jobPath(sel.jobs[0].def); got != smokeMobileAppPath {
		t.Fatalf("selected %q, want %s", got, smokeMobileAppPath)
	}
	if strings.Contains(sel.jobs[0].def.config, "startup demo") || strings.Contains(sel.jobs[0].def.config, "root demo") {
		t.Fatalf("selected unrelated mobile-app definition")
	}
	for _, f := range sel.folders {
		if folderPath(f) == "frontend" {
			t.Fatalf("unrelated folder %q should not be selected", folderPath(f))
		}
	}
}

func TestSelectSmokeFixturesRejectsAmbiguousCatalog(t *testing.T) {
	dup := jobDef{
		name:    "mobile-app",
		parents: []string{"DevTeam", "Frontend"},
		config:  pipelineXML("dup", "pipeline {}"),
		builds:  []map[string]string{nil},
	}
	jobs := append(allJobs(), dup)

	_, err := selectSmokeFixtures(allFolders(), jobs)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguity error for duplicate canonical path, got %v", err)
	}
}

func TestSelectSmokeFixturesRejectsMissingJobOrFolder(t *testing.T) {
	t.Run("missing-job", func(t *testing.T) {
		filtered := make([]jobDef, 0, len(allJobs()))
		for _, j := range allJobs() {
			if jobPath(j) != smokeTestsPath {
				filtered = append(filtered, j)
			}
		}
		_, err := selectSmokeFixtures(allFolders(), filtered)
		if err == nil || !strings.Contains(err.Error(), smokeTestsPath) {
			t.Fatalf("expected missing job error for %s, got %v", smokeTestsPath, err)
		}
	})

	t.Run("missing-folder", func(t *testing.T) {
		filtered := make([]folderDef, 0, len(allFolders()))
		for _, f := range allFolders() {
			if folderPath(f) != "DevTeam/Frontend" {
				filtered = append(filtered, f)
			}
		}
		_, err := selectSmokeFixtures(filtered, allJobs())
		if err == nil || !strings.Contains(err.Error(), "DevTeam/Frontend") {
			t.Fatalf("expected missing folder error for DevTeam/Frontend, got %v", err)
		}
	})
}

func TestNormalCatalogUnchanged(t *testing.T) {
	if got := len(allFolders()); got != 8 {
		t.Fatalf("allFolders() count = %d, want 8", got)
	}

	var foundMobile, foundSmoke bool
	for _, j := range allJobs() {
		switch jobPath(j) {
		case smokeMobileAppPath:
			foundMobile = true
			if len(j.builds) != 2 {
				t.Fatalf("normal catalog mobile-app builds = %d, want 2", len(j.builds))
			}
		case smokeTestsPath:
			foundSmoke = true
			if len(j.builds) != 5 {
				t.Fatalf("normal catalog smoke-tests builds = %d, want 5", len(j.builds))
			}
		}
	}
	if !foundMobile || !foundSmoke {
		t.Fatalf("normal catalog missing expected jobs: mobile=%v smoke=%v", foundMobile, foundSmoke)
	}
}

func TestSmokeFixtureDigestDeterministic(t *testing.T) {
	sel1, err := selectSmokeFixtures(allFolders(), allJobs())
	if err != nil {
		t.Fatal(err)
	}
	sel2, err := selectSmokeFixtures(allFolders(), allJobs())
	if err != nil {
		t.Fatal(err)
	}
	d1 := smokeFixtureDigest(sel1)
	d2 := smokeFixtureDigest(sel2)
	if !strings.HasPrefix(d1, "sha256:") || len(d1) != len("sha256:")+64 {
		t.Fatalf("unexpected digest format %q", d1)
	}
	if d1 != d2 {
		t.Fatalf("digest not deterministic: %q != %q", d1, d2)
	}
}

func TestSeedSmokeFoldersOnlyCreatesRequiredFolders(t *testing.T) {
	sel, err := selectSmokeFixtures(allFolders(), allJobs())
	if err != nil {
		t.Fatal(err)
	}

	var created []string
	folders := map[string]bool{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/crumbIssuer/api/json":
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/createItem"):
			parent := strings.TrimSuffix(r.URL.Path, "/createItem")
			if parent != "" && !folders[parent] {
				t.Errorf("parent %s not created before child", parent)
			}
			full := parent + "/job/" + r.URL.Query().Get("name")
			folders[full] = true
			created = append(created, full)
			fmt.Fprint(w, `{}`)
		default:
			path := strings.TrimSuffix(r.URL.Path, "/api/json")
			if !folders[path] {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `{}`)
		}
	}))
	defer server.Close()

	jenkins := gojenkins.CreateJenkins(server.Client(), server.URL)
	if err := seedFolderList(context.Background(), jenkins, sel.folders); err != nil {
		t.Fatalf("seedFolderList failed: %v", err)
	}

	want := []string{
		"/job/DevTeam",
		"/job/DevTeam/job/Frontend",
		"/job/QA",
		"/job/DevTeam/job/Backend",
		"/job/Dynamic",
		"/job/Ops",
		"/job/Ops/job/Monitoring",
	}
	if !slices.Equal(created, want) {
		t.Fatalf("created folders = %v, want %v", created, want)
	}
}

// --- Offline fake Jenkins server for readiness, verification, and failure tests ---

type fakeBuild struct {
	number       int64
	building     bool
	result       string
	wfapiStatus  string
	stages       []gojenkins.PipelineNode
	consoleText  string
	consoleError int
}

type fakeJob struct {
	buildable bool
	inQueue   bool
	config    string
	builds    []*fakeBuild
}

type fakeSmokeJenkins struct {
	mu sync.Mutex

	version        string
	readyAfter     int
	rootCalls      int
	requireUser    string
	requirePass    string
	whoAmIAnon     bool
	folders        map[string]bool
	jobs           map[string]*fakeJob
	triggers       map[string]int
	createdFolders []string
	createdJobs    []string
	plugins        []gojenkins.Plugin

	// Build progression hooks for simulating queued -> running -> completed.
	stayQueued       bool
	completeAfter    int
	mobilePollCounts int
	customStages     []gojenkins.PipelineNode
	customLog        string
	customResult     string
	consoleStatus    int

	// Transient error and post-trigger window simulation hooks.
	wfapiFailCount            int
	consoleFailCount          int
	buildPollFailCount        int
	triggerLeavesInQueueFalse bool
	postTriggerDelayPolls     int
	postTriggerPending        bool
}

func newFakeSmokeJenkins() *fakeSmokeJenkins {
	return &fakeSmokeJenkins{
		version:       "2.568.3",
		requireUser:   "admin",
		requirePass:   "admin",
		folders:       map[string]bool{},
		jobs:          map[string]*fakeJob{},
		triggers:      map[string]int{},
		completeAfter: 2,
		customResult:  "SUCCESS",
		customLog:     "Checking out source...\nRunning unit tests...\nUploading to TestFlight/Play Console...\nFinished: SUCCESS\n",
		plugins: []gojenkins.Plugin{
			{ShortName: "cloudbees-folder", Version: "6.985.v", Active: true, Enabled: true},
			{ShortName: "pipeline-rest-api", Version: "2.34", Active: true, Enabled: true},
			{ShortName: "workflow-aggregator", Version: "600.vb", Active: true, Enabled: true},
		},
	}
}

func defaultMobileAppStages() []gojenkins.PipelineNode {
	names := []string{
		"Checkout",
		"Dependencies",
		"Lint",
		"Unit Tests",
		"Build iOS",
		"Build Android",
		"UI Tests",
		"Publish",
	}
	stages := make([]gojenkins.PipelineNode, 0, len(names))
	for i, name := range names {
		stages = append(stages, gojenkins.PipelineNode{
			ID:     strconv.Itoa(i + 1),
			Name:   name,
			Status: "SUCCESS",
		})
	}
	return stages
}

func (f *fakeSmokeJenkins) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.readyAfter > 0 && r.URL.Path == "/api/json" {
		f.rootCalls++
		if f.rootCalls <= f.readyAfter {
			http.Error(w, "Please wait while Jenkins is getting ready to work", http.StatusServiceUnavailable)
			return
		}
	}

	user, pass, ok := r.BasicAuth()
	if !ok || user != f.requireUser || pass != f.requirePass {
		w.Header().Set("X-Jenkins", f.version)
		http.Error(w, "Invalid password/token", http.StatusUnauthorized)
		return
	}

	w.Header().Set("X-Jenkins", f.version)

	switch r.URL.Path {
	case "/api/json":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"mode":"NORMAL","nodeDescription":"fake"}`)
		return
	case "/whoAmI/api/json":
		w.Header().Set("Content-Type", "application/json")
		if f.whoAmIAnon {
			fmt.Fprint(w, `{"anonymous":true,"authenticated":false,"name":"anonymous"}`)
			return
		}
		fmt.Fprintf(w, `{"anonymous":false,"authenticated":true,"name":%q}`, user)
		return
	case "/crumbIssuer/api/json":
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"crumb":"test-crumb","crumbRequestField":"Jenkins-Crumb"}`)
		return
	case "/pluginManager/api/json":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"plugins": f.plugins})
		return
	case "/search/suggest", "/search/suggest/", "/search/suggest/api/json":
		w.Header().Set("Content-Type", "application/json")
		query := strings.ToLower(r.URL.Query().Get("query"))
		var suggestions []map[string]string
		for jobURL := range f.jobs {
			if strings.Contains(strings.ToLower(jobURL), query) {
				suggestions = append(suggestions, map[string]string{
					"name":  jobURL,
					"group": "Items",
					"type":  "org.jenkinsci.plugins.workflow.job.WorkflowJob",
					"url":   jobURL + "/",
				})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"suggestions": suggestions})
		return
	}

	// Folder and job creation.
	if parent, ok := strings.CutSuffix(r.URL.Path, "/createItem"); ok {
		name := r.URL.Query().Get("name")
		mode := r.URL.Query().Get("mode")
		full := parent + "/job/" + name
		body, _ := io.ReadAll(r.Body)
		if mode == "com.cloudbees.hudson.plugins.folder.Folder" {
			f.folders[full] = true
			f.createdFolders = append(f.createdFolders, full)
		} else {
			f.jobs[full] = &fakeJob{
				buildable: true,
				config:    string(body),
			}
			f.createdJobs = append(f.createdJobs, full)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{}`)
		return
	}

	// Config update.
	if jobPath, ok := strings.CutSuffix(r.URL.Path, "/config.xml"); ok {
		j, ok := f.jobs[jobPath]
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		j.config = string(body)
		w.WriteHeader(http.StatusOK)
		return
	}

	// Build trigger.
	if strings.HasSuffix(r.URL.Path, "/build") || strings.HasSuffix(r.URL.Path, "/buildWithParameters") {
		jobPath := strings.TrimSuffix(strings.TrimSuffix(r.URL.Path, "/buildWithParameters"), "/build")
		j, ok := f.jobs[jobPath]
		if !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		f.triggers[jobPath]++
		if f.triggerLeavesInQueueFalse && jobPath == smokeMobileAppCanonicalURL {
			f.postTriggerPending = true
			j.inQueue = false
		} else {
			j.inQueue = true
		}
		w.Header().Set("Location", "http://"+r.Host+"/queue/item/42/")
		w.WriteHeader(http.StatusCreated)
		return
	}

	// Console text.
	if withoutConsole, ok := strings.CutSuffix(r.URL.Path, "/consoleText"); ok {
		base, num, ok := splitBuildPath(withoutConsole)
		if !ok {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		b := f.findBuild(base, num)
		if b == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if f.consoleFailCount > 0 {
			f.consoleFailCount--
			http.Error(w, "transient console error", http.StatusInternalServerError)
			return
		}
		if b.consoleError != 0 {
			http.Error(w, "console error", b.consoleError)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, b.consoleText)
		return
	}

	// WFAPI describe (gojenkins Requester.GetJSON appends /api/json).
	if strings.HasSuffix(r.URL.Path, "/wfapi/describe") || strings.HasSuffix(r.URL.Path, "/wfapi/describe/api/json") {
		trimmed := strings.TrimSuffix(r.URL.Path, "/api/json")
		base, num, ok := splitBuildPath(strings.TrimSuffix(trimmed, "/wfapi/describe"))
		if !ok {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
		b := f.findBuild(base, num)
		if b == nil {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if f.wfapiFailCount > 0 {
			f.wfapiFailCount--
			http.Error(w, "transient wfapi error", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(gojenkins.PipelineRun{
			ID:     strconv.FormatInt(b.number, 10),
			Name:   fmt.Sprintf("#%d", b.number),
			Status: b.wfapiStatus,
			Stages: b.stages,
		})
		return
	}

	// Job / folder / build /api/json.
	if p, ok := strings.CutSuffix(r.URL.Path, "/api/json"); ok {
		if base, num, ok := splitBuildPath(p); ok {
			if f.buildPollFailCount > 0 {
				f.buildPollFailCount--
				http.Error(w, "transient build poll error", http.StatusInternalServerError)
				return
			}
			b := f.findBuild(base, num)
			if b == nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"number":   b.number,
				"building": b.building,
				"result":   b.result,
				"url":      "http://" + r.Host + base + "/" + strconv.FormatInt(b.number, 10) + "/",
			})
			return
		}

		if j, ok := f.jobs[p]; ok {
			f.advanceMobileAppLocked(p, j)
			allBuilds := make([]map[string]any, 0, len(j.builds))
			for _, b := range j.builds {
				allBuilds = append(allBuilds, map[string]any{
					"number": b.number,
					"url":    "http://" + r.Host + p + "/" + strconv.FormatInt(b.number, 10) + "/",
				})
			}
			resp := map[string]any{
				"name":      p[strings.LastIndex(p, "/")+1:],
				"url":       "http://" + r.Host + p,
				"buildable": j.buildable,
				"inQueue":   j.inQueue,
				"allBuilds": allBuilds,
				"builds":    allBuilds,
			}
			if len(j.builds) > 0 {
				last := j.builds[len(j.builds)-1]
				resp["lastBuild"] = map[string]any{
					"number": last.number,
					"url":    "http://" + r.Host + p + "/" + strconv.FormatInt(last.number, 10) + "/",
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		if f.folders[p] {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"_class":"com.cloudbees.hudson.plugins.folder.Folder"}`)
			return
		}

		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	http.Error(w, "not found", http.StatusNotFound)
}

func defaultSmokeStages(path string) []gojenkins.PipelineNode {
	var names []string
	switch path {
	case "/job/DevTeam/job/Backend/job/log-heavy-job":
		names = []string{"Generate Logs"}
	case "/job/DevTeam/job/Backend/job/timestamp-formats-log":
		names = []string{
			"ISO-8601 & RFC 3339",
			"Java, Python & Go Logs",
			"Short, Bracketed & Elapsed",
			"Syslog, CLF & Structured JSON",
			"Double-Timestamped (Timestamper + Tool)",
		}
	case "/job/DevTeam/job/Frontend/job/webapp-build":
		return defaultWebappBuildStages()
	default:
		return defaultMobileAppStages()
	}
	stages := make([]gojenkins.PipelineNode, 0, len(names))
	for i, name := range names {
		stages = append(stages, gojenkins.PipelineNode{
			ID:     strconv.Itoa(i + 1),
			Name:   name,
			Status: "SUCCESS",
		})
	}
	return stages
}

func defaultSmokeLog(path string) string {
	switch path {
	case "/job/DevTeam/job/Backend/job/log-heavy-job":
		return "[INFO] Processing batch 0: Initializing data pipeline workers...\n"
	case "/job/DevTeam/job/Backend/job/timestamp-formats-log":
		return "2026-12-05T09:13:47Z INFO  [ci-runner] Starting build job #412\nTomcat started on port 8080\n"
	case "/job/DevTeam/job/Frontend/job/webapp-build":
		return defaultWebappBuildLog
	default:
		return ""
	}
}

func defaultWebappBuildStages() []gojenkins.PipelineNode {
	names := []string{"Install", "Parallel Tests", "Unit", "Integration", "Lint", "Bundle"}
	out := make([]gojenkins.PipelineNode, len(names))
	for i, name := range names {
		out[i] = gojenkins.PipelineNode{
			ID:     strconv.Itoa(i + 1),
			Name:   name,
			Status: "SUCCESS",
		}
	}
	return out
}

const defaultWebappBuildLog = "Installing dependencies...\nRunning unit tests...\nRunning integration tests...\nNo linting errors found.\nBundle size: 1.2MB\nFinished: SUCCESS\n"

func defaultArtifactGeneratorStages() []gojenkins.PipelineNode {
	names := []string{"Build", "Generate Artifacts", "Archive"}
	out := make([]gojenkins.PipelineNode, len(names))
	for i, name := range names {
		out[i] = gojenkins.PipelineNode{
			ID:     strconv.Itoa(i + 1),
			Name:   name,
			Status: "SUCCESS",
		}
	}
	return out
}

const defaultArtifactGeneratorLog = "Compiling project...\nArtifacts archived successfully.\nFinished: SUCCESS\n"

func (f *fakeSmokeJenkins) advanceMobileAppLocked(path string, j *fakeJob) {
	if path == "/job/DevTeam/job/Backend/job/artifact-generator" {
		if j.inQueue && !f.stayQueued {
			j.inQueue = false
			j.builds = append(j.builds, &fakeBuild{
				number:      int64(len(j.builds) + 1),
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultArtifactGeneratorStages(),
				consoleText: defaultArtifactGeneratorLog,
			})
		}
		return
	}
	if path != smokeMobileAppCanonicalURL {
		if f.stayQueued {
			return
		}
		if (path == "/job/DevTeam/job/Frontend/job/webapp-build" ||
			path == "/job/DevTeam/job/Backend/job/log-heavy-job" ||
			path == "/job/DevTeam/job/Backend/job/timestamp-formats-log") &&
			(j.inQueue || (f.triggers[path] > 0 && len(j.builds) == 0)) {
			j.inQueue = false
			j.builds = append(j.builds, &fakeBuild{
				number:      int64(len(j.builds) + 1),
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultSmokeStages(path),
				consoleText: defaultSmokeLog(path),
			})
		}
		return
	}
	if f.stayQueued {
		return
	}
	if f.postTriggerPending {
		if f.postTriggerDelayPolls < 0 {
			// Window lasts forever (for timeout test).
			return
		}
		f.mobilePollCounts++
		if f.mobilePollCounts <= f.postTriggerDelayPolls {
			return
		}
		if f.mobilePollCounts == f.postTriggerDelayPolls+1 {
			stages := f.customStages
			if stages == nil {
				stages = defaultMobileAppStages()
			}
			j.builds = append(j.builds, &fakeBuild{
				number:       int64(len(j.builds) + 1),
				building:     true,
				result:       "",
				wfapiStatus:  "IN_PROGRESS",
				stages:       stages,
				consoleText:  f.customLog,
				consoleError: f.consoleStatus,
			})
			return
		}
		f.postTriggerPending = false
		if len(j.builds) > 0 {
			last := j.builds[len(j.builds)-1]
			last.building = false
			last.result = f.customResult
			last.wfapiStatus = f.customResult
		}
		return
	}
	if !j.inQueue {
		return
	}
	f.mobilePollCounts++
	if f.mobilePollCounts == 1 {
		// Transition from queued -> running build.
		stages := f.customStages
		if stages == nil {
			stages = defaultMobileAppStages()
		}
		j.builds = append(j.builds, &fakeBuild{
			number:       int64(len(j.builds) + 1),
			building:     true,
			result:       "",
			wfapiStatus:  "IN_PROGRESS",
			stages:       stages,
			consoleText:  f.customLog,
			consoleError: f.consoleStatus,
		})
		return
	}
	if f.mobilePollCounts >= f.completeAfter {
		j.inQueue = false
		if len(j.builds) > 0 {
			last := j.builds[len(j.builds)-1]
			last.building = false
			last.result = f.customResult
			last.wfapiStatus = f.customResult
		}
	}
}

func (f *fakeSmokeJenkins) findBuild(jobPath string, num int64) *fakeBuild {
	j, ok := f.jobs[jobPath]
	if !ok {
		return nil
	}
	for _, b := range j.builds {
		if b.number == num {
			return b
		}
	}
	return nil
}

func splitBuildPath(p string) (string, int64, bool) {
	idx := strings.LastIndex(p, "/")
	if idx <= 0 {
		return "", 0, false
	}
	num, err := strconv.ParseInt(p[idx+1:], 10, 64)
	if err != nil {
		return "", 0, false
	}
	return p[:idx], num, true
}

func TestPrepareSmokeFixturesColdAndIdempotentRepeat(t *testing.T) {
	fake := newFakeSmokeJenkins()
	fake.readyAfter = 2 // Simulate Jenkins 503 during cold boot.
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer server.Close()

	provPath := filepath.Join(t.TempDir(), "provenance.json")
	opts := smokeOptions{
		baseURL:       server.URL,
		user:          "admin",
		pass:          "admin",
		timeout:       2 * time.Second,
		pollInterval:  5 * time.Millisecond,
		provenanceOut: provPath,
		out:           io.Discard,
	}

	// Cold preparation.
	prov1, err := prepareSmokeFixtures(context.Background(), server.Client(), opts)
	if err != nil {
		t.Fatalf("cold prepareSmokeFixtures failed: %v", err)
	}
	if prov1.JenkinsVersion != "2.568.3" {
		t.Fatalf("version = %q, want 2.568.3", prov1.JenkinsVersion)
	}
	if !prov1.MobileApp.TriggeredByRun || prov1.MobileApp.BuildNumber != 1 || prov1.MobileApp.Result != "SUCCESS" {
		t.Fatalf("unexpected cold mobile-app provenance: %+v", prov1.MobileApp)
	}
	if !prov1.SmokeTests.Buildable || prov1.SmokeTests.BuildCount != 0 {
		t.Fatalf("unexpected smoke-tests provenance: %+v", prov1.SmokeTests)
	}
	if len(prov1.Plugins) != 3 {
		t.Fatalf("plugins count = %d, want 3", len(prov1.Plugins))
	}
	if fake.triggers[smokeMobileAppCanonicalURL] != 1 {
		t.Fatalf("cold mobile-app triggers = %d, want 1", fake.triggers[smokeMobileAppCanonicalURL])
	}
	if fake.triggers["/job/QA/job/smoke-tests"] != 0 {
		t.Fatalf("cold smoke-tests triggers = %d, want 0", fake.triggers["/job/QA/job/smoke-tests"])
	}
	wantFolders := []string{"/job/DevTeam", "/job/DevTeam/job/Frontend", "/job/QA", "/job/DevTeam/job/Backend", "/job/Dynamic", "/job/Ops", "/job/Ops/job/Monitoring"}
	if !slices.Equal(fake.createdFolders, wantFolders) {
		t.Fatalf("created folders = %v, want %v", fake.createdFolders, wantFolders)
	}
	wantJobs := []string{
		smokeMobileAppCanonicalURL,
		"/job/QA/job/smoke-tests",
		"/job/DevTeam/job/Backend/job/api-service",
		"/job/DevTeam/job/Frontend/job/webapp-build",
		"/job/quick-health-check",
		"/job/DevTeam/job/Backend/job/log-heavy-job",
		"/job/DevTeam/job/Backend/job/timestamp-formats-log",
		"/job/QA/job/all-param-types",
		"/job/Dynamic/job/dynamic-reference-summary",
		"/job/DevTeam/job/Backend/job/artifact-generator",
		"/job/Ops/job/Monitoring/job/long-running-scan",
	}
	if !slices.Equal(fake.createdJobs, wantJobs) {
		t.Fatalf("created jobs = %v, want %v", fake.createdJobs, wantJobs)
	}
	if prov1.WebappBuild == nil || !prov1.WebappBuild.TriggeredByRun || prov1.WebappBuild.BuildNumber != 2 || prov1.WebappBuild.Result != "SUCCESS" {
		t.Fatalf("unexpected cold webapp-build provenance: %+v", prov1.WebappBuild)
	}
	if fake.triggers["/job/DevTeam/job/Frontend/job/webapp-build"] != 2 {
		t.Fatalf("cold webapp-build triggers = %d, want 2", fake.triggers["/job/DevTeam/job/Frontend/job/webapp-build"])
	}
	if prov1.QuickHealthCheck == nil || !prov1.QuickHealthCheck.Buildable || prov1.QuickHealthCheck.BuildCount != 0 {
		t.Fatalf("unexpected cold quick-health-check provenance: %+v", prov1.QuickHealthCheck)
	}
	if fake.triggers["/job/quick-health-check"] != 0 {
		t.Fatalf("cold quick-health-check triggers = %d, want 0", fake.triggers["/job/quick-health-check"])
	}

	// Repeat preparation must NOT enqueue another build.
	prov2, err := prepareSmokeFixtures(context.Background(), server.Client(), opts)
	if err != nil {
		t.Fatalf("repeat prepareSmokeFixtures failed: %v", err)
	}
	if prov2.MobileApp.TriggeredByRun {
		t.Fatalf("repeat preparation unexpectedly triggered a build")
	}
	if prov2.MobileApp.BuildNumber != 1 {
		t.Fatalf("repeat build number = %d, want 1", prov2.MobileApp.BuildNumber)
	}
	if fake.triggers[smokeMobileAppCanonicalURL] != 1 {
		t.Fatalf("repeat mobile-app total triggers = %d, want 1", fake.triggers[smokeMobileAppCanonicalURL])
	}
}

func TestPrepareSmokeFixturesDoesNotDuplicateInFlightBuild(t *testing.T) {
	fake := newFakeSmokeJenkins()
	fake.folders["/job/DevTeam"] = true
	fake.folders["/job/DevTeam/job/Frontend"] = true
	fake.folders["/job/QA"] = true
	fake.folders["/job/Dynamic"] = true
	fake.folders["/job/DevTeam/job/Backend"] = true
	fake.folders["/job/Ops"] = true
	fake.folders["/job/Ops/job/Monitoring"] = true
	fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
		buildable: true,
		inQueue:   true,
	}
	fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{
		buildable: true,
	}
	server := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer server.Close()

	prov, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
		baseURL:      server.URL,
		user:         "admin",
		pass:         "admin",
		timeout:      2 * time.Second,
		pollInterval: 5 * time.Millisecond,
		out:          io.Discard,
	})
	if err != nil {
		t.Fatalf("prepareSmokeFixtures with in-flight build failed: %v", err)
	}
	if prov.MobileApp.TriggeredByRun {
		t.Fatalf("expected existing queued build to be awaited without re-triggering")
	}
	if fake.triggers[smokeMobileAppCanonicalURL] != 0 {
		t.Fatalf("expected 0 triggers when build was already queued, got %d", fake.triggers[smokeMobileAppCanonicalURL])
	}
}

func TestPrepareSmokeFixturesFailureReporting(t *testing.T) {
	t.Run("auth-timeout", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.requirePass = "different"
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      60 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "jenkins-auth-readiness", "timed out")
	})

	t.Run("anonymous-not-authenticated", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.whoAmIAnon = true
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      60 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "jenkins-auth-readiness", "did not authenticate")
	})

	t.Run("unrelated-startup-mobile-app-never-satisfies-readiness", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/frontend"] = true
		fake.jobs[startupDemoMobileAppURLPath] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultMobileAppStages(),
				consoleText: fake.customLog,
			}},
		}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      200 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			verifyOnly:   true,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-unambiguous", "frontend/mobile-app")
	})

	t.Run("unrelated-mobile-app-alongside-canonical-is-ambiguous", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.folders["/job/frontend"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultMobileAppStages(),
				consoleText: fake.customLog,
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: true}
		fake.jobs["/job/DevTeam/job/Backend/job/api-service"] = &fakeJob{buildable: true}
		fake.jobs[startupDemoMobileAppURLPath] = &fakeJob{buildable: true}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      200 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-unambiguous", "frontend/mobile-app")
		if fake.triggers[smokeMobileAppCanonicalURL] != 0 {
			t.Fatalf("should not trigger builds when ambiguous mobile-app exists")
		}
	})

	t.Run("global-search-unrelated-mobile-app-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.folders["/job/Other"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultMobileAppStages(),
				consoleText: fake.customLog,
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: true}
		fake.jobs["/job/DevTeam/job/Backend/job/api-service"] = &fakeJob{buildable: true}
		fake.jobs["/job/Other/job/mobile-app"] = &fakeJob{buildable: true}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      200 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-unambiguous", "/job/Other/job/mobile-app")
	})

	t.Run("queued-build-is-not-sufficient", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.stayQueued = true
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      500 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-completed-build", "queued")
	})

	t.Run("failed-build-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.customResult = "FAILURE"
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      500 * time.Millisecond,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-completed-build", "FAILURE")
	})

	t.Run("missing-stage-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.customStages = []gojenkins.PipelineNode{
			{ID: "1", Name: "Checkout", Status: "SUCCESS"},
		}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      500 * time.Millisecond,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-stages", "Dependencies")
	})

	t.Run("missing-log-text-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.customLog = "Checking out source...\n(truncated log)\n"
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      500 * time.Millisecond,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-log", "Running unit tests...")
	})

	t.Run("console-log-http-error-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.consoleStatus = http.StatusInternalServerError
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      500 * time.Millisecond,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-log", "HTTP 500")
	})

	t.Run("partial-setup-missing-smoke-tests-job", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultMobileAppStages(),
				consoleText: fake.customLog,
			}},
		}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      200 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			verifyOnly:   true,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "smoke-tests-job", "missing")
	})

	t.Run("smoke-tests-not-buildable-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultMobileAppStages(),
				consoleText: fake.customLog,
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: false}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      200 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			verifyOnly:   true,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "smoke-tests-job", "not buildable")
	})

	t.Run("smoke-tests-unnecessary-history-rejected", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultMobileAppStages(),
				consoleText: fake.customLog,
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{
			buildable: true,
			builds:    []*fakeBuild{{number: 1, result: "SUCCESS"}},
		}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      200 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			verifyOnly:   true,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "smoke-tests-job", "unnecessary historical build")
		if !strings.Contains(err.Error(), "down") || !strings.Contains(err.Error(), "-fresh") {
			t.Fatalf("error should explain how to reset disposable smoke state (down/up or up -fresh), got: %v", err)
		}
	})
}

func assertPreconditionError(t *testing.T, err error, wantPrecondition, wantSubstr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected precondition error %q, got nil", wantPrecondition)
	}
	var pe *preconditionError
	if !errors.As(err, &pe) {
		t.Fatalf("expected *preconditionError, got %T: %v", err, err)
	}
	if pe.precondition != wantPrecondition {
		t.Fatalf("precondition = %q, want %q (full error: %v)", pe.precondition, wantPrecondition, err)
	}
	if wantSubstr != "" && !strings.Contains(err.Error(), wantSubstr) {
		t.Fatalf("error %q missing expected substring %q", err.Error(), wantSubstr)
	}
}

func seedReadySmokeState(fake *fakeSmokeJenkins) {
	fake.folders["/job/DevTeam"] = true
	fake.folders["/job/DevTeam/job/Frontend"] = true
	fake.folders["/job/DevTeam/job/Backend"] = true
	fake.folders["/job/QA"] = true
	fake.folders["/job/Dynamic"] = true
	fake.folders["/job/DevTeam/job/Backend"] = true
	fake.folders["/job/Ops"] = true
	fake.folders["/job/Ops/job/Monitoring"] = true
	fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
		buildable: true,
		builds: []*fakeBuild{{
			number:      1,
			building:    false,
			result:      "SUCCESS",
			wfapiStatus: "SUCCESS",
			stages:      defaultMobileAppStages(),
			consoleText: fake.customLog,
		}},
	}
	fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: true}
	fake.jobs["/job/DevTeam/job/Backend/job/api-service"] = &fakeJob{buildable: true}
	fake.jobs["/job/DevTeam/job/Frontend/job/webapp-build"] = &fakeJob{
		buildable: true,
		builds: []*fakeBuild{
			{
				number:      1,
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultWebappBuildStages(),
				consoleText: defaultWebappBuildLog,
			},
			{
				number:      2,
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultWebappBuildStages(),
				consoleText: defaultWebappBuildLog,
			},
		},
	}
	fake.jobs["/job/quick-health-check"] = &fakeJob{buildable: true}
	for _, p := range []string{"/job/DevTeam/job/Backend/job/log-heavy-job", "/job/DevTeam/job/Backend/job/timestamp-formats-log"} {
		fake.jobs[p] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultSmokeStages(p),
				consoleText: defaultSmokeLog(p),
			}},
		}
	}
	fake.jobs["/job/QA/job/all-param-types"] = &fakeJob{buildable: true}
	fake.jobs["/job/Dynamic/job/dynamic-reference-summary"] = &fakeJob{buildable: true}
	fake.jobs["/job/DevTeam/job/Backend/job/artifact-generator"] = &fakeJob{
		buildable: true,
		builds: []*fakeBuild{
			{
				number:      1,
				building:    false,
				result:      "SUCCESS",
				wfapiStatus: "SUCCESS",
				stages:      defaultArtifactGeneratorStages(),
				consoleText: defaultArtifactGeneratorLog,
			},
		},
	}
	fake.jobs["/job/Ops/job/Monitoring/job/long-running-scan"] = &fakeJob{buildable: true}
}

func TestPrepareSmokeFixturesTransientVerificationErrorsRetryWithoutTrigger(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *fakeSmokeJenkins)
	}{
		{
			name: "wfapi-500-then-ok",
			setup: func(f *fakeSmokeJenkins) {
				f.wfapiFailCount = 2
			},
		},
		{
			name: "console-500-then-ok",
			setup: func(f *fakeSmokeJenkins) {
				f.consoleFailCount = 2
			},
		},
		{
			name: "get-last-build-500-then-ok",
			setup: func(f *fakeSmokeJenkins) {
				f.buildPollFailCount = 2
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeSmokeJenkins()
			seedReadySmokeState(fake)
			tc.setup(fake)
			server := httptest.NewServer(http.HandlerFunc(fake.handler))
			defer server.Close()

			prov, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
				baseURL:      server.URL,
				user:         "admin",
				pass:         "admin",
				timeout:      2 * time.Second,
				pollInterval: 5 * time.Millisecond,
				out:          io.Discard,
			})
			if err != nil {
				t.Fatalf("expected transient error to retry and succeed, got %v", err)
			}
			if prov.MobileApp.TriggeredByRun || fake.triggers[smokeMobileAppCanonicalURL] != 0 {
				t.Fatalf("transient error triggered unneeded build: triggered=%t count=%d",
					prov.MobileApp.TriggeredByRun, fake.triggers[smokeMobileAppCanonicalURL])
			}
			if prov.MobileApp.BuildNumber != 1 {
				t.Fatalf("build number = %d, want 1", prov.MobileApp.BuildNumber)
			}
		})
	}

	t.Run("verify-only-retries-transient-wfapi-500-without-trigger", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		seedReadySmokeState(fake)
		fake.wfapiFailCount = 2
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		prov, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      2 * time.Second,
			pollInterval: 5 * time.Millisecond,
			verifyOnly:   true,
			out:          io.Discard,
		})
		if err != nil {
			t.Fatalf("expected verify-only to retry transient wfapi 500 and succeed, got %v", err)
		}
		if prov.MobileApp.TriggeredByRun || fake.triggers[smokeMobileAppCanonicalURL] != 0 {
			t.Fatalf("verify-only must never trigger builds: count=%d", fake.triggers[smokeMobileAppCanonicalURL])
		}
	})
}

func TestPrepareSmokeFixturesPostTriggerWindow(t *testing.T) {
	t.Run("prior-failed-build-inqueue-false-then-new-build-succeeds", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				building:    false,
				result:      "FAILURE",
				wfapiStatus: "FAILED",
				stages:      defaultMobileAppStages(),
				consoleText: "failed",
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: true}
		fake.jobs["/job/DevTeam/job/Backend/job/api-service"] = &fakeJob{buildable: true}
		fake.triggerLeavesInQueueFalse = true
		fake.postTriggerDelayPolls = 3
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		prov, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      2 * time.Second,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		if err != nil {
			t.Fatalf("expected post-trigger wait to succeed on build #2, got %v", err)
		}
		if !prov.MobileApp.TriggeredByRun || fake.triggers[smokeMobileAppCanonicalURL] != 1 {
			t.Fatalf("expected exactly 1 trigger, got triggered=%t count=%d",
				prov.MobileApp.TriggeredByRun, fake.triggers[smokeMobileAppCanonicalURL])
		}
		if prov.MobileApp.BuildNumber != 2 {
			t.Fatalf("build number = %d, want 2", prov.MobileApp.BuildNumber)
		}
	})

	t.Run("no-build-visible-yet-after-trigger-inqueue-false", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.triggerLeavesInQueueFalse = true
		fake.postTriggerDelayPolls = 3
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		prov, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      2 * time.Second,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		if err != nil {
			t.Fatalf("expected post-trigger wait with no initial build to succeed, got %v", err)
		}
		if !prov.MobileApp.TriggeredByRun || fake.triggers[smokeMobileAppCanonicalURL] != 1 {
			t.Fatalf("expected exactly 1 trigger, got triggered=%t count=%d",
				prov.MobileApp.TriggeredByRun, fake.triggers[smokeMobileAppCanonicalURL])
		}
		if prov.MobileApp.BuildNumber != 1 {
			t.Fatalf("build number = %d, want 1", prov.MobileApp.BuildNumber)
		}
	})

	t.Run("newer-build-failed-fails-at-once", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				building:    false,
				result:      "FAILURE",
				wfapiStatus: "FAILED",
				stages:      defaultMobileAppStages(),
				consoleText: "failed",
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: true}
		fake.jobs["/job/DevTeam/job/Backend/job/api-service"] = &fakeJob{buildable: true}
		fake.triggerLeavesInQueueFalse = true
		fake.postTriggerDelayPolls = 2
		fake.customResult = "FAILURE"
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		start := time.Now()
		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      2 * time.Second,
			pollInterval: 5 * time.Millisecond,
			out:          io.Discard,
		})
		elapsed := time.Since(start)
		assertPreconditionError(t, err, "mobile-app-completed-build", "build #2 completed with result \"FAILURE\"")
		if elapsed > 500*time.Millisecond {
			t.Fatalf("expected newer FAILED build to fail at once, took %s", elapsed)
		}
	})

	t.Run("post-trigger-window-lasting-past-timeout-names-last-state", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		fake.folders["/job/DevTeam"] = true
		fake.folders["/job/DevTeam/job/Frontend"] = true
		fake.folders["/job/QA"] = true
		fake.folders["/job/Dynamic"] = true
		fake.folders["/job/DevTeam/job/Backend"] = true
		fake.folders["/job/Ops"] = true
		fake.folders["/job/Ops/job/Monitoring"] = true
		fake.jobs[smokeMobileAppCanonicalURL] = &fakeJob{
			buildable: true,
			builds: []*fakeBuild{{
				number:      1,
				building:    false,
				result:      "FAILURE",
				wfapiStatus: "FAILED",
				stages:      defaultMobileAppStages(),
				consoleText: "failed",
			}},
		}
		fake.jobs["/job/QA/job/smoke-tests"] = &fakeJob{buildable: true}
		fake.jobs["/job/DevTeam/job/Backend/job/api-service"] = &fakeJob{buildable: true}
		fake.triggerLeavesInQueueFalse = true
		fake.postTriggerDelayPolls = -1 // never advances to build #2
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			timeout:      500 * time.Millisecond,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "mobile-app-completed-build", "timed out")
		if !strings.Contains(err.Error(), "#1") || !strings.Contains(err.Error(), "FAILURE") {
			t.Fatalf("timeout error should name last observed state (#1 / FAILURE), got: %v", err)
		}
	})
}

func TestVerifyLongRunningScanAllowsCompletedHistory(t *testing.T) {
	t.Run("aborted-builds-pass", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		seedReadySmokeState(fake)
		fake.jobs["/job/Ops/job/Monitoring/job/long-running-scan"].builds = []*fakeBuild{
			{number: 1, building: false, result: "ABORTED"},
			{number: 2, building: false, result: "ABORTED"},
			{number: 3, building: false, result: "ABORTED"},
		}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		prov, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			verifyOnly:   true,
			timeout:      2 * time.Second,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		if err != nil {
			t.Fatalf("expected aborted historical builds on long-running-scan to pass verify, got: %v", err)
		}
		if prov.LongRunningScan == nil || prov.LongRunningScan.BuildCount != 3 {
			t.Fatalf("expected LongRunningScan build count 3, got %+v", prov.LongRunningScan)
		}
	})

	t.Run("running-build-fails", func(t *testing.T) {
		fake := newFakeSmokeJenkins()
		seedReadySmokeState(fake)
		fake.jobs["/job/Ops/job/Monitoring/job/long-running-scan"].builds = []*fakeBuild{
			{number: 1, building: true, result: ""},
		}
		server := httptest.NewServer(http.HandlerFunc(fake.handler))
		defer server.Close()

		_, err := prepareSmokeFixtures(context.Background(), server.Client(), smokeOptions{
			baseURL:      server.URL,
			user:         "admin",
			pass:         "admin",
			verifyOnly:   true,
			timeout:      2 * time.Second,
			pollInterval: 10 * time.Millisecond,
			out:          io.Discard,
		})
		assertPreconditionError(t, err, "long-running-scan-job", "running build")
	})
}
