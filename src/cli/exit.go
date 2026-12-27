// Package cli implements the headless jenktui-cli command-line front end.
// It emits a single JSON object on stdout and uses distinct exit codes so
// scripts and agents can tell usage errors, refused triggers, unknown timeouts,
// and receipt-persistence failures apart.
package cli

const (
	// ExitOK indicates the command succeeded.
	ExitOK = 0
	// ExitError indicates a general failure (configuration, store, lookup, etc.).
	ExitError = 1
	// ExitUsage indicates invalid arguments, flags, or unknown subcommands.
	ExitUsage = 2
	// ExitRefused indicates Jenkins refused or failed the build trigger.
	ExitRefused = 3
	// ExitUnknown indicates a timeout occurred during trigger with an unknown
	// outcome; the build may have been queued and must not be blindly retried.
	ExitUnknown = 4
	// ExitQueuedSaveFailed indicates Jenkins queued the build and returned a
	// queue ID, but saving the receipt failed; do not trigger a second build.
	ExitQueuedSaveFailed = 5
	// ExitBuildFinished indicates the target build has already finished or
	// there is nothing left to stop.
	ExitBuildFinished = 6
	// ExitBuildNotFound indicates the target build does not exist on Jenkins.
	ExitBuildNotFound = 7
	// ExitBuildFailed indicates a waited build finished with a failure result
	// (such as FAILURE, FAILED, or UNSTABLE).
	ExitBuildFailed = 8
	// ExitBuildAborted indicates a waited build was aborted (or its queue item
	// was canceled before starting).
	ExitBuildAborted = 9
	// ExitWaitTimeout indicates waiting for a triggered build hit a time limit
	// or was interrupted. The Jenkins build is not aborted.
	ExitWaitTimeout = 10
)
