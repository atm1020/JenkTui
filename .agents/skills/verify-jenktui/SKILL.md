---
name: verify-jenktui
description: Launch and drive the real JenkTui terminal UI against the repo's local Docker Jenkins, in an isolated $HOME and a private tmux server, to prove a feature or fix works the way a user would see it (screens, keypresses, runs.db rows, Jenkins state). Use after changing UI, polling, store, trigger, or log-viewer code, or whenever a claim about JenkTui behavior needs live evidence rather than unit tests.
---

# Verify JenkTui

JenkTui is a full-screen Bubble Tea TUI. The only user surface is the terminal,
so you drive it by sending keys to a tmux pane and reading the pane back as
text. Everything goes through `jt` (`dev/jt/`), a thin CLI over the shared
`dev/driver/` package so Go tests and `jt` can operate the same isolated RUN.
Build `jt` once per session from the repo root, then call the binary:

```bash
go build -o dist/bin/jt ./dev/jt && J=dist/bin/jt   # dist/ is gitignored
```

`$J --help` lists every command and environment override, and
`$J COMMAND --help` gives details and examples. Usage errors exit 2 with a
correct example invocation; timeouts, a dead app, and failed checks exit 1.
Rebuild after pulling changes to `dev/jt/` or `dev/driver/`.

Each command takes a **RUN id** that you choose (for example `fav-fix`). A RUN
gets its own binary build, its own `$HOME` (so its config, `runs.db`, logs, and
cache are separate), its own tmux socket (`tmux -L jtv-<RUN>`), and its own
evidence folder. Several RUNs can run side by side. Your real
`~/.config/JenkTui` and `~/.local/share/JenkTui` are never touched. This works
because on Linux, `src/config/dirs.go` builds every directory from
`os.UserHomeDir()`, which reads `$HOME`.

## Launch

Prerequisites: `go`, `tmux`, and Docker running the local
Jenkins LTS on `127.0.0.1:8080` (admin/admin) with the seed data loaded:

```bash
task jenkins:lts        # starts container jenkins-lts on 127.0.0.1:8080 (first boot ~1-2 min)
task seed               # creates/updates seed folders and jobs; preserves build history
```

Then start one instance:

```bash
$J up demo
```

`up` does the following:

- refuses any Jenkins URL that is not localhost
- checks that Jenkins answers HTTP 200 with the configured credentials
- runs `go build` into `${TMPDIR:-/tmp}/jenktui-verify/<RUN>/jenktui` (or uses
  `$JT_BINARY` directly when set)
- writes `server.json` (server id `local`, name `Local`) and `config.json`
  (`poll_interval: 3`, desktop and sound notifications off)
- starts the app in a 160x45 tmux pane

It treats the app as **ready** when the home splash shows `Jenkins   2.x.y` (3 spaces;
`jt up` matches `Jenkins +[0-9]+\.[0-9]+`).
That line only appears after an authenticated call to Jenkins succeeds. With
`JT_SECOND_SERVER=1` the app instead opens the startup server picker
(`Select Jenkins server`), which also counts as ready. `up` prints
`ready RUN=demo state=home|server-picker evidence=...`, or exits non-zero and
dumps the screen. After a failed `up`, run `down`.

Options:

- `JT_BINARY` launches an already-built `jenktui` binary instead of running
  `go build` on `up` (build-on-launch remains the default when unset).
- `JT_COLS`/`JT_ROWS` change the terminal size.
- `JT_CONFIG_JSON='{"theme":"Nord"}'` replaces config.json. Fields you leave
  out fall back to defaults (for example `log_timestamp_mode` defaults to
  `"compact"`, accepts `"compact"`, `"hide"`, or `"full"`, and custom log
  timestamp cycling uses `key_map.log_viewer.cycle_timestamps`). If you set
  `JT_CONFIG_JSON`, also set `"notification":{"desktop_enabled":false}` unless
  you really want a desktop popup.
- `JT_EDITOR` passes `EDITOR=<cmd>` into the isolated tmux pane so Replay `e`
  edit can be driven with a non-interactive script instead of an interactive
  editor.
- `JT_SECOND_SERVER=1` adds a second server (`local-b`, "Local B", same
  Jenkins) so the server selector has something to switch to.
- `JT_JENKINS_URL=http://127.0.0.1:8081` with `task jenkins:2479` and
  `task seed:2479` targets Jenkins 2.479.
- Private-CA HTTPS: run `task certs` and `task jenkins:tls`, then export
  `JT_JENKINS_URL=https://localhost:8443` and
  `JT_CA_CERT="$PWD/dev/docker/tls/ca.pem"` before `up`. Keep these exports
  for `doctor` and `jenkins` too: those commands use the current environment,
  not the RUN's saved connection. `JT_CA_CERT` becomes `ca_cert_path` in
  the isolated server entry. See [server setup](features/server-selector.md).

Run `$J doctor demo` before the first drive. Teardown is `$J down demo`; see Cleanup.

## Doctor

Run before the first drive, after a restart, and after any failed drive.
It is read-only:

```bash
$J doctor demo
```

It checks that:

- the private tmux session exists
- the app process is alive (`pane_dead=0`)
- the pane is running **this RUN's binary** (`/proc/<pid>/exe`)
- the isolated HOME and its log exist
- `jenktui.log` has no `panic` and no `router bug:` lines (`doctor` fails on
  `router bug:` even though it still prints the plain `ERRO` count as info,
  since ordinary bounded-history evictions log at `ERRO`)
- Jenkins auth works
- the seed job `DevTeam/Frontend/mobile-app` exists

It also prints the build stamp (`git describe --dirty`) and the app's own
`Starting JenkTui version=...` line. It exits non-zero on any `FAIL`.

If doctor fails on "pane runs our binary" or "process still running", the
instance is not worth driving. Read `$J log demo 80` and `$J screen demo`, then
run `down` and `up` again. If the process is healthy but the UI state is
unexpected, reset to a known view or relaunch before continuing.

## Drive

| Command | Use |
|---|---|
| `$J keys RUN K...` | tmux key names: `Enter` `Escape` `Tab` `Up` `Down` `C-p` `C-b` `C-s` `C-t` `C-r` `C-c`, or single characters like `b` `F` `L` (exits 1 if the app process died) |
| `$J type RUN 'text'` | literal text, for search boxes (no key-name parsing; exits 1 if the app process died) |
| `$J wait RUN 'ERE' [secs]` | poll until the regex matches the screen (default 20s); on timeout, dumps the screen and exits 1 |
| `$J crumb RUN 'ERE' [secs]` | like `wait`, but matches only the footer row (breadcrumb + toast). Use it to prove **which page is active** |
| `$J assert RUN FLAGS...` | assert region (`--dialog`, `--pane`, `--footer`, `--screen`), selection (`--selected`, `--no-selection`), presence/absence, alignment (`--align`), clipping (`--no-clipping`, `--not-clipped`), styles (`--style`), disappearance (`--gone`), and timing (`--timeout`, `--stable`) against one parsed ANSI frame; exits 0 on pass, 1 on failed check/timeout/missing or ambiguous region, 2 on usage error |
| `$J screen RUN` | print the current screen |

Prefer `$J assert` over plain `$J wait` whenever you need to prove content or
selection **inside** a dialog, pane, or footer (for example
`$J assert RUN --dialog Favorites --selected mobile-app --timeout 5s` or
`$J assert RUN --dialog Favorites --gone --timeout 5s`) so text on the
underlying screen cannot produce a false positive. All clauses in one
`jt assert` call evaluate against the same parsed ANSI frame, and missing or
ambiguous regions never pass negative assertions (`--absent`, `--no-selection`).
Negative clauses also require an uncovered region and a recognised app surface
(styled footer bar or titled box); `--no-selection` only recognises background-color
or reverse-video highlights, and `--screen --absent` means "not visible now".
Go end-to-end tests share the same assertion engine via `dev/driver`
(`Session.Assert`, `Session.AssertNow`, `Session.WaitAssert`, `Session.WaitRegionGone`).

**Always wait for the next view before sending the next key. Never use
`sleep` instead.** `wait` uses Go regular expressions over the entire screen;
use `(?m)` if `^` or `$` must match individual lines. A header or breadcrumb
under a dialog does not prove that dialog closed. Data loads asynchronously;
keys sent too early are dropped or land on the previous view. Two traps the
proof runs hit:

- Dialogs draw over the old page, so the old page's text (and the footer row,
  which `App.View` redraws on top) stays on screen. A plain `wait 'Health Score'`,
  `wait 'Jenkins'` (under top-anchored `Command Palette`), or `crumb 'admin.*home'`
  can match while the dialog is still open. **Use `crumb` for page transitions**,
  then `wait` for destination content; when closing a dialog over the same page,
  confirm the dialog's title is gone before sending the next key (and never send
  another key immediately after `Escape` without waiting for close, or tmux/Bubble Tea
  can merge `\x1b` + the next character into an escape sequence).
- A pipeline or unknown-kind job URL (including My Runs → `ctrl+j`) first
  paints a centered `Loading job...` spinner without
  page chrome. The job page drops every key while it is loading, and its
  `Health Score` header can render before loading finishes. A breadcrumb
  alone identifies the destination, not readiness. The job page is ready only when
  the master-detail build list has drawn a selected run row: `$J wait RUN '│▸ .*#[0-9]+'`
  (or `No pipeline runs found` on an empty job). Folder pages are ready
  at `N items` (or `shown/total items` when filtered; `Could not load children.` on
  failure). If classification finds an unsupported kind, wait for
  `Navigation to ... is not supported` and the configured `Back returns` hint
  instead of a build list. Back returns normally; Forward reopens that page.
  If initial polling fails, wait for `Could not load pipeline runs:` and
  `Back returns` instead. The error replaces the spinner; a successful poll
  retry can restore the page without reopening it.
- On the Build page, `Build #<n>` renders from `pipelineRun.ID` before build
  details finish loading (`m.build == nil`). Actions in `handleSharedBuildActions`
  (`ctrl+b`, `r`, `x`, `d`/`D`, `o`/`O`, `ctrl+j`) are dropped until `m.build`
  loads; wait for `Started by:` (or `Node:`) in addition to `Build #[0-9]+`
  before sending build actions.

The canonical "open a job" sequence:

```bash
$J keys RUN C-p && $J wait RUN 'Global Search' && $J keys RUN C-r && $J wait RUN 'Global Search' \
  && $J type RUN mobile-app && $J keys RUN Enter && $J wait RUN '‣ .*mobile-app' \
  && $J keys RUN Enter && $J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '│▸ .*#[0-9]+'
```

Stable handles to wait on:

- **Footer breadcrumb** (bottom row when help is collapsed): themed status bar
  showing the identity badge (` admin · Local`, dropping `· Local` on narrow
  terminals), `│`, the route path (e.g.
  `DevTeam  Frontend  mobile-app  557  console`, truncating parent segments
  with `…` on narrow terminals to preserve the leaf), optional transient toast
  pill (to the left of the help badge), and configured help key hint (`? help`,
  compacting to `?` on widths 12–23 and hiding below 12). When Help is expanded
  (`?`), help lines render *below* the footer row, so `$J crumb` (which inspects
  the last non-blank row) will not match the footer breadcrumb until help is
  collapsed. Nerd-font icons sit between the parts, so match the words with `.*`
  between them, not exact spacing.
- **Footer toast** (bottom row, to the left of the `? help` badge; 5s TTL):
  e.g. `Added to favorites`, `Build triggered, polling started: ...`,
  `Notification style saved`.
- **View headers**: `Command Palette` (`P`; configurable via `key_map.global.command_palette`), `Global Search` (framed search dialog title in Jenkins scope and the input
  placeholder; Favorites scope titles the dialog `Favorites` and uses
  `Search Favorites...`), `Health Score` or
  `No health report available` (job page), `Build #<n>` (build page),
  `Loaded: a-b/N | Line: x | Scroll: y%` (requires inner log width ≥ 100) and
  `[t] ts:compact` / `ts:hide` / `ts:full` (log viewer; rightmost toolbar item,
  hidden when horizontal space is tight such as split Build view at 160 cols or
  zoomed with the sidebar open; the key bracket reflects
  `key_map.log_viewer.cycle_timestamps`), `╭─ Global Search`,
  `╭─ Favorites` (search dialog scope titles on the top border), `My Runs`,
  `╭─ replay ─ .*mainScript\.groovy` and `[0-9]+ lines?` (Replay Script page;
  shows `edited` beside the line count after returning from `$EDITOR` with
  changes, and `first-last/total · pct%` on the bottom-right border).

Default keys (from `getDefaultKeyMapConfig` in `src/config/loader.go`;
active dialogs and text-input modes can intercept global keys):

- **Global:** `ctrl+p` search, `P` Command Palette, `b` back, `]` forward,
  `m` My Runs, `f` search Favorites, `ctrl+s` server, `ctrl+t` theme, `?` help
  toggle, `ctrl+g` toggle full global help while `?` is expanded, `ctrl+c` quit
  (inside the Global Search / Favorites picker, `S` — Shift+S,
  `key_map.dialogs.global_search.toggle_scope` — switches scope)
- **Job:** `1`/`2` (or `B`/`S`) focus `[1] builds` / `[2] stages` pane,
  `tab`/`shift+tab` toggle panes, `esc` backs out from `[2] stages` (or clears
  an applied filter), `j`/`k`/`up`/`down`, `g`/`G`/`home`/`end`,
  `pgup`/`pgdown`/`h`/`l` navigate builds, `/` filter builds (by ID, status, or
  stage), `enter` open build (or open focused stage directly from `[2] stages`),
  `L` log, `ctrl+b` trigger, `r` replay, `x` cancel, `n` copy node, `F` favorite,
  `o`/`O` open build/job in browser
- **Build:** `1`/`2`/`3` focus `[1] stages` / `[2] steps` / `[3] log` pane,
  `tab`/`shift+tab` cycle all 3 panes, `j`/`k`/`up`/`down` move vertically
  inside the active pane (`h`/`l`/`left`/`right` scroll horizontally in log),
  `enter` drills down (`stages → steps → log`, from zoomed stages unzooms and
  focuses `[3] log`, from zoomed sidebar focuses `[3] log`, or retries a failed
  log), `esc` backs out (`sidebar → zoom → log → prior pane → stages`), `<`/`>`
  quick prev/next stage from any pane, `s`/`S` cycle log scope
  (`full`/`stage`/`step`/`outside`), `F` follow live log, `L` toggle full/scoped
  log, `z` zoom focused pane (`[1] stages` when stages is focused, `[3] log` when
  log is focused; notifies on `[2] steps`), `\` toggle stages/steps side panel
  (while log is zoomed), `R` retry log, `/` search log, `w` wrap, `t` cycle
  timestamps (`compact`/`hide`/`full`; config: `log_timestamp_mode`,
  `key_map.log_viewer.cycle_timestamps`), `p` params and `n` copy node (non-log
  panes only; `[3] log` binds `n`/`p` to search match navigation), `d`/`D`
  artifacts, `ctrl+b` trigger (returns to job), `r` replay, `x` cancel, `o`/`O`
  open build/job in browser, `ctrl+j` job
- **Folder:** `j`/`k` move, `g`/`G` top/bottom, `pgup`/`pgdown` (or `h`/`l`)
  page, `enter` open child, `F` favorite the folder itself, `/` filter by name
  (`key_map.folder.search`; `esc` clears)
- **My Runs:** `j`/`k` move, `g`/`G` top/bottom, `pgup`/`pgdown` (or `h`/`l`)
  page, `enter` open build, `ctrl+j` open job, `L` log, `r` replay, `ctrl+b`
  trigger, `x` cancel, `d` delete, `o`/`O` open build/job in browser, `/` open
  inline Name/Build/Status filter editor (`tab` next field, `enter` apply, `esc`
  cancel), `t` focus Status filter, `s`/`S` cycle sort field/direction, `R`
  reset filter
- **Replay Script:** `j`/`k`/`up`/`down` scroll vertically, `h`/`l`/`left`/`right`
  scroll horizontally, `pgup`/`pgdown`/`space`/`ctrl+u`/`ctrl+d` page, `e` edit
  script in `$EDITOR`, `r` replay script

The home view has **no job list**. The way into jobs and folders is global
search (`C-p`) or Favorites/My Runs.

Back history holds only **3** views (`maxHistorySize` in
`src/ui/router/router.go`), so `b` cannot always reach home. If you need
home again, run `down` and `up`.

Closing dialogs: search, theme, node selector, and server selector dialogs
close with `ctrl+c` (inside a dialog, it closes only the dialog). Command
Palette, Notification Style, build params, artifact selector, and server setup
close with `esc` or `ctrl+c` (server setup returns to the server selector when
servers exist, or quits cleanly on 0-server first-run). Confirm and error
dialogs close with `esc`. Error dialogs with captured HTML offer `y` to copy it
(config: `key_map.dialogs.error.copy_html`); this writes the clipboard and may
expose sensitive data. See [error details](features/error-details.md). Outside
a dialog, `ctrl+c` **quits the app**. Run `doctor` after any `ctrl+c` you are
unsure about.

`type` sends text exactly, but it does not bypass the app's key routing:
in the build-params dialog, `j`, `k`, and `?` are navigation keys and never
reach the text field (see [features/build-actions.md](features/build-actions.md)).

The feature map in [`features/`](features/README.md) has a recipe for each
user-facing feature. Before claiming a feature works, read its file and drive
every entry point it lists.

## Watching a run

A human can watch any RUN live from another terminal without attaching a tmux
client, disturbing it, or resizing it:

```bash
$J attach <RUN>          # polls capture-pane -p -e; Ctrl+C stops
```

To follow an E2E suite run automatically across scenarios (polls
`tmux capture-pane -p -e -t jt` on the newest live E2E runner socket matching
`jtv-<digits>-<8hex>-NN-<scenario>` owned by your user under
`${TMUX_TMPDIR:-/tmp}/tmux-<uid>/`):

```bash
$J watch                 # exits 1 if no E2E run is active
$J watch --wait 60s      # wait up to 60s for the first scenario
$J watch --all           # fall back to manual jtv-* sessions when no E2E run is live
```

Manual instances (e.g. `jtv-demo`) are ignored by default and logged with the
`jt attach <RUN>` hint. With `--all`, `watch` still prefers live E2E sessions
and switches away from a manual session as soon as a live E2E session appears
(leaving the manual session running).

Neither command attaches a tmux client (`tmux attach -r` causes `tmux send-keys`
from the driver or E2E suite to fail with `client is read-only`). Both commands
only touch `jtv-*` sockets owned by the current user and never attach, send
keys, resize, use `pipe-pane`, create, or kill tmux servers. Each frame shows
the socket name and pane size; if your terminal is smaller than the pane,
output is cropped with a clear marker. Press `Ctrl+C` at any time to stop and
restore your terminal. Use a viewer terminal of at least 160x45 to see the
whole screen.

## Evidence

| Command | Writes |
|---|---|
| `$J snap RUN NAME` | `NAME.txt` (plain screen) and `NAME.ansi` (with colors: `cat` it in a terminal, or `less -R`) |
| `$J snapshot RUN NAME --dir DIR [--dialog TITLE\|--dialog-any\|--dialog-re ERE\|--pane TITLE\|--pane-re ERE\|--footer\|--screen] [--evidence DIR] [--mask x,y,w,h:REASON] [--update]` | compares cell-aware geometry/style/text against `DIR/NAME.{meta.json,ansi,txt}`; writes `expected.*`, `actual.*`, `diff.*`, and `summary.json` on mismatch (`--update` is local-only and forbidden in CI) |
| `$J note RUN 'text'` | a line in `transcript.log` |
| `$J db RUN 'SQL'` | runs a read-only query on the instance's `runs.db` and copies the output into the transcript |
| `$J jenkins RUN /path/api/json` | GET from the local Jenkins (use `-g`-style brackets such as `?tree=lastBuild[number,result]`) |
| `$J log RUN [N]` | tail of `jenktui.log` (has ANSI colors) |

`$J snapshot` supplements `$J assert` and never replaces behavioral
assertions; use it only against deterministic fixtures (for example, static
seeded jobs and pinned terminal dimensions).

Evidence lives in **`dist/verify/<RUN>/`** (gitignored; set `JT_EVIDENCE_ROOT`
to change it). It contains `transcript.log`, which timestamps every
key/type/wait/snap/db, plus `build.txt`. `down` adds `final-screen.txt`,
`logs/`, and a consistent `runs.db` backup. `server.json` is never copied,
because it contains credentials.

Proof standards:

- **Drive the real user path**: keys into the real binary against real
  Jenkins. Never claim a behavior from a unit test, a test-only setter, or by
  writing to `runs.db` yourself.
- **Snap before and after** the action, not only the final screen. The
  transcript shows the keys in between.
- **Verify the side effects** together with the screen:
  - favorites, My Runs, and trigger intents: rows in `runs.db` (tables `runs`,
    `favorites`, `trigger_intents`, `completion_outbox`, all keyed by
    `server_id = 'local'`)
  - triggers, cancels, and replays: Jenkins state via `$J jenkins`
  - downloads: files under the RUN's `home/.local/share/JenkTui/artifacts/`
    (copy them into the evidence folder before `down`)
- **Mocks:** none. The Docker Jenkins *is* the disposable boundary. Triggers,
  replays, and cancels really run builds there, which is expected. Never point
  `JT_JENKINS_URL` at a shared or production Jenkins (`jt` refuses
  non-localhost URLs).
- **Side effects that escape the sandbox:** `o`/`O` (open in browser) launch
  the host's browser; `y` (yank in the log viewer or copy HTML in an error
  dialog) and `n` / Command Palette `Copy Node` write the host clipboard; and
  desktop notifications are off unless you enable them. Avoid these keys unless
  they are the feature under test. If they are, say in the proof which effect
  you observed.

### Inspect an E2E failure bundle offline

Point `jt inspect` at the captured `failure-bundle/` directory, not the live RUN.
No Docker, Jenkins, tmux, JenkTui binary, or live config is needed:

```bash
B='dist/e2e/<suite-run-id>/scenarios/<scenario-run-id>/failure-bundle'  # substitute the actual path
$J inspect "$B"                                               # failure frame, text and regions
$J inspect "$B" --frame before --dialog Favorites --cell 12,40 # saved region, highlight and cell style
$J inspect "$B" --assertions                                  # discover recorded sequence numbers
$J inspect "$B" --event 17                                    # evaluate assertion #17 on failure frame
$J inspect "$B" --event 17 --frame before                     # compare against the before frame
```

Use the actual bundle path and sequence number. `--pane TITLE` selects a pane
instead of a dialog. Cell coordinates are zero-based `ROW,COL` in display
columns; a wide glyph's continuation reports its lead column and width. Style
and highlight observations require an ANSI capture. Use inspection rather than
printing raw ANSI from an untrusted bundle: `jt inspect` quotes text, accepts
only SGR styling in ANSI frames, and does not execute events or links.

`PASS`/`FAIL` describes the recorded predicate **on the selected frame**, not
what happened at assertion time. v1 did not retain assertion-time frames or
poll/stability observations. Missing, truncated, or redacted captures and
assertions without a recoverable terminal predicate produce no verdict. Exit
1 covers failed checks, no verdict, or invalid bundle; read the diagnostic to
distinguish them. For live reproduction, rerun the scenario against disposable
Jenkins as described below; offline inspection is not live proof. For exported CI failure archives, use
`jt repro --repo OWNER/REPO --run ID --attempt N --rev SHA [--archive PATH] --dry-run`
(or `--trust-pr-code --allow-mismatch` to replay in an isolated checkout; v1
manifests do not record plugin digests, so `--allow-mismatch` is required for
local replay). Partial output from an earlier `--dry-run`, identity-mismatch
stop, archive failure, infrastructure failure, or interrupted replay can be
retried with the same `--output` dir, while completed runs, partial dirs with
unknown entries, and unrelated non-empty `--output` dirs are refused without
deletion; see [docs/e2e.md](../../../docs/e2e.md).

## Cleanup

```bash
$J down demo
```

`down` saves the last screen, sends `ctrl+c`, kills **only** the private tmux
server `jtv-demo` (never by process name), copies the logs and `runs.db` into
`dist/verify/demo/`, and deletes `${TMPDIR:-/tmp}/jenktui-verify/demo/`. It is
safe to run again and safe to run after a failed `up`. Run it after **every**
attempt, including failed ones.

To find leftover instances: `ls ${TMPDIR:-/tmp}/jenktui-verify/` (one
directory per live RUN), or `ls /tmp/tmux-$(id -u)/ | grep jtv-`. Then
`$J down <RUN>` for each one.

`down` does not stop Jenkins, and does not undo builds you triggered there. To
reset Jenkins: `task jenkins:lts:reset && task seed` (this wipes all Jenkins
build history, so ask first if anyone else uses that container).

## Helpers

`jt` (`dev/jt/`) is a thin CLI over `dev/driver/`, which owns the shared session
lifecycle (`Up`, `Restart`, `Down`, `Doctor`, `PanePID`), process health,
deadlines, screen captures, and teardown for both manual CLI verification and
Go end-to-end tests. A session started by either interface can be inspected,
driven, or torn down from the other using the same RUN id, `JT_STATE_ROOT`, and
`JT_EVIDENCE_ROOT`. It talks to Jenkins over HTTP and reads `runs.db` with the
repo's pure-Go SQLite driver, so it needs no `curl` or `sqlite3`. Run `$J list`
to see RUNs that still have state.

For automated, repeatable end-to-end scenarios against a disposable Jenkins LTS
container (separate from the developer `jenkins-lts` on `:8080`), run the opt-in
suite in `dev/e2e/`:

```bash
task validate:e2e          # Jenkins-free registration and exception check
task test:e2e -- -list
task test:e2e -- -coverage  # offline route inventory, not run evidence
task test:e2e              # smoke; use -- -suite full for every scenario
task test:e2e -- -scenario home-authenticated
task test:e2e -- -scenario home-restart-state,home-authenticated
task test:e2e -- -scenario favorites-lifecycle
task test:e2e -- -scenario search-job-build-log
task test:e2e -- -scenario search-job-build-log,home-authenticated
task test:e2e -- -scenario trigger-my-runs
```

To distinguish registered routes from actual results, pass the run's
`summary.json` to `-coverage -summary` as shown in the
[route report guide](../../../docs/e2e.md#route-inventory-and-run-evidence).
`summary.json` also records `counts` (`selected`, `executed`, `missing`,
`passed`, `skipped`, `failed`, `expected_failure`, `unexpected_pass`),
`missing_ids`, `build_ms`, and `env_setup_ms`, and under `environment` how
Jenkins was started (`startup_mode`, `fixture_image_hash`, `fallback_reason`,
each omitted when unknown); format it for reading with
`go run ./dev/pre2e -summary <summary.json>`.
Missing scenario coverage does not remove a route from the manual recipe.

`dev/e2e` builds JenkTui once, reuses `dev/smoke` to start and tear down one
owned disposable Jenkins instance on a free loopback port, gives every scenario
a fresh isolated `HOME`, private `tmux` socket, `runs.db`, and evidence folder
under `dist/e2e/<run-id>/` (excluding `server.json` and tokens), runs `Doctor`
before and after each scenario, captures a sanitized agent-ready failure bundle
under `scenarios/<scenario-run-id>/failure-bundle/` on any failure (contract:
[`dev/e2e/FAILURE_BUNDLE.md`](../../../dev/e2e/FAILURE_BUNDLE.md)), and supports
explicit state-retaining restart via `Session.Restart`. The `search-job-build-log`
smoke scenario uses the existing seeded `DevTeam/Frontend/mobile-app` build
without triggering another one. See the
[navigation recipe](features/search-and-browse.md#automated-e2e-scenario) for the
keys and `nav-*` evidence names. To author or maintain automated scenarios, use
[jenktui-e2e-tests](../jenktui-e2e-tests/SKILL.md).
