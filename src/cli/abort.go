package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/core"
)

// AbortOutcome carries resolved job metadata returned alongside an abort call.
type AbortOutcome struct {
	JobName string
	JobURL  string
}

// AbortOutput is the JSON payload emitted by `jenktui-cli abort`.
type AbortOutput struct {
	OK       bool         `json:"ok"`
	Status   string       `json:"status"`
	ServerID string       `json:"server_id,omitempty"`
	Job      string       `json:"job,omitempty"`
	JobURL   string       `json:"job_url,omitempty"`
	Build    string       `json:"build,omitempty"`
	Error    *ErrorDetail `json:"error,omitempty"`
}

func defaultAbortBuild(ctx context.Context, settings Settings, job, buildID string) (AbortOutcome, error) {
	sess, err := core.Open(settings.Server, settings.DataDir, core.ActorAgent)
	if err != nil {
		return AbortOutcome{}, err
	}
	defer func() { _ = sess.Close() }()

	resolved, err := sess.Service.ResolveJob(ctx, job)
	if err != nil {
		return AbortOutcome{}, &core.StepError{Step: core.StepGetJob, Err: err}
	}
	var outcome AbortOutcome
	if details := resolved.GetDetails(); details != nil {
		outcome.JobName = details.Name
		outcome.JobURL = details.URL
	}
	return outcome, sess.Service.Abort(ctx, resolved, buildID)
}

func (r Runner) runAbort(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("abort", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		serverID   string
		timeoutRaw string
		jsonFlag   bool
	)
	fs.StringVar(&serverID, "server", "", "server ID from server.json")
	fs.StringVar(&timeoutRaw, "timeout", "", "request timeout duration (e.g. 15s)")
	fs.BoolVar(&jsonFlag, "json", true, "emit JSON output (always enabled)")
	_ = jsonFlag

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stderr)
			return ExitOK
		}
		return writeUsageError(stdout, err.Error())
	}

	remaining := fs.Args()
	if len(remaining) != 2 {
		return writeUsageError(stdout, "abort requires exactly <job> and <build> arguments")
	}
	job := strings.TrimSpace(remaining[0])
	if job == "" {
		return writeUsageError(stdout, "job argument cannot be empty")
	}
	buildRaw := strings.TrimSpace(remaining[1])
	buildNum, err := strconv.ParseInt(buildRaw, 10, 64)
	if err != nil || buildNum <= 0 {
		return writeUsageError(stdout, fmt.Sprintf("invalid build number %q (expected positive integer)", buildRaw))
	}
	buildID := strconv.FormatInt(buildNum, 10)

	var timeoutOverride time.Duration
	if timeoutRaw != "" {
		parsed, err := time.ParseDuration(timeoutRaw)
		if err != nil || parsed <= 0 {
			return writeUsageError(stdout, fmt.Sprintf("invalid --timeout %q (expected positive duration like 15s)", timeoutRaw))
		}
		timeoutOverride = parsed
	}

	settings, err := r.LoadSettings(serverID)
	if err != nil {
		return writeGeneralError(stdout, "config_error", err.Error())
	}
	timeout := settings.RequestTimeout
	if timeoutOverride > 0 {
		timeout = timeoutOverride
	}
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	outcome, err := r.AbortBuild(reqCtx, settings, job, buildID)
	return writeAbortResult(stdout, settings.Server.ID, job, buildID, outcome, err)
}

func isBuildNotFound(err error) bool {
	return err != nil && strings.TrimSpace(err.Error()) == "404"
}

func writeAbortResult(stdout io.Writer, serverID, jobArg, buildID string, outcome AbortOutcome, err error) int {
	out := AbortOutput{
		ServerID: serverID,
		Job:      outcome.JobName,
		JobURL:   outcome.JobURL,
		Build:    buildID,
	}
	if out.Job == "" {
		out.Job = jobArg
	}

	if err == nil {
		out.OK = true
		out.Status = "aborted"
		return writeJSON(stdout, out)
	}

	var stepErr *core.StepError
	hasStep := errors.As(err, &stepErr)

	switch {
	case errors.Is(err, core.ErrBuildFinished):
		out.OK = false
		out.Status = "finished"
		out.Error = &ErrorDetail{
			Code:    "build_finished",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitBuildFinished

	case errors.Is(err, core.ErrStopRefused):
		out.OK = false
		out.Status = "refused"
		out.Error = &ErrorDetail{
			Code:    "abort_refused",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitRefused

	case errors.Is(err, core.ErrNoJob), hasStep && stepErr.Step == core.StepGetJob:
		out.OK = false
		out.Status = "error"
		out.Error = &ErrorDetail{
			Code:    "job_lookup_failed",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitError

	case hasStep && stepErr.Step == core.StepParseBuildID:
		out.OK = false
		out.Status = "usage_error"
		out.Error = &ErrorDetail{
			Code:    "usage_error",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitUsage

	case hasStep && stepErr.Step == core.StepGetBuild && isBuildNotFound(stepErr.Err):
		out.OK = false
		out.Status = "not_found"
		out.Error = &ErrorDetail{
			Code:    "build_not_found",
			Message: fmt.Sprintf("build %s not found for job %s: %s", buildID, out.Job, err.Error()),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitBuildNotFound

	case hasStep && stepErr.Step == core.StepGetBuild:
		out.OK = false
		out.Status = "error"
		out.Error = &ErrorDetail{
			Code:    "build_lookup_failed",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitError

	case hasStep && stepErr.Step == core.StepStopBuild && errors.Is(err, context.DeadlineExceeded):
		out.OK = false
		out.Status = "unknown"
		out.Error = &ErrorDetail{
			Code:    "abort_timeout_unknown",
			Message: fmt.Sprintf("abort timed out with an unknown outcome; the build may still be running or stopping on Jenkins: %s", err.Error()),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitUnknown

	default:
		out.OK = false
		out.Status = "error"
		out.Error = &ErrorDetail{
			Code:    "abort_failed",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitError
	}
}
