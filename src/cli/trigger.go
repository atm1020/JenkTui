package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/core"
)

// TriggerOutput is the JSON payload emitted by `jenktui-cli trigger`.
type TriggerOutput struct {
	OK       bool         `json:"ok"`
	Status   string       `json:"status"`
	ServerID string       `json:"server_id,omitempty"`
	Job      string       `json:"job,omitempty"`
	JobURL   string       `json:"job_url,omitempty"`
	IntentID string       `json:"intent_id,omitempty"`
	QueueID  int64        `json:"queue_id,omitempty"`
	Actor    string       `json:"actor,omitempty"`
	Error    *ErrorDetail `json:"error,omitempty"`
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
	sess, err := core.Open(settings.Server, settings.DataDir, core.ActorAgent)
	if err != nil {
		return core.TriggerOutcome{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Service.TriggerJob(ctx, job, params)
}

func (r Runner) runTrigger(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trigger", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		serverID   string
		timeoutRaw string
		jsonFlag   bool
		params     paramFlag
	)
	fs.StringVar(&serverID, "server", "", "server ID from server.json")
	fs.StringVar(&timeoutRaw, "timeout", "", "request timeout duration (e.g. 15s)")
	fs.BoolVar(&jsonFlag, "json", true, "emit JSON output (always enabled)")
	fs.Var(&params, "param", "build parameter in KEY=VALUE form (repeatable)")
	fs.Var(&params, "p", "shorthand for --param")
	_ = jsonFlag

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

	outcome, err := r.TriggerJob(reqCtx, settings, job, map[string]string(params))
	return writeTriggerResult(stdout, settings.Server.ID, job, outcome, err)
}

func writeTriggerResult(stdout io.Writer, serverID, jobArg string, outcome core.TriggerOutcome, err error) int {
	out := TriggerOutput{
		ServerID: serverID,
		Job:      outcome.JobName,
		JobURL:   outcome.JobURL,
		IntentID: outcome.IntentID,
		QueueID:  outcome.QueueID,
		Actor:    string(core.ActorAgent),
	}
	if out.Job == "" {
		out.Job = jobArg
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
		out.OK = false
		out.Status = "queued_save_failed"
		out.Error = &ErrorDetail{
			Code:    "queued_save_failed",
			Message: fmt.Sprintf("Jenkins queued the build (queue_id=%d), but saving the receipt failed; do not trigger a second build: %s", outcome.QueueID, err.Error()),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitQueuedSaveFailed

	case hasStep && stepErr.Step == core.StepGetJob:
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

	case hasStep && stepErr.Step == core.StepPrepareTrigger:
		out.OK = false
		out.Status = "error"
		out.Error = &ErrorDetail{
			Code:    "prepare_failed",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitError

	case errors.Is(err, context.DeadlineExceeded):
		out.OK = false
		out.Status = "unknown"
		out.Error = &ErrorDetail{
			Code:    "trigger_timeout_unknown",
			Message: fmt.Sprintf("trigger timed out with an unknown outcome; the build may have been queued on Jenkins, do not blindly retry: %s", err.Error()),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitUnknown

	default:
		out.OK = false
		out.Status = "refused"
		out.Error = &ErrorDetail{
			Code:    "trigger_refused",
			Message: err.Error(),
		}
		if writeJSON(stdout, out) != ExitOK {
			return ExitError
		}
		return ExitRefused
	}
}
