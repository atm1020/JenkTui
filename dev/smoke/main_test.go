package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type recordedCall struct {
	dir  string
	name string
	args []string
}

type fakeRunner struct {
	calls   []recordedCall
	handler func(call recordedCall) (string, string, error)
}

func (f *fakeRunner) Run(_ context.Context, dir string, name string, args ...string) (string, string, error) {
	call := recordedCall{dir: dir, name: name, args: slices.Clone(args)}
	f.calls = append(f.calls, call)
	return f.handler(call)
}

func TestResolveResourcesAndSafetyGuards(t *testing.T) {
	res, err := resolveResources("e2e-01", 18080)
	if err != nil {
		t.Fatalf("resolveResources valid failed: %v", err)
	}
	if res.Container != "jenktui-smoke-e2e-01" || res.Volume != "jenktui-smoke-e2e-01-home" || res.URL != "http://127.0.0.1:18080" {
		t.Fatalf("unexpected resources: %+v", res)
	}

	for _, badPort := range []int{80, 8080, 8081, 8443, 70000} {
		if _, err := resolveResources("default", badPort); err == nil {
			t.Fatalf("expected error for port %d", badPort)
		}
	}

	for _, badID := range []string{"", "../oops", "UPPER", "has space"} {
		if _, err := resolveResources(badID, 18080); err == nil {
			t.Fatalf("expected error for id %q", badID)
		}
	}

	for _, protected := range []string{"jenkins-lts", "jenkins-2479", "jenkins-tls", "jenkins_lts_home", "jenkins_2479_home", "arbitrary"} {
		if err := assertOwnedName(protected); err == nil {
			t.Fatalf("expected assertOwnedName to reject %q", protected)
		}
	}
}

func TestUpColdStartAndRepeatReuse(t *testing.T) {
	repoRoot := t.TempDir()
	noopPath := filepath.Join(repoRoot, noopSeedRelPath)
	if err := os.MkdirAll(filepath.Dir(noopPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noopPath, []byte("// noop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pluginsPath := filepath.Join(repoRoot, pluginsRelPath)
	if err := os.WriteFile(pluginsPath, []byte("cloudbees-folder\npipeline-rest-api\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	containerCreated := false
	volumeCreated := false
	seedRuns := 0

	runner := &fakeRunner{
		handler: func(call recordedCall) (string, string, error) {
			switch call.name {
			case "docker":
				switch {
				case len(call.args) >= 2 && call.args[0] == "image" && call.args[1] == "inspect":
					return `[{"Id":"sha256:abc123","RepoTags":["docker-jenkins-lts:latest"],"Created":"2026-09-12T00:00:00Z"}]`, "", nil
				case len(call.args) >= 3 && call.args[0] == "inspect" && call.args[1] == "--type":
					if !containerCreated {
						return "", "Error: No such container: " + call.args[3], errors.New("exit 1")
					}
					return `[{"Name":"/jenktui-smoke-ci","Image":"sha256:abc123","Config":{"Image":"docker-jenkins-lts:latest","Labels":{"jenktui.managed":"true","jenktui.purpose":"smoke","jenktui.smoke.id":"ci"}},"HostConfig":{"PortBindings":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"18081"}]}},"State":{"Running":true,"Status":"running"},"NetworkSettings":{"Ports":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"18081"}]}}}]`, "", nil
				case len(call.args) >= 2 && call.args[0] == "volume" && call.args[1] == "inspect":
					if !volumeCreated {
						return "", "Error: No such volume: " + call.args[2], errors.New("exit 1")
					}
					return `[{"Name":"jenktui-smoke-ci-home","Labels":{"jenktui.managed":"true","jenktui.purpose":"smoke","jenktui.smoke.id":"ci"}}]`, "", nil
				case len(call.args) >= 2 && call.args[0] == "volume" && call.args[1] == "create":
					volumeCreated = true
					return "jenktui-smoke-ci-home\n", "", nil
				case len(call.args) >= 4 && call.args[0] == "run" && slices.Contains(call.args, "cat"):
					return "cloudbees-folder\npipeline-rest-api\n", "", nil
				case len(call.args) >= 1 && call.args[0] == "run":
					containerCreated = true
					return "containerid123\n", "", nil
				}
			case "go":
				seedRuns++
				// Locate -provenance-out argument and write realistic dev/seed provenance JSON.
				for i := range call.args {
					if call.args[i] == "-provenance-out" && i+1 < len(call.args) {
						prov := seedProvenance{
							PreparedAt:     "2026-12-26T19:00:00Z",
							JenkinsURL:     "http://127.0.0.1:18081",
							JenkinsVersion: "2.568.3",
							Plugins: []seedPluginInfo{
								{ShortName: "cloudbees-folder", Version: "6.985", Active: true, Enabled: true},
								{ShortName: "pipeline-rest-api", Version: "2.34", Active: true, Enabled: true},
							},
							FixtureRevision: seedFixtureRevision{
								Digest:    "sha256:deadbeef",
								GitCommit: "1234567",
							},
							Folders: []string{"DevTeam", "DevTeam/Frontend", "QA"},
							MobileApp: seedMobileAppState{
								Path:           "DevTeam/Frontend/mobile-app",
								BuildNumber:    1,
								Result:         "SUCCESS",
								Stages:         []string{"Checkout", "Publish"},
								TriggeredByRun: seedRuns == 1,
							},
							SmokeTests: seedSmokeTestsStatus{
								Path:       "QA/smoke-tests",
								Buildable:  true,
								BuildCount: 0,
							},
						}
						data, _ := json.Marshal(prov)
						if err := os.WriteFile(call.args[i+1], data, 0o644); err != nil {
							return "", err.Error(), err
						}
					}
				}
				return "Smoke fixtures ready\n", "", nil
			}
			return "", fmt.Sprintf("unexpected call: %+v", call), errors.New("unexpected")
		},
	}

	provOut := filepath.Join(t.TempDir(), "combined-prov.json")
	var stdout, stderr bytes.Buffer
	opts := upOptions{
		id:            "ci",
		port:          18081,
		image:         defaultSmokeImage,
		timeout:       time.Minute,
		pollInterval:  time.Second,
		provenanceOut: provOut,
		repoRoot:      repoRoot,
		stdout:        &stdout,
		stderr:        &stderr,
	}

	// Cold start.
	prov1, err := runUpOrVerify(context.Background(), runner, opts)
	if err != nil {
		t.Fatalf("cold up failed: %v", err)
	}
	if prov1.ReusedContainer {
		t.Fatalf("expected ReusedContainer=false on cold start")
	}
	if prov1.Image.ID != "sha256:abc123" || prov1.JenkinsVersion != "2.568.3" || prov1.FixtureRevision.Digest != "sha256:deadbeef" {
		t.Fatalf("unexpected combined provenance: %+v", prov1)
	}
	// Verify docker run mounted smoke-noop-seed.groovy and bound only 127.0.0.1:18081.
	var sawDockerRun bool
	for _, c := range runner.calls {
		if c.name == "docker" && len(c.args) > 1 && c.args[0] == "run" && c.args[1] == "-d" {
			sawDockerRun = true
			joined := strings.Join(c.args, " ")
			if !strings.Contains(joined, "127.0.0.1:18081:8080") {
				t.Fatalf("docker run missing loopback port binding: %s", joined)
			}
			if !strings.Contains(joined, noopPath+":"+refSeedMountPath+":ro") {
				t.Fatalf("docker run missing noop seed mount: %s", joined)
			}
			if !strings.Contains(joined, "jenktui-smoke-ci-home:/var/jenkins_home") {
				t.Fatalf("docker run missing owned volume mount: %s", joined)
			}
		}
	}
	if !sawDockerRun {
		t.Fatal("expected docker run on cold start")
	}

	// Repeat run reuses owned container without creating a new container/volume.
	callsBeforeRepeat := len(runner.calls)
	prov2, err := runUpOrVerify(context.Background(), runner, opts)
	if err != nil {
		t.Fatalf("repeat up failed: %v", err)
	}
	if !prov2.ReusedContainer {
		t.Fatalf("expected ReusedContainer=true on repeat run")
	}
	if prov2.MobileApp.TriggeredByRun {
		t.Fatalf("expected repeat run not to trigger a new build")
	}
	for _, c := range runner.calls[callsBeforeRepeat:] {
		if c.name == "docker" && len(c.args) > 0 && (c.args[0] == "run" || (c.args[0] == "volume" && c.args[1] == "create")) {
			t.Fatalf("repeat run should not recreate docker resources: %+v", c)
		}
	}

	// Verify provenance JSON file was written and parses cleanly.
	raw, err := os.ReadFile(provOut)
	if err != nil {
		t.Fatalf("reading written provenance: %v", err)
	}
	var parsed combinedProvenance
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("parsing written provenance: %v", err)
	}
	if parsed.ContainerName != "jenktui-smoke-ci" || parsed.VolumeName != "jenktui-smoke-ci-home" {
		t.Fatalf("unexpected written provenance: %+v", parsed)
	}
}

func TestTeardownRefusesUnownedResources(t *testing.T) {
	runner := &fakeRunner{
		handler: func(call recordedCall) (string, string, error) {
			if call.name == "docker" && len(call.args) >= 3 && call.args[0] == "inspect" {
				// Return a container missing jenktui.managed=true label.
				return `[{"Name":"/jenktui-smoke-bad","Config":{"Labels":{}},"State":{"Running":true}}]`, "", nil
			}
			return "", "should not reach remove", errors.New("unexpected remove")
		},
	}

	res, err := resolveResources("bad", defaultSmokePort)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = teardownOwnedResources(context.Background(), runner, res, &out)
	if err == nil || !strings.Contains(err.Error(), "missing required smoke ownership labels") {
		t.Fatalf("expected ownership refusal, got %v", err)
	}
	for _, c := range runner.calls {
		if c.name == "docker" && len(c.args) > 0 && (c.args[0] == "rm" || (c.args[0] == "volume" && c.args[1] == "rm")) {
			t.Fatalf("must not remove unowned resource: %+v", c)
		}
	}
}

func TestTeardownRemovesExactOwnedNamesOnly(t *testing.T) {
	var removedContainers, removedVolumes []string
	runner := &fakeRunner{
		handler: func(call recordedCall) (string, string, error) {
			switch {
			case call.name == "docker" && len(call.args) >= 3 && call.args[0] == "inspect":
				return `[{"Name":"/jenktui-smoke-test1","Config":{"Labels":{"jenktui.managed":"true","jenktui.purpose":"smoke","jenktui.smoke.id":"test1"}},"State":{"Running":true}}]`, "", nil
			case call.name == "docker" && len(call.args) == 3 && call.args[0] == "rm" && call.args[1] == "-f":
				removedContainers = append(removedContainers, call.args[2])
				return call.args[2] + "\n", "", nil
			case call.name == "docker" && len(call.args) == 3 && call.args[0] == "volume" && call.args[1] == "inspect":
				return `[{"Name":"jenktui-smoke-test1-home","Labels":{"jenktui.managed":"true","jenktui.purpose":"smoke","jenktui.smoke.id":"test1"}}]`, "", nil
			case call.name == "docker" && len(call.args) == 3 && call.args[0] == "volume" && call.args[1] == "rm":
				removedVolumes = append(removedVolumes, call.args[2])
				return call.args[2] + "\n", "", nil
			default:
				return "", fmt.Sprintf("unexpected call: %+v", call), errors.New("unexpected")
			}
		},
	}

	res, err := resolveResources("test1", defaultSmokePort)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := teardownOwnedResources(context.Background(), runner, res, &out); err != nil {
		t.Fatalf("teardown failed: %v", err)
	}
	if !slices.Equal(removedContainers, []string{"jenktui-smoke-test1"}) {
		t.Fatalf("removed containers = %v, want [jenktui-smoke-test1]", removedContainers)
	}
	if !slices.Equal(removedVolumes, []string{"jenktui-smoke-test1-home"}) {
		t.Fatalf("removed volumes = %v, want [jenktui-smoke-test1-home]", removedVolumes)
	}
}

func TestSyncPluginsIfNeeded(t *testing.T) {
	repoRoot := t.TempDir()
	pluginsPath := filepath.Join(repoRoot, pluginsRelPath)
	if err := os.MkdirAll(filepath.Dir(pluginsPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pluginsPath, []byte("# comment\ncloudbees-folder\nworkflow-aggregator\npipeline-rest-api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := resolveResources("sync", defaultSmokePort)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("up-to-date-image-skips-sync", func(t *testing.T) {
		runner := &fakeRunner{
			handler: func(call recordedCall) (string, string, error) {
				if call.name == "docker" && slices.Contains(call.args, "cat") {
					return "cloudbees-folder\nworkflow-aggregator\npipeline-rest-api\n", "", nil
				}
				return "", "unexpected sync", errors.New("unexpected")
			},
		}
		var out bytes.Buffer
		if err := syncPluginsIfNeeded(context.Background(), runner, res, defaultSmokeImage, repoRoot, &out); err != nil {
			t.Fatalf("syncPluginsIfNeeded failed: %v", err)
		}
		if len(runner.calls) != 1 {
			t.Fatalf("expected only baked plugins check, got %d calls", len(runner.calls))
		}
	})

	t.Run("stale-image-syncs-into-owned-volume", func(t *testing.T) {
		runner := &fakeRunner{
			handler: func(call recordedCall) (string, string, error) {
				if call.name == "docker" && slices.Contains(call.args, "cat") {
					return "pipeline-rest-api\nansicolor\n", "", nil
				}
				if call.name == "docker" && slices.Contains(call.args, "jenkins-plugin-cli") {
					joined := strings.Join(call.args, " ")
					if !strings.Contains(joined, "jenktui-smoke-sync-home:/var/jenkins_home") {
						return "", "wrong volume", errors.New("wrong volume")
					}
					if !strings.Contains(joined, pluginsPath+":/tmp/smoke-plugins.txt:ro") {
						return "", "wrong plugins file", errors.New("wrong plugins file")
					}
					return "Done\n", "", nil
				}
				return "", "unexpected call", errors.New("unexpected")
			},
		}
		var out bytes.Buffer
		if err := syncPluginsIfNeeded(context.Background(), runner, res, defaultSmokeImage, repoRoot, &out); err != nil {
			t.Fatalf("syncPluginsIfNeeded stale image failed: %v", err)
		}
		if len(runner.calls) != 2 {
			t.Fatalf("expected baked check + plugin sync, got %d calls", len(runner.calls))
		}
		if !strings.Contains(out.String(), "cloudbees-folder") {
			t.Fatalf("expected log naming missing plugin, got %q", out.String())
		}
	})
}

func TestUpRefusesStoppedContainerWithDifferentPort(t *testing.T) {
	repoRoot := t.TempDir()
	startCalled := false
	runner := &fakeRunner{
		handler: func(call recordedCall) (string, string, error) {
			switch {
			case call.name == "docker" && len(call.args) >= 2 && call.args[0] == "image" && call.args[1] == "inspect":
				return `[{"Id":"sha256:abc123","RepoTags":["docker-jenkins-lts:latest"]}]`, "", nil
			case call.name == "docker" && len(call.args) >= 3 && call.args[0] == "inspect":
				return `[{"Name":"/jenktui-smoke-stopped","Config":{"Image":"docker-jenkins-lts:latest","Labels":{"jenktui.managed":"true","jenktui.purpose":"smoke","jenktui.smoke.id":"stopped"}},"HostConfig":{"PortBindings":{"8080/tcp":[{"HostIp":"127.0.0.1","HostPort":"18081"}]}},"State":{"Running":false,"Status":"exited"},"NetworkSettings":{"Ports":{}}}]`, "", nil
			case call.name == "docker" && len(call.args) >= 1 && call.args[0] == "start":
				startCalled = true
				return "", "", nil
			default:
				return "", fmt.Sprintf("unexpected call: %+v", call), errors.New("unexpected")
			}
		},
	}

	var stdout, stderr bytes.Buffer
	_, err := runUpOrVerify(context.Background(), runner, upOptions{
		id:           "stopped",
		port:         18082,
		image:        defaultSmokeImage,
		timeout:      time.Minute,
		pollInterval: time.Second,
		repoRoot:     repoRoot,
		stdout:       &stdout,
		stderr:       &stderr,
	})
	if err == nil {
		t.Fatal("expected error when reusing stopped container bound to a different port")
	}
	if startCalled {
		t.Fatal("docker start must not be called when stopped container has a mismatched port")
	}
	if !strings.Contains(err.Error(), "go run ./dev/smoke down -id stopped") {
		t.Fatalf("error should include exact down command, got: %v", err)
	}
	if !strings.Contains(err.Error(), "-port 18081") {
		t.Fatalf("error should include matching -port hint, got: %v", err)
	}
}

func TestUpRefusesEmptyHostIP(t *testing.T) {
	for _, running := range []bool{false, true} {
		name := "stopped"
		stateJSON := `{"Running":false,"Status":"exited"}`
		netPortsJSON := `{}`
		if running {
			name = "running"
			stateJSON = `{"Running":true,"Status":"running"}`
			netPortsJSON = `{"8080/tcp":[{"HostIp":"","HostPort":"18080"}]}`
		}
		t.Run(name, func(t *testing.T) {
			startCalled := false
			runner := &fakeRunner{
				handler: func(call recordedCall) (string, string, error) {
					switch {
					case call.name == "docker" && len(call.args) >= 2 && call.args[0] == "image" && call.args[1] == "inspect":
						return `[{"Id":"sha256:abc123","RepoTags":["docker-jenkins-lts:latest"]}]`, "", nil
					case call.name == "docker" && len(call.args) >= 3 && call.args[0] == "inspect":
						return fmt.Sprintf(`[{"Name":"/jenktui-smoke-wild","Config":{"Image":"docker-jenkins-lts:latest","Labels":{"jenktui.managed":"true","jenktui.purpose":"smoke","jenktui.smoke.id":"wild"}},"HostConfig":{"PortBindings":{"8080/tcp":[{"HostIp":"","HostPort":"18080"}]}},"State":%s,"NetworkSettings":{"Ports":%s}}]`, stateJSON, netPortsJSON), "", nil
					case call.name == "docker" && len(call.args) >= 1 && call.args[0] == "start":
						startCalled = true
						return "", "", nil
					default:
						return "", fmt.Sprintf("unexpected call: %+v", call), errors.New("unexpected")
					}
				},
			}

			var stdout, stderr bytes.Buffer
			_, err := runUpOrVerify(context.Background(), runner, upOptions{
				id:           "wild",
				port:         18080,
				image:        defaultSmokeImage,
				timeout:      time.Minute,
				pollInterval: time.Second,
				repoRoot:     t.TempDir(),
				stdout:       &stdout,
				stderr:       &stderr,
			})
			if err == nil {
				t.Fatalf("expected error for empty HostIP (running=%t)", running)
			}
			if startCalled {
				t.Fatal("docker start must not be called when HostIP is empty")
			}
			if !strings.Contains(err.Error(), "127.0.0.1") || !strings.Contains(err.Error(), "go run ./dev/smoke down -id wild") {
				t.Fatalf("error should require 127.0.0.1 and include down hint, got: %v", err)
			}
		})
	}
}

func TestFailedUpKeepsResourcesAndPrintsDownHint(t *testing.T) {
	repoRoot := t.TempDir()
	noopPath := filepath.Join(repoRoot, noopSeedRelPath)
	if err := os.MkdirAll(filepath.Dir(noopPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noopPath, []byte("// noop\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, pluginsRelPath), []byte("cloudbees-folder\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rmCalled := false
	runner := &fakeRunner{}
	runner.handler = func(call recordedCall) (string, string, error) {
		switch call.name {
		case "docker":
			switch {
			case len(call.args) >= 2 && call.args[0] == "image" && call.args[1] == "inspect":
				return `[{"Id":"sha256:abc123","RepoTags":["docker-jenkins-lts:latest"]}]`, "", nil
			case len(call.args) >= 3 && call.args[0] == "inspect":
				if !slices.ContainsFunc(runner.calls, func(c recordedCall) bool { return slices.Contains(c.args, "-d") }) {
					return "", "Error: No such container", errors.New("exit 1")
				}
				return `[{"Image":"sha256:abc"}]`, "", nil
			case len(call.args) >= 2 && call.args[0] == "volume" && call.args[1] == "inspect":
				return "", "Error: No such volume", errors.New("exit 1")
			case len(call.args) >= 2 && call.args[0] == "volume" && call.args[1] == "create":
				return "jenktui-smoke-fail1-home\n", "", nil
			case len(call.args) >= 4 && call.args[0] == "run" && slices.Contains(call.args, "cat"):
				return "cloudbees-folder\n", "", nil
			case len(call.args) >= 1 && call.args[0] == "run":
				return "containerid123\n", "", nil
			case len(call.args) >= 1 && call.args[0] == "rm":
				rmCalled = true
				return "", "", nil
			}
		case "go":
			return "", "precondition failed (mobile-app-log): timed out\n", errors.New("exit status 1")
		}
		return "", fmt.Sprintf("unexpected call: %+v", call), errors.New("unexpected")
	}

	var stdout, stderr bytes.Buffer
	_, err := runUpOrVerify(context.Background(), runner, upOptions{
		id:           "fail1",
		port:         18083,
		image:        defaultSmokeImage,
		timeout:      time.Minute,
		pollInterval: time.Second,
		repoRoot:     repoRoot,
		stdout:       &stdout,
		stderr:       &stderr,
	})
	if err == nil {
		t.Fatal("expected failed up to return an error")
	}
	if rmCalled {
		t.Fatal("failed up must keep resources for inspection, not remove them")
	}
	if !strings.Contains(stderr.String(), "go run ./dev/smoke down -id fail1") {
		t.Fatalf("stderr should print exact down command for id fail1, got:\n%s", stderr.String())
	}
}
