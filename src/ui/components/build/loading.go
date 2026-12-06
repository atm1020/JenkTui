package build

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/stagegraph"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// graphProbeTimeout bounds the optional pipeline-graph-view probe during Build
// load so a stalled plugin endpoint cannot hold up or time out the page once
// required Jenkins requests have succeeded.
var graphProbeTimeout = 1500 * time.Millisecond

// jobDetailsTree matches src/ui/components/job: projects only the job fields
// needed by the build page, instant ctrl+b triggers, replay/browser actions,
// and instant ctrl+j return to the job page, without fetching builds[].
const jobDetailsTree = "_class,name,url,color," +
	"healthReport[description,score]," +
	"lastBuild[number]," +
	"nextBuildNumber," +
	"property[parameterDefinitions[name,type,description,choices,defaultParameterValue[name,value]]]"

// buildDetailsTree projects only the build fields needed by the build page and
// its actions: build number (artifact fingerprint fallback), trigger causes
// (Started by / Details), and artifacts (Artifacts list & download). Build
// parameters (p) are fetched on demand from /parameters/ HTML.
const buildDetailsTree = "number," +
	"actions[causes[userName,userId,shortDescription]]," +
	"artifacts[fileName,relativePath]"

func (m *Model) fetchBuild() tea.Cmd {
	m.cancelInFlightRequest()
	requestCtx, cancel := m.ctx.RequestContext()
	m.cancelRequest = cancel
	m.fetchGeneration++
	generation := m.fetchGeneration
	run, jobURL, jenkins, initialStageID := m.pipelineRun, m.jobURL, m.ctx.Jenkins, m.initialStageID
	cache := m.ctx.GraphCapabilityCache()
	serverKey := m.ctx.GraphServerKey()

	return func() tea.Msg {
		defer cancel()
		msg := loadBuild(requestCtx, jenkins, cache, serverKey, jobURL, run, initialStageID)
		msg.model = m
		msg.Generation = generation
		return msg
	}
}

type loadStepFailure struct {
	err   error
	title string
}

// pickLoadFailure selects the most relevant failure from a parallel load phase.
// When the parent context is still active, sibling cancellations triggered by
// another step's error are ignored so the root failure and its title win.
func pickLoadFailure(parentCtx context.Context, failures ...loadStepFailure) (loadStepFailure, bool) {
	if errors.Is(parentCtx.Err(), context.Canceled) {
		for _, f := range failures {
			if f.err != nil {
				return loadStepFailure{err: parentCtx.Err(), title: f.title}, true
			}
		}
		return loadStepFailure{err: parentCtx.Err(), title: "Could not load build details"}, true
	}
	if parentCtx.Err() == nil {
		for _, f := range failures {
			if f.err != nil && !errors.Is(f.err, context.Canceled) {
				return f, true
			}
		}
	}
	for _, f := range failures {
		if f.err != nil {
			return f, true
		}
	}
	if err := parentCtx.Err(); err != nil {
		return loadStepFailure{err: err, title: "Could not load build details"}, true
	}
	return loadStepFailure{}, false
}

func fetchJobDetails(ctx context.Context, jenkins *gojenkins.Jenkins, job *gojenkins.Job) error {
	resp, err := jenkins.Requester.GetJSON(ctx, job.Base, job.Raw, map[string]string{"tree": jobDetailsTree})
	if err != nil {
		return err
	}
	if resp == nil {
		return errors.New("empty response from Jenkins")
	}
	// The requester has already drained and closed the body.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		return nil
	}
	return errors.New(strconv.Itoa(resp.StatusCode))
}

func fetchBuildDetails(ctx context.Context, job *gojenkins.Job, id int64) (*gojenkins.Build, error) {
	if job == nil || job.Jenkins == nil {
		return nil, errors.New("jenkins client is unavailable")
	}
	base := strings.TrimRight(job.Base, "/")
	if base == "" && job.Raw != nil && job.Raw.URL != "" {
		base = strings.TrimRight(strings.ReplaceAll(job.Raw.URL, job.Jenkins.Server, ""), "/")
	}
	b := &gojenkins.Build{
		Jenkins: job.Jenkins,
		Job:     job,
		Raw:     new(gojenkins.BuildResponse),
		Base:    base + "/" + strconv.FormatInt(id, 10),
	}
	resp, err := job.Jenkins.Requester.GetJSON(ctx, b.Base, b.Raw, map[string]string{"tree": buildDetailsTree})
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, errors.New("empty response from Jenkins")
	}
	// The requester has already drained and closed the body.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusOK {
		return b, nil
	}
	return nil, errors.New(strconv.Itoa(resp.StatusCode))
}

func extractBuildCause(build *gojenkins.Build) (startedBy, startedByDetails string) {
	if build == nil || build.Raw == nil {
		return "", ""
	}
	for _, action := range build.Raw.Actions {
		if action.Causes == nil {
			continue
		}
		for _, cause := range action.Causes {
			if user, ok := cause["userName"]; ok {
				startedBy = fmt.Sprintf("%v", user)
			} else if user, ok := cause["userId"]; ok {
				startedBy = fmt.Sprintf("%v", user)
			}
			if desc, ok := cause["shortDescription"]; ok {
				startedByDetails = fmt.Sprintf("%v", desc)
			}
		}
		break
	}
	return startedBy, startedByDetails
}

// loadBuild gathers everything needed for the first render. A known run from
// Job skips discovery and fetches projected build details, the optional
// pipeline-graph-view tree, and the initial stage node concurrently (1 RTT).
// A URL-only / My Runs reference resolves projected job details, pipeline run
// summary, and projected build details in parallel before fetching the optional
// pipeline-graph-view tree and initial stage node concurrently (2 RTTs). One
// context cancels the entire initial load, including its final stage-details
// request.
func loadBuild(
	ctx context.Context,
	jenkins *gojenkins.Jenkins,
	cache *stagegraph.CapabilityCache,
	serverKey string,
	jobURL string,
	run gojenkins.PipelineRun,
	initialStageID string,
) BuildFetchedMsg {
	id, err := strconv.ParseInt(run.ID, 10, 64)
	if err != nil || id <= 0 {
		return BuildFetchedMsg{Error: fmt.Errorf("invalid build ID: %q", run.ID), ErrorTitle: "Could not load build details"}
	}

	needJob := run.Job == nil
	needRun := run.Status == ""

	job := run.Job
	if needJob {
		if jenkins == nil || !jobref.IsJobURL(jobURL) {
			return BuildFetchedMsg{Error: fmt.Errorf("job is unavailable"), ErrorTitle: "Failed to get job"}
		}
		jobID, parents := jobref.ToIDAndParents(jobURL)
		job = jenkins.JobRef(jobID, parents...)
		run.Job = job
	}
	if run.Base == "" && job != nil && job.Base != "" {
		run.Base = strings.TrimRight(job.Base, "/") + "/" + run.ID
	}

	fetchStageInPhase1 := !needRun && len(run.Stages) > 0

	var (
		jobErr         error
		loaded         *gojenkins.PipelineRun
		runErr         error
		build          *gojenkins.Build
		buildErr       error
		node           *gojenkins.PipelineNode
		nodeErr        error
		pluginTree     *stagegraph.PluginTree
		phase1Stage    stagegraph.StageNode
		fetchedStageID string
	)
	if fetchStageInPhase1 {
		wfGraph := stagegraph.FromWFAPI(run)
		phase1Stage = initialStageToFetch(wfGraph, run.Stages, initialStageID)
	}

	phaseCtx, cancelPhase := context.WithCancel(ctx)
	defer cancelPhase()

	var wg sync.WaitGroup
	if needJob {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := fetchJobDetails(phaseCtx, jenkins, job); err != nil {
				jobErr = err
				cancelPhase()
			}
		}()
	}
	if needRun {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := job.GetPipelineRun(phaseCtx, run.ID)
			if err != nil {
				runErr = err
				cancelPhase()
				return
			}
			loaded = r
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		b, err := fetchBuildDetails(phaseCtx, job, id)
		if err != nil {
			buildErr = err
			cancelPhase()
			return
		}
		build = b
	}()

	if fetchStageInPhase1 && phase1Stage.ID != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := run.GetNode(phaseCtx, phase1Stage.ID)
			if err != nil {
				nodeErr = err
				cancelPhase()
				return
			}
			node = n
			fetchedStageID = phase1Stage.ID
		}()
	}

	if fetchStageInPhase1 && jenkins != nil && jenkins.Requester != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			probeCtx, cancelProbe := context.WithTimeout(phaseCtx, graphProbeTimeout)
			defer cancelProbe()
			if tree, ok, _ := stagegraph.FetchTree(probeCtx, jenkins, cache, serverKey, run); ok {
				pluginTree = tree
			}
		}()
	}

	wg.Wait()

	if failure, ok := pickLoadFailure(ctx,
		loadStepFailure{err: jobErr, title: "Failed to get job"},
		loadStepFailure{err: runErr, title: fmt.Sprintf("Failed to get build #%s", run.ID)},
		loadStepFailure{err: buildErr, title: fmt.Sprintf("Failed to fetch build #%s", run.ID)},
		loadStepFailure{err: nodeErr, title: fmt.Sprintf("Could not get '%s' Build stage details", phase1Stage.Name)},
	); ok {
		return BuildFetchedMsg{Error: failure.err, ErrorTitle: failure.title}
	}

	if needRun && loaded != nil {
		// Keep the requested identity even when Jenkins omits wfapi self links.
		loaded.ID = run.ID
		if loaded.Base == "" {
			loaded.Base = strings.TrimRight(job.Base, "/") + "/" + run.ID
		}
		loaded.Job = job
		run = *loaded
	}

	if needRun && len(run.Stages) > 0 {
		wfGraph := stagegraph.FromWFAPI(run)
		phase2Stage := initialStageToFetch(wfGraph, run.Stages, initialStageID)
		p2Ctx, cancelP2 := context.WithCancel(ctx)
		var p2wg sync.WaitGroup
		if phase2Stage.ID != "" {
			p2wg.Add(1)
			go func() {
				defer p2wg.Done()
				n, err := run.GetNode(p2Ctx, phase2Stage.ID)
				if err != nil {
					nodeErr = err
					cancelP2()
					return
				}
				node = n
				fetchedStageID = phase2Stage.ID
			}()
		}
		if jenkins != nil && jenkins.Requester != nil {
			p2wg.Add(1)
			go func() {
				defer p2wg.Done()
				probeCtx, cancelProbe := context.WithTimeout(p2Ctx, graphProbeTimeout)
				defer cancelProbe()
				if tree, ok, _ := stagegraph.FetchTree(probeCtx, jenkins, cache, serverKey, run); ok {
					pluginTree = tree
				}
			}()
		}
		p2wg.Wait()
		cancelP2()
		if failure, ok := pickLoadFailure(ctx,
			loadStepFailure{err: nodeErr, title: fmt.Sprintf("Could not get '%s' Build stage details", phase2Stage.Name)},
		); ok {
			return BuildFetchedMsg{Error: failure.err, ErrorTitle: failure.title}
		}
	}

	wfGraph := stagegraph.FromWFAPI(run)
	var graph stagegraph.Graph
	if pluginTree != nil {
		graph = stagegraph.FromPluginTree(pluginTree, run)
	} else {
		graph = wfGraph
	}

	var focusedStageID string
	if len(run.Stages) > 0 {
		targetStage := initialStageToFetch(graph, run.Stages, initialStageID)
		if targetStage.ID != "" {
			focusedStageID = targetStage.ID
			if targetStage.ID != fetchedStageID {
				replacement, err := run.GetNode(ctx, targetStage.ID)
				if err != nil {
					if ctx.Err() == nil && node != nil && fetchedStageID != "" && pluginTree != nil {
						// Keep the already-loaded WFAPI graph, focus, and stage details
						// when the optional plugin tree pointed to an unavailable node.
						pluginTree = nil
						graph = wfGraph
						focusedStageID = fetchedStageID
					} else {
						return BuildFetchedMsg{Error: err, ErrorTitle: fmt.Sprintf("Could not get '%s' Build stage details", targetStage.Name)}
					}
				} else {
					node = replacement
				}
			}
		}
	}

	msg := BuildFetchedMsg{
		PipelineRun:    run,
		PluginTree:     pluginTree,
		StageGraph:     &graph,
		FocusedStageID: focusedStageID,
		Build:          *build,
		Node:           node,
	}
	msg.StartedBy, msg.StartedByDetails = extractBuildCause(build)
	return msg
}

func initialStageToFetch(graph stagegraph.Graph, rawStages []gojenkins.PipelineNode, requestedID string) stagegraph.StageNode {
	rows := stagegraph.Flatten(graph)
	if requestedID != "" {
		for i := range rows {
			if rows[i].Navigable && rows[i].Node.ID == requestedID {
				return rows[i].Node
			}
		}
		for _, s := range rawStages {
			if s.ID == requestedID {
				return stagegraph.StageNode{ID: s.ID, Name: s.Name}
			}
		}
	}
	idx := stagegraph.InitialFocusIndex(rows)
	if idx >= 0 {
		for i := range rows {
			if rows[i].Navigable && rows[i].NavIndex == idx {
				return rows[i].Node
			}
		}
	}
	if len(rawStages) > 0 {
		s := rawStages[0]
		return stagegraph.StageNode{ID: s.ID, Name: s.Name}
	}
	return stagegraph.StageNode{}
}
