package main

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atm1020/gojenkins"
)

func TestChoiceParamXML(t *testing.T) {
	param := choiceParam("REGION", []string{"east", "west & beyond"}, "Region")
	var decoded struct {
		Choices struct {
			Class string `xml:"class,attr"`
			Array struct {
				Class  string   `xml:"class,attr"`
				Values []string `xml:"string"`
			} `xml:"a"`
		} `xml:"choices"`
	}
	if err := xml.Unmarshal([]byte("<param>"+param.body+"</param>"), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Choices.Class != "java.util.Arrays$ArrayList" || decoded.Choices.Array.Class != "string-array" {
		t.Fatalf("missing Jenkins list/array types: %+v", decoded.Choices)
	}
	if values := decoded.Choices.Array.Values; len(values) != 2 || values[1] != "west & beyond" {
		t.Fatalf("unexpected choices: %v", values)
	}
}

func TestComplexParallelJobsXML(t *testing.T) {
	jobs := complexParallelJobs()
	if len(jobs) == 0 {
		t.Fatal("expected at least one complex parallel job")
	}
	for _, j := range jobs {
		var flow struct {
			XMLName    xml.Name `xml:"flow-definition"`
			Definition struct {
				Script string `xml:"script"`
			} `xml:"definition"`
		}
		if err := xml.Unmarshal([]byte(j.config), &flow); err != nil {
			t.Fatalf("job %s produced invalid XML: %v", j.name, err)
		}
		if !strings.Contains(flow.Definition.Script, "parallel {") {
			t.Fatalf("job %s pipeline script missing parallel blocks", j.name)
		}
		if !strings.Contains(flow.Definition.Script, "currentBuild.displayName") {
			t.Fatalf("job %s pipeline script missing custom build displayName", j.name)
		}
	}
}

func TestTimestampJobsXML(t *testing.T) {
	jobs := timestampJobs()
	if len(jobs) != 3 {
		t.Fatalf("expected 3 timestamp fixture jobs, got %d", len(jobs))
	}
	for _, j := range jobs {
		switch j.name {
		case "timestamper-freestyle":
			var project struct {
				XMLName       xml.Name `xml:"project"`
				BuildWrappers struct {
					Timestamper *struct{} `xml:"hudson.plugins.timestamper.TimestamperBuildWrapper"`
				} `xml:"buildWrappers"`
			}
			if err := xml.Unmarshal([]byte(j.config), &project); err != nil {
				t.Fatalf("job %s produced invalid XML: %v", j.name, err)
			}
			if project.BuildWrappers.Timestamper == nil {
				t.Fatalf("job %s missing TimestamperBuildWrapper", j.name)
			}
		default:
			var flow struct {
				XMLName    xml.Name `xml:"flow-definition"`
				Definition struct {
					Script string `xml:"script"`
				} `xml:"definition"`
			}
			if err := xml.Unmarshal([]byte(j.config), &flow); err != nil {
				t.Fatalf("job %s produced invalid XML: %v", j.name, err)
			}
			if j.name == "timestamper-pipeline" && !strings.Contains(flow.Definition.Script, "timestamps()") {
				t.Fatalf("job %s pipeline script missing timestamps() option", j.name)
			}
			if j.name == "timestamp-formats-log" && !strings.Contains(flow.Definition.Script, "timestamps {") {
				t.Fatalf("job %s pipeline script missing timestamps block", j.name)
			}
		}
	}
}

func TestLogStyleJobsXML(t *testing.T) {
	jobs := logStyleJobs()
	if len(jobs) != 1 {
		t.Fatalf("expected 1 log style fixture job, got %d", len(jobs))
	}
	j := jobs[0]
	var flow struct {
		XMLName    xml.Name `xml:"flow-definition"`
		Definition struct {
			Script string `xml:"script"`
		} `xml:"definition"`
	}
	if err := xml.Unmarshal([]byte(j.config), &flow); err != nil {
		t.Fatalf("job %s produced invalid XML: %v", j.name, err)
	}
	for _, want := range []string{"ansiColor('xterm')", "WRAP_MATCH_TOKEN", "GroovySandbox.java:162", "width-260:"} {
		if !strings.Contains(flow.Definition.Script, want) {
			t.Fatalf("job %s pipeline script missing %q", j.name, want)
		}
	}
}

func TestSeedFolders(t *testing.T) {
	for _, mode := range []string{"new", "existing", "html-success", "missing-plugin"} {
		t.Run(mode, func(t *testing.T) {
			creates := 0
			folders := map[string]bool{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.URL.Path == "/crumbIssuer/api/json":
					fmt.Fprint(w, `{}`)
				case strings.HasSuffix(r.URL.Path, "/createItem"):
					creates++
					if mode == "missing-plugin" {
						w.Header().Set("X-Error", "No item type com.cloudbees.hudson.plugins.folder.Folder is known")
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					parent := strings.TrimSuffix(r.URL.Path, "/createItem")
					if parent != "" && !folders[parent] {
						t.Errorf("parent %s not created", parent)
					}
					folders[parent+"/job/"+r.URL.Query().Get("name")] = true
					if mode == "html-success" {
						http.Redirect(w, r, parent+"/job/"+r.URL.Query().Get("name")+"/", http.StatusFound)
						return
					}
					fmt.Fprint(w, `{}`)
				default:
					if mode == "html-success" && !strings.HasSuffix(r.URL.Path, "/api/json") {
						w.Header().Set("Content-Type", "text/html")
						fmt.Fprint(w, "<html>created</html>")
						return
					}
					path := strings.TrimSuffix(r.URL.Path, "/api/json")
					if mode != "existing" && !folders[path] {
						http.Error(w, "<html>not found</html>", http.StatusNotFound)
						return
					}
					fmt.Fprint(w, `{}`)
				}
			}))
			defer server.Close()
			jenkins := gojenkins.CreateJenkins(server.Client(), server.URL)
			err := seedFolders(context.Background(), jenkins)
			if mode == "missing-plugin" {
				if err == nil || !strings.Contains(err.Error(), "No item type") || !strings.Contains(err.Error(), "--build") {
					t.Fatalf("expected actionable plugin error, got %v", err)
				}
				if creates != 1 {
					t.Fatalf("continued after folder failure: %d creates", creates)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want := 8
			if mode == "existing" {
				want = 0
			}
			if creates != want {
				t.Fatalf("got %d creates, want %d", creates, want)
			}
		})
	}
}
