# Console log viewer

The log viewer shows a build's full console log. It loads the log in chunks,
supports vim-style movement, and searches within the log, showing a match
counter and next/previous navigation. It is built for logs with thousands of
lines.

## Sub-features

- `log-open`: `L` on a job page (stage pane's selected build) or a build page opens the
  full log. The footer breadcrumb ends with `console`.
- `log-status`: a status line `Loaded: a-b/N | Line: x | Scroll: y%`.
- `log-move`: `j`/`k` move by line, `{` pages down, `}` pages up, `G` (or
  `end`) jumps to the bottom, and `gg` (or `home`) jumps to the top.
- `log-search`: `/` focuses `Search in logs...`. Type the query and press
  Enter to show a `k/N` match counter. `n` and `p` go to the next and
  previous match.
- `log-wrap`: `w` toggles line wrapping.
- `log-timestamps`: `t` (configurable via `key_map.log_viewer.cycle_timestamps`)
  cycles leading log timestamp display through `compact` (default, configurable
  via `log_timestamp_mode` in `config.json`: dimmed `HH:MM:SS` with duplicate
  Timestamper/tool timestamps collapsed) → `hide` (leading timestamps stripped)
  → `full` (raw unmodified lines).
- `log-visual`: `v` starts visual (line selection) mode, `y` yanks the
  selection to the clipboard, and `esc` exits.

## How to get to it (user POV)

- Job page → `L` (the stage pane's selected build's log).
- Build page → `L` (full log), or `ctrl+l` (the selected stage's step log;
  this uses the selected flow step and leaves the build breadcrumb unchanged).
- My Runs row → `L`.

## Driving it with jt

Preconditions:

- The instance is ready. `DevTeam/Backend/log-heavy-job` has a completed
  build (check with
  `$J jenkins RUN '/job/DevTeam/job/Backend/job/log-heavy-job/api/json?tree=lastCompletedBuild[number]'`).
  If it has none, trigger one first, following
  [trigger-and-my-runs.md](./trigger-and-my-runs.md).
- For observing visual timestamp prefix changes across `compact` / `hide` /
  `full`, open a completed build whose console log contains leading timestamps
  (for example a Timestamper-enabled pipeline or lines prefixed with ISO-8601 /
  `HH:MM:SS` timestamps). If no seeded job on the local Jenkins emits leading
  timestamps, trigger a disposable local build with timestamped output or use
  `DevTeam/Backend/log-heavy-job` to confirm mode cycling and post-cycle search
  stay healthy.

Steps:

- **Open the job.**
  - Run `$J keys RUN C-p && $J wait RUN 'Global Search'`.
  - Then run `$J keys RUN C-r && $J wait RUN 'Global Search' && $J type RUN log-heavy-job && $J keys RUN Enter && $J wait RUN '‣ .*log-heavy-job'`.
  - Then run `$J keys RUN Enter && $J crumb RUN 'Backend.*log-heavy-job' && $J wait RUN '│▸ .*#[0-9]+'`.
    If you skip the build-box wait, the job page silently drops `L`.
- **Open the log.**
  - Run `$J keys RUN L && $J wait RUN 'Loaded:'`.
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
  - Verified 2026-10-03 on build #33 (`dist/verify/proof-pages/`).
- **Cycle all three timestamp modes (`compact` → `hide` → `full` → `compact`).**
  - Open a build log (from Job → `L`, Build → `L`, or My Runs → `L`) and wait
    for `Loaded:`.
  - Default startup mode is `compact`: snap before cycling
    (`$J snap RUN log-ts-compact`). On timestamped lines, leading timestamps
    render as dimmed `HH:MM:SS` (collapsing duplicate Timestamper/tool
    prefixes).
  - Press `t` to switch to `hide`:
    `$J keys RUN t && $J wait RUN 'Loaded:' && $J snap RUN log-ts-hide`.
    Leading timestamps are stripped from rendered lines.
  - Press `t` again to switch to `full`:
    `$J keys RUN t && $J wait RUN 'Loaded:' && $J snap RUN log-ts-full`.
    Raw unmodified timestamps appear.
  - Press `t` once more to wrap back to `compact`:
    `$J keys RUN t && $J wait RUN 'Loaded:' && $J snap RUN log-ts-compact-wrap`.
- **Search after changing timestamp modes.**
  - After switching to `hide` (press `t` from `compact`), run a search for a
    log payload string (for example `Processing batch` on `log-heavy-job` or a
    message token on a timestamped build):
    `$J keys RUN / && $J type RUN 'Processing batch' && $J keys RUN Enter && $J wait RUN '1/[0-9]+'`.
  - Step matches with `$J keys RUN n && $J wait RUN '2/[0-9]+'` and
    `$J keys RUN p && $J wait RUN '1/[0-9]+'`, then snap
    (`$J snap RUN log-ts-search-hide`).
  - Press `t` to switch to `full`, repeat `/` search + `Enter` + `n`/`p`, and
    snap (`$J snap RUN log-ts-search-full`) to confirm match counts,
    highlighting, and navigation remain accurate after mode changes.
- **Configured `log_timestamp_mode` and custom `cycle_timestamps` keybinding.**
  - Verify explicit startup modes (`"compact"`, `"hide"`, `"full"`) and a
    custom cycle keybinding using `JT_CONFIG_JSON`:
    ```bash
    JT_CONFIG_JSON='{"log_timestamp_mode":"hide","key_map":{"log_viewer":{"cycle_timestamps":["T"]}},"notification":{"desktop_enabled":false}}' \
      $J up ts-custom && $J doctor ts-custom
    ```
  - Open a build log via `L` and wait for `Loaded:`.
  - Snap the initial `hide` render (`$J snap ts-custom log-ts-custom-hide`).
  - Confirm default `t` no longer cycles (`$J keys ts-custom t` leaves the
    rendered lines unchanged), then cycle through the remaining modes with `T`:
    - `$J keys ts-custom T && $J wait ts-custom 'Loaded:' && $J snap ts-custom log-ts-custom-full`
    - `$J keys ts-custom T && $J wait ts-custom 'Loaded:' && $J snap ts-custom log-ts-custom-compact`
  - Run `/` search after cycling to confirm matches still resolve cleanly, then
    tear down with `$J down ts-custom` (repeat with `"log_timestamp_mode":"full"`
    or `"compact"` if verifying a specific startup mode).
- **Proof.**
  - Run `$J snap RUN log-search-1` after the search.
  - Run `$J snap RUN log-search-4` after `nnn`.
  - The `Loaded: …/N` total should match the line count of
    `$J jenkins RUN '/job/DevTeam/job/Backend/job/log-heavy-job/lastBuild/consoleText'`
    (pipe it through `wc -l`, allowing ±1 for a trailing newline).

## Gotchas

- `gg` is a two-key chord. Send both keys with `$J type RUN gg`.
  An intervening movement key clears the pending `g`.
- Page keys look reversed: by default, `{` pages **down** and `}` pages
  **up**.
- After a search, the focus stays in the search box until you press Enter.
  Typing `n` before Enter adds an `n` to the query.
- `log_timestamp_mode` accepts `compact` (default), `hide`, or `full`; invalid
  values fall back to `compact`. Custom cycling uses
  `key_map.log_viewer.cycle_timestamps` (note the underscore in `log_viewer`).
  Search scans raw log lines while rendering applies the active timestamp mode,
  so search for log message text when testing across `hide` and `full` modes.
- `y` writes the **host** clipboard (it escapes the sandbox). Use it only
  when verifying yank, and say so in the proof.
- Full console opening downloads a snapshot; it does not continuously
  tail a running build. Reopening can fetch newer output. Use a completed,
  numbered build for count comparisons.
- Full `Loaded:` and match-counter handles require a wide terminal; keep
  the default 160 columns for these recipes.
