package build

import (
	"github.com/atm1020/jenktui/src/stagegraph"
	"github.com/atm1020/jenktui/src/store"

	"github.com/atm1020/gojenkins"
)

// OpenBuildMsg is sent when the build view should be opened.
// Pass a known PipelineRun from Job, or JobURL and BuildID from My Runs.
// The destination fetches missing data after navigation.
type OpenBuildMsg struct {
	PipelineRun    gojenkins.PipelineRun
	JobURL         string
	BuildID        string
	InitialStageID string
}

// BuildFetchedMsg contains all data needed for the initial build render.
type BuildFetchedMsg struct {
	model            *Model
	Generation       int
	PipelineRun      gojenkins.PipelineRun
	PluginTree       *stagegraph.PluginTree
	StageGraph       *stagegraph.Graph
	FocusedStageID   string
	Node             *gojenkins.PipelineNode
	Build            gojenkins.Build
	StartedBy        string
	StartedByDetails string
	Actor            store.Actor
	Error            error
	ErrorTitle       string
}

// BuildActorLoadedMsg delivers an asynchronous runs.db actor lookup for the
// active build so the build info header reflects agent runs without Jenkins calls.
type BuildActorLoadedMsg struct {
	model      *Model
	Generation int
	Actor      store.Actor
}

// GraphTreeFetchedMsg delivers an asynchronous pipeline-graph-view refresh for
// an active build during live polling.
type GraphTreeFetchedMsg struct {
	model      *Model
	Generation int
	Tree       *stagegraph.PluginTree
	Error      error
}

// LoadFailedMsg asks the shell to return to the source and show its error dialog.
// The shell checks both the page instance and generation before navigating.
type LoadFailedMsg struct {
	Model      *Model
	Generation int
	Error      error
	ErrorTitle string
}

type NodeDownloadedMsg struct {
	model        *Model
	Generation   int
	PipelineNode gojenkins.PipelineNode
	Error        error
	ErrorTitle   string
}

// SidebarNodeDownloadedMsg delivers on-demand stage flow nodes for a stage
// expanded inside the zoomed log side panel without interrupting StageDetails.
type SidebarNodeDownloadedMsg struct {
	model        *Model
	Generation   int
	StageID      string
	PipelineNode gojenkins.PipelineNode
	Error        error
}

// ReplayMsg requests replaying (re-running) the build via the script view.
// Pass a known Job and PipelineRun from Build, or JobURL and BuildID from
// My Runs; the destination fetches the replay script and metadata after
// navigation.
type ReplayMsg struct {
	Job         *gojenkins.Job
	PipelineRun gojenkins.PipelineRun
	JobURL      string
	BuildID     string
}

// BuildParamsFetchedMsg is sent when build parameters have been fetched.
type BuildParamsFetchedMsg struct {
	Params []gojenkins.BuildParameter
	Error  error
}

// ArtifactsDownloadedMsg is sent when the requested artifacts have been saved to disk.
type ArtifactsDownloadedMsg struct {
	Dir   string
	Count int
}

// ArtifactsDownloadFailedMsg is sent when artifact download fails.
type ArtifactsDownloadFailedMsg struct {
	Error error
}

// FetchNodeLogMsg requests the parent build model to load and focus a step's log.
type FetchNodeLogMsg struct {
	NodeID string
}

// StepLogFetchedMsg delivers the inline log file (or empty/error status) for a
// pipeline flow node without navigating away from the Build page.
type StepLogFetchedMsg struct {
	model      *Model
	Generation int
	NodeID     string
	StepName   string
	FilePath   string
	Empty      bool
	Terminal   bool
	Error      error
}

// FullLogDownloadedMsg delivers the downloaded (or incrementally appended) full
// console log file and its optional stage/step/outside-stage line index for the
// inline log pane.
type FullLogDownloadedMsg struct {
	model       *Model
	Generation  int
	Stream      *progressiveLogStream
	FilePath    string
	Index       *LogIndex
	StageSig    string
	NewLines    []string
	TotalLines  int
	MoreData    bool
	Incremental bool
	Terminal    bool
	Error       error
}

// FullLogReindexedMsg delivers a rebuilt plain-text LogIndex after build stage
// metadata arrives for a full log that was already downloaded by URL.
type FullLogReindexedMsg struct {
	model      *Model
	Generation int
	StageSig   string
	Index      *LogIndex
}

// LiveLogTickMsg triggers the next incremental progressive log poll for an
// in-progress build.
type LiveLogTickMsg struct {
	model      *Model
	Generation int
}

// ScopedLogExtractedMsg delivers a locally extracted slice of the indexed full
// console log (for a single stage, single step, or outside-of-stage lines).
type ScopedLogExtractedMsg struct {
	model      *Model
	Generation int
	Scope      logMode
	Key        string
	FilePath   string
	Empty      bool
	Error      error
}

// ScopedLogAppendedMsg reports newly streamed lines appended to the active
// scoped log file so the embedded viewer can tail them dynamically.
type ScopedLogAppendedMsg struct {
	model      *Model
	Generation int
	Scope      logMode
	Key        string
	NewLines   []string
	Error      error
}
