package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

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
	wantFolders := []string{"DevTeam", "DevTeam/Frontend", "QA"}
	if !slices.Equal(gotFolders, wantFolders) {
		t.Fatalf("smoke folders = %v, want %v", gotFolders, wantFolders)
	}

	if len(sel.jobs) != 2 {
		t.Fatalf("smoke jobs count = %d, want 2", len(sel.jobs))
	}

	mobile := sel.jobs[0]
	if got := jobPath(mobile.def); got != "DevTeam/Frontend/mobile-app" {
		t.Fatalf("first smoke job = %q, want DevTeam/Frontend/mobile-app", got)
	}
	if len(mobile.def.builds) != 1 {
		t.Fatalf("mobile-app smoke builds = %d, want 1", len(mobile.def.builds))
	}

	smoke := sel.jobs[1]
	if got := jobPath(smoke.def); got != "QA/smoke-tests" {
		t.Fatalf("second smoke job = %q, want QA/smoke-tests", got)
	}
	if len(smoke.def.builds) != 0 {
		t.Fatalf("smoke-tests smoke builds = %d, want 0", len(smoke.def.builds))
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
	if len(sel.jobs) != 2 {
		t.Fatalf("selected %d jobs, want 2", len(sel.jobs))
	}
	if got := jobPath(sel.jobs[0].def); got != "DevTeam/Frontend/mobile-app" {
		t.Fatalf("selected %q, want DevTeam/Frontend/mobile-app", got)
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
			if jobPath(j) != "QA/smoke-tests" {
				filtered = append(filtered, j)
			}
		}
		_, err := selectSmokeFixtures(allFolders(), filtered)
		if err == nil || !strings.Contains(err.Error(), "QA/smoke-tests") {
			t.Fatalf("expected missing job error for QA/smoke-tests, got %v", err)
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
		case "DevTeam/Frontend/mobile-app":
			foundMobile = true
			if len(j.builds) != 2 {
				t.Fatalf("normal catalog mobile-app builds = %d, want 2", len(j.builds))
			}
		case "QA/smoke-tests":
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
	}
	if !slices.Equal(created, want) {
		t.Fatalf("created folders = %v, want %v", created, want)
	}
}
