# Trigger a build and My Runs

The user triggers a build from JenkTui and confirms it. JenkTui then tracks
that run live: queued, then in progress, then finished. My Runs lists every
build the user triggered on this server, with live status, and can open,
replay, or delete them.

## Sub-features

- `trigger-feedback`: `ctrl+b` on a job or build page opens the confirmation
  or form at once, because those pages already hold the job. My Runs knows the
  job by URL only, so it has to ask: the row the user acted on shows a spinner
  and `Triggering` in its status cell while the job resolves, and no dialog
  appears until the answer is in. The trigger dialog is therefore only ever
  seen at its finished size, and the footer does not show the wait. The
  state can be too short for normal `snap`/`screen` polling. Use the automated
  `trigger-my-runs` scenario below for pre-key capture and a row-scoped check;
  failing to catch it with a manual snap does not prove it was absent.
- `trigger-size`: the confirmation is sized by its question, so it stays close
  to the text and does not stretch to the width used by lists and the parameter
  form. The same job confirms at the same width from a job, a build, and My
  Runs. A longer job name makes a wider box; the terminal width does not.
- `confirm-buttons`: the confirmation renders on the shared framed dialog shell
  (`╭─ Confirm ─╮`, shared transparent dialog surface, subtle divider, and configured footer
  key-hint row). `Yes` and `No` sit together on one line against the dialog's
  right edge, the same distance from it at every dialog width and question
  length, defaulting safely to `No`. This applies to every confirmation, not
  just triggers.
- `trigger-confirm`: `ctrl+b` on a job page asks
  `Are you sure you want to trigger…`. `y` confirms, and `n`/`esc` cancel
  without side effects.
- `trigger-toast`: a confirmed trigger shows
  `Build triggered, polling started: <displayName>` in the footer.
- `trigger-live`: the new build appears live in the job page's `[1] builds`
  pane with an animated spinner (preserving the previous selection until you
  move onto it).
- `myruns-row`: `m` opens `My Runs` (framed `my runs` summary strip with live
  status breakdown — `in progress`/`passed`/`failed`/`aborted`/`other` — or
  active filter summary with top-border note `filtered  (R resets)` above the
  framed `runs` table with columns `JOB BUILD STATUS STARTED DURATION`, faint
  horizontal row separators, `1 run` / `N runs` and `pos/total` readouts, and
  `Loading runs...` / `No runs yet` / `No runs match the current filter` states).
  The triggered run shows `In progress`, then its final status (`Success` for
  mobile-app) without a manual refresh.
- `myruns-persist`: the run is a row in `runs.db` table `runs`
  (`server_id='local'`), and its trigger intent is resolved in
  `trigger_intents`.
- `myruns-actor`: a run started by an agent shows the icon `󰚩` at the right
  end of its JOB cell, beside the build number (`… 󰚩 #42`), next to `#42 󰚩` in
  the Job page's `[1] builds` pane, and beside `Started by:` in the Build
  page's `build` header. Runs the user started, and rows from databases older
  than the label, show nothing extra. The icon stays on narrow terminals
  (`80x24`); the job name truncates first. It is column `actor` (`human`/`agent`)
  in `runs` and `trigger_intents`.
- `myruns-other-process`: an open JenkTui notices what another process writes to
  the same `runs.db`. Within one `poll_interval` a new trigger is polled and My
  Runs reloads, without a restart or a key press.
- `store-upgrade`: a version 1 `runs.db` becomes version 3 on start and keeps its
  rows. A version 2 (old beta) file is refused unchanged: My Runs stays empty and
  the footer reads `Failed to load runs: runs.db uses beta schema version 2…`.
- `myruns-actions`: `j`/`k`/`g`/`G`/`pgup`/`pgdown`/`h`/`l` navigate, Enter
  opens the build, `ctrl+j` opens the job immediately in its loading state,
  `L` the log, `r` replay, `ctrl+b` re-trigger, `x` cancel/abort (warns
  `Build #<id> has already finished` on terminal rows; confirms on active rows),
  `o`/`O` open build/job in browser, `d` deletes the row immediately from
  `runs.db` (no confirm dialog or toast), `/` opens the framed inline `filter`
  panel (`tab next · enter apply · esc cancel`) for Name/Build/Status/Runner.
  Tab cycles through those fields. On Runner, `j`/`k`/`Up`/`Down` select
  All, Manual (any non-agent run), or Agent and reload the rows immediately.
  Enter keeps the selection and shows `Runner: Manual` or `Runner: Agent` in the
  summary; Escape restores the previous query. `s` cycles the sort field (`Date` → `Duration` → `Status`) and `S` toggles sort
  direction (`↓` ↔ `↑`, e.g. `Order: Duration ↓` → `Order: Duration ↑`), `t`
  opens the filter panel focused on Status (`j`/`k`/`Up`/`Down` select), and
  `R` resets filter/sort.

## How to get to it (user POV)

- Trigger: `ctrl+b` on a job page, on a build page, or on a My Runs row.
- My Runs: `m` from any page, Command Palette `P` → `My Runs`, or Favorites
  `f` → `r` on a favorited job (opens pre-filtered to that job).

## Automated smoke scenario

```bash
task test:e2e -- -scenario trigger-my-runs
task test:e2e -- -scenario trigger-my-runs,home-authenticated
task test:e2e -- -scenario home-authenticated,home-restart-state,favorites-lifecycle,trigger-my-runs
```

`trigger-my-runs` covers Jenkins Global Search (`ctrl+p`) → exact
`DevTeam/Frontend/mobile-app` job → trigger (`ctrl+b`) → default Enter on
**No**, then reopen → confirm once (`y`) → job-scoped My Runs (`m`). Each
invocation owns its Jenkins instance and verifies the fixture without reseeding
between scenarios. This build has enough running time to require `In progress`
before `Success` in the same open view, with no keys sent after `m`. The follow
phase has a 90s overall cap. An older success or merely the latest Jenkins
number cannot satisfy the scenario: the new build must match the one persisted
Jenkins queue receipt, and both the terminal run and resolved intent must match
that exact job, server, and build. After `Success`, it checks that the
correlated row is selected, starts targeted capture before sending `C-b` once,
and verifies a spinner and `Triggering` on that row before the finished
confirmation. Escape dismisses the confirmation without starting a second build.

Look under `dist/e2e/<run-id>/scenarios/<scenario-run-id>/` for `trigger-default-no`,
`trigger-cancelled`, `trigger-accepted`, `my-runs-in-progress`, and
`my-runs-success` and `my-runs-trigger-confirmation` snapshots. The transcript
reports the two observed times, capture costs, and largest sampling gap. For a
transition failure, inspect `failure-bundle/screens/recent.json` for the frames
and markers before the failure; a missing transient with a sampled confirmation
is inconclusive, and not sampling the confirmation means the window was
insufficient. On a follow failure, check `my-runs-failure` and the final
Jenkins/SQLite observations in the transcript.

In `task test:e2e -- -coverage`, the scenario registers
`trigger-from-job`, `my-runs-key`, and `my-runs-trigger-feedback` under
`trigger-and-my-runs`. Submitting a second build from My Runs
(`trigger-from-my-runs`) and submitting from the build page (`trigger-from-build`)
remain separate recipe checks. Additional full-suite scenarios:
`my-runs-controls` (palette and Favorites `r` entries, job-scoped `m`, server
isolation, `/` and `t` filters, `R` reset, `s`/`S` sort, `Enter` build, `ctrl+j`
job, immediate `d` delete and reload persistence; currently **skipped** via
`Scenario.Exception` due to the known router double-eviction defect at
`src/ui/router/router.go:58` — post-restart `doctor` reports
`router bug: evicting view that is still in backStack evicted=myruns`),
`my-runs-actors-second-process` (`core.ActorAgent` second-process trigger via
`dev/agenttrigger`, live reload without user refresh, and `80x24` narrow-width
truncation keeping `agent` visible), `store-upgrade-v1` (synthetic v1→v3 upgrade
retaining rows and favorites), and `store-refuse-beta-v2` (synthetic beta v2
refusal leaving `runs.db` unchanged).

## Driving it with jt

Preconditions:

- The instance is freshly started, so My Runs is empty.
- Nobody else is building `DevTeam/Frontend/mobile-app`.
- Record the baseline with
  `$J jenkins RUN '/job/DevTeam/job/Frontend/job/mobile-app/api/json?tree=fullName,buildable,inQueue,nextBuildNumber,builds[number,queueId,building,result]'`.
  Confirm the canonical job is buildable and idle, and record its build history.
  Call `nextBuildNumber` **N**. It is an expectation, not proof of correlation.

Steps:

- **Open the job.**
  - Run `$J keys RUN C-p && $J wait RUN 'Global Search' && $J type RUN mobile-app && $J keys RUN Enter && $J wait RUN '1 item'`.
  - Then run `$J keys RUN Enter && $J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '│▸ .*#[0-9]+'`.
  - Then run `$J snap RUN trigger-before`.
- **Ask to trigger.**
  - Run `$J keys RUN C-b && $J wait RUN 'Are you sure you want to trigger'`.
  - The dialog appears on the keypress, with no intermediate frame: this page
    already holds the job. Do not expect any loading text in the footer.
  - Compare this snap's dialog border against the build-page and My Runs
    trigger snaps below: the same job confirms at the same width from all
    three, and the box hugs its question rather than spanning the terminal.
    `TestResolvedPagesTriggerWithoutAnyWait` pins the request-free open;
    the snaps show the sizing against a real terminal and job name.
- **Cancel using the safe default, then confirm.**
  - In `Confirm` verify the exact job name and selected **No**. Snap the dialog,
    press Enter without moving the selection, and wait for it to disappear
    (`$J assert RUN --dialog Confirm --gone --timeout 5s`) and for
    `$J crumb RUN 'Build trigger aborted'`. Repeat the Jenkins baseline query
    and check `select count(*) from trigger_intents`: no job change or intent.
  - Reopen with `C-b`, wait for `Confirm`, and press `y` **once**. Wait for
    `$J crumb RUN 'Build triggered, polling started: .*mobile-app'` and snap
    `trigger-toast`.
  - Read `select server_id,job_url,queue_id from trigger_intents`. There should
    be one receipt, for `local` and the exact job URL. Record its queue ID **Q**.
    Compare the Jenkins job query with the baseline: exactly one new build,
    number **N**, with `queueId` **Q**. Don't attribute a run by build number alone.
- **Live build on the job page.**
  - Run `$J wait RUN '#<N>\b' 30`, substituting the recorded build number.
  - The new build appears live at the top of `[1] builds` with a spinner.
- **My Runs while running.**
  - Run `$J keys RUN m && $J crumb RUN 'Local.*My Runs'` and
    `$J assert RUN --pane runs --present-re 'mobile-app +#<N> +.*In progress' --timeout 30s`,
    substituting **N**. Then run `$J snap RUN myruns-running`.
- **Completion tracked.**
  - Leave the view open and send no keys. Run
    `$J assert RUN --pane runs --present-re 'mobile-app +#<N> +.*Success' --timeout 90s`.
    mobile-app takes about 26s, plus queue time and the 3s poll.
  - The same single-line row now reads `▸ <JOB>  #N   Success  <YYYY-MM-DD HH:MM>  ~29s`.
    If you observed `In progress`, the footer also briefly shows
    `Build #N completed: Success`. A first observation that is already
    terminal does not generate a completion toast.
  - Then run `$J snap RUN myruns-done`.
- **Store side effects.**
  - Run `$J db RUN "select job_name,job_url,build_id,status,server_id,end_time from runs"`.
    Expect one row for the exact mobile-app job on `local`, build **N**,
    `SUCCESS`, and a positive `end_time`.
  - Run `$J db RUN "select server_id,job_url,state,queue_id,build_id,resolved_at from trigger_intents"`.
    Expect one `resolved` intent for the same job and server, build **N**,
    queue ID **Q**, and a positive `resolved_at`.
- **Jenkins side effect.**
  - Run `$J jenkins RUN '/job/DevTeam/job/Frontend/job/mobile-app/<N>/api/json?tree=number,queueId,result,building'`,
    substituting **N**. Verify `number = N`, `queueId = Q`, `result = "SUCCESS"`,
    and `building = false`. Repeat the job-level query to ensure there is no
    additional queued or new build.
- **My Runs → job.**
  - Wait for the actual row (`$J wait RUN 'mobile-app +#<N> +.*Success'`), not
    just the header or job-name filter.
  - Run `$J snap RUN myruns-job-before && $J keys RUN C-j`.
  - Run `$J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '│▸ .*#[0-9]+'`
    and `$J snap RUN myruns-job-after`.
  - The first frame can be `Loading job...`; wait for `│▸ .*#[0-9]+` before
    sending job actions.
- **Build-page trigger (required).**
  - From the ready job page, run
    `$J keys RUN Enter && $J wait RUN 'Build #[0-9]+' && $J wait RUN 'Started by:'`
    (`Build #N` renders before `m.build` loads, and `C-b` is dropped until
    `m.build != nil`).
  - Run `$J snap RUN build-trigger-before && $J keys RUN C-b && $J wait RUN 'Are you sure you want to trigger'`.
  - Run `$J snap RUN build-trigger-dialog && $J keys RUN y && $J crumb RUN 'Build triggered'`.
  - Run `$J snap RUN build-trigger-after`. This entry point returns to the job.
- **My Runs trigger (required).**
  - Run `$J keys RUN m && $J crumb RUN 'My Runs' && $J wait RUN '#[0-9]+'`.
  - Run `$J snap RUN myruns-trigger-before && $J keys RUN C-b`.
  - This row has to resolve its job first. If the server is slow enough, the
    selected row's status reads `Triggering` with a spinner before the dialog
    opens; snap it if you catch it. Then run
    `$J wait RUN 'Are you sure you want to trigger'`. No loading box appears
    over the list. `TestMyRunsShowsTheWaitOnItsRowThenOpensTheDialog` pins the
    row animation, the single resolve request, and the dialog that follows.
  - Run `$J snap RUN myruns-trigger-dialog && $J keys RUN y && $J crumb RUN 'Build triggered'`.
  - Run `$J snap RUN myruns-trigger-after`. Repeat the store and Jenkins queries
    above: each confirmation creates a separate intent/queue receipt. Wait for
    the newest row to resolve, not just an older row's `Success` text.
- **Parameterized and dynamic triggers (required).**
  - Repeat all three trigger entry points with `deploy-service`: wait for
    `Build deploy-service`, snapshot the form, submit with `C-s`, then verify
    `ENVIRONMENT` in Jenkins and each intent in `runs.db`. See
    [build-actions.md](./build-actions.md) for editing the value.
  - Open `cascade-infra-4-level` through search. Snapshot before `C-b`, wait
    for `Build cascade-infra-4-level`, then `aws-us-east-1-k8s-01` and `default`.
  - Snapshot resolved choices, then run `$J keys RUN Enter && $J wait RUN 'gcp'`
    and `$J keys RUN Down Enter && $J wait RUN 'gcp-us-central1-k8s-01'`.
    Wait for `default`, snapshot again, submit with `C-s`, and wait for
    `Build triggered`. Open My Runs and wait for that run's success.
  - Verify Jenkins parameters `CLOUD=gcp`, `REGION=us-central1`,
    `CLUSTER=gcp-us-central1-k8s-01`, `NAMESPACES=default`, plus its resolved
    intent and `SUCCESS` row. This proves form loading and cascading choices
    still work after reusing the already-polled parameter definitions.
- **Agent label and other processes (after store, poll, or My Runs row changes).**
  - No command starts agent runs yet, so use a throwaway Go program kept in a
    gitignored folder whose name starts with `_`, such as
    `dist/verify/RUN/_agent/`. It opens
    `store.NewForServer(<RUN data dir>, "local")`, passes an unstarted
    `poll.NewManager` to `core.New(jenkins, manager, core.ActorAgent)`, calls
    `ResolveJob` and `Trigger`, and exits. The data dir is
    `${TMPDIR:-/tmp}/jenktui-verify/RUN/home/.local/share/JenkTui`.
  - Leave My Runs open with every row finished, so that no poll is running that
    could find the build by itself. Run `$J snap RUN agent-before`, start the
    program for `webapp-build`, send no keys, then run
    `$J wait RUN 'webapp-build .*󰚩 +#[0-9]+' 30` and `$J snap RUN agent-after`.
  - Run `$J db RUN "select build_id,status,actor from runs"`. The new row is
    `agent`, and rows triggered from the TUI are `human`.
- **Upgrade (after schema changes).**
  - Create `runs.db` with the older binary, copy it into the RUN's data dir
    before `$J up RUN`, and check that `select version from schema_version` is 3
    and that every old row is still listed.
- **Explicit cancel shortcut (optional, in addition to default Enter).**
  - On the job page, run `$J keys RUN C-b && $J wait RUN 'Are you sure' && $J keys RUN n`.
  - Expect `$J crumb RUN 'Build trigger aborted'`; Jenkins
    `lastBuild.number` and the trigger-intent count remain unchanged.
- **My Runs Runner filter (`myruns-actions`).**
  - With the human and agent rows already visible, press `/` then Tab three
    times. In the `filter` pane, verify `Runner: All` is focused and the menu
    lists All, Manual, and Agent.
  - Press Down and verify the `runs` pane shows the non-agent build ID but not
    the agent one, without pressing Enter. Press `j` to switch to Agent and
    verify the inverse. Move back with `k`, press Enter, and check `Runner: Manual`
    in the `my runs` summary pane.
  - Reopen Runner, move down to Agent, and press Escape. Verify the Manual
    summary and rows are restored. Press `R` and verify both rows are
    back and the Runner summary is gone.
- **My Runs sort toggle (`myruns-actions`).**
  - On My Runs with at least one row (`$J wait RUN '#[0-9]+'`), cycle the sort
    field to Duration with `$J keys RUN s && $J wait RUN 'Order: Duration ↓'`
    and snap `myruns-sort-desc`.
  - Toggle sort direction with `$J keys RUN S` and wait for the updated screen
    (`$J wait RUN 'Order: Duration ↑'`), then snap `myruns-sort-asc`. Reset
    with `$J keys RUN R && $J wait RUN 'Order: Date ↓'` if continuing.

## Gotchas

- Resolved job/build pages reuse their loaded parameter definitions without
  another job GET. My Runs resolves its URL once (one job GET, not two).
  Reopen a page to pick up externally changed parameter definitions; dynamic
  choice values still resolve through the live build form.
- A job-name match can come from My Runs' framed `my runs` summary strip
  before any row is loaded. Wait for `#<build number>` in a row before `ctrl+j`
  or Enter; an early key is ignored. Likewise, an old breadcrumb can briefly
  remain during navigation, so also wait for destination content.
- Every confirmed trigger runs a real build on the Docker Jenkins. That is
  expected, but do not loop this recipe without need.
- Status words on screen are title case (`In progress`, `Success`). In
  `runs.db` and the Jenkins API they are upper case (`SUCCESS`).
- Pressing `m` **from a job page** (the only page implementing
  `RunHistoryQuery()`) opens My Runs pre-filtered to that job (`my runs`
  summary strip with top-border note `filtered  (R resets)` and
  `Name: DevTeam  Frontend  mobile-app | Order: Date ↓`). Pressing `m` from
  Home, Build, Folder, or Replay Script shows all runs. `R` resets the filter.
  Drive both entry points if the filter is under test.
- `wait 'Success'` can match an older build elsewhere on screen. Scope the
  assertion to the `runs` pane and match job, exact build ID, and result on
  one row; independently confirm the active server in the footer.
- If `In progress` never appears but the run reaches `Success`, the build
  finished between polls. That still counts as tracked. Note it with
  `$J note` instead of failing the run.
- Desktop completion notifications are off in the harness config. To verify
  them, start with
  `JT_CONFIG_JSON='{"poll_interval":3,"notification":{"desktop_enabled":true}}'`
  and observe the host popup as well as `completion_outbox.delivered_at`.
  A delivered DB acknowledgement alone does not prove desktop delivery.
