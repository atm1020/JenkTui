package job

import (
	"github.com/atm1020/jenktui/src/jobref"

	"github.com/atm1020/gojenkins"
)

type JobLoadedMsg struct {
	Generation         int
	Job                *gojenkins.Job
	PipelineRuns       []gojenkins.PipelineRun
	HasInProgressBuild bool
	IsFavorite         bool
	AgentRunIDs        map[string]struct{}
	RedirectTarget     *jobref.Target
	UnsupportedMessage string
	Error              error
	ErrorTitle         string
}

// AgentRunsLoadedMsg delivers the set of agent-started build IDs read from
// runs.db for the current job so [1] builds can badge them without extra
// Jenkins requests.
type AgentRunsLoadedMsg struct {
	Generation int
	RunIDs     map[string]struct{}
}

type OpenScriptViewMsg struct {
	Job         *gojenkins.Job
	PipelineRun gojenkins.PipelineRun
}

type AttachmentDownloadCompletedMsg struct{}

// FavoriteToggledMsg is emitted after a toggle's store write completes.
type FavoriteToggledMsg struct {
	Favorited bool
}

// RunParamsLoadedMsg delivers build parameter values fetched asynchronously for
// runs displayed on the job page.
type RunParamsLoadedMsg struct {
	RequestID uint64
	Params    map[string][]jobParamInsight
	RunID     string // non-empty for a single-run fetch
	Err       error
}

// CopyNodesResolvedMsg delivers stage executor names resolved from Jenkins
// stage-detail endpoints before executing Copy Node.
type CopyNodesResolvedMsg struct {
	RequestID     uint64
	RunID         string
	Stages        []gojenkins.PipelineNode
	ResolvedNodes map[string]string
	Err           error
}
