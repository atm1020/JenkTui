# Job and build pages

The job page uses an Omaci-inspired framed master-detail layout matching the
build page: a compact framed `job` summary bar at the top, a left `[1] builds`
pane with single-line build rows (status icon/spinner, `#N`, mini stage-status
dots, compact duration, start time, and inline `/` filter), and a right
`[2] stages` Stage Timeline View previewing the selected build's stages on a
shared horizontal time axis with zero horizontal overflow (including indented
`├─`/`└─` parallel branches and direct stage drill-in). Opening a build shows
an Omaci-inspired unified layout: a compact framed `build` summary bar, a
framed `[1] stages` Stage Timeline View plotted on a shared horizontal time
axis with tree connectors and durations, and a split bottom area pairing a
compact `[2] steps` list on the left with an inline `[3] log` viewer on the
right (with instant stage/step jumping, 4 log scopes cycled via `s`/`S` —
`full`, `stage`, `step`, `outside` — and `[z]` log zoom).

## Sub-features

- `job-unsupported`: an unresolved target with no supported page stays on
  the destination with `Navigation to ... is not supported` and a configured
  Back-key hint. Back returns to the caller; Forward reopens the message.
- `job-header`: compact 4-line framed `job` bar showing the full display path
  (including job name when nested, e.g. `DevTeam  Frontend  mobile-app`) in
  its top border, job name, favorite bookmark, `Health Score: N%` (or
  `No health report available`), run count, and build stability text.
- `job-builds`: `[1] builds` pane showing recent `#N` runs from classic
  `wfapi/runs`, newest first, staying live-synced as new builds start. Each
  row shows its status icon/spinner, `#N`, mini stage-status dots (`●`/`✖`/
  `◐`/`◔`/`○`), compact duration, and start timestamp. `/` filters inline by
  build ID, status, or stage name (`Enter` applies, `Esc` clears).
- `job-insights`: framed `insights` card stacked below `[1] builds` when the
  terminal height allows (auto-collapsing on short terminals), showing
  analytics over the loaded run window: pass rate and streak, outcome-colored
  duration sparkline + average (and min/max range when room), selected build
  summary (`Selected #N` with failure/active/slowest callout, duration delta
  vs. avg, stage breakdown, and distinct nodes), root-cause top failing stages,
  slowest stages (avg with mini bars), and per-run build parameters
  (`Parameters (#N)`, loaded via one cached background batch query for
  parameterized jobs with non-default values highlighted and secret/password
  values masked). Updates `Selected #N` and `Parameters (#N)` live as build
  selection moves while keeping window trends anchored to all loaded runs.
- `job-startup`: the first ready content includes stage summaries from classic
  `/wfapi/runs` (without `fullStages=true`), without a second runs fetch or a
  later stage pop-in. Cold URL opens wait for both the projected job record
  (`?tree=` without `builds`) and runs state; replay supplies runs, not
  cold job-request completion. Revisiting an already-resolved pipeline job
  (`Back`/`Forward` or `ctrl+j` from a build page) with a warm replay renders
  immediately while refreshing metadata in the background. A startup poll
  failure replaces loading with `Could not load pipeline runs:` plus the
  underlying error and Back hint. A successful retry restores stages; refresh
  failures leave already-loaded runs usable.
- `job-stages`: `[2] stages` previews the currently selected build using the
  shared Stage Timeline View (`STAGE` / time axis / `DUR`, `▄` bars, pulsing
  running bars + `now` marker, bottom-right `[n] node: <execNode>` border
  readout showing the build summary while `[1] builds` is focused or the focused
  stage's node while `[2] stages` is focused — with `n` copying the node or
  opening the node selector — and `├─`/`└─` tree connectors for parallel
  branches such as `webapp-build`: `Install`, `Parallel Tests { Unit,
  Integration, Lint }`, `Bundle`), with zero horizontal overflow.
- `job-nav`: `[1] builds` is focused initially; `j`/`k`, `g`/`G`, `Home`/`End`,
  `PgUp`/`PgDn` move between builds and update `[2] stages` live. `1`/`2` (or
  `B`/`S`) and `Tab`/`Shift+Tab` switch between `[1] builds` and `[2] stages`;
  `Esc` returns from `[2] stages` to `[1] builds`. `/` filters builds by ID,
  status, or stage name (`Enter` or `Up`/`Down` commits, `Esc` clears). In
  `[2] stages`, `j`/`k` step across navigable stages and `Enter` opens the Build
  page focused directly on that stage.
- `build-open`: Enter opens the framed `build` bar (`Build #N` with `Started`,
  `Status`, `Started by`, `Details`, `Node`, and `Artifacts`, without a
  duplicate top-right status badge), the framed `[1] stages` timeline (sharing
  the job page's `stagetimeline.Pane` header `#N · <summary>` on the left and
  status icon + compact duration on the right), and the split `steps` + inline
  `log` panes. Opening
  from a job page fetches projected build details (`?tree=` without `depth=1`),
  the initial stage node, and the optional `pipeline-graph-view` plugin tree
  (capability-cached per server) in parallel (1 RTT); opening from My Runs /
  URL-only fetches projected job details (`?tree=` without `builds`),
  `wfapi/describe`, and projected build details in parallel before the initial
  stage node and optional plugin tree (2 RTTs), preserving instant `ctrl+b`
  triggers (once `m.build` loads — wait for `Started by:`), `p` build params,
  artifact downloads, browser open, and `ctrl+j` return to the job page.
  Opening a failed or running build auto-focuses the first failed navigable
  stage (or active stage if none failed), loads its steps, and loads + indexes
  the inline console log (auto-following the live tail for in-progress builds,
  or jumping to the focused stage/step line for completed builds).
- `build-stages`: on the build page, stages render inside the `[1] stages` frame
  as a Stage Timeline View (`STAGE` / time axis / `DUR`) with half-block bars
  (`▄`, shaded/pulsing bars and a live `now` marker while running), a
  bottom-right `[n] node: <execNode>` border readout tracking the focused stage, and
  `├─`/`└─` tree connectors for parallel branches. `1`/`2`/`3` jump directly
  between `[1] stages`, `[2] steps`, and `[3] log` (`Tab`/`Shift+Tab` cycle all
  3 panes). `j`/`k`/`↑`/`↓` move vertically inside whichever pane is focused
  (in `[1] stages`, moving the focus marker `▸` skips empty Declarative parallel
  wrapper headings and jumps the inline log to that stage; `<`/`>` also hop
  prev/next stage from any pane). `z` on `[1] stages` toggles full-screen zoomed
  stages mode (`zoomed` in the top border); while zoomed, `j`/`k` navigate
  stages, `Enter` unzooms and focuses `[3] log`, and `z` or `Esc` unzooms back
  to the 3-pane view (`1`/`2`/`3` and `Tab`/`Shift+Tab` also unzoom). `Enter`
  drills down (`stages → steps → log`) and `Esc` backs out (`zoom → log → prior pane → stages`).
- `build-inline-log`: the right-hand `[3] log` pane supports 4 scopes cycled via
  `s`/`S`: `full` (with stage/step jumping), `stage` (cleanly de-interleaved
  across parallel branches via `/logText/progressiveHtml`), `step`, and
  `outside` (showing Pre-stage setup and Post-stage errors/stacktraces outside
  stages). In-progress builds stream incremental progressive chunks dynamically
  with auto-follow (`● LIVE` / `[F] ■ follow`), pause on scroll-up (`○ PAUSED` /
  `[F] □ follow`), resume on `G` or `F`, and drain final lines automatically on
  completion. `z` toggles zoomed log mode (`z` unzooms immediately; `\` toggles
  the collapsible right-hand `[\] stages` outline sidebar while zoomed
  (`space`/`l`/`→` expand stages on demand, `h`/`←` collapse or jump to parent
  stage, `Enter` focuses log, `Tab`/`Shift+Tab` switch focus between log and
  sidebar, and `Esc` closes the sidebar before unzooming; `1`/`2` unzoom
  straight to stages/steps); `L` toggles full console log ↔ scoped log; `F`
  toggles live follow; `R` (or `Enter` on error) retries loading. Log keys
  `/`, `w`, and `t` also bridge directly from `[1] stages`, `[2] steps`, and
  the zoomed sidebar.
- `build-step-log`: `Enter` from `[2] steps` focuses `[3] log` on the selected
  flow step (preserving the `Loading <stage> stage…` stale-details guard during
  stage switches from both `[1] stages` and `[2] steps`). The footer **stays**
  at `…mobile-app  N` (no `console`) in scoped mode, and shows `…console` when
  focused on Full Console log.
- `build-help`: `?` toggles local pane help rendered below the footer, and
  `ctrl+g` toggles full merged local+global help while expanded.
- `build-params`: `p` (non-log panes only) opens the framed `╭─ Build Parameters`
  overlay (`N params` in the top-right border, aligned key/value columns with
  subtle horizontal row separators, graceful value wrapping, `↑/↓`/`j`/`k`
  scrolling with bottom-right `first-last/total` on overflow, transparent OSC 11
  canvas), or `No parameters used for this build` when empty. Closes with `esc`.

## How to get to it (user POV)

- Global search result → Enter.
- Folder listing row → Enter.
- Favorites row → Enter.
- My Runs row: Enter opens the build, and `ctrl+j` opens the job.
- From a build page, `ctrl+j` returns to its job.

## Driving it with jt

Preconditions:

- The instance is ready. `DevTeam/Frontend/mobile-app` has at least one
  completed build (two to verify selection movement). Check with
  `$J jenkins RUN '/job/DevTeam/job/Frontend/job/mobile-app/api/json?tree=lastCompletedBuild[number]'`.

Steps:

- **Open the job.**
  - Follow `search-open-job` in
    [search-and-browse.md](./search-and-browse.md).
  - Wait for `$J wait RUN '│▸ .*#[0-9]+'` before pressing any key. The
    `[1] builds` pane lists `#<lastBuild>` first (a stale list is possible;
    see Gotchas).
- **Shared startup and replay.**
  - Repeat job opening from search, a folder row, Favorites, My Runs `ctrl+j`,
    and a build page `ctrl+j`. Snap the caller before opening and the ready
    job afterwards; wait for `[1] builds` (`│▸ .*#[0-9]+`) and a stage name
    (`Checkout` for mobile-app), not just health/breadcrumb text.
  - From a folder, use `$J wait RUN '[0-9]+ items'` (local seed counts vary).
    Snap before Enter, then after readiness. Back to the folder, snap,
    Forward to the job, wait for the same content, and snap again.
  - Trigger mobile-app through the UI, wait for its My Runs row to read
    `In progress`, snap before `ctrl+j`, reopen the job, and snap its running
    stage/pulse. Cross-check `building=true` in Jenkins, then the resolved
    intent and final `SUCCESS` row in runs.db. See the trigger recipe.
  - A local server can complete startup between terminal captures. The real
    poll-manager request-count regression test pins two parallel initial
    requests (one projected job query without `builds` and one classic
    `wfapi/runs` query without `fullStages=true`), including snapshot/job
    ordering and replay; terminal snapshots alone cannot prove request counts.
  - If initial polling fails, wait for `Could not load pipeline runs:` and
    `Back returns`, then snap the error and use Back to leave. Do not require
    a build list on a failed load. Do not change shared Jenkins permissions to
    manufacture a failure: the persistent-403 real-manager regression test
    covers this case, both result orderings, stale failures, and recovery.
- **Unsupported kind.**
  - Search for `quick-health-check`, snap the selected result, then press Enter.
  - Run `$J wait RUN 'Navigation to .*quick-health-check.* is not supported'`
    and `$J wait RUN 'Back returns'`, then snap the unsupported page.
  - Press `b`, wait for the caller's breadcrumb and content, and snap it.
    Press `]`, wait for the same unsupported message, and snap again.
  - This is a real destination, not an error dialog or an automatic back-out.
- **Inspect the stages.**
  - Run `$J screen RUN | grep -E 'Checkout|Unit Tests'`.
  - Stage names appear in `[2] stages`.
- **Move the selection and drill into a stage.**
  - Run `$J keys RUN j`, wait for `[2] stages ─ #<N-1>`, then capture
    `$J snap RUN job-selection`. The selected build changes to the
    second-newest build, `[2] stages` updates live to its timeline, and the
    `insights` card below `[1] builds` updates `Selected #<N-1>` while keeping
    the job's `Pass rate`, `Duration` sparkline, stage analytics, and
    `Parameters` (when parameterized, e.g. `complex-parallel-pipeline`) visible.
  - Press `2` (or `Tab` / `S`) to focus `[2] stages` (`Esc` or `1` returns
    focus to `[1] builds` while on the job page), `j` to move `▸` to
    `Dependencies`, and `Enter` to open the Build page with `Dependencies`
    focused in `[1] stages` and its steps preloaded in `[2] steps`
    (`Stage: Dependencies`).
  - Return to the job page with `$J keys RUN C-j && $J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '│▸ .*#[0-9]+'`,
    then press `/` in `[1] builds` to filter builds by ID, status, or stage name
    (`Enter` commits, `Esc` clears).
- **Open the build.**
  - Run `$J keys RUN Enter && $J crumb RUN 'mobile-app.*<N>' && $J wait RUN 'Build #<N>'`.
  - Wait for loaded details (`$J wait RUN 'Stage ID:'` on this completed
    pipeline) before further keys. The header alone can precede readiness.
    Capture `$J snap RUN build-page` while on the build page.
  - Also verify opening a build from My Runs (`m`, wait for `#<N>`, Enter,
    wait for `Build #<N>` and `Stage ID:`) and returning via `ctrl+j` to the
    job page (`Health Score` and `│▸ .*#[0-9]+`). Request projections and
    concurrency (1 RTT job→build, 2 RTTs My Runs→build) are pinned by
    `src/ui/components/build/loading_test.go`.
- **Move between stages and panes.**
  - From `[1] stages` (initial focus), run `$J keys RUN j`.
  - The timeline focus marker (`▸`) moves from `Checkout` to `Dependencies`.
  - Press `2` (or `Enter`) to focus `[2] steps`, `3` (or `Enter`) to focus
    `[3] log`, `1` to return to `[1] stages`, and `Tab` / `Shift+Tab` to cycle
    all 3 panes cleanly.
- **Parallel stages (`DevTeam/Frontend/webapp-build`).**
  - Open `DevTeam/Frontend/webapp-build` via Global Search (`C-p`), wait for
    `$J crumb RUN 'Frontend.*webapp-build'`, `$J wait RUN '│▸ .*#[0-9]+'`, and
    `$J wait RUN 'Parallel Tests'`, then capture `$J snap RUN parallel-job-page`.
  - Confirm `[2] stages` renders the Stage Timeline View (`STAGE` / axis /
    `DUR`) with `Install`, `Parallel Tests` (`├─ Unit`, `├─ Integration`,
    `└─ Lint`), and `Bundle` with zero horizontal overflow, while `[1] builds`
    shows compact stage-status dots (`●●●` / `●✖●`) per build.
  - Open a completed build with `Enter`, wait for `$J wait RUN 'Stage ID:'`,
    and capture `$J snap RUN parallel-build-page`. Confirm the Stage Timeline
    View renders the `[1] stages` header, `STAGE` / time-axis / `DUR`,
    horizontal block bars, and indented `├─`/`└─` parallel branches under
    `Parallel Tests`.
  - Press `j` from `Install` in `[1] stages` and verify navigation skips the
    empty `Parallel Tests` wrapper heading and focuses `Unit` directly
    (`Stage: Unit` in `[2] steps`), jumping the inline log to `Running unit tests...`.
    Press `s` (`Stage: Unit`) to verify parallel branch de-interleaving (only
    `Unit` lines), `s` again for step scope, and `s` again (`Outside Stages`)
    for Pre-stage & Post-stage lines (`S` cycles backward).
  - On a failed build (such as a failed run of `DevTeam/Backend/flaky-tests` or
    a failing `complex-parallel-pipeline` scenario; seeded `webapp-build` runs
    always pass), verify smart auto-focus lands on the first failed navigable
    stage and cycling to `Outside Stages` (`S` from `full`) surfaces any
    Pre-stage/Post-stage output.
  - Trigger a live run (`C-b` → confirm `y`), wait for the new `#N` row and
    final `SUCCESS` transition, then cross-check `$J db` (`runs` table) and
    `$J jenkins` (`/job/DevTeam/job/Frontend/job/webapp-build/<N>/api/json`).
  - For live mid-run parallel verification, open `DevTeam/Frontend/webapp-parallel-long`
    (`Lint 10s`, `Unit 18s`, `Integration 26s`), trigger a live run (`C-b` → `y`),
    and capture a mid-run snap while `Parallel Tests` is active: confirm `[2] stages`
    renders `Parallel Tests` with indented `├─`/`└─` branches, pulsing running
    bars, live `now` marker, and live elapsed durations on all active branches
    (staying active even after `Lint` and `Unit` complete while `Integration` is
    still running). Open the live build with `Enter` to confirm the Build page
    Stage Timeline View renders the same grouped running branches, live `now`
    marker, and live-following console log (`● LIVE` / `[F] ■ follow`).
- **Switch stage and drill into step log at once.**
  - Reopen a completed `DevTeam/Frontend/mobile-app` build (via Global Search
    `C-p` → `mobile-app` → `Enter`, wait for `│▸ .*#[0-9]+`, then `Enter` and
    `$J wait RUN 'Stage ID:'`), select `Checkout` in `[1] stages`, and wait for
    its details (`Stage: Checkout` in `[2] steps`). Then send `$J keys RUN j Enter` together. If the
    footer reports `Loading Dependencies stage…`, wait for
    `Stage: Dependencies` and press `Enter` to enter steps and `Enter`
    again to focus the step log; confirm the inline log shows Dependencies
    output (`Installing pods/gradle deps...`), never Checkout's. Return focus
    with `Escape` or `2`. This guards #119.
- **Zoom stages & focus log with Enter.**
  - From `[1] stages`, press `z` to zoom the stages view full-screen
    (`$J wait RUN '\[1\] stages.*zoomed'`), navigate to another stage with `j`,
    and press `Enter` to unzoom and focus `[3] log` (`$J wait RUN 'Build #<N>'`
    and `[3] log` active). Verify `z` and `Escape` from zoomed stages also
    unzoom back to `[1] stages`, and pressing `z` on `[2] steps` does not zoom
    and shows a footer notification (`Zoom is not available for the steps pane`).
- **Full log toggle & zoom from the build page.**
  - First focus `[1] stages` (`$J keys RUN 1`) if `[3] log` is already focused
    in `full` mode (pressing `L` while `[3] log` is already focused in `full`
    mode toggles *out* into scoped mode and removes `console` from the footer).
    Then run `$J keys RUN L && $J crumb RUN '<N>.*console' && $J wait RUN 'Loaded:'`
    (`Loaded:` requires inner log width ≥ 100, met at default `160×45`), then `z`
    to zoom full-screen (`zoomed`) and `Escape` (or `z`) to return to the split
    build view.
- **Back to the job.**
  - From `[1] stages` or `[2] steps` (`1` or `2`), run `$J keys RUN b && $J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '│▸ .*#[0-9]+'`.
- **Proof.**
  - Run `$J snap RUN job-page` on the job page; retain the earlier
    `build-page` snap from the actual build page.
  - Cross-check the build's real result with
    `$J jenkins RUN '/job/DevTeam/job/Frontend/job/mobile-app/<N>/api/json?tree=result,duration'`.

## Gotchas

- **App bug — `build-help` overflow at `160×45`:** Pressing `?` on the Build
  page at `160×45` renders `bubbles/help` wider than 160 columns, clipping the
  rightmost column (`o`/`O`) and hiding `ctrl+g more` / merged global bindings
  (full merged help via `ctrl+g` is likewise clipped on the right). Do not
  weaken `build-help` expectations to hide this bug.
- The left `[1] builds` pane initializes from the 10 runs returned by classic
  Stage View (`wfapi/runs`), so older builds beyond the latest 10 do not appear
  on initial load; during a session `setRuns` merges newly observed runs without
  evicting previously seen ones (up to the 50-run insights window), keeping the
  previous selection until moved.
- Both Job `[2] stages` and Build `[1] stages` use the vertical Stage Timeline
  View with zero horizontal overflow and vertical viewport scrolling (`j`/`k`),
  so stages are never clipped at the right edge; long parallel pipelines scroll
  vertically instead.
- A pipeline or unknown-kind target opens immediately with a centered `Loading job...`
  spinner before its job data arrives. Wait for `│▸ .*#[0-9]+` (or `No pipeline
  runs found` on an empty job), not a header or breadcrumb alone, before sending
  job keys; the loading frame may be too brief to catch against local Jenkins.
- The job page animates (spinners) while a build runs. `snap` captures a
  single frame, so wait for text, not for a spinner glyph.
- The `.ansi` snap is the only place where status colors and the selection
  highlight are visible. The plain `.txt` loses them.

## Automated E2E scenario

`search-job-build-log` in `dev/e2e/navigation_scenario.go` (suite `smoke`)
correlates the selected build in `[1] builds` with Jenkins' read-only
`lastCompletedBuild` API, opens the build (`Enter`), rejects loading
placeholders until `Stage ID:` is visible, checks every stage name from
`wfapi/describe` and the active selection inside `[1] stages`, advances to the
next stage confirming `[2] steps` updates (`Stage: <name>`), zooms the full
console (`L` → `z`), and returns via `z` → `1` → `b` → `b`, checking active
destinations.

- Named evidence snaps: `nav-03-job-page`, `nav-04-build-page`,
  `nav-05-build-stage-selected`, `nav-07-back-build`, `nav-08-back-job`.

`help-palette-controls` in `dev/e2e/help_palette_scenario.go` (suite `full`)
covers `job-and-build/build-help` by opening a build page and verifying
pane-sensitive help (`zoom stages` on `[1] stages` vs `zoom log` on `[3] log`,
with mutual negative checks).

`job-build-master-detail` in `dev/e2e/job_build_nav_scenario.go` (suite `full`)
uses the 2-build `DevTeam/Frontend/webapp-build` smoke fixture to validate job
identity, health summary, build selection/movement (`j`/`g`), inline `/` build
filtering, `[2] stages` preview and stage drill-in (`build-from-job-stage`),
empty `Build Parameters` overlay (`p`), zoomed stages (`z` → `Enter`), `Ctrl+J`
return to the owning job, and Back/Forward (`b`/`]`).

`job-build-master-detail` checks the empty-state `Build Parameters` overlay
(`No parameters used for this build`); populated parameter rows are not
covered by this scenario.

- Named evidence snaps: `jb-01-webapp-job`, `jb-02-build-moved`,
  `jb-02b-build-filtered`, `jb-03-job-stage-focused`, `jb-04-build-from-stage`,
  `jb-05-build-params`, `jb-06-return-ctrl-j`, `jb-07-forward-job`.

`parallel-build-logs` in `dev/e2e/parallel_build_scenario.go` (suite `full`)
verifies `webapp-build` parallel branch tree connectors (`├─`/`└─`), wrapper
skip from `Install` to `Unit`, both `[2] steps` → `[3] log` Enter branches
(full-log jump keeping `Full Console` and `console` in the footer, and scoped
step-log drill-in after leaving full mode keeping the footer scoped without
`console`), `s`/`S` log scope cycling (`Stage: Unit` de-interleaving
`Integration` output, step scope, and `Outside Stages`), and `[3] log` local
help.

- Named evidence snaps: `par-01-job-parallel-stages`,
  `par-02-build-parallel-stages`, `par-03a-full-log-jump`,
  `par-03-step-log-inline`, `par-04a-scope-stage`, `par-04b-scope-outside`,
  `par-05-back-job`.

`job-states-recovery` in `dev/e2e/job_states_scenario.go` (suite `full`) covers
cold empty job readiness (`QA/smoke-tests` showing `No pipeline runs found`),
unsupported freestyle kind (`quick-health-check` with Back/Forward), and a
controlled HTTP 403 poll failure on `mobile-app/wfapi/runs` via the
scenario-owned `FaultProxy` (verifying `Could not load pipeline runs:` and
`Back returns`, safe return to Home, and recovery on reopen after clearing the
fault).

- Named evidence snaps: `states-01-empty-job`, `states-02-unsupported-job`,
  `states-03-poll-failure`, `states-04-poll-recovered`.

Smoke seed fixtures (`dev/seed/smoke.go`) provision all 11 jobs:
- `DevTeam/Frontend/mobile-app` (1 completed `SUCCESS` build, unchanged)
- `DevTeam/Frontend/webapp-build` (2 completed `SUCCESS` builds, parallel branches + history)
- `DevTeam/Backend/api-service` (0 builds, trigger-ready job)
- `QA/smoke-tests` (0 builds, trigger-ready empty pipeline)
- `quick-health-check` (0 builds, root freestyle unsupported kind)
- `DevTeam/Backend/log-heavy-job` (1 completed `SUCCESS` build, 1,500+ log lines)
- `DevTeam/Backend/timestamp-formats-log` (1 completed `SUCCESS` build, timestamp format varieties)
- `QA/all-param-types` (0 builds, ordinary parameterized pipeline: string, text, bool, choice, password)
- `Dynamic/dynamic-reference-summary` (0 builds, Active Choices cascading checkboxes and `DynamicReferenceParameter` read-only/degraded fields)
- `DevTeam/Backend/artifact-generator` (1 completed `SUCCESS` build, 5 archived artifacts)
- `Ops/Monitoring/long-running-scan` (0 initial builds, idle cancellable pipeline; completed historical builds permitted)

```bash
task test:e2e -- -scenario search-job-build-log
task test:e2e -- -scenario search-job-build-log,home-authenticated
task test:e2e -- -scenario help-palette-controls
task test:e2e -- -scenario job-build-master-detail,parallel-build-logs,job-states-recovery
```

### Live replay control

`replay-build-navigation` (opt-in suite `replay-proof`) drives Global Search →
`DevTeam/Frontend/mobile-app` → the exact successful build from the fixture.
To test replay itself, keep the same assertions in both controls. In a Go
build overlay outside the repo, substitute only the rendered build headline
in `src/ui/components/build/build.go`: change
`accent.Render("Build " + runName)` to `accent.Render("Build #999999")`.
Use an absolute overlay path and do not edit the fixture or scenario. From the
repo root, with `OVERLAY` set to that generated JSON:

```bash
GOFLAGS="-overlay=$OVERLAY" go run ./dev/e2e -scenario replay-build-navigation
# Expect failure at exact-build-header. Set B to that run's failure-bundle path.
GOFLAGS="-overlay=$OVERLAY" go run ./dev/e2e -replay "$B"
go run ./dev/e2e -replay "$B"
```

Expect `reproduced` with the overlay, then `not reproduced` with the corrected
binary, both at `exact-build-header`. Check `replay.json` for distinct fresh
run IDs and the fixture build number. The first run's sanitized failure pane
should show `Build #999999`; the second run's sanitized `after.ansi` should
show the fixture's exact number. Compare a file checksum inventory of `$B`
before and after, and check that only the published evidence remains under
both replay output directories. Follow [owned-run cleanup and timing limits](../../../../docs/e2e.md#replay-a-recorded-failure).
