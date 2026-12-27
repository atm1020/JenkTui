# Console log viewer (integrated Build & Log page)

The console log viewer is integrated directly into the Build page's `log` panel
(replacing separate `joblog` and `flowlogviewer` screens). Opening a log via
`L` from Job or My Runs lands straight in the Build page's zoomed full-console
log view (`zoomed`), and pressing `z` (or `Esc`) unzooms into the full split
Build + Stages + Steps + Log view. It loads logs in chunks, indexes stage/step/
outside-of-stage lines from Jenkins' `/logText/progressiveHtml` (falling back to
`/logText/progressiveText` and `/consoleText`), supports vim-style movement, and
searches within the log with a match counter and next/previous navigation.

## Sub-features

- `log-open`: `L` on a job page (`[1] builds` pane's selected build) or My Runs row
  opens the unified Build page in zoomed full console log mode (`zoomed`,
  footer breadcrumb ends with `console`). On the build page, `L` toggles Full
  Console ↔ scoped log (focusing the log pane first if already in `full` mode);
  `z` zooms the currently focused pane (`[1] stages` zooms stages, `[3] log`
  zooms/unzooms log and restores `[3] log`, `[2] steps` emits `"Zoom is not
  available for the steps pane"`; `1`/`2` unzoom straight to stages/steps). `R`
  (or `Enter` on load failure) retries/refreshes the active log scope.
- `log-sidebar`: in zoomed log mode (`L` or `z`), `\` (configurable via
  `key_map.build.toggle_log_sidebar`) toggles a collapsible right-hand
  Stages/Steps outline panel (defaults to closed, resets to closed on unzoom).
  Opening focuses the panel with only the active stage expanded; `j`/`k` move
  across stages/steps and live-sync the log; `space` toggles expand/collapse
  and `l`/`→` expands a stage (fetching steps on demand); `h`/`←` collapses or
  jumps to parent stage; `Enter` focuses the log while keeping the panel open;
  `Tab`/`Shift+Tab` toggles focus between log and panel; `Esc` closes the panel
  first (second `Esc` unzooms).
- `log-scopes`: `s`/`S` cycle through the 4 scopes: `full` (with instant
  stage/step jump), `stage` (de-interleaved across parallel branches), `step`,
  and `outside` (Pre-stage setup & Post-stage errors/stacktraces).
- `log-status`: a status line `Loaded: a-b/N | Line: x | Scroll: y%` in the
  embedded log toolbar.
- `log-move`: when the `[3] log` pane is focused (`3`/`Tab`/`Enter` from
  steps/zoomed), `j`/`k` move by line, `h`/`l`/`left`/`right` scroll
  horizontally when unwrapped (6 cols/step), `{` pages down, `}` pages up, `G`
  (or `end`) jumps to the bottom, and `gg` (or `home`) jumps to the top.
- `log-search`: `/` focuses the inline search input (also bridged directly from
  stages, steps, and the zoomed sidebar, alongside `w` and `t`). Type the query
  (up to 32 chars) and press Enter to show a `k/N` match counter (`Esc` exits the
  search input without clearing prior highlights; a 0-match query keeps focus in
  the search input and toasts `"No matches found for '<query>'"`). `n` and `p`
  go to the next and previous match.
- `log-wrap`: `w` toggles line wrapping. Exercise wrapped continuation gutters,
  embedded ANSI colors, timestamps, visual selection, and search highlights on
  wrapped rows against `DevTeam/Backend/log-wrap-styles`.
- `log-timestamps`: `t` (configurable via `key_map.log_viewer.cycle_timestamps`)
  cycles leading log timestamp display through `compact` (default, configurable
  via `log_timestamp_mode` in `config.json`: dimmed `HH:MM:SS` with duplicate
  Timestamper/tool timestamps collapsed) → `hide` (leading timestamps stripped)
  → `full` (raw unmodified lines). Works from any pane on the Build page and
  preserves the chosen mode across scope switches. Exercise against
  `DevTeam/Backend/timestamper-pipeline` and
  `DevTeam/Backend/timestamp-formats-log`.
- `log-visual`: `v` toggles visual (line selection) mode (` VISUAL  [y] yank  [esc] exit`
  toolbar, toasts `"Visual mode enabled"` / `"Visual mode disabled"`; `j`/`k`/`gg`/`G`
  extend selection), `y` yanks the raw disk lines to the clipboard (`"Copied N lines"`),
  and `esc` exits.
- `log-live-follow`: opening an in-progress build (via `Enter` or zoomed `L`
  from Job or My Runs) automatically streams incremental progressive chunks
  (`/logText/progressiveHtml`, falling back to `/logText/progressiveText` and
  `/consoleText`) and follows the live tail (`● LIVE` badge + `[F] ■ follow`,
  unless opened directly on an already-finished stage). Scrolling up (`k`, `}`,
  `gg`), searching (`/`), stepping matches (`n`/`p`), changing stage/step in
  `full` scope, or entering visual mode (`v`) auto-pauses follow (`○ PAUSED` +
  `[F] □ follow`) while lines continue loading in the background; `G` or `F`
  resumes follow (`"Following live logs"` / `"Live log follow paused"`; finished
  builds toast `"Build has finished — live follow is only available while running"`)
  and jumps to the latest output. When the build completes, final lines drain
  automatically and the live badge clears.

## How to get to it (user POV)

- Job page → `L` (unified Build page opened in zoomed full console log mode).
- Build page → inline `[3] log` pane (auto-loaded on open; `3`/`Tab`/`Enter`
  from steps focuses it, `s`/`S` cycle scopes, `L` toggles full/scoped, `z`
  zooms).
- My Runs row → `L` (unified Build page opened in zoomed full console log mode).

## Driving it with jt

Preconditions:

- The instance is ready. `DevTeam/Backend/log-heavy-job` has a completed
  build (check with
  `$J jenkins RUN '/job/DevTeam/job/Backend/job/log-heavy-job/api/json?tree=lastCompletedBuild[number]'`).
  If it has none, trigger one first, following
  [trigger-and-my-runs.md](./trigger-and-my-runs.md).
- For the timestamp-mode steps below, `DevTeam/Backend/timestamp-formats-log`
  also has a completed build (check with
  `$J jenkins RUN '/job/DevTeam/job/Backend/job/timestamp-formats-log/api/json?tree=lastCompletedBuild[number]'`).
  `DevTeam/Backend/timestamper-pipeline` can additionally be used to verify
  Jenkins Timestamper output across parallel stages.

Steps:

- **Open the job.**
  - Run `$J keys RUN C-p && $J wait RUN 'Global Search'`.
  - Then run `$J keys RUN C-r && $J wait RUN 'Global Search' && $J type RUN log-heavy-job && $J keys RUN Enter && $J wait RUN '‣ .*log-heavy-job'`.
  - Then run `$J keys RUN Enter && $J crumb RUN 'Backend.*log-heavy-job' && $J wait RUN '│▸ .*#[0-9]+'`.
    If you skip the builds-pane wait, the job page silently drops `L`.
- **Open the log.**
  - Run `$J keys RUN L && $J crumb RUN 'log-heavy-job.*console' && $J wait RUN 'Loaded:' && $J wait RUN 'zoomed'`.
  - Expect `Loaded: a-b/N | Line: 1 | Scroll: 0%`, with the actual log's
    total. Buffer windows depend on viewport size, not fixed 250-line
    chunks. The footer matches `log-heavy-job.*console`.
- **Jump to the bottom and back.**
  - Run `$J keys RUN G && $J wait RUN 'Scroll: 100%'`. The status line
    shows a loaded range ending at the actual total, proving the tail
    window was fetched.
  - Then run `$J type RUN gg && $J wait RUN 'Line: 1 .*Scroll: 0%'`.
- **Search.**
  - Run `$J keys RUN / && $J type RUN 'Processing batch' && $J keys RUN Enter && $J wait RUN '1/500'`.
  - The first match is highlighted.
- **Next and previous match.**
  - Run `$J type RUN nnn && $J wait RUN '4/500'`.
  - Then run `$J keys RUN p && $J wait RUN '3/500'`.
- **Toggle zoomed stages/steps side panel.**
  - Run `$J keys RUN '\' && $J wait RUN '\[\\\] stages'`.
  - Confirm the right-hand outline opens (default was closed) with the active
    stage expanded. Navigate with `j`/`k` and expand/collapse with `l`/`h` or
    `Space`, press `Tab` or `Enter` to focus the log while keeping the panel
    open, and press `Escape` to close the panel while staying zoomed.
- **Unzoom into the unified Build view.**
  - Run `$J keys RUN z && $J wait RUN 'Build #' && $J wait RUN 'stages'`.
  - Confirms `Job -> L` opens the integrated Build + Log page and preserves the
    inline search/cursor state when switching between zoomed and split views.
- **Proof (`log-heavy-job`).**
  - Capture `$J snap RUN log-search-1` after the search and `$J snap RUN log-search-4`
    after `nnn` while still on `log-heavy-job`.
  - Before switching to `timestamp-formats-log`, compare the displayed
    `Loaded: …/N` total against the line count of the same build's console text
    (`$J jenkins RUN '/job/DevTeam/job/Backend/job/log-heavy-job/<N>/consoleText'`,
    piped through `wc -l`, allowing ±1 for a trailing newline).
- **Cycle all three timestamp modes (`compact` → `hide` → `full` → `compact`).**
  - Open `DevTeam/Backend/timestamp-formats-log` via Global Search (`C-p`,
    `C-r`, type `timestamp-formats-log`, `Enter`, `Enter`), wait for
    `│▸ .*#[0-9]+`, then open the zoomed log with
    `$J keys RUN L && $J crumb RUN 'timestamp-formats-log.*console' && $J wait RUN 'Loaded:'`.
  - Confirm default `compact` mode: `$J wait RUN '\[t\] ts:compact'` and
    `$J snap RUN log-ts-compact`. Leading ISO/RFC3339 timestamps render as
    dimmed `HH:MM:SS` followed by a single space (e.g., `09:13:47 INFO  [ci-runner]`).
  - Press `t` to switch to `hide`:
    `$J keys RUN t && $J wait RUN '\[t\] ts:hide' && $J snap RUN log-ts-hide`.
    Leading timestamps are stripped (e.g., `INFO  [ci-runner]`).
  - Press `t` again to switch to `full`:
    `$J keys RUN t && $J wait RUN '\[t\] ts:full' && $J snap RUN log-ts-full`.
    Raw unmodified timestamps appear (e.g., `2026-12-05T09:13:47Z INFO  [ci-runner]`).
  - Press `t` once more to wrap back to `compact`:
    `$J keys RUN t && $J wait RUN '\[t\] ts:compact'`.
- **Search after changing timestamp modes.**
  - Cycle to `hide` (`$J keys RUN t && $J wait RUN '\[t\] ts:hide'`), then
    search for a payload string:
    `$J keys RUN / && $J type RUN 'INFO' && $J keys RUN Enter && $J wait RUN '1/[0-9]+'`.
  - Step matches with `$J keys RUN n && $J wait RUN '2/[0-9]+'` and
    `$J keys RUN p && $J wait RUN '1/[0-9]+'`, then snap
    (`$J snap RUN log-ts-search-hide`).
  - Cycle to `full` (`$J keys RUN t && $J wait RUN '\[t\] ts:full'`) and repeat
    `/` search (e.g. `Tomcat` or `INFO`) to confirm search highlights and
    match navigation remain accurate across mode switches
    (`$J snap RUN log-ts-search-full`).
- **Configured `log_timestamp_mode` and custom `cycle_timestamps` keybinding.**
  - Start a dedicated RUN with custom config (repeat with
    `"log_timestamp_mode":"full"` or `"compact"` if verifying a specific
    startup mode):
    ```bash
    JT_CONFIG_JSON='{"log_timestamp_mode":"hide","key_map":{"log_viewer":{"cycle_timestamps":["T"]}},"notification":{"desktop_enabled":false}}' \
      $J up ts-custom && $J doctor ts-custom
    ```
  - Open `DevTeam/Backend/timestamp-formats-log` and press `L`.
  - Confirm the configured startup mode and custom hint:
    `$J wait ts-custom '\[T\] ts:hide' && $J snap ts-custom log-ts-custom-hide`.
  - Verify the default `t` key no longer cycles (screen stays `[T] ts:hide`),
    then cycle through all remaining modes with the custom key `T`:
    - `$J keys ts-custom T && $J wait ts-custom '\[T\] ts:full' && $J snap ts-custom log-ts-custom-full`
    - `$J keys ts-custom T && $J wait ts-custom '\[T\] ts:compact' && $J snap ts-custom log-ts-custom-compact`
  - Run a search after cycling (`/` → `INFO` → `Enter`) and confirm `1/[0-9]+`
    matches appear, then tear down with `$J down ts-custom`.

## Gotchas

- `gg` is a two-key chord. Send both keys with `$J type RUN gg`.
  An intervening movement key clears the pending `g`.
- Page keys look reversed: by default, `{` pages **down** and `}` pages
  **up**.
- After pressing `/`, focus stays in the search box until you press Enter on a
  matching query (or `Esc` to blur without clearing prior highlights). Typing
  `n` before Enter adds an `n` to the query, and a 0-match query keeps focus in
  the search box (`Matches: 1/0 |`).
- `Scroll: 0%` at Line 1 only holds for long logs (`total > 200`, such as
  `log-heavy-job`); shorter logs print `1%` or higher at Line 1.
- `log_timestamp_mode` accepts `compact` (default), `hide`, or `full`; invalid
  values fall back to `compact`. Custom cycling uses
  `key_map.log_viewer.cycle_timestamps` (note the underscore in `log_viewer`).
  Search scans raw log lines while rendering applies the active timestamp mode,
  so search for log message text when testing across `hide` and `full` modes.
- `y` writes the **host** clipboard (it escapes the sandbox). Use it only
  when verifying yank, and say so in the proof.
- In-progress builds auto-follow and stream new output dynamically (`● LIVE`);
  use a completed, numbered build when asserting an exact static line count.
- Full `Loaded:`, match-counter, and `[t] ts:<mode>` toolbar handles require
  horizontal space (`[t] ts:<mode>` is the rightmost toolbar item and hides in
  unzoomed split view at 160 cols or when the zoomed sidebar is open, though `t`
  still cycles modes). Keep the default 160 columns and stay zoomed with the
  sidebar closed when waiting on `\[t\] ts:`.

## Automated E2E scenarios

- `search-job-build-log` in `dev/e2e/navigation_scenario.go` (suite `smoke`)
  focuses and zooms the full console log (`L` → `z`) for the correlated
  `DevTeam/Frontend/mobile-app` build, verifies a known line against Jenkins'
  read-only `consoleText` endpoint via log search (`/`) inside the `[3] log` pane,
  checks `Full Console (#N)` and cursor marker (`›`), unzooms (`z`), focuses
  stages (`1`), and returns via Back (`b`). Snaps: `nav-06-log-viewer`,
  `nav-07-back-build`, `nav-08-back-job`, `nav-09-back-home`.
- `log-scope-focus-controls` in `dev/e2e/log_scope_scenario.go` (suite `full`)
  exercises `Job → L` (`log-viewer/open-from-job`), zoomed sidebar toggle/nav/
  `Enter` focus return/`Esc` (`log-viewer/sidebar`), `z`/`1`/`2` unzoom, inline
  focus via `1`/`3`/`Tab`/`Shift+Tab` (`log-viewer/focus-inline`), search bridge
  `/` from `[1] stages` (`log-viewer/search-bridge`), and `s`/`S` cycling across
  `full`, `stage`, `step`, and `outside` verifying border notes, strictly
  narrowed/distinct `Loaded: a-b/N` totals, and scope-specific content markers
  derived from Jenkins `consoleText` (`log-viewer/scopes`). Wraps `step → outside → full`
  as an expected failure tracked under `ATM-72` (buffer and `Loaded:` total
  stay stuck on `outside` `1-30/30` after rapid `s, s`). Snaps:
  `log-scope-01-job-open` through `log-scope-07-scope-outside`.
- `log-heavy-nav-search-wrap` in `dev/e2e/log_nav_scenario.go` (suite `full`)
  uses `DevTeam/Backend/log-heavy-job` to compare `Loaded: a-b/N` and a stage
  boundary line against Jenkins `consoleText`/`wfapi`, test `G`, `gg`, `{`, `}`
  chunked navigation (`log-viewer/scroll`), `/Processing batch` search with
  derived match total, cursor-row check, and `nnn`/`p` movement
  (`log-viewer/search`, `log-viewer/search-next-prev`), and `w` wrap toggle
  (`log-viewer/wrap`). Snaps: `log-nav-01-tail`, `log-nav-02-search-1`,
  `log-nav-03-search-4`, `log-nav-04-wrap-on`.
- `log-timestamps-and-visual` in `dev/e2e/log_modes_scenario.go` (suite `full`)
  uses `DevTeam/Backend/timestamp-formats-log` to cycle `t` across `compact`,
  `hide`, `full`, and back with mode-aware search checks in `hide` and `full`
  (`log-viewer/timestamps`), and enters/extends/exits visual selection (`v`,
  `j`, `j`, `Esc`) verifying ANSI background highlighting stays on the anchor
  row and extends across every row `anchor..cursor` without pressing `y` (no
  host clipboard writes). Snaps: `log-ts-01-compact`,
  `log-ts-02-hide`, `log-ts-03-full`, `log-visual-00-before`,
  `log-visual-01-selected`.
- `log-timestamp-custom-config` in `dev/e2e/log_modes_scenario.go` (suite
  `full`) starts with `log_timestamp_mode: "hide"` and custom
  `cycle_timestamps: ["T"]`, confirms startup mode, verifies default `t` does
  not cycle, and cycles `hide → full → compact` with `T`
  (`log-viewer/timestamp-default`). Snap: `log-ts-custom-01-hide`.
- `log-live-follow-and-my-runs` in `dev/e2e/log_modes_scenario.go` (suite
  `full`) triggers `DevTeam/Frontend/mobile-app`, opens the running build via
  `My Runs → L` (`log-viewer/open-from-my-runs`), verifies `● LIVE` auto-follow,
  auto-pause on `k` (`○ PAUSED`, proving the cursor line stays frozen while
  output grows), resume on `F` (`● LIVE`, proving the cursor returns to the live
  tail), badge clearing, and positive final Jenkins content (`Finished: SUCCESS`
  at the tail without pressing `G`, and total vs `consoleText`) when the build
  finishes (`log-viewer/live-follow`). The final tail-tracking assertion
  (`log-live-tail-track`: both the `Line: <final>` tail-tracking assertion and
  the on-screen `Finished: SUCCESS` marker wait without pressing `G`, because
  both depend on the tail being followed) is **skipped until `ATM-76` is fixed**
  (nondeterministic product race: the final drained chunk is appended with
  `follow=false` when `!msg.MoreData && !buildActive` in
  `src/ui/components/build/log_pane.go`, failing locally and passing on hosted
  CI; expires `2027-01-31` UTC). Its `log-viewer/live-follow` route reports
  `skipped` in coverage while the check is skipped. Remove the skip in the same
  change as the fix. All other assertions in `log-live-follow-and-my-runs`
  (pause freeze, `F` resume, badge clearing, `Loaded` line totals vs
  `consoleText`, final `consoleText` last line `== "Finished: SUCCESS"` via the
  Jenkins GET API, and the `log-live-03-drained` snap) remain mandatory.
  Snaps: `log-live-01-following`, `log-live-02-paused`, `log-live-03-drained`.

Remaining recipe-only gaps: `log-viewer/visual-yank` (pressing `y` writes the
host clipboard, so automated runs intentionally stop at visual selection exit),
`log-viewer/retry` (requires a failed log fetch), and **narrow-width / runtime
resize** (`dev/driver` exposes `WithTerminalSize` only at session start and has
no live resize API, so responsive log-toolbar checks across widths are not yet
automated; existing log scenarios run at 160×45).

```bash
task test:e2e -- -scenario search-job-build-log
task test:e2e -- -scenario log-scope-focus-controls,log-heavy-nav-search-wrap,log-timestamps-and-visual,log-timestamp-custom-config,log-live-follow-and-my-runs
```
