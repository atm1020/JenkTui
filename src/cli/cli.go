package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/atm1020/jenktui/src/core"
	"github.com/atm1020/jenktui/src/version"
)

// Runner wires injectable dependencies for testing without global state.
type Runner struct {
	LoadSettings       func(opts SettingsOptions) (Settings, error)
	TriggerJob         func(ctx context.Context, settings Settings, job string, params map[string]string) (core.TriggerOutcome, error)
	TriggerAndWait     func(ctx context.Context, triggerTimeout time.Duration, settings Settings, job string, params map[string]string) (core.TriggerOutcome, core.WaitOutcome, error)
	AbortBuild         func(ctx context.Context, settings Settings, job, buildID string) (AbortOutcome, error)
	SearchBuildLog     func(ctx context.Context, settings Settings, job, buildID string, opts core.LogSearchOptions) (core.LogSearchResult, error)
	GetFailedStageLog  func(ctx context.Context, settings Settings, job, buildID string) (core.StageLogResult, error)
	GetStageLog        func(ctx context.Context, settings Settings, job, buildID, stage string) (core.StageLogResult, error)
	GetOutsideStageLog func(ctx context.Context, settings Settings, job, buildID string) (core.OutsideLogResult, error)
}

func defaultRunner() Runner {
	return Runner{
		LoadSettings:       defaultResolveSettings,
		TriggerJob:         defaultTriggerJob,
		TriggerAndWait:     defaultTriggerAndWait,
		AbortBuild:         defaultAbortBuild,
		SearchBuildLog:     defaultSearchBuildLog,
		GetFailedStageLog:  defaultGetFailedStageLog,
		GetStageLog:        defaultGetStageLog,
		GetOutsideStageLog: defaultGetOutsideStageLog,
	}
}

// Run executes jenktui-cli with the given arguments and returns a process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return defaultRunner().Run(ctx, args, stdout, stderr)
}

// Run dispatches subcommands and writes JSON responses to stdout.
func (r Runner) Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return writeUsageError(stdout, "missing subcommand (expected: trigger, abort, log, version, help)")
	}

	switch args[0] {
	case "trigger":
		return r.runTrigger(ctx, args[1:], stdout, stderr)
	case "abort":
		return r.runAbort(ctx, args[1:], stdout, stderr)
	case "log":
		return r.runLog(ctx, args[1:], stdout, stderr)
	case "version", "--version", "-v":
		if len(args) > 1 {
			return writeUsageError(stdout, fmt.Sprintf("unexpected argument %q for version command", args[1]))
		}
		return writeJSON(stdout, VersionOutput{
			OK:      true,
			Version: version.Version,
			Commit:  version.Commit,
			Date:    version.Date,
			Full:    version.Full(),
		})
	case "help", "--help", "-h":
		printUsage(stderr)
		return ExitOK
	default:
		return writeUsageError(stdout, fmt.Sprintf("unknown subcommand %q (expected: trigger, abort, log, version, help)", args[0]))
	}
}
