package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/gojenkins"
	"github.com/atm1020/jenktui/src/jenkinshttp"
)

const (
	smokeMobileAppPath           = "DevTeam/Frontend/mobile-app"
	smokeMobileAppCanonicalURL   = "/job/DevTeam/job/Frontend/job/mobile-app"
	smokeBackendAPIServicePath   = "DevTeam/Backend/api-service"
	smokeTestsPath               = "QA/smoke-tests"
	smokeWebappBuildPath         = "DevTeam/Frontend/webapp-build"
	smokeQuickHealthCheckPath    = "quick-health-check"
	smokeLogHeavyPath            = "DevTeam/Backend/log-heavy-job"
	smokeTimestampFormatsLogPath = "DevTeam/Backend/timestamp-formats-log"
	smokeAllParamTypesPath       = "QA/all-param-types"
	smokeDynamicRefSummaryPath   = "Dynamic/dynamic-reference-summary"
	smokeArtifactGeneratorPath   = "DevTeam/Backend/artifact-generator"
	smokeLongRunningScanPath     = "Ops/Monitoring/long-running-scan"
	startupDemoMobileAppURLPath  = "/job/frontend/job/mobile-app"
	rootMobileAppURLPath         = "/job/mobile-app"
)

// smokeJobSpec defines the exact canonical job and required state for E2E smoke runs.
type smokeJobSpec struct {
	path           string
	requiredBuilds int
	expectedStages []string
	expectedLogs   []string
}

type smokeSelectedJob struct {
	def  jobDef
	spec smokeJobSpec
}

type smokeSelection struct {
	folders []folderDef
	jobs    []smokeSelectedJob
}

// smokeOptions configures smoke fixture preparation and verification.
type smokeOptions struct {
	baseURL       string
	user          string
	pass          string
	timeout       time.Duration
	pollInterval  time.Duration
	verifyOnly    bool
	provenanceOut string
	out           io.Writer
}

// preconditionError reports an explicit failed smoke readiness precondition.
type preconditionError struct {
	precondition string
	detail       string
	cause        error
}

func (e *preconditionError) Error() string {
	if e.cause != nil && e.detail != "" {
		return fmt.Sprintf("precondition failed (%s): %s: %v", e.precondition, e.detail, e.cause)
	}
	if e.detail != "" {
		return fmt.Sprintf("precondition failed (%s): %s", e.precondition, e.detail)
	}
	if e.cause != nil {
		return fmt.Sprintf("precondition failed (%s): %v", e.precondition, e.cause)
	}
	return fmt.Sprintf("precondition failed (%s)", e.precondition)
}

func (e *preconditionError) Unwrap() error {
	return e.cause
}

// smokeProvenance captures resolved Jenkins runtime and verified fixture details.
type smokeProvenance struct {
	PreparedAt        string               `json:"prepared_at"`
	JenkinsURL        string               `json:"jenkins_url"`
	JenkinsVersion    string               `json:"jenkins_version"`
	Plugins           []smokePluginInfo    `json:"plugins"`
	FixtureRevision   smokeFixtureRevision `json:"fixture_revision"`
	Folders           []string             `json:"folders"`
	MobileApp         smokeMobileAppState  `json:"mobile_app"`
	SmokeTests        smokeTestsJobState   `json:"smoke_tests"`
	WebappBuild       *smokeMobileAppState `json:"webapp_build,omitempty"`
	QuickHealthCheck  *smokeTestsJobState  `json:"quick_health_check,omitempty"`
	AllParamTypes     *smokeTestsJobState  `json:"all_param_types,omitempty"`
	DynamicRefSum     *smokeTestsJobState  `json:"dynamic_reference_summary,omitempty"`
	ArtifactGenerator *smokeMobileAppState `json:"artifact_generator,omitempty"`
	LongRunningScan   *smokeTestsJobState  `json:"long_running_scan,omitempty"`
}

type smokePluginInfo struct {
	ShortName string `json:"short_name"`
	Version   string `json:"version"`
	Active    bool   `json:"active"`
	Enabled   bool   `json:"enabled"`
}

type smokeFixtureRevision struct {
	Digest    string `json:"digest"`
	GitCommit string `json:"git_commit,omitempty"`
	GitDirty  bool   `json:"git_dirty,omitempty"`
}

type smokeMobileAppState struct {
	Path           string   `json:"path"`
	BuildNumber    int64    `json:"build_number"`
	Result         string   `json:"result"`
	Stages         []string `json:"stages"`
	TriggeredByRun bool     `json:"triggered_by_run"`
}

type smokeTestsJobState struct {
	Path       string `json:"path"`
	Buildable  bool   `json:"buildable"`
	BuildCount int    `json:"build_count"`
}

// smokeFixtureSpecs returns the minimal canonical job set needed for smoke runs.
func smokeFixtureSpecs() []smokeJobSpec {
	return []smokeJobSpec{
		{
			path:           smokeMobileAppPath,
			requiredBuilds: 1,
			expectedStages: []string{
				"Checkout",
				"Dependencies",
				"Lint",
				"Unit Tests",
				"Build iOS",
				"Build Android",
				"UI Tests",
				"Publish",
			},
			expectedLogs: []string{
				"Checking out source...",
				"Running unit tests...",
				"Uploading to TestFlight/Play Console...",
			},
		},
		{
			path:           smokeTestsPath,
			requiredBuilds: 0,
		},
		{
			path:           smokeBackendAPIServicePath,
			requiredBuilds: 0,
		},
		{
			path:           smokeWebappBuildPath,
			requiredBuilds: 2,
			expectedStages: []string{
				"Install",
				"Parallel Tests",
				"Unit",
				"Integration",
				"Lint",
				"Bundle",
			},
			expectedLogs: []string{
				"Installing dependencies...",
				"Running unit tests...",
				"Running integration tests...",
				"No linting errors found.",
				"Bundle size: 1.2MB",
			},
		},
		{
			path:           smokeQuickHealthCheckPath,
			requiredBuilds: 0,
		},
		{
			path:           smokeLogHeavyPath,
			requiredBuilds: 1,
			expectedStages: []string{
				"Generate Logs",
			},
			expectedLogs: []string{
				"Processing batch ",
			},
		},
		{
			path:           smokeTimestampFormatsLogPath,
			requiredBuilds: 1,
			expectedStages: []string{
				"ISO-8601 & RFC 3339",
				"Java, Python & Go Logs",
				"Short, Bracketed & Elapsed",
				"Syslog, CLF & Structured JSON",
				"Double-Timestamped (Timestamper + Tool)",
			},
			expectedLogs: []string{
				"2026-12-05T09:13:47Z INFO  [ci-runner] Starting build job #412",
				"Tomcat started on port 8080",
			},
		},
		{
			path:           smokeAllParamTypesPath,
			requiredBuilds: 0,
		},
		{
			path:           smokeDynamicRefSummaryPath,
			requiredBuilds: 0,
		},
		{
			path:           smokeArtifactGeneratorPath,
			requiredBuilds: 1,
			expectedStages: []string{
				"Build",
				"Generate Artifacts",
				"Archive",
			},
			expectedLogs: []string{
				"Artifacts archived successfully.",
			},
		},
		{
			path:           smokeLongRunningScanPath,
			requiredBuilds: 0,
		},
	}
}

// selectSmokeFixtures selects only the exact canonical jobs and required parent
// folders for smoke runs, reusing the catalog definitions in dev/seed without
// matching unrelated paths or triggering unnecessary historical builds.
func selectSmokeFixtures(folders []folderDef, jobs []jobDef) (smokeSelection, error) {
	specs := smokeFixtureSpecs()

	jobsByPath := make(map[string][]jobDef, len(jobs))
	for _, j := range jobs {
		p := jobPath(j)
		jobsByPath[p] = append(jobsByPath[p], j)
	}

	foldersByPath := make(map[string][]folderDef, len(folders))
	for _, f := range folders {
		p := folderPath(f)
		foldersByPath[p] = append(foldersByPath[p], f)
	}

	selectedJobs := make([]smokeSelectedJob, 0, len(specs))
	requiredFolderPaths := make([]string, 0, 4)
	seenFolder := make(map[string]bool)

	for _, spec := range specs {
		matches := jobsByPath[spec.path]
		switch len(matches) {
		case 0:
			return smokeSelection{}, fmt.Errorf("smoke fixture job %q not found in seed catalog", spec.path)
		case 1:
		default:
			return smokeSelection{}, fmt.Errorf("ambiguous smoke fixture job %q: found %d definitions in seed catalog", spec.path, len(matches))
		}

		cloned, err := cloneJobWithBuildCount(matches[0], spec.requiredBuilds)
		if err != nil {
			return smokeSelection{}, fmt.Errorf("preparing smoke fixture %q: %w", spec.path, err)
		}
		selectedJobs = append(selectedJobs, smokeSelectedJob{
			def:  cloned,
			spec: spec,
		})

		// Collect every ancestor folder in parent-before-child order.
		for depth := 1; depth <= len(cloned.parents); depth++ {
			fp := strings.Join(cloned.parents[:depth], "/")
			if !seenFolder[fp] {
				seenFolder[fp] = true
				requiredFolderPaths = append(requiredFolderPaths, fp)
			}
		}
	}

	selectedFolders := make([]folderDef, 0, len(requiredFolderPaths))
	for _, fp := range requiredFolderPaths {
		matches := foldersByPath[fp]
		switch len(matches) {
		case 0:
			return smokeSelection{}, fmt.Errorf("required smoke folder %q not found in seed catalog", fp)
		case 1:
		default:
			return smokeSelection{}, fmt.Errorf("ambiguous smoke folder %q: found %d definitions in seed catalog", fp, len(matches))
		}
		f := matches[0]
		selectedFolders = append(selectedFolders, folderDef{
			name:    f.name,
			parents: slices.Clone(f.parents),
		})
	}

	return smokeSelection{
		folders: selectedFolders,
		jobs:    selectedJobs,
	}, nil
}

func cloneJobWithBuildCount(j jobDef, count int) (jobDef, error) {
	if count < 0 {
		return jobDef{}, fmt.Errorf("negative build count %d", count)
	}
	out := jobDef{
		name:    j.name,
		parents: slices.Clone(j.parents),
		config:  j.config,
		desc:    j.desc,
	}
	if count == 0 {
		return out, nil
	}
	if len(j.builds) < count {
		return jobDef{}, fmt.Errorf("requested %d build(s), but catalog defines only %d", count, len(j.builds))
	}
	out.builds = make([]map[string]string, count)
	for i := range count {
		if j.builds[i] != nil {
			out.builds[i] = maps.Clone(j.builds[i])
		}
	}
	return out, nil
}

// smokeFixtureDigest computes a deterministic content digest over the selected
// smoke folders, job configs, and expected verification contract.
func smokeFixtureDigest(sel smokeSelection) string {
	h := sha256.New()
	for _, f := range sel.folders {
		fmt.Fprintf(h, "folder:%s\n", folderPath(f))
	}
	for _, j := range sel.jobs {
		fmt.Fprintf(h, "job:%s\nbuilds:%d\nconfig:\n%s\n", jobPath(j.def), j.spec.requiredBuilds, j.def.config)
		for _, stage := range j.spec.expectedStages {
			fmt.Fprintf(h, "stage:%s\n", stage)
		}
		for _, marker := range j.spec.expectedLogs {
			fmt.Fprintf(h, "log:%s\n", marker)
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func prepareSmokeFixtures(ctx context.Context, httpClient *http.Client, opts smokeOptions) (smokeProvenance, error) {
	if opts.out == nil {
		opts.out = io.Discard
	}
	if opts.timeout <= 0 {
		opts.timeout = 5 * time.Minute
	}
	if opts.pollInterval <= 0 {
		opts.pollInterval = 2 * time.Second
	}
	opts.baseURL = strings.TrimRight(opts.baseURL, "/")

	sel, err := selectSmokeFixtures(allFolders(), allJobs())
	if err != nil {
		return smokeProvenance{}, &preconditionError{
			precondition: "smoke-selection",
			cause:        err,
		}
	}

	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()

	fmt.Fprintf(opts.out, "Waiting for authenticated Jenkins readiness at %s (timeout %s)...\n", opts.baseURL, opts.timeout)
	jenkins, err := waitForAuthenticatedJenkins(ctx, httpClient, opts)
	if err != nil {
		return smokeProvenance{}, err
	}
	fmt.Fprintf(opts.out, "Authenticated as %q on Jenkins %s.\n", opts.user, jenkins.Version)

	if err := checkNoAmbiguousMobileApp(ctx, httpClient, jenkins, opts); err != nil {
		return smokeProvenance{}, err
	}

	triggeredByPath := make(map[string]bool)
	preTriggerByPath := make(map[string]int64)
	triggeredWebappBuild := false
	triggeredArtifactGenerator := false
	if !opts.verifyOnly {
		if err := seedFolderList(ctx, jenkins, sel.folders); err != nil {
			return smokeProvenance{}, &preconditionError{
				precondition: "smoke-folders",
				cause:        err,
			}
		}

		for _, selected := range sel.jobs {
			job, err := ensureSmokeJob(ctx, jenkins, selected.def, opts.out)
			if err != nil {
				return smokeProvenance{}, err
			}
			if selected.spec.requiredBuilds == 0 {
				continue
			}

			if selected.spec.requiredBuilds > 1 {
				triggered, err := ensureAdditionalSmokeBuilds(ctx, httpClient, job, selected.spec, opts)
				if err != nil {
					return smokeProvenance{}, err
				}
				if selected.spec.path == smokeWebappBuildPath && triggered {
					triggeredWebappBuild = true
				}
				continue
			}

			triggered, priorBuild, err := ensureRequiredSmokeBuild(ctx, httpClient, job, selected.spec, opts)
			if err != nil {
				return smokeProvenance{}, err
			}
			triggeredByPath[selected.spec.path] = triggered
			preTriggerByPath[selected.spec.path] = priorBuild
			if selected.spec.path == smokeArtifactGeneratorPath && triggered {
				triggeredArtifactGenerator = true
			}
		}
	}

	prov, err := waitAndVerifySmokeFixtures(ctx, httpClient, jenkins, sel, opts, triggeredByPath, preTriggerByPath, triggeredWebappBuild, triggeredArtifactGenerator)
	if err != nil {
		return smokeProvenance{}, err
	}

	if opts.provenanceOut != "" {
		if err := writeJSONFile(opts.provenanceOut, prov); err != nil {
			return smokeProvenance{}, fmt.Errorf("writing provenance to %s: %w", opts.provenanceOut, err)
		}
	}
	return prov, nil
}

func waitForAuthenticatedJenkins(ctx context.Context, httpClient *http.Client, opts smokeOptions) (*gojenkins.Jenkins, error) {
	var lastErr error
	for {
		jenkins, err := checkAuthenticatedJenkins(ctx, httpClient, opts)
		if err == nil {
			return jenkins, nil
		}
		if lastErr == nil || ctx.Err() == nil {
			lastErr = err
		}

		if err := sleepWithContext(ctx, opts.pollInterval); err != nil {
			return nil, &preconditionError{
				precondition: "jenkins-auth-readiness",
				detail:       fmt.Sprintf("timed out after %s waiting for authenticated Jenkins at %s", opts.timeout, opts.baseURL),
				cause:        lastErr,
			}
		}
	}
}

func checkAuthenticatedJenkins(ctx context.Context, httpClient *http.Client, opts smokeOptions) (*gojenkins.Jenkins, error) {
	jenkins := gojenkins.CreateJenkins(httpClient, opts.baseURL, opts.user, opts.pass)
	if _, err := jenkins.Init(ctx); err != nil {
		if explained, ok := jenkinshttp.Explain(err); ok {
			return nil, errors.New(explained)
		}
		return nil, err
	}
	if strings.TrimSpace(jenkins.Version) == "" {
		return nil, errors.New("jenkins responded without X-Jenkins version header")
	}

	status, body, err := doAuthenticatedGET(ctx, httpClient, opts.baseURL+"/whoAmI/api/json", opts.user, opts.pass)
	if err != nil {
		return nil, fmt.Errorf("checking /whoAmI/api/json: %w", err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("/whoAmI/api/json returned HTTP %d", status)
	}

	var who struct {
		Anonymous     bool   `json:"anonymous"`
		Authenticated bool   `json:"authenticated"`
		Name          string `json:"name"`
	}
	if err := json.Unmarshal(body, &who); err != nil {
		return nil, fmt.Errorf("decoding /whoAmI/api/json: %w", err)
	}
	if !who.Authenticated || who.Anonymous {
		return nil, fmt.Errorf("jenkins did not authenticate user %q (authenticated=%t, anonymous=%t)", opts.user, who.Authenticated, who.Anonymous)
	}
	if opts.user != "" && who.Name != opts.user {
		return nil, fmt.Errorf("jenkins authenticated as %q, expected %q", who.Name, opts.user)
	}
	return jenkins, nil
}

func checkNoAmbiguousMobileApp(ctx context.Context, httpClient *http.Client, jenkins *gojenkins.Jenkins, opts smokeOptions) error {
	// Probe the exact startup-created demo job path and root-level path directly.
	for _, forbidden := range []struct {
		urlPath string
		label   string
	}{
		{startupDemoMobileAppURLPath, "frontend/mobile-app"},
		{rootMobileAppURLPath, "mobile-app"},
	} {
		status, _, err := doAuthenticatedGET(ctx, httpClient, opts.baseURL+forbidden.urlPath+"/api/json", opts.user, opts.pass)
		if err != nil {
			return &preconditionError{
				precondition: "mobile-app-unambiguous",
				detail:       fmt.Sprintf("checking unrelated path %q", forbidden.label),
				cause:        err,
			}
		}
		if status == http.StatusOK {
			return &preconditionError{
				precondition: "mobile-app-unambiguous",
				detail:       fmt.Sprintf("unrelated job %q exists and causes ambiguous mobile-app selection; only %s is permitted", forbidden.label, smokeMobileAppPath),
			}
		}
		if status != http.StatusNotFound {
			return &preconditionError{
				precondition: "mobile-app-unambiguous",
				detail:       fmt.Sprintf("unexpected HTTP %d probing unrelated path %q", status, forbidden.label),
			}
		}
	}

	if jenkins.IsVersionGreaterOrEqual("2.492") {
		searchResp, err := jenkins.GlobalSearch(ctx, "mobile-app")
		if err != nil {
			return &preconditionError{
				precondition: "mobile-app-unambiguous",
				detail:       "querying Jenkins global search for \"mobile-app\"",
				cause:        err,
			}
		}
		for _, s := range searchResp.Suggestions {
			if s == nil {
				continue
			}
			norm := normalizeJenkinsJobURL(opts.baseURL, s.URL)
			if norm == "" || norm == smokeMobileAppCanonicalURL {
				continue
			}
			if strings.HasPrefix(norm, "/job/") || strings.EqualFold(s.Group, "Items") {
				return &preconditionError{
					precondition: "mobile-app-unambiguous",
					detail:       fmt.Sprintf("unrelated Jenkins item %q (%s) matches \"mobile-app\"; only %s is permitted", norm, s.Name, smokeMobileAppPath),
				}
			}
		}
	}

	return nil
}

func normalizeJenkinsJobURL(baseURL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if trimmed, ok := strings.CutPrefix(raw, baseURL); ok {
		raw = trimmed
	} else if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		raw = u.Path
	}
	if idx := strings.IndexAny(raw, "?#"); idx >= 0 {
		raw = raw[:idx]
	}
	raw = strings.TrimRight(raw, "/")
	if raw != "" && !strings.HasPrefix(raw, "/") {
		raw = "/" + raw
	}
	return raw
}

func ensureSmokeJob(ctx context.Context, jenkins *gojenkins.Jenkins, def jobDef, out io.Writer) (*gojenkins.Job, error) {
	path := jobPath(def)
	precond := "mobile-app-job"
	switch path {
	case smokeTestsPath:
		precond = "smoke-tests-job"
	case smokeBackendAPIServicePath:
		precond = "backend-api-service-job"
	case smokeWebappBuildPath:
		precond = "webapp-build-job"
	case smokeQuickHealthCheckPath:
		precond = "quick-health-check-job"
	case smokeAllParamTypesPath:
		precond = "all-param-types-job"
	case smokeDynamicRefSummaryPath:
		precond = "dynamic-reference-summary-job"
	}

	job, err := jenkins.GetJob(ctx, def.name, slices.Clone(def.parents)...)
	if err == nil {
		fmt.Fprintf(out, "Updating existing smoke job: %s\n", path)
		if err := job.UpdateConfig(ctx, def.config); err != nil {
			return nil, &preconditionError{
				precondition: precond,
				detail:       fmt.Sprintf("updating config for %s", path),
				cause:        err,
			}
		}
		return job, nil
	}

	fmt.Fprintf(out, "Creating smoke job: %s\n", path)
	if len(def.parents) > 0 {
		job, err = jenkins.CreateJobInFolder(ctx, def.config, def.name, slices.Clone(def.parents)...)
	} else {
		job, err = jenkins.CreateJob(ctx, def.config, def.name)
	}
	if err != nil {
		// Re-fetch in case Jenkins returned a non-JSON redirect on create.
		job, lookupErr := jenkins.GetJob(ctx, def.name, slices.Clone(def.parents)...)
		if lookupErr != nil {
			return nil, &preconditionError{
				precondition: precond,
				detail:       fmt.Sprintf("creating job %s", path),
				cause:        err,
			}
		}
		return job, nil
	}
	return job, nil
}

type mobileAppCheckOutcome int

const (
	// mobileAppReady indicates a verified completed SUCCESS build with expected stages and log markers.
	mobileAppReady mobileAppCheckOutcome = iota
	// mobileAppPending indicates a build is queued, in progress, or not yet visible after a trigger.
	mobileAppPending
	// mobileAppTransientError indicates a retryable Jenkins/HTTP/network error that must never trigger a build.
	mobileAppTransientError
	// mobileAppNeedsBuild indicates no build exists, a build finished non-SUCCESS, or a completed build failed content checks.
	mobileAppNeedsBuild
)

// ensureRequiredSmokeBuild schedules a single build only when no verified
// completed build exists, no build is already queued or running, and no
// transient Jenkins error prevented inspecting the existing build.
func ensureRequiredSmokeBuild(
	ctx context.Context,
	httpClient *http.Client,
	job *gojenkins.Job,
	spec smokeJobSpec,
	opts smokeOptions,
) (bool, int64, error) {
	var lastPollErr error
	for {
		if _, err := job.Poll(ctx); err == nil {
			break
		} else {
			if lastPollErr == nil || ctx.Err() == nil {
				lastPollErr = err
			}
			if sleepErr := sleepWithContext(ctx, opts.pollInterval); sleepErr != nil {
				return false, 0, &preconditionError{
					precondition: "mobile-app-job",
					detail:       fmt.Sprintf("timed out after %s polling %s", opts.timeout, spec.path),
					cause:        lastPollErr,
				}
			}
		}
	}

	state, outcome, verifyErr := verifyMobileAppState(ctx, httpClient, job, spec, opts, 0, false)
	switch outcome {
	case mobileAppReady:
		fmt.Fprintf(opts.out, "Reusing verified completed build #%d for %s.\n", state.BuildNumber, spec.path)
		return false, 0, nil
	case mobileAppPending:
		fmt.Fprintf(opts.out, "Build already queued or in progress for %s; waiting without enqueuing another.\n", spec.path)
		return false, 0, nil
	case mobileAppTransientError:
		fmt.Fprintf(opts.out, "Transient error checking %s (%v); retrying verification without enqueuing a build.\n", spec.path, verifyErr)
		return false, 0, nil
	}

	var preTriggerBuild int64
	if job.Raw != nil {
		preTriggerBuild = job.Raw.LastBuild.Number
	}

	fmt.Fprintf(opts.out, "Triggering 1 build for %s...\n", spec.path)
	if _, err := job.InvokeSimple(ctx, map[string]string{}); err != nil {
		return false, 0, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("triggering build for %s", spec.path),
			cause:        err,
		}
	}
	return true, preTriggerBuild, nil
}

func ensureAdditionalSmokeBuilds(
	ctx context.Context,
	httpClient *http.Client,
	job *gojenkins.Job,
	spec smokeJobSpec,
	opts smokeOptions,
) (bool, error) {
	if _, err := job.Poll(ctx); err != nil {
		return false, &preconditionError{
			precondition: "webapp-build-job",
			detail:       fmt.Sprintf("polling %s", spec.path),
			cause:        err,
		}
	}
	ids, err := job.GetAllBuildIds(ctx)
	if err != nil {
		return false, &preconditionError{
			precondition: "webapp-build-completed-build",
			detail:       fmt.Sprintf("listing builds for %s", spec.path),
			cause:        err,
		}
	}
	haveCompleted := 0
	inFlight := job.Raw != nil && job.Raw.InQueue
	for _, id := range ids {
		build, err := job.GetBuild(ctx, id.Number)
		if err != nil {
			fmt.Fprintf(opts.out, "Transient error inspecting build #%d for %s (%v); retrying verification without enqueuing a build.\n", id.Number, spec.path, err)
			return false, nil
		}
		if build.IsRunning(ctx) {
			inFlight = true
			continue
		}
		if build.GetResult() == "SUCCESS" {
			haveCompleted++
		}
	}
	missing := spec.requiredBuilds - haveCompleted
	if missing <= 0 {
		fmt.Fprintf(opts.out, "Reusing %d verified completed build(s) for %s.\n", haveCompleted, spec.path)
		return false, nil
	}
	if inFlight {
		fmt.Fprintf(opts.out, "Build already queued or in progress for %s (%d/%d complete); waiting without enqueuing another.\n", spec.path, haveCompleted, spec.requiredBuilds)
		return false, nil
	}
	fmt.Fprintf(opts.out, "Triggering build %d/%d for %s...\n", haveCompleted+1, spec.requiredBuilds, spec.path)
	if _, err := job.InvokeSimple(ctx, map[string]string{}); err != nil {
		return false, &preconditionError{
			precondition: "webapp-build-completed-build",
			detail:       fmt.Sprintf("triggering build for %s", spec.path),
			cause:        err,
		}
	}
	return true, nil
}

func waitAndVerifySmokeFixtures(
	ctx context.Context,
	httpClient *http.Client,
	jenkins *gojenkins.Jenkins,
	sel smokeSelection,
	opts smokeOptions,
	triggeredByPath map[string]bool,
	preTriggerByPath map[string]int64,
	triggeredWebappBuild bool,
	triggeredArtifactGenerator bool,
) (smokeProvenance, error) {
	// Verify required folders exist at exact canonical paths.
	folderPaths := make([]string, 0, len(sel.folders))
	for _, f := range sel.folders {
		fp := folderPath(f)
		folderPaths = append(folderPaths, fp)
		if _, err := jenkins.GetFolder(ctx, f.name, slices.Clone(f.parents)...); err != nil {
			return smokeProvenance{}, &preconditionError{
				precondition: "smoke-folders",
				detail:       fmt.Sprintf("required folder %q is missing", fp),
				cause:        err,
			}
		}
	}

	if err := checkNoAmbiguousMobileApp(ctx, httpClient, jenkins, opts); err != nil {
		return smokeProvenance{}, err
	}

	var (
		mobileState      smokeMobileAppState
		smokeJobState    smokeTestsJobState
		healthJobState   *smokeTestsJobState
		allParamJobState *smokeTestsJobState
		dynRefJobState   *smokeTestsJobState
		longScanState    *smokeTestsJobState
		webappState      *smokeMobileAppState
		artifactState    *smokeMobileAppState
	)
	for _, selected := range sel.jobs {
		switch selected.spec.path {
		case smokeTestsPath:
			state, err := verifySmokeTestsJob(ctx, jenkins, selected.def)
			if err != nil {
				return smokeProvenance{}, err
			}
			smokeJobState = state
		case smokeBackendAPIServicePath:
			if backendJob, err := jenkins.GetJob(ctx, selected.def.name, slices.Clone(selected.def.parents)...); err != nil {
				return smokeProvenance{}, &preconditionError{
					precondition: "backend-api-service-job",
					detail:       fmt.Sprintf("required job %q is missing", smokeBackendAPIServicePath),
					cause:        err,
				}
			} else if !backendJob.Raw.Buildable {
				return smokeProvenance{}, &preconditionError{
					precondition: "backend-api-service-job",
					detail:       fmt.Sprintf("required job %q is not buildable (disabled)", smokeBackendAPIServicePath),
				}
			}
		case smokeQuickHealthCheckPath:
			state, err := verifyEmptySmokeJob(ctx, jenkins, selected.def, smokeQuickHealthCheckPath, "quick-health-check-job")
			if err != nil {
				return smokeProvenance{}, err
			}
			healthJobState = &state
		case smokeAllParamTypesPath:
			state, err := verifyBuildableSmokeJob(ctx, jenkins, selected.def, smokeAllParamTypesPath, "all-param-types-job")
			if err != nil {
				return smokeProvenance{}, err
			}
			allParamJobState = &state
		case smokeDynamicRefSummaryPath:
			state, err := verifyBuildableSmokeJob(ctx, jenkins, selected.def, smokeDynamicRefSummaryPath, "dynamic-reference-summary-job")
			if err != nil {
				return smokeProvenance{}, err
			}
			dynRefJobState = &state
		case smokeLongRunningScanPath:
			state, err := verifyIdleSmokeJob(ctx, jenkins, selected.def, smokeLongRunningScanPath, "long-running-scan-job", true)
			if err != nil {
				return smokeProvenance{}, err
			}
			longScanState = &state
		case smokeWebappBuildPath:
			state, err := waitAndVerifyMultiBuildJob(ctx, httpClient, jenkins, selected.def, selected.spec, opts, triggeredWebappBuild)
			if err != nil {
				return smokeProvenance{}, err
			}
			webappState = &state
		case smokeArtifactGeneratorPath:
			state, err := waitAndVerifyMultiBuildJob(ctx, httpClient, jenkins, selected.def, selected.spec, opts, triggeredArtifactGenerator)
			if err != nil {
				return smokeProvenance{}, err
			}
			artifactState = &state
		default:
			state, err := waitForRequiredSmokeJob(
				ctx,
				httpClient,
				jenkins,
				selected,
				opts,
				triggeredByPath[selected.spec.path],
				preTriggerByPath[selected.spec.path],
			)
			if err != nil {
				return smokeProvenance{}, err
			}
			if selected.spec.path == smokeMobileAppPath {
				mobileState = state
			}
		}
	}

	plugins, err := collectJenkinsPlugins(ctx, jenkins)
	if err != nil {
		return smokeProvenance{}, &preconditionError{
			precondition: "jenkins-plugins",
			detail:       "querying installed Jenkins plugins",
			cause:        err,
		}
	}

	gitCommit, gitDirty := detectGitRevision(ctx)

	return smokeProvenance{
		PreparedAt:     time.Now().UTC().Format(time.RFC3339),
		JenkinsURL:     opts.baseURL,
		JenkinsVersion: jenkins.Version,
		Plugins:        plugins,
		FixtureRevision: smokeFixtureRevision{
			Digest:    smokeFixtureDigest(sel),
			GitCommit: gitCommit,
			GitDirty:  gitDirty,
		},
		Folders:           folderPaths,
		MobileApp:         mobileState,
		SmokeTests:        smokeJobState,
		WebappBuild:       webappState,
		QuickHealthCheck:  healthJobState,
		AllParamTypes:     allParamJobState,
		DynamicRefSum:     dynRefJobState,
		ArtifactGenerator: artifactState,
		LongRunningScan:   longScanState,
	}, nil
}

func waitForRequiredSmokeJob(
	ctx context.Context,
	httpClient *http.Client,
	jenkins *gojenkins.Jenkins,
	selected smokeSelectedJob,
	opts smokeOptions,
	triggered bool,
	preTriggerBuildNum int64,
) (smokeMobileAppState, error) {
	precondPrefix := "mobile-app"
	if selected.spec.path != smokeMobileAppPath {
		precondPrefix = selected.def.name
	}
	job, err := jenkins.GetJob(ctx, selected.def.name, slices.Clone(selected.def.parents)...)
	if err != nil {
		return smokeMobileAppState{}, &preconditionError{
			precondition: precondPrefix + "-job",
			detail:       fmt.Sprintf("required job %q is missing", selected.spec.path),
			cause:        err,
		}
	}
	if !job.Raw.Buildable {
		return smokeMobileAppState{}, &preconditionError{
			precondition: precondPrefix + "-job",
			detail:       fmt.Sprintf("required job %q is not buildable (disabled)", selected.spec.path),
		}
	}

	var lastVerifyErr error
	for {
		if _, err := job.Poll(ctx); err != nil {
			if ctx.Err() != nil && lastVerifyErr != nil {
				return smokeMobileAppState{}, &preconditionError{
					precondition: extractPrecondition(lastVerifyErr, precondPrefix+"-completed-build"),
					detail:       fmt.Sprintf("timed out after %s: %v", opts.timeout, lastVerifyErr),
				}
			}
			pollErr := &preconditionError{
				precondition: precondPrefix + "-job",
				detail:       fmt.Sprintf("polling %s", selected.spec.path),
				cause:        err,
			}
			if lastVerifyErr == nil || ctx.Err() == nil {
				lastVerifyErr = pollErr
			}
			if sleepErr := sleepWithContext(ctx, opts.pollInterval); sleepErr != nil {
				return smokeMobileAppState{}, &preconditionError{
					precondition: extractPrecondition(lastVerifyErr, precondPrefix+"-job"),
					detail:       fmt.Sprintf("timed out after %s: %v", opts.timeout, lastVerifyErr),
				}
			}
			continue
		}

		state, outcome, verifyErr := verifyMobileAppState(
			ctx,
			httpClient,
			job,
			selected.spec,
			opts,
			preTriggerBuildNum,
			triggered,
		)
		if outcome == mobileAppReady {
			state.TriggeredByRun = triggered
			return state, nil
		}
		if ctx.Err() != nil && lastVerifyErr != nil {
			return smokeMobileAppState{}, &preconditionError{
				precondition: extractPrecondition(lastVerifyErr, precondPrefix+"-completed-build"),
				detail:       fmt.Sprintf("timed out after %s: %v", opts.timeout, lastVerifyErr),
			}
		}

		retryable := outcome == mobileAppTransientError || (outcome == mobileAppPending && !opts.verifyOnly)
		if !retryable {
			return smokeMobileAppState{}, verifyErr
		}
		if lastVerifyErr == nil || ctx.Err() == nil {
			lastVerifyErr = verifyErr
		}

		if err := sleepWithContext(ctx, opts.pollInterval); err != nil {
			return smokeMobileAppState{}, &preconditionError{
				precondition: extractPrecondition(lastVerifyErr, precondPrefix+"-completed-build"),
				detail:       fmt.Sprintf("timed out after %s: %v", opts.timeout, lastVerifyErr),
			}
		}
	}
}

func waitAndVerifyMultiBuildJob(
	ctx context.Context,
	httpClient *http.Client,
	jenkins *gojenkins.Jenkins,
	def jobDef,
	spec smokeJobSpec,
	opts smokeOptions,
	triggered bool,
) (smokeMobileAppState, error) {
	job, err := jenkins.GetJob(ctx, def.name, slices.Clone(def.parents)...)
	if err != nil {
		return smokeMobileAppState{}, &preconditionError{
			precondition: "webapp-build-job",
			detail:       fmt.Sprintf("required job %q is missing", spec.path),
			cause:        err,
		}
	}
	if !job.Raw.Buildable {
		return smokeMobileAppState{}, &preconditionError{
			precondition: "webapp-build-job",
			detail:       fmt.Sprintf("required job %q is not buildable (disabled)", spec.path),
		}
	}

	var lastVerifyErr error
	for {
		if _, err := job.Poll(ctx); err != nil {
			if ctx.Err() != nil && lastVerifyErr != nil {
				return smokeMobileAppState{}, lastVerifyErr
			}
			lastVerifyErr = &preconditionError{
				precondition: "webapp-build-job",
				detail:       fmt.Sprintf("polling %s", spec.path),
				cause:        err,
			}
			if sleepErr := sleepWithContext(ctx, opts.pollInterval); sleepErr != nil {
				return smokeMobileAppState{}, lastVerifyErr
			}
			continue
		}

		ids, err := job.GetAllBuildIds(ctx)
		if err != nil {
			lastVerifyErr = &preconditionError{
				precondition: "webapp-build-completed-build",
				detail:       fmt.Sprintf("listing builds for %s", spec.path),
				cause:        err,
			}
		} else {
			completedSuccess := 0
			inFlight := job.Raw != nil && job.Raw.InQueue
			var buildErr error
			for _, id := range ids {
				b, berr := job.GetBuild(ctx, id.Number)
				if berr != nil {
					buildErr = berr
					break
				}
				if b.IsRunning(ctx) {
					inFlight = true
					continue
				}
				if b.GetResult() == "SUCCESS" {
					completedSuccess++
				}
			}
			if buildErr != nil {
				lastVerifyErr = &preconditionError{
					precondition: "webapp-build-completed-build",
					detail:       fmt.Sprintf("inspecting builds for %s", spec.path),
					cause:        buildErr,
				}
			} else if completedSuccess >= spec.requiredBuilds && !inFlight {
				state, outcome, verifyErr := verifyMobileAppState(ctx, httpClient, job, spec, opts, 0, false)
				if outcome == mobileAppReady {
					state.TriggeredByRun = triggered
					return state, nil
				}
				lastVerifyErr = verifyErr
				if outcome != mobileAppTransientError && outcome != mobileAppPending {
					return smokeMobileAppState{}, verifyErr
				}
			} else if opts.verifyOnly && !inFlight {
				return smokeMobileAppState{}, &preconditionError{
					precondition: "webapp-build-completed-build",
					detail:       fmt.Sprintf("%s has %d completed SUCCESS build(s), need %d", spec.path, completedSuccess, spec.requiredBuilds),
				}
			} else if !opts.verifyOnly && !inFlight {
				fmt.Fprintf(opts.out, "Triggering build %d/%d for %s...\n", completedSuccess+1, spec.requiredBuilds, spec.path)
				if _, trigErr := job.InvokeSimple(ctx, map[string]string{}); trigErr != nil {
					return smokeMobileAppState{}, &preconditionError{
						precondition: "webapp-build-completed-build",
						detail:       fmt.Sprintf("triggering build for %s", spec.path),
						cause:        trigErr,
					}
				}
				triggered = true
				lastVerifyErr = &preconditionError{
					precondition: "webapp-build-completed-build",
					detail:       fmt.Sprintf("%s waiting for %d/%d completed SUCCESS builds (inFlight=true)", spec.path, completedSuccess, spec.requiredBuilds),
				}
			} else {
				lastVerifyErr = &preconditionError{
					precondition: "webapp-build-completed-build",
					detail:       fmt.Sprintf("%s waiting for %d/%d completed SUCCESS builds (inFlight=%t)", spec.path, completedSuccess, spec.requiredBuilds, inFlight),
				}
			}
		}

		if err := sleepWithContext(ctx, opts.pollInterval); err != nil {
			return smokeMobileAppState{}, lastVerifyErr
		}
	}
}

func verifySmokeTestsJob(ctx context.Context, jenkins *gojenkins.Jenkins, def jobDef) (smokeTestsJobState, error) {
	return verifyEmptySmokeJob(ctx, jenkins, def, smokeTestsPath, "smoke-tests-job")
}

func verifyEmptySmokeJob(ctx context.Context, jenkins *gojenkins.Jenkins, def jobDef, path, precond string) (smokeTestsJobState, error) {
	return verifyIdleSmokeJob(ctx, jenkins, def, path, precond, false)
}

func verifyIdleSmokeJob(ctx context.Context, jenkins *gojenkins.Jenkins, def jobDef, path, precond string, allowHistoricalBuilds bool) (smokeTestsJobState, error) {
	job, err := jenkins.GetJob(ctx, def.name, slices.Clone(def.parents)...)
	if err != nil {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("required job %q is missing", path),
			cause:        err,
		}
	}
	if !job.Raw.Buildable {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("required job %q is not buildable (disabled)", path),
		}
	}
	if job.Raw.InQueue {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("required job %q unexpectedly has a queued build", path),
		}
	}
	builds, err := job.GetAllBuildIds(ctx)
	if err != nil {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("listing builds for %s", path),
			cause:        err,
		}
	}
	if !allowHistoricalBuilds && len(builds) > 0 {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail: fmt.Sprintf(
				"required job %q has %d unnecessary historical build(s); expected 0 (once %s has a build, up and verify fail on purpose until you reset disposable storage with `down` then `up`, or `up -fresh`)",
				path,
				len(builds),
				path,
			),
		}
	}
	if allowHistoricalBuilds {
		for _, b := range builds {
			build, err := job.GetBuild(ctx, b.Number)
			if err != nil {
				return smokeTestsJobState{}, &preconditionError{
					precondition: precond,
					detail:       fmt.Sprintf("reading build #%d for %s", b.Number, path),
					cause:        err,
				}
			}
			if build.Raw.Building {
				return smokeTestsJobState{}, &preconditionError{
					precondition: precond,
					detail:       fmt.Sprintf("required job %q unexpectedly has a running build (#%d)", path, b.Number),
				}
			}
		}
	}
	return smokeTestsJobState{
		Path:       path,
		Buildable:  true,
		BuildCount: len(builds),
	}, nil
}

// verifyBuildableSmokeJob verifies that a parameterized fixture job exists and
// is buildable without failing if earlier scenarios already triggered builds.
func verifyBuildableSmokeJob(ctx context.Context, jenkins *gojenkins.Jenkins, def jobDef, path, precond string) (smokeTestsJobState, error) {
	job, err := jenkins.GetJob(ctx, def.name, slices.Clone(def.parents)...)
	if err != nil {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("required job %q is missing", path),
			cause:        err,
		}
	}
	if !job.Raw.Buildable {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("required job %q is not buildable (disabled)", path),
		}
	}
	builds, err := job.GetAllBuildIds(ctx)
	if err != nil {
		return smokeTestsJobState{}, &preconditionError{
			precondition: precond,
			detail:       fmt.Sprintf("listing builds for %s", path),
			cause:        err,
		}
	}
	return smokeTestsJobState{
		Path:       path,
		Buildable:  true,
		BuildCount: len(builds),
	}, nil
}

// verifyMobileAppState verifies the real Jenkins state for DevTeam/Frontend/mobile-app:
// a completed SUCCESS build (never merely queued or running), all expected wfapi
// stages, and expected console log markers.
func verifyMobileAppState(
	ctx context.Context,
	httpClient *http.Client,
	job *gojenkins.Job,
	spec smokeJobSpec,
	opts smokeOptions,
	preTriggerBuildNum int64,
	awaitNewBuild bool,
) (smokeMobileAppState, mobileAppCheckOutcome, error) {
	var lastNum int64
	if job.Raw != nil {
		lastNum = job.Raw.LastBuild.Number
	}

	if lastNum == 0 {
		if job.Raw != nil && job.Raw.InQueue {
			return smokeMobileAppState{}, mobileAppPending, &preconditionError{
				precondition: "mobile-app-completed-build",
				detail:       fmt.Sprintf("%s has only a queued build; a queued build is not sufficient", spec.path),
			}
		}
		if awaitNewBuild {
			return smokeMobileAppState{}, mobileAppPending, &preconditionError{
				precondition: "mobile-app-completed-build",
				detail:       fmt.Sprintf("%s has no build visible yet after trigger (waiting for build > #%d, inQueue=false)", spec.path, preTriggerBuildNum),
			}
		}
		return smokeMobileAppState{}, mobileAppNeedsBuild, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("%s has no completed build yet", spec.path),
		}
	}

	if awaitNewBuild && lastNum <= preTriggerBuildNum {
		stateDesc := fmt.Sprintf("last observed build #%d", lastNum)
		if b, err := job.GetLastBuild(ctx); err == nil {
			if b.IsRunning(ctx) {
				stateDesc = fmt.Sprintf("last observed build #%d still in progress", lastNum)
			} else {
				stateDesc = fmt.Sprintf("last observed build #%d result=%q", lastNum, b.GetResult())
			}
		}
		inQueue := job.Raw != nil && job.Raw.InQueue
		if inQueue {
			return smokeMobileAppState{}, mobileAppPending, &preconditionError{
				precondition: "mobile-app-completed-build",
				detail:       fmt.Sprintf("%s build is queued (waiting for build > #%d; %s); a queued build is not sufficient", spec.path, preTriggerBuildNum, stateDesc),
			}
		}
		return smokeMobileAppState{}, mobileAppPending, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("%s waiting for new build > #%d (%s, inQueue=false)", spec.path, preTriggerBuildNum, stateDesc),
		}
	}

	lastBuild, lastErr := job.GetLastBuild(ctx)
	if lastErr != nil {
		return smokeMobileAppState{}, mobileAppTransientError, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("fetching build #%d for %s", lastNum, spec.path),
			cause:        lastErr,
		}
	}

	buildNum := lastBuild.GetBuildNumber()
	if lastBuild.IsRunning(ctx) {
		return smokeMobileAppState{}, mobileAppPending, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("%s build #%d is still in progress", spec.path, buildNum),
		}
	}
	if job.Raw.InQueue && lastBuild.GetResult() != "SUCCESS" && !awaitNewBuild {
		return smokeMobileAppState{}, mobileAppPending, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("%s build is queued (previous build #%d result=%q); a queued build is not sufficient", spec.path, buildNum, lastBuild.GetResult()),
		}
	}
	if result := lastBuild.GetResult(); result != "SUCCESS" {
		return smokeMobileAppState{}, mobileAppNeedsBuild, &preconditionError{
			precondition: "mobile-app-completed-build",
			detail:       fmt.Sprintf("%s build #%d completed with result %q, want SUCCESS", spec.path, buildNum, result),
		}
	}

	// Verify wfapi pipeline stage data on the completed build.
	run, err := job.GetPipelineRun(ctx, strconv.FormatInt(buildNum, 10))
	if err != nil {
		return smokeMobileAppState{}, mobileAppTransientError, &preconditionError{
			precondition: "mobile-app-stages",
			detail:       fmt.Sprintf("fetching wfapi stage data for %s #%d", spec.path, buildNum),
			cause:        err,
		}
	}
	if run.Status == "IN_PROGRESS" {
		return smokeMobileAppState{}, mobileAppTransientError, &preconditionError{
			precondition: "mobile-app-stages",
			detail:       fmt.Sprintf("%s #%d wfapi status is still IN_PROGRESS", spec.path, buildNum),
		}
	}
	if run.Status != "SUCCESS" {
		return smokeMobileAppState{}, mobileAppNeedsBuild, &preconditionError{
			precondition: "mobile-app-stages",
			detail:       fmt.Sprintf("%s #%d wfapi status is %q, want SUCCESS", spec.path, buildNum, run.Status),
		}
	}

	stageStatusByName := make(map[string]string, len(run.Stages))
	stageNames := make([]string, 0, len(run.Stages))
	for _, st := range run.Stages {
		stageStatusByName[st.Name] = st.Status
		stageNames = append(stageNames, st.Name)
	}
	for _, wantStage := range spec.expectedStages {
		gotStatus, ok := stageStatusByName[wantStage]
		if !ok {
			return smokeMobileAppState{}, mobileAppNeedsBuild, &preconditionError{
				precondition: "mobile-app-stages",
				detail:       fmt.Sprintf("%s #%d missing expected stage %q (found: %v)", spec.path, buildNum, wantStage, stageNames),
			}
		}
		if gotStatus != "SUCCESS" {
			return smokeMobileAppState{}, mobileAppNeedsBuild, &preconditionError{
				precondition: "mobile-app-stages",
				detail:       fmt.Sprintf("%s #%d stage %q has status %q, want SUCCESS", spec.path, buildNum, wantStage, gotStatus),
			}
		}
	}

	// Verify console log text directly over authenticated HTTP so errors are not swallowed.
	consoleURL := fmt.Sprintf("%s%s/%d/consoleText", opts.baseURL, job.Base, buildNum)
	status, logBytes, err := doAuthenticatedGET(ctx, httpClient, consoleURL, opts.user, opts.pass)
	if err != nil {
		return smokeMobileAppState{}, mobileAppTransientError, &preconditionError{
			precondition: "mobile-app-log",
			detail:       fmt.Sprintf("fetching console log for %s #%d", spec.path, buildNum),
			cause:        err,
		}
	}
	if status != http.StatusOK {
		return smokeMobileAppState{}, mobileAppTransientError, &preconditionError{
			precondition: "mobile-app-log",
			detail:       fmt.Sprintf("console log for %s #%d returned HTTP %d", spec.path, buildNum, status),
		}
	}
	logText := string(logBytes)
	for _, marker := range spec.expectedLogs {
		if !strings.Contains(logText, marker) {
			return smokeMobileAppState{}, mobileAppNeedsBuild, &preconditionError{
				precondition: "mobile-app-log",
				detail:       fmt.Sprintf("console log for %s #%d missing expected text %q", spec.path, buildNum, marker),
			}
		}
	}

	return smokeMobileAppState{
		Path:        spec.path,
		BuildNumber: buildNum,
		Result:      "SUCCESS",
		Stages:      stageNames,
	}, mobileAppReady, nil
}

func collectJenkinsPlugins(ctx context.Context, jenkins *gojenkins.Jenkins) ([]smokePluginInfo, error) {
	plugins, err := jenkins.GetPlugins(ctx, 1)
	if err != nil {
		return nil, err
	}
	if plugins == nil || plugins.Raw == nil {
		return nil, nil
	}
	out := make([]smokePluginInfo, 0, len(plugins.Raw.Plugins))
	for _, p := range plugins.Raw.Plugins {
		out = append(out, smokePluginInfo{
			ShortName: p.ShortName,
			Version:   p.Version,
			Active:    p.Active,
			Enabled:   p.Enabled,
		})
	}
	slices.SortFunc(out, func(a, b smokePluginInfo) int {
		return cmp.Compare(a.ShortName, b.ShortName)
	})
	return out, nil
}

func detectGitRevision(ctx context.Context) (string, bool) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	commit := strings.TrimSpace(string(out))
	statusCmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=no")
	statusOut, statusErr := statusCmd.Output()
	dirty := statusErr == nil && len(strings.TrimSpace(string(statusOut))) > 0
	return commit, dirty
}

func doAuthenticatedGET(ctx context.Context, client *http.Client, targetURL, user, pass string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return 0, nil, err
	}
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, body, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func extractPrecondition(err error, fallback string) string {
	var pe *preconditionError
	if errors.As(err, &pe) && pe.precondition != "" {
		return pe.precondition
	}
	return fallback
}

func writeJSONFile(path string, value any) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}
