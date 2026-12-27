package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/core"
)

// LogSearchOutput is the JSON payload emitted by `jenktui-cli log --search`.
type LogSearchOutput struct {
	OK              bool                  `json:"ok"`
	Status          string                `json:"status"`
	Mode            string                `json:"mode"`
	ServerID        string                `json:"server_id,omitempty"`
	Job             string                `json:"job,omitempty"`
	JobURL          string                `json:"job_url,omitempty"`
	BuildID         string                `json:"build_id,omitempty"`
	Source          string                `json:"source,omitempty"`
	TotalLines      int                   `json:"total_lines"`
	Query           string                `json:"query"`
	Regex           bool                  `json:"regex"`
	CaseInsensitive bool                  `json:"ignore_case"`
	Context         int                   `json:"context"`
	MatchCount      int                   `json:"match_count"`
	Truncated       bool                  `json:"truncated"`
	Matches         []core.LogSearchMatch `json:"matches"`
}

// StageLogOutput is the JSON payload emitted by `jenktui-cli log --failed-stage`
// and `jenktui-cli log --stage <name-or-id>`.
type StageLogOutput struct {
	OK           bool                `json:"ok"`
	Status       string              `json:"status"`
	Mode         string              `json:"mode"`
	ServerID     string              `json:"server_id,omitempty"`
	Job          string              `json:"job,omitempty"`
	JobURL       string              `json:"job_url,omitempty"`
	BuildID      string              `json:"build_id,omitempty"`
	BuildStatus  string              `json:"build_status,omitempty"`
	Source       string              `json:"source,omitempty"`
	TotalLines   int                 `json:"total_lines"`
	Stage        core.StageSummary   `json:"stage"`
	FailedStages []core.StageSummary `json:"failed_stages,omitempty"`
	LineCount    int                 `json:"line_count"`
	Lines        []core.LogLine      `json:"lines"`
}

// OutsideLogOutput is the JSON payload emitted by `jenktui-cli log --outside`.
type OutsideLogOutput struct {
	OK           bool                    `json:"ok"`
	Status       string                  `json:"status"`
	Mode         string                  `json:"mode"`
	ServerID     string                  `json:"server_id,omitempty"`
	Job          string                  `json:"job,omitempty"`
	JobURL       string                  `json:"job_url,omitempty"`
	BuildID      string                  `json:"build_id,omitempty"`
	Source       string                  `json:"source,omitempty"`
	TotalLines   int                     `json:"total_lines"`
	OutsideLines int                     `json:"outside_lines"`
	Regions      []core.OutsideLogRegion `json:"regions"`
}

func defaultSearchBuildLog(ctx context.Context, settings Settings, job, buildID string, opts core.LogSearchOptions) (core.LogSearchResult, error) {
	sess, err := core.OpenClient(settings.Server)
	if err != nil {
		return core.LogSearchResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Service.SearchBuildLog(ctx, job, buildID, opts)
}

func defaultGetFailedStageLog(ctx context.Context, settings Settings, job, buildID string) (core.StageLogResult, error) {
	sess, err := core.OpenClient(settings.Server)
	if err != nil {
		return core.StageLogResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Service.GetFailedStageLog(ctx, job, buildID)
}

func defaultGetStageLog(ctx context.Context, settings Settings, job, buildID, stage string) (core.StageLogResult, error) {
	sess, err := core.OpenClient(settings.Server)
	if err != nil {
		return core.StageLogResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Service.GetStageLog(ctx, job, buildID, stage)
}

func defaultGetOutsideStageLog(ctx context.Context, settings Settings, job, buildID string) (core.OutsideLogResult, error) {
	sess, err := core.OpenClient(settings.Server)
	if err != nil {
		return core.OutsideLogResult{}, err
	}
	defer func() { _ = sess.Close() }()
	return sess.Service.GetOutsideStageLog(ctx, job, buildID)
}

func (r Runner) runLog(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("log", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		serverID    string
		timeoutRaw  string
		jsonFlag    bool
		searchQuery string
		useRegex    bool
		ignoreCase  bool
		contextN    int
		maxMatches  int
		failedOnly  bool
		stageSelect string
		outsideOnly bool
	)
	fs.StringVar(&serverID, "server", "", "server ID from server.json")
	fs.StringVar(&timeoutRaw, "timeout", "", "request timeout duration (e.g. 15s)")
	fs.BoolVar(&jsonFlag, "json", true, "emit JSON output (always enabled)")
	noDBOverride := noDBFlag(fs)
	fs.StringVar(&searchQuery, "search", "", "search build console log for substring or regex")
	fs.BoolVar(&useRegex, "regex", false, "interpret --search as a Go regular expression")
	fs.BoolVar(&ignoreCase, "ignore-case", false, "case-insensitive matching for --search")
	fs.BoolVar(&ignoreCase, "i", false, "shorthand for --ignore-case")
	fs.IntVar(&contextN, "context", core.DefaultSearchContext, "lines of context before and after each match")
	fs.IntVar(&contextN, "C", core.DefaultSearchContext, "shorthand for --context")
	fs.IntVar(&maxMatches, "max-matches", core.DefaultMaxMatches, "maximum number of search matches to return")
	fs.BoolVar(&failedOnly, "failed-stage", false, "name the failed stage and return its log")
	fs.StringVar(&stageSelect, "stage", "", "fetch log lines for a specific stage name or ID")
	fs.BoolVar(&outsideOnly, "outside", false, "fetch log lines outside any pipeline stage")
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
		return writeUsageError(stdout, "log requires <job> and <build> arguments")
	}
	job := strings.TrimSpace(remaining[0])
	buildID := strings.TrimSpace(remaining[1])
	if job == "" || buildID == "" {
		return writeUsageError(stdout, "<job> and <build> arguments cannot be empty")
	}

	modes := 0
	if searchQuery != "" {
		modes++
	}
	if failedOnly {
		modes++
	}
	if stageSelect != "" {
		modes++
	}
	if outsideOnly {
		modes++
	}
	if modes != 1 {
		return writeUsageError(stdout, "log requires exactly one of --search, --failed-stage, --stage, or --outside")
	}

	if contextN < 0 || contextN > core.MaxSearchContext {
		return writeUsageError(stdout, fmt.Sprintf("invalid --context %d (expected 0..%d)", contextN, core.MaxSearchContext))
	}
	if maxMatches <= 0 || maxMatches > core.MaxSearchMatches {
		return writeUsageError(stdout, fmt.Sprintf("invalid --max-matches %d (expected 1..%d)", maxMatches, core.MaxSearchMatches))
	}
	if useRegex && searchQuery != "" {
		pattern := searchQuery
		if ignoreCase {
			pattern = "(?i)" + pattern
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return writeUsageError(stdout, fmt.Sprintf("invalid --search regex %q: %s", searchQuery, err.Error()))
		}
	}

	var timeoutOverride time.Duration
	if timeoutRaw != "" {
		parsed, err := time.ParseDuration(timeoutRaw)
		if err != nil || parsed <= 0 {
			return writeUsageError(stdout, fmt.Sprintf("invalid --timeout %q (expected positive duration like 15s)", timeoutRaw))
		}
		timeoutOverride = parsed
	}

	settings, err := r.LoadSettings(SettingsOptions{ServerID: serverID, NoDB: noDBOverride()})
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

	switch {
	case searchQuery != "":
		res, err := r.SearchBuildLog(reqCtx, settings, job, buildID, core.LogSearchOptions{
			Query:           searchQuery,
			Regex:           useRegex,
			CaseInsensitive: ignoreCase,
			Context:         contextN,
			MaxMatches:      maxMatches,
		})
		if err != nil {
			return writeLogError(stdout, err)
		}
		return writeJSON(stdout, LogSearchOutput{
			OK:              true,
			Status:          "ok",
			Mode:            "search",
			ServerID:        settings.Server.ID,
			Job:             res.JobName,
			JobURL:          res.JobURL,
			BuildID:         res.BuildID,
			Source:          res.Source,
			TotalLines:      res.TotalLines,
			Query:           res.Query,
			Regex:           res.Regex,
			CaseInsensitive: res.CaseInsensitive,
			Context:         res.Context,
			MatchCount:      len(res.Matches),
			Truncated:       res.Truncated,
			Matches:         res.Matches,
		})

	case failedOnly:
		res, err := r.GetFailedStageLog(reqCtx, settings, job, buildID)
		if err != nil {
			return writeLogError(stdout, err)
		}
		return writeStageLogOutput(stdout, settings.Server.ID, "failed_stage", res)

	case stageSelect != "":
		res, err := r.GetStageLog(reqCtx, settings, job, buildID, stageSelect)
		if err != nil {
			return writeLogError(stdout, err)
		}
		return writeStageLogOutput(stdout, settings.Server.ID, "stage", res)

	default:
		res, err := r.GetOutsideStageLog(reqCtx, settings, job, buildID)
		if err != nil {
			return writeLogError(stdout, err)
		}
		return writeJSON(stdout, OutsideLogOutput{
			OK:           true,
			Status:       "ok",
			Mode:         "outside",
			ServerID:     settings.Server.ID,
			Job:          res.JobName,
			JobURL:       res.JobURL,
			BuildID:      res.BuildID,
			Source:       res.Source,
			TotalLines:   res.TotalLines,
			OutsideLines: res.OutsideLines,
			Regions:      res.Regions,
		})
	}
}

func writeStageLogOutput(stdout io.Writer, serverID, mode string, res core.StageLogResult) int {
	return writeJSON(stdout, StageLogOutput{
		OK:           true,
		Status:       "ok",
		Mode:         mode,
		ServerID:     serverID,
		Job:          res.JobName,
		JobURL:       res.JobURL,
		BuildID:      res.BuildID,
		BuildStatus:  res.BuildStatus,
		Source:       res.Source,
		TotalLines:   res.TotalLines,
		Stage:        res.Stage,
		FailedStages: res.FailedStages,
		LineCount:    len(res.Lines),
		Lines:        res.Lines,
	})
}

func writeLogError(stdout io.Writer, err error) int {
	var stepErr *core.StepError
	if errors.As(err, &stepErr) {
		switch stepErr.Step {
		case core.StepParseBuildID:
			return writeUsageError(stdout, err.Error())
		case core.StepGetJob:
			return writeGeneralError(stdout, "job_lookup_failed", err.Error())
		case core.StepGetBuild:
			return writeGeneralError(stdout, "build_lookup_failed", err.Error())
		case core.StepGetStages:
			switch {
			case errors.Is(err, core.ErrNoFailedStage):
				return writeGeneralError(stdout, "no_failed_stage", err.Error())
			case errors.Is(err, core.ErrStageNotFound):
				return writeGeneralError(stdout, "stage_not_found", err.Error())
			default:
				return writeGeneralError(stdout, "stages_fetch_failed", err.Error())
			}
		case core.StepGetLog:
			return writeGeneralError(stdout, "log_fetch_failed", err.Error())
		case core.StepSearchLog:
			return writeUsageError(stdout, err.Error())
		}
	}
	return writeGeneralError(stdout, "log_fetch_failed", err.Error())
}
