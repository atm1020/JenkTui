package buildaction

import (
	"errors"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
)

// coreService binds core to the server that is active right now. It is built
// per action so a server switch cannot leave an old client behind.
func coreService(ctx *context.ProgramContext) *core.Service {
	if ctx == nil {
		return core.New(nil, nil, core.ActorHuman)
	}
	// A nil *poll.Manager stored in the interface would not compare equal to nil.
	var tracker core.Tracker
	if ctx.PollManager != nil {
		tracker = ctx.PollManager
	}
	return core.New(ctx.Jenkins, tracker, core.ActorHuman)
}

// resolveJob loads the job a URL names. Views that store only identifiers
// (My Runs rows) need the live job before they can act on it.
func resolveJob(ctx *context.ProgramContext, jobURL string) (*gojenkins.Job, error) {
	requestCtx, cancel := ctx.RequestContext()
	defer cancel()
	return coreService(ctx).ResolveJob(requestCtx, jobURL)
}

var stepTitles = map[core.Step]string{
	core.StepPrepareTrigger: "Failed to prepare build tracking",
	core.StepTrigger:        "Failed to trigger build",
	core.StepPrepareReplay:  "Failed to prepare replay tracking",
	core.StepReplay:         "Failed to invoke script job",
	core.StepParseBuildID:   "Failed to parse build ID",
	core.StepGetBuild:       "Failed to get build",
	core.StepStopBuild:      "Failed to cancel build",
}

// coreError words a core failure for the error dialog. fallback titles errors
// that belong to no particular step.
func coreError(err error, fallback string) util.ErrorMsg {
	var stepErr *core.StepError
	if errors.As(err, &stepErr) {
		return util.ErrorMsg{Error: stepErr.Err, Title: stepTitles[stepErr.Step]}
	}
	return util.ErrorMsg{Error: err, Title: fallback}
}
