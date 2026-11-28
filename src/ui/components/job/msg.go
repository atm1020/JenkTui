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
	RedirectTarget     *jobref.Target
	UnsupportedMessage string
	Error              error
	ErrorTitle         string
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
	Generation int
	Params     map[string][]jobParamInsight
	RunID      string // non-empty for a single-run fetch
	Err        error
}
