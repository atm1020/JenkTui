# Build actions: parameters, artifacts, replay, cancel

From a job page or a build page, the user can trigger a parameterized build
through a typed form, download artifacts, replay a pipeline script, and
cancel a running build. Every action has an observable Jenkins side effect.

## Sub-features

- `params-dialog`: `ctrl+b` on a parameterized job opens the framed
  `╭─ Build <job>` dialog (`N params` top-right subtitle, transparent OSC 11
  canvas, windowing with bottom-right `first-last/total` when fields exceed the
  viewport), a form with one block per parameter separated by subtle horizontal
  dividers. Each block shows the active `▸` focus indicator, name, right-aligned
  type badge (`string`, `text`, `bool`, `choice`, `cascade`, `reference`,
  `password`, ...), wrapped description, and value (bool toggles display the
  configured `Toggle` key hint). Pressing `enter` on a choice/cascade field
  opens a framed nested choice picker overlay (`╭─ <PARAM>`, `N choices` /
  `M/N choices` subtitle, inline `/` filter, single-select `enter`/`ctrl+s`,
  multi-select `space` toggle with `✓ `, transparent OSC 11 canvas with cursor
  row highlight, dimming the underlying form). Active Choices parameters resolve
  dynamically (`loading choices…` spinner, dependent cascade propagation,
  `ctrl+r` reload, submit blocked while pending; `DynamicReferenceParameter`
  degrades to text with a pinned bottom fallback banner and omits
  `omitValueField` params on submit). `?` toggles a pinned full-help section.
- `params-submit`: `ctrl+s` submits (`esc` or `ctrl+c` cancels with toast
  `Build trigger aborted`). The footer shows
  `Build triggered, polling started: <job>`, the values reach Jenkins, and
  triggering from a Build page navigates back to the Job page.
- `params-error`: if Jenkins rejects the request, a `Failed to trigger build` dialog
  appears and the log records `Failed to trigger build`. `esc` closes it.
- `artifacts-select`: `d` on a build page opens the framed `╭─ Download artifacts`
  dialog (`N of M selected` in the top-right border, transparent OSC 11 canvas
  with only the cursor row highlighted) when the build has 2 or more artifacts
  (a single artifact downloads directly; 0 warns
  `No artifacts available for this build`). The dialog lists `▸ [ ] name` /
  `  [ ] name` entries (scrolling with bottom-right `first-last/total` when
  longer than the viewport): `space` toggles an entry (turning `[x]` and the
  top-right count green), Enter downloads the selected ones (shows a pinned
  warning banner `Select at least one artifact` plus footer toast if none
  checked; toggling clears the banner), `a` downloads all, `esc` or `ctrl+c`
  closes, and `D` on the build page downloads everything without the selector.
  After saving, a confirmation asks `Downloaded N artifact(s). Open folder?`;
  use `n` to dismiss without launching the host file manager.
- `artifacts-saved`: the toast reads `Artifacts saved to <path>` (emitted
  simultaneously with the open-folder confirmation; 5s TTL). Files land under
  `<data>/artifacts/<server-id>/<job-path-with-underscores>/<build>/` with mode
  `0600`.
- `replay-view`: `r` on a job page, build page, or My Runs row opens the
  framed `replay` script view (`╭─ replay ─ <job> #<N> · mainScript.groovy`,
  `<M> lines` top-right, `first-last/M · pct%` scroll readout bottom-right)
  with syntax-highlighted, numbered Groovy source (`1 │ ...`). The route
  breadcrumb ends with `mainScript.groovy` (before the right-edge `? help`
  badge).
- `replay-run`: in the script view, `r` replays and navigates back to the job
  page. The toast reads `Build triggered, polling started: <job>`, Jenkins
  records the cause `Replayed #N`, and the run appears in My Runs.
- `replay-edit`: `e` opens `$EDITOR` on the temporary Groovy script; returning
  with modified contents updates the highlighted source, line count, and shows
  `edited` beside the line count in the top-right border, and `r` submits the
  edited script to Jenkins. Launch with `JT_EDITOR=<script>` to drive this
  round-trip with a non-interactive script instead of an interactive editor.
- `cancel`: `x` asks `Are you sure you want to cancel build #N?`, and `y`
  aborts it. The toast reads `Build #N cancelled successfully`, Jenkins
  reports `ABORTED`, and My Runs gets the `ABORTED` row.

## How to get to it (user POV)

- Params: `ctrl+b` on a job page, a build page, or a My Runs row of a
  parameterized job.
- Artifacts: `d` or `D` on a build page.
- Replay: `r` on a job page (uses the selected build), a build page, or a My
  Runs row.
- Cancel: `x` on a job page (uses the selected build), a build page, or a My
  Runs row.

## Driving it with jt

Preconditions:

- A fresh RUN. Use the canonical "open a job" sequence from `SKILL.md` for
  each job below, ending on `$J wait RUN '│▸ .*#[0-9]+'`.
- Jobs: `Ops/Deployments/deploy-service` (string param `ENVIRONMENT`, about
  11s), `DevTeam/Backend/artifact-generator` (5 artifacts), and
  `Ops/Monitoring/long-running-scan` (runs long enough to cancel).
- Discover the actual completed artifact build number **N** and newly
  triggered build IDs from Jenkins; historical #26 and B+1 assumptions
  are not reliable when another client can build.

Steps:

- **Parameterized trigger.**
  - On deploy-service, run `$J keys RUN C-b && $J wait RUN 'Build deploy-service'`.
    The `ENVIRONMENT` block shows `> staging`.
  - Clear the value with `BSpace` (send it 20 times with
    `$J keys RUN BSpace BSpace ...`), then run `$J type RUN verify-env`.
    The block shows `> verify-env`. Run `$J snap RUN params-filled`.
  - Run `$J keys RUN C-s && $J crumb RUN 'Build triggered' 10`.
  - Substitute the correlated build ID for `<NEW>`:
    `$J jenkins RUN '/job/Ops/job/Deployments/job/deploy-service/<NEW>/api/json?tree=result,actions%5Bparameters%5Bname,value%5D%5D'`
    lists `ENVIRONMENT = verify-env`.
- **Artifacts.**
  - On artifact-generator, run `$J keys RUN Enter`, wait for the actual
    `Build #N`, `Started by:` (proving `m.build` loaded), and `Artifacts: 1\.`
    before acting (later filenames in the single-line `Artifacts:` summary can
    truncate on narrower panes, and `Build #N` renders before `m.build` loads).
  - Run `$J keys RUN d && $J wait RUN 'Download artifacts'`.
  - Run `$J keys RUN j j Space && $J wait RUN '\[x\] coverage.csv'`.
  - Run `$J keys RUN Enter && $J wait RUN 'Downloaded 1 artifact' 10`.
    Check `$J crumb RUN 'Artifacts saved to' 5` immediately (the 5s toast fires
    simultaneously with the confirmation dialog), snap the confirmation, then
    dismiss with `$J keys RUN n`.
  - Proof: GET `/job/DevTeam/job/Backend/job/artifact-generator/N/artifact/build/reports/coverage.csv`
    with `$J jenkins RUN`, then compare bytes with the downloaded file
    (remove the one newline `jt jenkins` appends). Verify mode `0600`.
    Then copy the file into `dist/verify/RUN/artifacts/` **before** `down`.
- **Replay.**
  - On the artifact-generator build page (after `Started by:` has rendered),
    run `$J keys RUN r && $J crumb RUN 'mainScript.groovy'`.
    Wait for `$J wait RUN '╭─ replay ─ .*mainScript\.groovy'` and
    `$J wait RUN '[0-9]+ lines?'` (or `pipeline`) before acting; the footer and
    loading frame can appear before the Groovy source loads.
  - Scroll down (`$J keys RUN j`) if the script exceeds the viewport and verify
    the bottom-right scroll readout updates; snap `replay-view`.
  - Run `$J keys RUN r && $J crumb RUN 'Build triggered, polling started' 10`.
  - Substitute the replay's correlated build ID for `<NEW>`:
    `$J jenkins RUN '/job/DevTeam/job/Backend/job/artifact-generator/<NEW>/api/json?tree=result,actions%5Bcauses%5BshortDescription%5D%5D'`
    lists `Replayed #N`, and
    `$J db RUN "select build_id,status from runs where job_name like '%artifact-generator%'"`
    reaches `SUCCESS`.
- **Replay display (view only, no build).** After a rendering change, open a
  script with `r` and do not press `r` again.
  - `j`, `Space`, `k`, `PageUp`: the source and the bottom-right
    `first-last/M · pct%` readout move together.
  - With `JT_EDITOR` adding a tab-indented line and a CJK line, each wider than
    the frame, press `e`, then `l` until both ends show and `h` back. Tabs draw
    as four spaces, no line wraps, and the right border stays aligned.
  - `C-t`: the frame border dims behind `Select Theme`; apply `Gruvbox` and
    check that the source colors and border change. Reopen, press `k`, then
    `C-c`: the frame returns unchanged.
  - Resize with `tmux -L jtv-RUN resize-window -x 80 -y 24` (and back),
    waiting for the new `first-last/M` readout each time.
- **Replay edit (`JT_EDITOR`).**
  - Create a disposable executable script in `${TMPDIR:-/tmp}` (e.g.
    `EDIT_SCRIPT=$(mktemp "${TMPDIR:-/tmp}/jt-replay-edit.XXXXXX.sh")`) that
    appends a harmless comment (`printf '\n// verify-replay-edit\n' >> "$1"`) or
    injects an `echo 'verify-replay-edit'` line inside a `steps` block, `chmod +x`
    it, and start the RUN with `JT_EDITOR="$EDIT_SCRIPT" $J up RUN`.
  - Open `DevTeam/Backend/artifact-generator` → a completed build `#N` (wait for
    `Started by:`), then run
    `$J keys RUN r && $J crumb RUN 'mainScript.groovy' && $J wait RUN '[0-9]+ lines?'`.
  - Snap `replay-edit-before`, run `$J keys RUN e && $J wait RUN 'edited'`, and
    verify the top-right border displays `<M> lines  edited` and the source
    shows the added line; snap `replay-edit-after`.
  - Press `r` (`$J keys RUN r && $J crumb RUN 'Build triggered, polling started' 10`),
    wait for the correlated replay build `<NEW>` to finish, and verify via
    `$J jenkins RUN '/job/DevTeam/job/Backend/job/artifact-generator/<NEW>/replay/'`
    (or `/consoleText` if an `echo` was inserted inside `steps`) that the
    replayed build on Jenkins contains `verify-replay-edit`. Remove
    `$EDIT_SCRIPT` after `down`.
- **Narrow-terminal dialogs (`JT_COLS=80 JT_ROWS=24`).**
  - Launch `JT_COLS=80 JT_ROWS=24 $J up RUN` (the minimum supported terminal
    size; smaller terminals render the `Terminal too small` guard instead of
    app dialogs). Open `Build Parameters` (`p` on a completed build page of a
    parameterized job such as `deploy-service` or `all-param-types`) and
    `Download artifacts` (`d` on `artifact-generator`), and verify `j`/`k`
    scrolling, `first-last/total` readouts, and frame/line clamping with zero
    horizontal overflow.
- **Cancel.**
  - On long-running-scan, run
    `$J keys RUN C-b && $J wait RUN 'Are you sure you want to trigger' && $J keys RUN y && $J crumb RUN 'Build triggered' 10`.
  - Poll Jenkins until `…/lastBuild/api/json?tree=number,building` shows
    `building: true`.
  - Wait for `#<new>` to appear at the top of `[1] builds`. If the selection
    marker is not already on `#<new>`, move up with `$J keys RUN k` until
    `▸ .*#<new>` is selected (multiple `k` presses may be needed if another
    build was created after the previously selected row).
  - Run `$J keys RUN x && $J wait RUN 'Are you sure you want to cancel build #<new>'`.
  - Run `$J keys RUN y && $J crumb RUN 'cancelled successfully' 10`.
  - Proof: Jenkins `…/<new>/api/json?tree=result` returns `ABORTED`, and
    `$J db RUN "select build_id,status from runs where job_name like '%long-running%'"`
    returns `<new> ABORTED`.
- **Cancel from the build page.** Start another long-running-scan build as
  above and select it, then:
  - Run `$J keys RUN Enter && $J wait RUN 'Build #<new>' && $J wait RUN 'Started by:'`.
  - Run `$J keys RUN x && $J wait RUN 'Are you sure you want to cancel build #<new>'`.
  - Run `$J keys RUN y && $J crumb RUN 'cancelled successfully' 10`, then repeat
    the Jenkins and `runs` proof above.
- **Cancel from My Runs.**
  - Run `$J keys RUN m && $J crumb RUN 'My Runs'`, and with a long-running-scan
    row selected run `$J keys RUN C-b && $J wait RUN 'Are you sure you want to trigger' 15`,
    then `$J keys RUN y && $J crumb RUN 'Build triggered' 10`.
  - The selection stays on the older, finished row. Run
    `$J keys RUN x && $J crumb RUN 'has already finished' 5`: no dialog opens.
  - Run `$J keys RUN k && $J wait RUN '▸ .*#<new>'`, then
    `$J keys RUN x && $J wait RUN 'Are you sure you want to cancel build #<new>'`.
  - Run `$J keys RUN y && $J crumb RUN 'cancelled successfully' 10`, then
    `$J wait RUN '#<new> .*Aborted'` and repeat the proof above.

Verified 2026-10-03 (`dist/verify/proof-pages/`): deploy-service #13
`ENVIRONMENT=verify-env` SUCCESS, a byte-identical artifact download,
artifact-generator #27 replayed from #26, and long-running-scan #113
ABORTED. Re-verified 2026-12-21 (`dist/verify/maint-main/`).
Cancel from the build page (#119) and My Runs (#120) verified 2026-12-22
(`dist/verify/abort-entry/`).

## Automated E2E scenarios

- `param-builds-ordinary` (`full` suite, `smoke` seed profile): drives
  `QA/all-param-types` from the job page (`build-actions/params-from-job`),
  verifies defaults and cancels via `Escape` without Jenkins or `trigger_intents`
  side effects (`build-actions/params-cancel`), fills string/text/bool/choice/password
  fields with non-sensitive synthetic values (verifying password masking), injects
  a controlled HTTP 500 via `FaultProxy` on `buildWithParameters` to verify the
  error dialog without creating a build, then submits cleanly through the UI
  (`build-actions/params-submit`) and verifies submitted parameters, queue-ID
  correlation, final `SUCCESS` status in Jenkins and `runs.db`, and opening the
  form from the build page (`build-actions/params-from-build`) and My Runs
  (`build-actions/params-from-my-runs`).
- `param-builds-dynamic` (`full` suite, `smoke` seed profile; **expected failure on ATM-73**): drives
  `Dynamic/dynamic-reference-summary` (`trigger-and-my-runs/dynamic-params`),
  verifies `DynamicReferenceParameter` fields render with the unsupported
  fallback banner (`omitValueField` params initially show
  `display-only; not sent with the build` and are recorded by Jenkins as
  `UNAVAILABLE` default fallback; omission is unit-tested in
  `src/ui/components/dialogs/buildparams/buildparams_test.go:631`),
  selects `search-v2` under `ENV=dev`, switches `ENV` to `production`, verifies
  the dependent refresh removes `search-v2` (both in the form and in the
  picker) without accepting the obsolete option, submits with `dark-mode`, and
  verifies parameters (including `PLAN_SUMMARY=UNAVAILABLE` and
  `CHECKLIST=UNAVAILABLE`) and final `SUCCESS` status in Jenkins and `runs.db`,
  then fails as expected on `dynamic-ref-no-request-failed` (`ATM-73`).

Run both with:

```bash
task test:e2e -- -scenario param-builds-ordinary,param-builds-dynamic
```

- `build-actions-replay` (`full`, `smoke` seed — **skipped / blocked by ATM-63**):
  registered for `build-actions/replay-from-job`, `replay-from-build`,
  `replay-from-my-runs`, `replay-submit`, and `replay-edit` using
  `DevTeam/Backend/artifact-generator` and a disposable non-interactive
  `EDITOR` script prepared by the runner. Verifies `Replayed #<N>` causes,
  console marker for edited scripts, and SQLite run/intent correlation (with
  `queue_id=NULL` validated explicitly). Currently declared with a tracked skip
  `Scenario.Exception` (issue `ATM-63`, expires `2027-01-31`) because post-drive
  `doctor` fails (`FAIL no router bug in jenktui.log`) on the pre-existing
  router double-eviction defect in `src/ui/router/router.go:54-59`. Do not treat
  this scenario as passing until that router defect is fixed and the exception
  is removed.
- `build-actions-cancel` (`full`, `smoke` seed): covers `build-actions/cancel-from-job`,
  `cancel-from-build`, and `cancel-from-my-runs` (plus declining cancellation)
  using `Ops/Monitoring/long-running-scan`. Registers teardown cleanup to stop
  owned running builds on failure, and verifies `ABORTED` in Jenkins and SQLite.
  Leaves completed `ABORTED` builds on `long-running-scan`; `VerifyBaseline`
  allows completed historical builds there while rejecting queued or running
  builds.
- `build-actions-artifacts` (`full`, `smoke` seed): covers `build-actions/artifacts-select`
  (including the empty-selection warning) and `artifacts-all` on
  `DevTeam/Backend/artifact-generator`. Dismisses the open-folder prompt with `n`
  and verifies `0600` permissions and SHA-256 checksums against Jenkins.

## Gotchas

- **App bug ATM-73 in `buildparams/dynamic.go` (`DynamicReferenceParameter`):**
  `gojenkins` (`BuildForm.Resolve`) explicitly rejects `DynamicReferenceParameter`
  as unsupported (it renders markup, not choices), so `handleFormLoaded` degrades
  it to a text input (`display-only; not sent with the build` for `omitValueField`
  params, or `dynamic reference parameters are not supported`). However,
  `propagateChange` (`src/ui/components/dialogs/buildparams/dynamic.go:215-242`)
  does not skip `DynamicReferenceParameter`, so whenever a parent choice
  resolves or changes (`FEATURES`, `ENV`), it calls `form.Resolve` on dependent
  reference parameters and `shortResolveError` overwrites the reason with
  `request failed`. Tracked in `ATM-73` and declared via `Scenario.Exception`
  on `param-builds-dynamic`. When `JenkTui` omits `omitValueField` params from
  `buildWithParameters` (unit-tested in
  `src/ui/components/dialogs/buildparams/buildparams_test.go:631`), Jenkins
  records their `defaultParameterValue` (`UNAVAILABLE`) in
  `build.actions[parameters]`.
- **App bugs in `buildparams.go`:**
  - String and text parameters cannot contain `j`, `k`, or `?` (navigation and
    help keys are matched before the focused field in `handleKeyPress`; typing
    `-jtv` produces `-tv`).
  - `enter` (`OpenPicker`) is matched unconditionally before `updateFocusedField`,
    so `enter` cannot insert newlines in multiline `text` fields.
- **Large choice pickers auto-activate filtering:** On large choice pickers
  (`filterable-service-matrix`, 40 choices), the choice picker opens with
  `/ Filter choices...` already active (`startsFiltering=true`). Typing
  characters filters immediately without pressing `/`, and pressing `/` inserts
  a literal `/` into the filter box.
- **Stale fixture:** older seeded `QA/all-param-types` jobs can have
  `REGION` with `choices: []`, causing Jenkins `500` on submit. This was
  still present in the local instance on 2026-11-08; the dialog showed
  `no choices` and then `Failed to trigger build`. The current seeder fixes
  choice XML and updates existing jobs. Inspect the parameter definitions
  before using this fixture; reseed when appropriate rather than assuming
  all current installations reproduce the rejection.
- After a trigger, `[1] builds` updates live with the new build at the top
  while deliberately preserving selection by build ID on the **previous** build
  (`prevSelectedID`). If you press `x` right away, it targets the old, finished
  build and warns that the build has already finished. Move up (`k`) until the
  selection marker (`▸`) is on the exact target build number first.
- Every action here runs or aborts real builds on the Docker Jenkins. Use
  short jobs, and do not loop.
- `jt type` passes `--` to tmux, so text that starts with `-` is sent as
  text. Remember this only if you call tmux directly.
