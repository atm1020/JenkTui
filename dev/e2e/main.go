// Command e2e runs isolated Go end-to-end scenarios sequentially against one
// owned disposable Jenkins LTS environment.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string { return strings.Join(*s, ",") }
func (s *stringSliceFlag) Set(val string) error {
	*s = append(*s, val)
	return nil
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	reg := NewRegistry()
	if err := registerDefaultScenarios(reg); err != nil {
		fmt.Fprintf(os.Stderr, "e2e: registration: %v; fix registerDefaultScenarios\n", err)
		os.Exit(1)
	}
	os.Exit(runCLI(ctx, os.Args[1:], reg, os.Stdout, os.Stderr))
}

type cliDeps struct {
	repoRoot       string
	builder        BinaryBuilder
	env            EnvironmentBackend
	sessionFactory SessionFactory
}

func runCLI(ctx context.Context, args []string, reg *Registry, stdout, stderr io.Writer) int {
	return runCLIWithDeps(ctx, args, reg, cliDeps{}, stdout, stderr)
}

func runCLIWithDeps(ctx context.Context, args []string, reg *Registry, deps cliDeps, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("e2e", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		suiteFlag    = fs.String("suite", "", "Suite to run: smoke (default when -scenario is unset) or full (all scenarios)")
		scenarioFlag stringSliceFlag
		shardFlag    = fs.String("shard", "", "Run one duration-balanced shard of the full suite, as index/count (1-based)")
		planFlag     = fs.Int("shard-plan", 0, "Print the JSON assignment for this many shards without starting Jenkins (standalone)")
		verifyFlag   = fs.String("shard-verify", "", "Combine and verify downloaded shard summaries in this directory without starting Jenkins (standalone)")
		countFlag    = fs.Int("shard-count", 0, "With -shard-verify: planned number of shards")
		hashFlag     = fs.String("shard-image-hash", "", "With -shard-verify: fixture image hash every shard must have booted from")
		seededFlag   = fs.String("shard-seeded-digest", "", "With -shard-verify: registry digest of the seeded image every shard must have pulled")
		baseFlag     = fs.String("shard-base-digest", "", "With -shard-verify: registry digest of the base image every shard must have pulled")
		runFlag      = fs.String("shard-run-id", "", "With -shard-verify: workflow run ID every leg.json must name")
		attemptFlag  = fs.String("shard-run-attempt", "", "With -shard-verify: run attempt every leg.json must name")
		shaFlag      = fs.String("shard-sha", "", "With -shard-verify: revision every leg.json must name")
		resultFlag   = fs.String("shard-result", "", "With -shard-verify: result of the shard jobs, as in needs.<job>.result")
		combinedFlag = fs.String("shard-output", "", "With -shard-verify: path of the combined summary.json to write")
		listFlag     = fs.Bool("list", false, "List registered suites and scenario IDs without starting Jenkins")
		validateFlag = fs.Bool("validate", false, "Validate scenario registrations offline (standalone)")
		replayFlag   = fs.String("replay", "", "Replay a supported failure bundle directory against new disposable Jenkins")
		coverageFlag = fs.Bool("coverage", false, "Report the route inventory without starting Jenkins")
		formatFlag   = fs.String("format", "text", "Coverage output format: text or json")
		summaryFlag  = fs.String("summary", "", "Optional suite summary.json to overlay on the coverage inventory")
		portFlag     = fs.Int("port", 0, "Disposable loopback port for Jenkins (0 allocates a free port)")
		imageFlag    = fs.String("image", "", "Optional local Jenkins LTS Docker image override")
		timeoutFlag  = fs.Duration("timeout", defaultSuiteTimeout, "Timeout for Jenkins startup and fixture preparation")
		pollFlag     = fs.Duration("poll-interval", defaultPollInterval, "Poll interval for Jenkins readiness")
		failFastFlag = fs.Bool("fail-fast", false, "Stop running remaining scenarios after the first failure")
		evidRootFlag = fs.String("evidence-root", "", "Optional evidence output directory (default: <repo>/dist/e2e)")
		stateRootFlg = fs.String("state-root", "", "Optional disposable state directory")
		failureOut   = fs.String("failure-output", "", "Export bounded, sanitized bundles on suite failure to a new directory")
	)
	fs.Var(&scenarioFlag, "scenario", "Scenario ID to run (repeatable or comma-separated; runs in listed order)")

	fs.Usage = func() {
		fmt.Fprintf(stderr, `Usage: go run ./dev/e2e [flags]

Run isolated JenkTui E2E scenarios sequentially against one owned disposable
Jenkins LTS instance (never touches developer jenkins-lts on :8080).

Examples:
  go run ./dev/e2e -list
  go run ./dev/e2e -validate
  go run ./dev/e2e -coverage
  go run ./dev/e2e -coverage -format json -summary dist/e2e/<run-id>/summary.json
  go run ./dev/e2e -replay dist/e2e/<run-id>/scenarios/<scenario-run-id>/failure-bundle
  go run ./dev/e2e -suite full
  go run ./dev/e2e -shard-plan 4
  go run ./dev/e2e -shard 1/4
  go run ./dev/e2e -shard-verify downloads -shard-count 4 -shard-image-hash <hash> -shard-seeded-digest <digest> -shard-base-digest <digest> -shard-run-id local -shard-run-attempt 0 -shard-sha <sha> -shard-result success -shard-output summary.json
  go run ./dev/e2e -scenario home-authenticated
  go run ./dev/e2e -scenario home-restart-state,home-authenticated

Flags:
`)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "e2e: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	if *validateFlag {
		if fs.NFlag() != 1 {
			fmt.Fprintln(stderr, "e2e: -validate must be used alone")
			return 2
		}
		if err := validateCLIRegistrations(ctx, deps.repoRoot, reg); err != nil {
			fmt.Fprintf(stderr, "e2e: registration: %v\n", err)
			return 1
		}
		fmt.Fprintln(stdout, "e2e: scenario registrations valid")
		return 0
	}

	var replaySet, shardSet, planSet bool
	verifyFlags := 0
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "shard-verify", "shard-count", "shard-image-hash", "shard-seeded-digest", "shard-base-digest", "shard-run-id", "shard-run-attempt", "shard-sha", "shard-result", "shard-output":
			verifyFlags++
		}
		replaySet = replaySet || f.Name == "replay"
		shardSet = shardSet || f.Name == "shard"
		planSet = planSet || f.Name == "shard-plan"
	})
	if planSet {
		if fs.NFlag() != 1 {
			fmt.Fprintln(stderr, "e2e: -shard-plan must be used alone")
			return 2
		}
		plan, err := planShards(reg, *planFlag, observedWeightsMS)
		if err != nil {
			fmt.Fprintf(stderr, "e2e: %v\n", err)
			return 2
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(plan); err != nil {
			fmt.Fprintf(stderr, "e2e: shard plan: %v\n", err)
			return 1
		}
		return 0
	}
	if verifyFlags > 0 {
		if verifyFlags != 10 || fs.NFlag() != 10 || *verifyFlag == "" || *hashFlag == "" || *runFlag == "" ||
			!digestPattern.MatchString(*seededFlag) || !digestPattern.MatchString(*baseFlag) ||
			*attemptFlag == "" || *shaFlag == "" || *combinedFlag == "" {
			fmt.Fprintln(stderr, "e2e: -shard-verify requires -shard-count, -shard-image-hash, -shard-seeded-digest and -shard-base-digest (sha256 digests), -shard-run-id, -shard-run-attempt, -shard-sha, -shard-result and -shard-output, and no other options")
			return 2
		}
		want := shardExpectation{
			Count: *countFlag, ImageHash: *hashFlag,
			RunID: *runFlag, RunAttempt: *attemptFlag, SHA: *shaFlag,
			SeededDigest: *seededFlag, BaseDigest: *baseFlag,
		}
		return runShardVerify(reg, *verifyFlag, want, *resultFlag, *combinedFlag, stdout, stderr)
	}
	if replaySet {
		if fs.NFlag() != 1 || *replayFlag == "" {
			fmt.Fprintln(stderr, "e2e: -replay requires a bundle directory and cannot be combined with other options")
			return 2
		}
		return runReplayCLI(ctx, *replayFlag, reg, deps, stdout, stderr)
	}

	var suiteSet, coverageOptions bool
	var nonCoverageFlag string
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "coverage":
		case "format", "summary":
			coverageOptions = true
		default:
			nonCoverageFlag = f.Name
			suiteSet = suiteSet || f.Name == "suite"
		}
	})
	if *coverageFlag {
		if nonCoverageFlag != "" || (*formatFlag != "text" && *formatFlag != "json") {
			fmt.Fprintln(stderr, "e2e: -coverage accepts only -format text|json and -summary path")
			return 2
		}
		if err := writeCoverageReport(stdout, *formatFlag, *summaryFlag, reg); err != nil {
			fmt.Fprintf(stderr, "e2e: coverage: %v\n", err)
			return 1
		}
		return 0
	}
	if coverageOptions {
		fmt.Fprintln(stderr, "e2e: -format and -summary require -coverage")
		return 2
	}
	if *listFlag {
		if shardSet {
			fmt.Fprintln(stderr, "e2e: -shard cannot be combined with -list")
			return 2
		}
		printScenarioList(stdout, reg)
		return 0
	}

	sel := Selection{
		Suite:       *suiteFlag,
		SuiteSet:    suiteSet,
		ScenarioIDs: scenarioFlag,
	}
	if shardSet {
		if suiteSet || len(scenarioFlag) > 0 {
			fmt.Fprintln(stderr, "e2e: -shard cannot be combined with -suite or -scenario")
			return 2
		}
		ids, err := shardScenarioIDs(reg, *shardFlag)
		if err != nil {
			fmt.Fprintf(stderr, "e2e: %v\n", err)
			return 2
		}
		sel = Selection{ScenarioIDs: ids}
	}
	// Validate selection before locating repo or starting Docker so invalid
	// selections fail fast offline with exit code 2.
	if _, err := reg.Select(sel); err != nil {
		fmt.Fprintf(stderr, "e2e: %v\n", err)
		return 2
	}

	repoRoot := deps.repoRoot
	if repoRoot == "" {
		var err error
		repoRoot, err = driver.FindRepoRoot(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "e2e: %v\n", err)
			return 1
		}
	}

	runner := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:       repoRoot,
		StateRoot:      *stateRootFlg,
		EvidenceRoot:   *evidRootFlag,
		FailureOutput:  *failureOut,
		Port:           *portFlag,
		Image:          *imageFlag,
		Timeout:        *timeoutFlag,
		PollInterval:   *pollFlag,
		FailFast:       *failFastFlag,
		CommandArgs:    slices.Clone(args),
		Selection:      sel,
		Stdout:         stdout,
		Stderr:         stderr,
		Builder:        deps.builder,
		Env:            deps.env,
		SessionFactory: deps.sessionFactory,
	})

	report, err := runner.Run(ctx)
	if err != nil {
		if report.Canceled || errors.Is(err, context.Canceled) {
			fmt.Fprintf(stderr, "e2e: cancelled (%s; evidence: %s)\n", formatSuiteCounts(report.Counts), report.EvidenceDir)
			return 130
		}
		fmt.Fprintf(stderr, "e2e: FAILED: %v (%s; evidence: %s)\n", err, formatSuiteCounts(report.Counts), report.EvidenceDir)
		return 1
	}

	fmt.Fprintf(stdout, "e2e: completed in %s (%s; evidence: %s)\n",
		time.Duration(report.DurationMS)*time.Millisecond, formatSuiteCounts(report.Counts), report.EvidenceDir)
	return 0
}

func formatSuiteCounts(c SuiteCounts) string {
	return fmt.Sprintf("selected=%d, executed=%d, missing=%d, passed=%d, skipped=%d, failed=%d, expected-failure=%d, unexpected-pass=%d",
		c.Selected, c.Executed, c.Missing, c.Passed, c.Skipped, c.Failed, c.ExpectedFailure, c.UnexpectedPass)
}

func validateCLIRegistrations(ctx context.Context, repoRoot string, reg *Registry) error {
	if repoRoot == "" {
		var err error
		repoRoot, err = driver.FindRepoRoot(ctx)
		if err != nil {
			return err
		}
	}
	return validateDefaultRegistrations(os.DirFS(repoRoot), reg)
}

func printScenarioList(w io.Writer, reg *Registry) {
	scenarios := reg.List()
	if len(scenarios) == 0 {
		fmt.Fprintln(w, "No scenarios registered.")
		return
	}
	fmt.Fprintf(w, "Suites: %s\n\n", strings.Join(reg.Suites(), ", "))
	for _, sc := range scenarios {
		membership := FullSuiteName
		if sc.Suite == DefaultSuiteName {
			membership = DefaultSuiteName + "," + FullSuiteName
		}
		fmt.Fprintf(w, "%-28s  suites=%-10s  seed=%-8s  %s\n", sc.ID, membership, sc.SeedProfile, sc.Description)
	}
}
