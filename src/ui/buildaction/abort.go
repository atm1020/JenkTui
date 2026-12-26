package buildaction

import (
	"errors"
	"fmt"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/ui/components/dialogs/confirm"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// ConfirmAbort asks before stopping a running build. Finished builds are
// answered locally because Jenkins cannot cancel them.
func ConfirmAbort(ctx *context.ProgramContext, job *gojenkins.Job, buildID string, finished bool) tea.Cmd {
	return confirmAbort(ctx, buildID, finished, Abort(ctx, job, buildID))
}

// ConfirmAbortByURL is ConfirmAbort for callers that know only the job's URL,
// such as My Runs rows. The job is resolved after the user confirms, so an
// unnecessary Jenkins round trip is avoided when they decline.
func ConfirmAbortByURL(ctx *context.ProgramContext, jobURL, buildID string, finished bool) tea.Cmd {
	return confirmAbort(ctx, buildID, finished, AbortByURL(ctx, jobURL, buildID))
}

func confirmAbort(ctx *context.ProgramContext, buildID string, finished bool, abort tea.Cmd) tea.Cmd {
	if finished {
		return util.CmdHandler(alreadyFinished(buildID))
	}

	dialog := confirm.NewConfirmDialog(
		fmt.Sprintf("Are you sure you want to cancel build #%s?", buildID),
		abort,
		util.CmdHandler(util.FooterNotiMsg{Message: "Build cancellation aborted"}),
		ctx.Config.KeyMapConfig.Dialog.Confirm,
	)
	return util.CmdHandler(util.OpenDialogMsg{Dialog: dialog})
}

// Abort stops a running build. A build that finished in the meantime is a
// warning; a refused stop is an error rather than a silent no-op.
func Abort(ctx *context.ProgramContext, job *gojenkins.Job, buildID string) tea.Cmd {
	return func() tea.Msg {
		requestCtx, cancel := ctx.RequestContext()
		defer cancel()

		err := coreService(ctx).Abort(requestCtx, job, buildID)
		switch {
		case errors.Is(err, core.ErrBuildFinished):
			return alreadyFinished(buildID)
		case errors.Is(err, core.ErrStopRefused):
			return util.ErrorMsg{Error: err, Title: "Cancel failed"}
		case err != nil:
			return coreError(err, "Failed to cancel build")
		}
		return util.FooterNotiMsg{
			Message: fmt.Sprintf("Build #%s cancelled successfully", buildID),
		}
	}
}

func alreadyFinished(buildID string) util.FooterNotiMsg {
	return util.FooterNotiMsg{
		Message: fmt.Sprintf("Build #%s has already finished", buildID),
		Type:    util.NotiWarning,
	}
}

// AbortByURL resolves the job from its URL before stopping the build.
func AbortByURL(ctx *context.ProgramContext, jobURL, buildID string) tea.Cmd {
	return func() tea.Msg {
		job, err := resolveJob(ctx, jobURL)
		if err != nil {
			return util.ErrorMsg{Error: err, Title: "Failed to get job"}
		}
		return Abort(ctx, job, buildID)()
	}
}
