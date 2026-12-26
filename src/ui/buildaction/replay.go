package buildaction

import (
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// Replay reruns a pipeline build with script as its main script. Before polling
// is ready the replay still runs, and the message reports it as untracked.
func Replay(ctx *context.ProgramContext, job *gojenkins.Job, run *gojenkins.PipelineRun, script string) tea.Cmd {
	return func() tea.Msg {
		// Replay gets a deadline but is deliberately not tied to CleanUp:
		// cancelling after Jenkins accepts it could prevent intent persistence.
		requestCtx, cancel := ctx.RequestContext()
		defer cancel()

		tracked := ctx.PollManager != nil
		result, err := coreService(ctx).Replay(requestCtx, job, run, script)
		if err != nil {
			return coreError(err, "Failed to invoke script job")
		}
		return util.RunTriggeredMsg{Job: job, IntentID: result.IntentID, Tracked: tracked}
	}
}
