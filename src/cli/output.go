package cli

import (
	"encoding/json"
	"fmt"
	"io"
)

// ErrorDetail carries a machine-readable error code and human-readable message.
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// VersionOutput is the JSON payload for `jenktui-cli version` / `--version`.
type VersionOutput struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	Date    string `json:"date,omitempty"`
	Full    string `json:"full"`
}

// ErrorOutput is the JSON payload for command, usage, and setup errors.
type ErrorOutput struct {
	OK     bool        `json:"ok"`
	Status string      `json:"status"`
	Error  ErrorDetail `json:"error"`
}

func writeJSONWithCode(w io.Writer, exitCode int, v any) int {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ExitError
	}
	return exitCode
}

func writeJSON(w io.Writer, v any) int {
	return writeJSONWithCode(w, ExitOK, v)
}

func writeError(stdout io.Writer, exitCode int, status, code, message string) int {
	return writeJSONWithCode(stdout, exitCode, ErrorOutput{
		OK:     false,
		Status: status,
		Error: ErrorDetail{
			Code:    code,
			Message: message,
		},
	})
}

func writeUsageError(stdout io.Writer, msg string) int {
	return writeError(stdout, ExitUsage, "usage_error", "usage_error", msg)
}

func writeGeneralError(stdout io.Writer, code, msg string) int {
	return writeError(stdout, ExitError, "error", code, msg)
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `jenktui-cli - headless CLI for JenkTui

Usage:
  jenktui-cli trigger [flags] <job>
  jenktui-cli abort [flags] <job> <build>
  jenktui-cli log [flags] <job> <build>
  jenktui-cli version
  jenktui-cli help

Subcommands:
  trigger    Trigger a Jenkins build (pass --agent to label as actor "agent")
  abort      Stop a running Jenkins build
  log        Search a build log, fetch a failed/named stage log, or fetch outside-stage lines
  version    Print shared build version information as JSON
  help       Show this help text

Database mode:
  By default, trigger persists intents to runs.db. To run without a database:
    --no-db / --no-db=false   Flag (highest priority)
    JENKTUI_NO_DB=<bool>      Environment variable (overrides config.json)
    "no_db": true             Setting in config.json (lowest priority)

Exit codes:
  0  Success
  1  General error (config, store, lookup, or unexpected failure)
  2  Usage error (invalid command, flag, parameter, or missing job/build)
  3  Request refused by Jenkins (trigger or abort)
  4  Timeout with unknown outcome (do not blindly retry)
  5  Build queued on Jenkins, but saving the receipt failed (queue_id included)
  6  Build already finished or nothing to stop
  7  Build not found on Jenkins
  8  Waited build finished with a failure result
  9  Waited build was aborted
  10 Wait timed out or was interrupted (Jenkins build was not aborted)
`)
}
