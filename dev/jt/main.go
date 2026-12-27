// Command jt drives a real, isolated JenkTui instance in a private tmux
// server so agents can verify features the way a user sees them. Every
// command takes a RUN id; one RUN is one isolated $HOME (config, runs.db,
// logs, cache) plus one private tmux socket. Run `jt --help`.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const usageText = `jt — drive an isolated JenkTui instance or inspect a saved failure offline.

Build once per session from the repo root, then call the binary:
  go build -o dist/bin/jt ./dev/jt && J=dist/bin/jt

Live commands take a RUN id (any [A-Za-z0-9_-] slug you choose). One RUN =
one isolated $HOME (config, runs.db, logs, cache) + one private tmux socket.

  jt up      RUN            build the app, write isolated config, launch, wait for ready
  jt cli     RUN ARG...     build/run jenktui-cli with isolated HOME and return its exit code
  jt doctor  RUN            read-only health check of that instance
  jt keys    RUN KEY...     tmux send-keys (named keys: Enter Escape C-p C-b Tab Up ...)
  jt type    RUN TEXT       send TEXT literally (no key-name interpretation)
  jt wait    RUN REGEX [S]  poll the screen until REGEX matches (default 20s)
  jt crumb   RUN REGEX [S]  like wait, but only the footer row (breadcrumb + toast);
                            use it to prove WHICH page is active (dialogs overlay old text)
  jt assert  RUN FLAGS...   assert region/selection/alignment/clipping/style on one frame
  jt snapshot RUN NAME ...  compare (or explicitly --update) a cell-aware visual baseline
  jt screen  RUN            print the current screen (plain text)
  jt snap    RUN NAME       save screen to evidence as NAME.txt (+ NAME.ansi)
  jt note    RUN TEXT       append a line to the evidence transcript
  jt db      RUN SQL        read-only query against the instance's runs.db
  jt jenkins RUN PATH       GET PATH from the local Jenkins (e.g. /job/QA/api/json)
  jt log     RUN [N]        tail the instance's jenktui.log (default 40 lines)
  jt down    RUN            stop instance, copy logs+db into evidence, delete state
  jt attach  RUN            view a live RUN's tmux pane without attaching a client
  jt watch   [FLAGS]        follow E2E runner tmux sessions without attaching a client
  jt list                   list RUNs that still have state (candidates for down)
  jt inspect BUNDLE FLAGS   inspect a saved v1 failure bundle without a live RUN
  jt repro FLAGS            validate and replay a CI failure bundle in isolation

Run "jt COMMAND --help" for details and examples.

Env overrides:
  JT_JENKINS_URL      (default http://127.0.0.1:8080, must be loopback; https allowed)
  JT_CA_CERT          PEM CA certificate for an https JT_JENKINS_URL; written into
                      server.json as ca_cert_path. Set up the TLS stack with:
                      go run ./dev/certs && task jenkins:tls
  JT_JENKINS_USER     (default admin)    JT_JENKINS_TOKEN (default admin)
  JT_STATE_ROOT       (default ${TMPDIR:-/tmp}/jenktui-verify)  — deleted by down
  JT_EVIDENCE_ROOT    (default <repo>/dist/verify)              — survives down
  JT_BINARY           path to an already-built jenktui binary (default: go build
                      into $JT_STATE_ROOT/RUN/jenktui on launch)
  JT_COLS / JT_ROWS   terminal size (default 160x45)
  JT_CONFIG_JSON      replacement config.json (JSON object; missing fields use defaults)
  JT_EDITOR           set EDITOR in the app environment (e.g., a script for
                      deterministic Replay/script editing without a human editor)
  JT_DEVELOPMENT=1    start the app with DEVELOPMENT=1 (pprof on localhost:6060; one
                      instance at a time) for ` + "`go run ./dev/perf live`" + `
  JT_SECOND_SERVER=1  add a second server.json entry (id local-b, name "Local B",
                      same Jenkins) so the server selector has something to switch to

Exit codes: 0 ok, 1 failure (timeout, app died, check failed), 2 usage error.
`

type usageError struct {
	msg      string
	examples []string
}

func (e *usageError) Error() string { return e.msg }

func usageErr(msg string, examples ...string) error {
	return &usageError{msg: msg, examples: examples}
}

type command struct {
	help string
	// min/max positional arguments after RUN; max < 0 means unbounded.
	min, max int
	run      func(context.Context, *driver.Session, []string, io.Writer, io.Writer) error
}

var commands = map[string]command{
	"up":       {helpUp, 0, 0, cmdUp},
	"cli":      {helpCli, 1, -1, cmdCLI},
	"doctor":   {helpDoctor, 0, 0, cmdDoctor},
	"keys":     {helpKeys, 1, -1, cmdKeys},
	"type":     {helpType, 1, 1, cmdType},
	"wait":     {helpWait, 1, 2, cmdWait},
	"crumb":    {helpCrumb, 1, 2, cmdCrumb},
	"assert":   {helpAssert, 1, -1, cmdAssert},
	"snapshot": {helpSnapshot, 1, -1, cmdSnapshot},
	"screen":   {helpScreen, 0, 0, cmdScreen},
	"snap":     {helpSnap, 1, 1, cmdSnap},
	"note":     {helpNote, 1, -1, cmdNote},
	"db":       {helpDB, 1, 1, cmdDB},
	"jenkins":  {helpJenkins, 1, 1, cmdJenkins},
	"log":      {helpLog, 0, 1, cmdLog},
	"attach":   {helpAttach, 0, 0, cmdAttach},
	"down":     {helpDown, 0, 0, cmdDown},
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	err := dispatch(ctx, args, stdout, stderr)
	var ue *usageError
	var ec exitCodeError
	switch {
	case err == nil:
		return 0
	case errors.As(err, &ec):
		return ec.code
	case errors.As(err, &ue):
		fmt.Fprintf(stderr, "jt: error: %s\n", ue.msg)
		for _, ex := range ue.examples {
			fmt.Fprintf(stderr, "  %s\n", ex)
		}
		return 2
	default:
		fmt.Fprintf(stderr, "jt: %v\n", err)
		return 1
	}
}

func dispatch(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || isHelp(args[0]) || args[0] == "help" {
		fmt.Fprint(stdout, usageText)
		return nil
	}
	name, rest := args[0], args[1:]
	if name == "inspect" {
		return cmdInspect(rest, stdout)
	}
	if name == "repro" {
		return cmdRepro(ctx, rest, stdout, stderr)
	}
	if name == "watch" {
		return cmdWatch(ctx, rest, stdout, stderr)
	}
	if name == "list" {
		if len(rest) > 0 && isHelp(rest[0]) {
			fmt.Fprint(stdout, helpList)
			return nil
		}
		cfg, err := loadConfig(ctx)
		if err != nil {
			return err
		}
		return cmdList(cfg, stdout)
	}
	cmd, ok := commands[name]
	if !ok {
		return usageErr(fmt.Sprintf("unknown command %q", name), "jt --help", "jt up demo")
	}
	// --help is honored anywhere except as literal text for type/note or args for cli.
	if len(rest) > 0 && isHelp(rest[0]) || len(rest) > 1 && isHelp(rest[len(rest)-1]) && name != "type" && name != "note" && name != "cli" {
		fmt.Fprint(stdout, cmd.help)
		return nil
	}
	if len(rest) == 0 {
		return usageErr(name+" needs a RUN id", exampleOf(cmd.help))
	}
	runID, params := rest[0], rest[1:]
	if err := driver.ValidateRunID(runID); err != nil {
		return usageErr(fmt.Sprintf("RUN id %q must match [A-Za-z0-9_-]+", runID), exampleOf(cmd.help))
	}
	if len(params) < cmd.min || cmd.max >= 0 && len(params) > cmd.max {
		return usageErr(fmt.Sprintf("%s got %d argument(s) after RUN", name, len(params)), exampleOf(cmd.help))
	}
	cfg, err := loadConfig(ctx)
	if err != nil {
		return err
	}
	s, err := driver.NewSession(cfg, runID)
	if err != nil {
		return mapConfigErr(err)
	}
	return cmd.run(ctx, s, params, stdout, stderr)
}

func isHelp(arg string) bool { return arg == "-h" || arg == "--help" }

// exampleOf returns the first example invocation from a help text.
func exampleOf(help string) string {
	_, after, ok := strings.Cut(help, "Examples:\n")
	if !ok {
		return "jt --help"
	}
	line, _, _ := strings.Cut(after, "\n")
	return strings.TrimSpace(line)
}

func loadConfig(ctx context.Context) (driver.Config, error) {
	cfg, err := driver.LoadConfigFromEnv(ctx)
	if err != nil {
		return driver.Config{}, mapConfigErr(err)
	}
	return cfg, nil
}

func mapConfigErr(err error) error {
	if !errors.Is(err, driver.ErrInvalidConfig) {
		return err
	}
	msg := strings.TrimPrefix(err.Error(), driver.ErrInvalidConfig.Error()+": ")
	switch {
	case strings.Contains(msg, "JT_CONFIG_JSON"):
		return usageErr(msg, `JT_CONFIG_JSON='{"theme":"Nord","notification":{"desktop_enabled":false}}' jt up demo`)
	case strings.Contains(msg, "JT_BINARY"):
		return usageErr(msg, "JT_BINARY=dist/bin/jenktui jt up demo")
	case strings.Contains(msg, "JT_ROWS"):
		return usageErr(msg, "JT_ROWS=200 jt up demo")
	default:
		return usageErr(msg, "JT_COLS=200 jt up demo")
	}
}

func mapNotRunning(err error, runID string) error {
	if errors.Is(err, driver.ErrNotRunning) {
		return usageErr(fmt.Sprintf("no instance for RUN=%s", runID), "jt up "+runID)
	}
	return err
}

func cmdList(cfg driver.Config, w io.Writer) error {
	runs, err := driver.ListRuns(cfg.StateRoot)
	if err != nil {
		return err
	}
	for _, r := range runs {
		fmt.Fprintf(w, "%s\tstate=%s\n", r.RunID, r.StateDir)
	}
	return nil
}

func cmdUp(ctx context.Context, s *driver.Session, _ []string, stdout, stderr io.Writer) error {
	res, err := s.Up(ctx)
	if err != nil {
		if errors.Is(err, driver.ErrAlreadyRunning) {
			return usageErr(fmt.Sprintf("RUN=%s already running", s.RunID()), "jt down "+s.RunID(), "or pick another RUN id")
		}
		var we *driver.WaitError
		if errors.As(err, &we) {
			if we.Screen != "" {
				fmt.Fprintf(stderr, "--- screen ---\n%s", we.Screen)
			}
			return fmt.Errorf("%w; see: jt log %s; then: jt down %s", err, s.RunID(), s.RunID())
		}
		return err
	}
	fmt.Fprintf(stdout, "ready RUN=%s state=%s  evidence=%s\n", res.RunID, res.State, res.EvidenceDir)
	return nil
}

func cmdDoctor(ctx context.Context, s *driver.Session, _ []string, stdout, _ io.Writer) error {
	report, err := s.Doctor(ctx)
	report.Format(stdout)
	return err
}

func cmdKeys(ctx context.Context, s *driver.Session, args []string, _, _ io.Writer) error {
	return mapNotRunning(s.SendKeys(ctx, args...), s.RunID())
}

func cmdType(ctx context.Context, s *driver.Session, args []string, _, _ io.Writer) error {
	return mapNotRunning(s.Type(ctx, args[0]), s.RunID())
}

func cmdWait(ctx context.Context, s *driver.Session, args []string, stdout, stderr io.Writer) error {
	return cmdWaitNamed(ctx, s, "wait", args, stdout, stderr)
}

func cmdCrumb(ctx context.Context, s *driver.Session, args []string, stdout, stderr io.Writer) error {
	return cmdWaitNamed(ctx, s, "crumb", args, stdout, stderr)
}

func cmdWaitNamed(ctx context.Context, s *driver.Session, name string, args []string, stdout, stderr io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !s.Alive(ctx) {
		return usageErr(fmt.Sprintf("no instance for RUN=%s", s.RunID()), "jt up "+s.RunID())
	}
	re, err := regexp.Compile(args[0])
	if err != nil {
		return usageErr(fmt.Sprintf("bad REGEX: %v", err), "jt "+name+" demo 'Health Score'")
	}
	timeout := driver.DefaultWaitTimeout
	if len(args) == 2 {
		secs, err := strconv.ParseFloat(args[1], 64)
		if err != nil || secs <= 0 {
			return usageErr(fmt.Sprintf("SECONDS %q must be a positive number", args[1]), "jt "+name+" demo 'Health Score' 30")
		}
		timeout = time.Duration(secs * float64(time.Second))
	}
	if name == "crumb" {
		_, err = s.WaitCrumb(ctx, re, timeout)
	} else {
		_, err = s.Wait(ctx, re, timeout)
	}
	if err != nil {
		var we *driver.WaitError
		if errors.As(err, &we) && we.Screen != "" {
			fmt.Fprintf(stderr, "--- screen ---\n%s", we.Screen)
		}
		return mapNotRunning(err, s.RunID())
	}
	fmt.Fprintf(stdout, "%s matched /%s/\n", name, args[0])
	return nil
}

func cmdScreen(ctx context.Context, s *driver.Session, _ []string, stdout, _ io.Writer) error {
	screen, err := s.Screen(ctx)
	if err != nil {
		return mapNotRunning(err, s.RunID())
	}
	fmt.Fprint(stdout, screen)
	return nil
}

func cmdSnap(ctx context.Context, s *driver.Session, args []string, stdout, _ io.Writer) error {
	res, err := s.Snap(ctx, args[0])
	if err != nil {
		if errors.Is(err, driver.ErrInvalidArg) {
			return usageErr(fmt.Sprintf("snap NAME %q must match [A-Za-z0-9._-]+", args[0]), "jt snap demo fav-toggle-after")
		}
		return mapNotRunning(err, s.RunID())
	}
	fmt.Fprintln(stdout, res.TxtPath)
	return nil
}

func cmdNote(_ context.Context, s *driver.Session, args []string, _, _ io.Writer) error {
	return s.Note(strings.Join(args, " "))
}

func cmdDB(ctx context.Context, s *driver.Session, args []string, stdout, _ io.Writer) error {
	out, err := s.QueryDB(ctx, args[0])
	if err != nil {
		return err
	}
	fmt.Fprint(stdout, out)
	return nil
}

func cmdJenkins(ctx context.Context, s *driver.Session, args []string, stdout, _ io.Writer) error {
	body, err := s.Jenkins(ctx, args[0])
	if err != nil {
		if errors.Is(err, driver.ErrInvalidArg) {
			return usageErr(fmt.Sprintf("PATH %q must start with /", args[0]), "jt jenkins demo /job/QA/api/json")
		}
		return err
	}
	// A trailing newline, as the recipes expect (`... consoleText | wc -l`).
	fmt.Fprintf(stdout, "%s\n", body)
	return nil
}

func cmdLog(_ context.Context, s *driver.Session, args []string, stdout, _ io.Writer) error {
	n := 40
	if len(args) == 1 {
		var err error
		if n, err = strconv.Atoi(args[0]); err != nil || n < 1 {
			return usageErr(fmt.Sprintf("N %q must be a positive integer", args[0]), "jt log demo 200")
		}
	}
	out, err := s.LogTail(n)
	if err != nil {
		return err
	}
	fmt.Fprint(stdout, out)
	return nil
}

func cmdAttach(ctx context.Context, s *driver.Session, _ []string, stdout, stderr io.Writer) error {
	env, err := defaultWatchEnv(stdout, stderr)
	if err != nil {
		return err
	}
	return env.attachToSocket(ctx, s.SocketName(), defaultWatchPoll)
}

func cmdWatch(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && isHelp(args[0]) {
		fmt.Fprint(stdout, helpWatch)
		return nil
	}
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var opts watchOptions
	fs.DurationVar(&opts.wait, "wait", 0, "how long to wait for an initial E2E run before exiting 1")
	fs.DurationVar(&opts.poll, "poll", defaultWatchPoll, "poll interval while capturing frames and waiting for a jtv-* socket")
	fs.DurationVar(&opts.gap, "gap", defaultWatchGap, "how long to wait for the next scenario after one ends")
	fs.BoolVar(&opts.all, "all", false, "also view non-E2E manual jtv-* sessions when no E2E session is live")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, helpWatch)
			return nil
		}
		return usageErr(err.Error(), exampleOf(helpWatch))
	}
	if fs.NArg() != 0 {
		return usageErr(fmt.Sprintf("watch takes no positional arguments (got %d)", fs.NArg()), exampleOf(helpWatch))
	}
	if opts.wait < 0 {
		return usageErr("--wait must be non-negative", "jt watch --wait 30s")
	}
	if opts.poll <= 0 {
		return usageErr("--poll must be positive", "jt watch --poll 200ms")
	}
	if opts.gap <= 0 {
		return usageErr("--gap must be positive", "jt watch --gap 15s")
	}
	env, err := defaultWatchEnv(stdout, stderr)
	if err != nil {
		return err
	}
	return env.watch(ctx, opts)
}

func cmdDown(ctx context.Context, s *driver.Session, _ []string, stdout, stderr io.Writer) error {
	res, err := s.Down(ctx)
	for _, w := range res.Warnings {
		fmt.Fprintf(stderr, "jt: warning: %s\n", w)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "stopped RUN=%s; evidence kept in %s\n", res.RunID, res.EvidenceDir)
	return nil
}
