package main

const helpUp = `jt up RUN

Build the app into $JT_STATE_ROOT/RUN/jenktui (or launch $JT_BINARY directly if
set), write an isolated server.json (id local) and config.json (poll 3s,
notifications off), start it in a private tmux server (jtv-RUN), and wait until
the home splash shows the Jenkins version or the startup server picker. Prints
"ready RUN=... state=home|server-picker". Refuses a RUN that is already running
and any non-localhost Jenkins. Honors JT_EDITOR as EDITOR in the app
environment. After a failed up, run down.

Examples:
  jt up demo
  JT_BINARY=dist/bin/jenktui jt up fast
  JT_SECOND_SERVER=1 jt up servers
  JT_CONFIG_JSON='{"theme":"Nord","notification":{"desktop_enabled":false}}' jt up nord
  JT_EDITOR=/path/to/edit.sh jt up replay
  JT_DEVELOPMENT=1 jt up perf
`

const helpCli = `jt cli RUN ARG...

Build ./cmd/jenktui-cli into $JT_STATE_ROOT/RUN/jenktui-cli (if missing),
ensure isolated server.json and config.json exist under RUN's HOME (without
requiring a live TUI), execute jenktui-cli with ARG..., and return its exact
stdout, stderr, and exit code. Logs the invocation and exit code to the
evidence transcript.

Examples:
  jt cli demo version
  jt cli demo trigger QA/smoke-tests
  jt cli demo trigger --param BROWSER=firefox --param HEADLESS=true QA/integration-suite
`

const helpDoctor = `jt doctor RUN

Read-only health check: tmux session, app alive, pane runs this RUN's binary
(Linux), isolated HOME and log, no panic or router bug in jenktui.log, Jenkins
auth, seed data. Prints ok/FAIL/info lines; exits 1 on any FAIL.

Examples:
  jt doctor demo
`

const helpKeys = `jt keys RUN KEY...

Send tmux key names (Enter Escape Tab Up Down C-p C-b C-s C-t C-r C-c) or
single characters. Always wait for the next view before the next key.

Examples:
  jt keys demo C-p
  jt keys demo Down Down Enter
  jt keys demo F
`

const helpType = `jt type RUN TEXT

Send TEXT literally (no key-name parsing), e.g. into a search box. Text that
starts with "-" is fine.

Examples:
  jt type demo mobile-app
  jt type demo '--dry-run'
`

const helpWait = `jt wait RUN REGEX [SECONDS]

Poll the whole screen every 250ms until REGEX (Go RE2 syntax, POSIX classes
like [[:space:]] work) matches. Default timeout 20s. On timeout or if the app
exits, dumps the screen to stderr and exits 1.

Examples:
  jt wait demo 'Global Search'
  jt wait demo '│ #[0-9]+ │' 30
`

const helpCrumb = `jt crumb RUN REGEX [SECONDS]

Like wait, but matches only the last non-blank row: the footer breadcrumb and
toast. Use it to prove which page is active, since dialogs draw over the old
page's text. Join breadcrumb words with .* (nerd-font glyphs sit between).

Examples:
  jt crumb demo 'Frontend.*mobile-app'
  jt crumb demo 'Added to favorites' 10
`

const helpAssert = `jt assert RUN [FLAGS...]

Evaluate region, selection, text, alignment, clipping, and style assertions
against one parsed ANSI terminal frame from the live session (via dev/driver).
All specified clauses are checked simultaneously on the same frame. Missing or
ambiguous regions and capture errors never satisfy negative assertions.

Region flags (at most one; default --screen):
  --dialog TITLE      intact unoccluded framed dialog with exact TITLE
  --dialog-any        sole open framed dialog (fails if 0 or >1)
  --dialog-re REGEX   intact unoccluded framed dialog matching REGEX
  --pane TITLE        intact framed pane with exact TITLE
  --pane-re REGEX     intact framed pane matching REGEX
  --footer            styled footer bar (works with collapsed or expanded help)
  --screen            entire terminal frame

Clause flags (repeatable; combine freely on one frame):
  --present TEXT      literal text present inside the region
  --present-re REGEX  regex matches inside the region
  --absent TEXT       literal text absent inside the region
  --absent-re REGEX   regex does not match inside the region
  --selected TEXT     highlighted/selected row contains substring TEXT
                      (use --selected-re for exact or anchored matches)
  --selected-re RE    highlighted/selected row matches RE
  --no-selection      no row in the region is highlighted
  --align SPEC        left[:TEXT], right[:TEXT], center[:TEXT], col=N:TEXT,
                      or columns:A,B[,C...] (same interior display column)
  --not-clipped TEXT  TEXT appears in full without ellipsis or split wide chars
  --no-clipping       no truncation ellipsis or split wide chars in region
  --style SPEC        ATTR[,ATTR]:TEXT (bold, not-bold, italic, underline,
                      reverse, fg=#rrggbb|nondefault|default, bg=...)
  --gone              assert target --dialog or --pane is not present on screen

Limits:
  Negative clauses (--absent, --absent-re, --no-selection, --no-clipping)
  require an uncovered region and a recognised app surface (styled footer bar
  or titled box). --no-selection only detects background-color or reverse-video
  row highlights, and --screen --absent means the text is not visible now.

Timing flags:
  --timeout DUR       bounded readiness wait (e.g. 5s, 500ms, or seconds; default 0 = immediate)
  --stable DUR        condition must hold continuously for DUR
  --poll DUR          poll interval override

Exit codes: 0 passed, 1 assertion/timeout/region/app failure, 2 usage error.

Examples:
  jt assert demo --dialog Favorites --selected mobile-app --timeout 5s
  jt assert demo --dialog Favorites --no-selection --present mobile-app
  jt assert demo --dialog Favorites --align columns:Backend,mobile-app --no-clipping
  jt assert demo --dialog Favorites --gone --timeout 5s
  jt assert demo --footer --present 'Added to favorites' --stable 500ms
`

const helpScreen = `jt screen RUN

Print the current screen as plain text.

Examples:
  jt screen demo
`

const helpSnap = `jt snap RUN NAME

Save the screen to the evidence folder as NAME.txt (plain) and NAME.ansi
(with colors; view with less -R). Prints the .txt path.

Examples:
  jt snap demo fav-toggle-before
`

const helpNote = `jt note RUN TEXT...

Append a timestamped line to the evidence transcript.

Examples:
  jt note demo 'baseline lastBuild=557'
`

const helpDB = `jt db RUN SQL

Run a read-only query against the instance's runs.db and print a column
table. The query and its output are copied into the transcript.

Examples:
  jt db demo 'select job_path, build_number, status from runs'
  jt db demo "select * from favorites where server_id='local'"
`

const helpJenkins = `jt jenkins RUN PATH

GET PATH from the local Jenkins with the configured credentials and print the
body followed by a newline. Brackets in tree= queries need no escaping.
Exits 1 on a non-2xx response.

Examples:
  jt jenkins demo '/job/DevTeam/job/Frontend/job/mobile-app/api/json?tree=lastBuild[number],inQueue'
  jt jenkins demo /job/DevTeam/job/Frontend/job/mobile-app/557/consoleText
`

const helpLog = `jt log RUN [N]

Print the last N lines of the instance's jenktui.log (default 40; has ANSI
colors). ERRO lines from router history eviction are normal.

Examples:
  jt log demo
  jt log demo 200
`

const helpAttach = `jt attach RUN

View the live private tmux pane (jtv-RUN, session jt) by polling
tmux capture-pane -p -e -t jt into the alternate screen. No tmux client is
attached, so tmux send-keys from the driver or E2E suite continues to work
without "client is read-only" errors.

Shows a one-line header with the socket name and pane size. If your terminal is
smaller than the pane, output is cropped with a clear marker and the target pane
is never resized. Press Ctrl+C to stop and restore your terminal.

Only touches sockets named jtv-* owned by the current user under
${TMUX_TMPDIR:-/tmp}/tmux-<uid>/. Never attaches, sends keys, resizes, uses
pipe-pane, creates, or kills servers.

Examples:
  jt attach demo
`

const helpWatch = `jt watch [--wait DUR] [--poll DUR] [--gap DUR] [--all]

Follow the E2E runner by polling tmux capture-pane -p -e -t jt on the newest
live E2E jtv-* tmux socket (jtv-<digits>-<8hex>-NN-<scenario>) owned by the
current user under ${TMUX_TMPDIR:-/tmp}/tmux-<uid>/. No tmux client is attached,
so E2E tmux send-keys continues to work without "client is read-only" errors.

Non-E2E manual sessions (such as jtv-demo) are ignored by default so watch waits
for real E2E scenarios; view one directly with "jt attach RUN" or pass --all.
With --all, watch still prefers live E2E sessions over manual ones. If it is
viewing a manual session and a live E2E session appears, watch switches to that
E2E session automatically (leaving the manual session running).

When a scenario ends and the next one starts, watch switches automatically until
no next scenario appears within --gap. Shows a one-line header with the socket
name and pane size; if your terminal is smaller than the pane, output is cropped
with a clear marker and the target pane is never resized. Press Ctrl+C at any
time to stop and restore your terminal.

If no matching run is active (and --wait expires or is 0), watch prints a clear
message and exits 1. Never attaches, sends keys, resizes, uses pipe-pane,
creates, or kills servers.

Flags:
  --wait DUR   wait up to DUR for an initial run (default 0 = exit immediately)
  --poll DUR   poll interval for frame capture and socket discovery (default 200ms)
  --gap DUR    wait up to DUR for the next scenario after one ends (default 15s)
  --all        fall back to non-E2E manual jtv-* sessions when no E2E run is live

Examples:
  jt watch
  jt watch --wait 60s
  jt watch --gap 30s
  jt watch --all
`

const helpDown = `jt down RUN

Save the last screen, send ctrl+c, kill only the private tmux server, copy
logs and a consistent runs.db backup into the evidence folder (never
server.json), and delete the RUN's state. Safe to repeat and safe after a
failed up.

Examples:
  jt down demo
`

const helpInspect = inspectUsage + `

Read an existing ATM-47 v1 failure-bundle directory without tmux, Docker,
Jenkins, a JenkTui binary, or live JT configuration. The default frame is
failure; before is also selectable when saved. Cell coordinates are zero-based
ROW,COL in display cells, not byte offsets. Style and highlights require ANSI.

--assertions lists recorded assertion sequence numbers. --event evaluates a
supported recorded terminal predicate against the selected frame only, using
the live assertion engine. It does not replay actions or verify original
assertion timing. Missing, truncated, or sanitized observations can prevent a
verdict. Exit 0 means inspection/listing succeeded or the frame passed, 1 means
failure/no verdict/invalid bundle, and 2 means invalid command arguments.

Examples:
  jt inspect ./failure-bundle --frame before --dialog Favorites --cell 12,40
  jt inspect ./failure-bundle --assertions
  jt inspect ./failure-bundle --event 17
`

const helpSnapshot = `jt snapshot RUN NAME --dir DIR [FLAGS...]

Compare the current rendered ANSI frame (or a scoped region) against a saved
cell-aware visual baseline in DIR (NAME.meta.json, NAME.ansi, NAME.txt).
Checks exact geometry, border glyphs, text, wide-character placement, and SGR
style. Behavioral assertions remain mandatory.

Baseline updates require explicit --update and are forbidden in CI.
On mismatch, expected, actual, highlighted diff, and summary.json are written
to --evidence (default: $JT_EVIDENCE_ROOT/RUN/snapshot-diff/NAME).

Examples:
  jt snapshot demo favorites-160x45 --dir dev/e2e/baselines/favorites --dialog Favorites
  jt snapshot demo favorites-160x45 --dir dev/e2e/baselines/favorites --dialog Favorites --update
  jt snapshot demo fav-dynamic --dir baselines --dialog Favorites --mask 15,2,7,1:"relative clock"
`

const helpList = `jt list

List RUNs that still have state under $JT_STATE_ROOT (leftovers to down).

Examples:
  jt list
`

const helpRepro = reproUsage + `

Resolve, validate, and replay a CI failure bundle exported by ATM-55
(terminal-e2e-failure) without modifying the current branch, working tree, or
Jenkins configuration. Use --archive PATH to inspect or replay a local zip
archive without network access.

Building or running PR code requires explicit --trust-pr-code approval.
Use --dry-run first to validate the archive and inspect recorded revision, image,
Jenkins version, fixture digest, and terminal identity without executing code.
Unrecorded manifest fields, unverified local values (including image, Jenkins
version, fixture digest when not checked locally, and v1 plugin digests), or
mismatches mark identity as non-exact (exact: false) and require --allow-mismatch
before replay runs. Both evidence sets (ci-bundle/ and replay-evidence/) and
repro-report.json are preserved under --output (default
dist/ci-repro/run-<run>-a<attempt>-<sha8>). Partial output from an earlier --dry-run, identity-mismatch stop, archive
failure, infrastructure failure, or interrupted replay is cleared and reused on
retry; completed runs, partial dirs with unknown entries, and unrelated
non-empty directories are refused without deletion. On Unix, handled
cancellation sends SIGTERM to the replay process group and waits a bounded grace
period (60s, exceeding dev/e2e's 45s teardown window) to give dev/e2e's cleanup
handler a chance to release its tmux server, state, Docker container, and volume
before escalating to SIGKILL; cleanup is best-effort and not guaranteed if
teardown hangs or exceeds the grace period. jt then cleans up owned jtv-* tmux
servers (when TMUX_TMPDIR fits Unix socket limits), the detached worktree, and
disposable state. SIGKILL of jt itself cannot be caught and relies on the next
non---dry-run stale sweep (scoped to jt-owned ci-repro-state-* dirs older than
24h).

Examples:
  jt repro --repo owner/repo --run 12345 --attempt 1 --rev <40-hex-sha> --archive ./failure.zip --dry-run
  jt repro --repo owner/repo --run 12345 --attempt 1 --rev <40-hex-sha> --trust-pr-code
`
