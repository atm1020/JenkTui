package cli

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/core"
)

const defaultWaitTimeout = 10 * time.Minute

// TriggerOutput is the JSON payload emitted by `jenktui-cli trigger`.
type TriggerOutput struct {
	OK          bool         `json:"ok"`
	Status      string       `json:"status"`
	ServerID    string       `json:"server_id,omitempty"`
	Job         string       `json:"job,omitempty"`
	JobURL      string       `json:"job_url,omitempty"`
	IntentID    string       `json:"intent_id,omitempty"`
	QueueID     int64        `json:"queue_id,omitempty"`
	BuildNumber int64        `json:"build_number,omitempty"`
	BuildURL    string       `json:"build_url,omitempty"`
	Result      string       `json:"result,omitempty"`
	Actor       string       `json:"actor,omitempty"`
	Error       *ErrorDetail `json:"error,omitempty"`
}

type paramFlag map[string]string

func (p *paramFlag) String() string { return "" }

func (p *paramFlag) Set(raw string) error {
	key, val, ok := strings.Cut(raw, "=")
	if !ok || strings.TrimSpace(key) == "" {
		return fmt.Errorf("invalid parameter %q (expected KEY=VALUE)", raw)
	}
	if *p == nil {
		*p = make(map[string]string)
	}
	(*p)[key] = val
	return nil
}

func defaultTriggerJob(ctx context.Context, settings Settings, job string, params map[string]string) (core.TriggerOutcome, error) {
	sess, err := openSession(settings)
	if err != nil {
		return core.TriggerOutcome{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Service.TriggerJob(ctx, job, params)
}

func defaultTriggerAndWait(ctx context.Context, triggerTimeout time.Duration, settings Settings, job string, params map[string]string) (core.TriggerOutcome, core.WaitOutcome, error) {
	sess, err := openSession(settings)
	if err != nil {
		return core.TriggerOutcome{}, core.WaitOutcome{}, err
	}
	defer func() { _ = sess.Close() }()

	triggerCtx, cancel := context.WithTimeout(ctx, triggerTimeout)
	outcome, err := sess.Service.TriggerJob(triggerCtx, job, params)
	cancel()
	if err != nil {
		return outcome, core.WaitOutcome{}, err
	}
	wait, err := sess.Service.WaitForBuild(ctx, outcome, core.WaitOptions{})
	return outcome, wait, err
}

func (r Runner) runTrigger(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trigger", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		serverID   string
		timeoutRaw string
		waitFlag   bool
		agentFlag  bool
		params     paramFlag
	)
	fs.StringVar(&serverID, "server", "", "server ID from server.json")
	fs.StringVar(&timeoutRaw, "timeout", "", "request timeout duration, or wait timeout when --wait is set (e.g. 15s)")
	fs.Bool("json", true, "emit JSON output (always enabled)")
	fs.BoolVar(&waitFlag, "wait", false, "wait for the triggered build to finish without aborting it on timeout/interrupt")
	fs.BoolVar(&agentFlag, "agent", false, "label the triggered build as actor \"agent\" (defaults to \"human\")")
	noDBOverride := noDBFlag(fs)
	fs.Var(&params, "param", "build parameter in KEY=VALUE form (repeatable)")
	fs.Var(&params, "p", "shorthand for --param")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stderr)
			return ExitOK
		}
		return writeUsageError(stdout, err.Error())
	}

	remaining := fs.Args()
	if len(remaining) != 1 {
		return writeUsageError(stdout, "trigger requires exactly one <job> argument")
	}
	job := strings.TrimSpace(remaining[0])
	if job == "" {
		return writeUsageError(stdout, "job argument cannot be empty")
	}

	timeoutOverride, err := parseTimeoutFlag(timeoutRaw)
	if err != nil {
		return writeUsageError(stdout, err.Error())
	}

	settings, err := r.LoadSettings(SettingsOptions{ServerID: serverID, NoDB: noDBOverride()})
	if err != nil {
		return writeGeneralError(stdout, "config_error", err.Error())
	}
	settings.Actor = core.ActorHuman
	if agentFlag {
		settings.Actor = core.ActorAgent
	}
	triggerTimeout := resolveRequestTimeout(settings.RequestTimeout, 0)

	if !waitFlag {
		reqCtx, cancel := context.WithTimeout(ctx, resolveRequestTimeout(triggerTimeout, timeoutOverride))
		defer cancel()

		outcome, err := r.TriggerJob(reqCtx, settings, job, map[string]string(params))
		return writeTriggerResult(stdout, settings.Server.ID, job, settings.Actor, outcome, err)
	}

	waitTimeout := defaultWaitTimeout
	if timeoutOverride > 0 {
		waitTimeout = timeoutOverride
	}
	waitCtx, cancel := context.WithTimeout(ctx, waitTimeout)
	defer cancel()

	outcome, wait, err := r.TriggerAndWait(waitCtx, triggerTimeout, settings, job, map[string]string(params))
	return writeWaitResult(stdout, settings.Server.ID, job, settings.Actor, outcome, wait, err)
}

func writeWaitResult(stdout io.Writer, serverID, jobArg string, actor core.Actor, outcome core.TriggerOutcome, wait core.WaitOutcome, err error) int {
	// If trigger itself failed (no queue ID, or receipt save failed), reuse the
	// standard trigger error mapping so exits 1, 3, 4, and 5 stay unchanged.
	var stepErr *core.StepError
	if err != nil && (errors.As(err, &stepErr) || outcome.QueueID <= 0) {
		return writeTriggerResult(stdout, serverID, jobArg, actor, outcome, err)
	}

	out := TriggerOutput{
		ServerID:    serverID,
		Job:         cmp.Or(wait.JobName, outcome.JobName, jobArg),
		JobURL:      cmp.Or(wait.JobURL, outcome.JobURL),
		IntentID:    cmp.Or(wait.IntentID, outcome.IntentID),
		QueueID:     cmp.Or(wait.QueueID, outcome.QueueID),
		BuildNumber: wait.BuildNumber,
		BuildURL:    wait.BuildURL,
		Actor:       string(actor),
	}

	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			status, code, verb := "timeout", "wait_timeout", "timed out"
			if errors.Is(err, context.Canceled) {
				status, code, verb = "interrupted", "wait_interrupted", "was interrupted"
			}
			msg := fmt.Sprintf("wait %s while queue item %d was still queued on Jenkins; build was not aborted", verb, out.QueueID)
			if out.BuildNumber > 0 {
				msg = fmt.Sprintf("wait %s while build #%d was still running on Jenkins; build was not aborted", verb, out.BuildNumber)
			}
			out.Status = status
			out.Error = &ErrorDetail{Code: code, Message: msg}
			return writeJSONWithCode(stdout, ExitWaitTimeout, out)
		}

		out.Status = "error"
		out.Error = &ErrorDetail{Code: "wait_failed", Message: err.Error()}
		return writeJSONWithCode(stdout, ExitError, out)
	}

	out.Result = wait.Result
	switch buildstatus.PipelineStatus(wait.Result).Outcome() {
	case buildstatus.OutcomeSuccess:
		out.OK = true
		out.Status = "completed"
		return writeJSON(stdout, out)

	case buildstatus.OutcomeAborted:
		out.Status = "aborted"
		msg := fmt.Sprintf("queue item %d was canceled before starting", out.QueueID)
		if out.BuildNumber > 0 {
			msg = fmt.Sprintf("build #%d finished with result %s", out.BuildNumber, wait.Result)
		}
		out.Error = &ErrorDetail{Code: "build_aborted", Message: msg}
		return writeJSONWithCode(stdout, ExitBuildAborted, out)

	default:
		out.Status = "failed"
		out.Error = &ErrorDetail{
			Code:    "build_failed",
			Message: fmt.Sprintf("build #%d finished with result %s", out.BuildNumber, wait.Result),
		}
		return writeJSONWithCode(stdout, ExitBuildFailed, out)
	}
}

func writeTriggerResult(stdout io.Writer, serverID, jobArg string, actor core.Actor, outcome core.TriggerOutcome, err error) int {
	out := TriggerOutput{
		ServerID: serverID,
		Job:      cmp.Or(outcome.JobName, jobArg),
		JobURL:   outcome.JobURL,
		IntentID: outcome.IntentID,
		QueueID:  outcome.QueueID,
		Actor:    string(actor),
	}

	if err == nil {
		out.OK = true
		out.Status = "triggered"
		return writeJSON(stdout, out)
	}

	var stepErr *core.StepError
	hasStep := errors.As(err, &stepErr)

	switch {
	case outcome.QueueID > 0:
		out.Status = "queued_save_failed"
		out.Error = &ErrorDetail{
			Code:    "queued_save_failed",
			Message: fmt.Sprintf("Jenkins queued the build (queue_id=%d), but saving the receipt failed; do not trigger a second build: %s", outcome.QueueID, err.Error()),
		}
		return writeJSONWithCode(stdout, ExitQueuedSaveFailed, out)

	case hasStep && stepErr.Step == core.StepGetJob:
		out.Status = "error"
		out.Error = &ErrorDetail{Code: "job_lookup_failed", Message: err.Error()}
		return writeJSONWithCode(stdout, ExitError, out)

	case hasStep && stepErr.Step == core.StepPrepareTrigger:
		out.Status = "error"
		out.Error = &ErrorDetail{Code: "prepare_failed", Message: err.Error()}
		return writeJSONWithCode(stdout, ExitError, out)

	case errors.Is(err, context.DeadlineExceeded):
		out.Status = "unknown"
		out.Error = &ErrorDetail{
			Code:    "trigger_timeout_unknown",
			Message: fmt.Sprintf("trigger timed out with an unknown outcome; the build may have been queued on Jenkins, do not blindly retry: %s", err.Error()),
		}
		return writeJSONWithCode(stdout, ExitUnknown, out)

	default:
		out.Status = "refused"
		out.Error = &ErrorDetail{Code: "trigger_refused", Message: err.Error()}
		return writeJSONWithCode(stdout, ExitRefused, out)
	}
}
