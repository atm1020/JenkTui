# Terminal E2E design and roadmap

**Status:** local terminal suites, Jenkins-free registration checks, and an advisory PR workflow are wired. See the [developer quickstart](../README.md#end-to-end-scenarios) to run the suites directly.

## Design in use

- **One driver, two clients.** [`dev/driver`](../dev/driver/) owns terminal I/O, frame parsing, scoped assertions, session lifecycle and health checks. [`jt`](../dev/jt/) exposes the driver to exploratory live recipes; [`dev/e2e`](../dev/e2e/) calls it in Go for repeatable scenarios. The scenario path drives the real binary by keystrokes and observes the rendered terminal, not Bubble Tea models, routes, or test-only setters. Read-only SQLite and Jenkins API observations complement terminal assertions when the contract includes a durable or remote effect.
- **Isolate at the right boundary.** A suite builds once and uses [`dev/smoke`](../dev/smoke/) to run one owned Docker Jenkins LTS with its own volume and loopback port. `task jenkins:smoke:image` can also build a local [seeded image](../README.md#seeded-image) that already holds the `smoke` baseline, which the suite boots from when it matches the current sources. CI [reuses that image](#seeded-image-in-ci) between runs. A scenario gets a private tmux server, isolated HOME/config/SQLite and its own evidence directory. `Restart` retains only that scenario's application state; Jenkins is shared within the suite and is not reset between scenarios.
- **Seed only what the suite needs.** `smoke` is the only supported profile. It prepares `DevTeam/Frontend/mobile-app` (one known successful pipeline build), `DevTeam/Frontend/webapp-build` (two completed successful pipeline builds with parallel branches), `DevTeam/Backend/api-service` (trigger-ready job, no historical builds), `QA/smoke-tests` (trigger-ready pipeline, no historical builds), `quick-health-check` (root freestyle job, no historical builds), `DevTeam/Backend/log-heavy-job` (one completed build with 1,500+ log lines), `DevTeam/Backend/timestamp-formats-log` (one completed build with timestamp format varieties), `QA/all-param-types` (ordinary parameterized pipeline: string, text, bool, choice, password), `Dynamic/dynamic-reference-summary` (Active Choices cascading checkboxes and `DynamicReferenceParameter` read-only/degraded fields), `DevTeam/Backend/artifact-generator` (one completed successful pipeline build with 5 archived artifacts), and `Ops/Monitoring/long-running-scan` (idle cancellable pipeline; seeded with no builds, and baseline verification permits completed historical builds such as `ABORTED` left by `build-actions-cancel` while rejecting queued or running builds). Seed preparation checks fixture shape rather than assuming a developer's build history. New profiles are an extension point, not implemented alternatives to `smoke`.
- **Assert behavior on the right surface.** [`CheckSpec`](../dev/driver/clause.go) checks clauses together on one parsed frame within a resolved region. A missing or ambiguous dialog cannot satisfy a negative interior assertion; closing it is a separate `RegionGone` check. Selection is not text presence. [`AssertOptions`](../dev/driver/assert.go) distinguishes a single capture, bounded readiness polling and stability over sampled frames.
- **Keep short-lived states diagnosable.** The driver retains recent sampled frames and key/assertion markers without increasing normal polling. `ObserveKeyTransition` takes a baseline before dispatching one key, samples at 10 ms ticks for at most two seconds, and requires the scoped transient before the finished dialog. Two inconclusive/failure outcomes are distinct: an **insufficient observation window** (`ErrTimeout`) means the two-second window expired before the destination dialog was sampled; **cannot prove absence** (`ErrTransitionNotObserved`) means the destination dialog *was* sampled without a prior matching transient, which is an inconclusive miss rather than proof it never rendered because discrete samples (spaced up to `MaxGap`) can skip shorter states. Separate guards fail without proving absence if the baseline is not clear (`ErrTransitionBaselineDirty`, key not sent) or if the dialog appears without matching the finished check (`ErrTransitionUnfinishedDialog`). The [failure bundle](../dev/e2e/FAILURE_BUNDLE.md#recent-terminal-frames) carries the ordered tail and loss counts.
- **Keep the first failure and clean up owned resources.** Evidence under `dist/e2e/<suite-run-id>/` includes the suite summary, fixture provenance and per-scenario artifacts. Scenario failures collect the [sanitized failure bundle](../dev/e2e/FAILURE_BUNDLE.md) before cleanup mutates state. The runner checks session health and attempts owned cleanup on normal exit, failure and handled cancellation; it does not manage developer Jenkins or personal JenkTui state.

## Scenario boundary enforcement

`task lint:e2e` runs the configured `depguard` and type-aware `forbidigo` rules
plus the Go source checker. It needs no Docker or tmux. `task lint` (and thus
`task check`) and CI also run both layers. Run `task test:e2e:lint` to exercise
the actual lint configuration against intentionally broken and compliant
sources, including aliased imports in `_test.go` files. Ordinary `go test ./...`
includes the checker and runtime-guard unit tests without requiring golangci-lint.

| Diagnostic | Static check | Runtime guard | Review responsibility |
| --- | --- | --- | --- |
| `E2E-SCOPE`, `E2E-IMPORT` | Check `*_scenario.go`, `*_scenario_test.go`, and legacy `scenarios{,_test}.go`; reject unclassified Go files, lint-skipping directives, and imports outside the allowed standard library, terminal driver and ANSI helper. | — | Keep scenario logic out of listed framework files. |
| `E2E-TMUX`, `E2E-APP` | Reject direct process APIs, application imports and raw driver setup. | `ScenarioContext.Start` owns the private tmux session and isolated app state. `TypeDisposableToken` delegates to `DriverSession.TypeRedacted` so masked token input is never logged; `ResizePane` delegates to `DriverSession.Resize`, which updates the session's tracked dimensions alongside tmux so margin-tab expansion stays aligned. | Actions must be user input through the session, not fixture side effects or alternate wrappers. |
| `E2E-DB` | Reject direct SQL/SQLite and filesystem mutation APIs. | `QueryDB` on the real scenario session accepts one `SELECT` (optional final semicolon) and opens only the session database read-only. Statements with embedded semicolons are rejected. Before `Start`, scenarios may seed a synthetic pre-current `runs.db` exclusively inside their isolated data directory via `PrepareLegacyDB` (returning its initial digest via `FileSHA256`). | Read only scenario-owned state; fixture setup must not fake the outcome under test. |
| `E2E-JENKINS` | Reject direct network/Jenkins clients. | `Session().Jenkins` sends only GETs to the suite controller; it checks the runtime path against the approved JSON, stage, console, and `/artifact/...` endpoints and never follows redirects. There is no direct Jenkins mutation API for scenarios. To test HTTP error handling without mutating shared Jenkins, scenarios may opt into the runner-owned loopback `FaultProxy` via `StartFaultProxy()` and `WithJenkinsURL(proxy.URL())`, which forwards to the suite controller, applies an in-memory status/content-type/body rule by URL path substring (`SetPathStatus` / `SetPathResponse`) until `Clear()`, records non-sensitive request metadata (`Requests()` / `ResetRequests()`: method, path, status, auth/crumb presence only — no tokens, header values, or bodies), and shuts down on scenario teardown. Scenarios testing desktop notification failure or OSC 52 copy may also opt into `WithIsolatedNotifications()` (unsets `DISPLAY`/`WAYLAND_DISPLAY`, points `DBUS_SESSION_BUS_ADDRESS` at a nonexistent per-scenario socket); the private tmux server enables `set-clipboard on` so OSC 52 writes can be inspected via `driver.Session.PasteBuffer`. For second-process actor testing, `TriggerAsAgent` launches the separate [`dev/agenttrigger`](../dev/agenttrigger/) helper (`core.ActorAgent` + `store` + `poll`) against the scenario's isolated `runs.db` and suite Jenkins. | Actions under test go through the terminal. If a new fixture needs mutation, review a narrowly typed fixture operation that validates suite ownership and run-scoped targets and registers cleanup. |
| `E2E-SLEEP`, `E2E-WAIT`, `E2E-WAIT-CONTEXT` | Reject fixed sleeps, raw timers, manual `for` loops, channel/concurrency constructs, known blocking sync waits and detached contexts (`context.Background` remains allowed in offline tests). | Standard driver waits take timeouts. `driver.PollObservation` requires a positive interval and timeout of at most two minutes; the live scenario body gets a five-minute deadline before separate bounded diagnostics/cleanup. | Range over finite data, propagate the supplied context, and poll observations rather than retrying user actions. These checks are not a termination proof or a sandbox. |

Scope is by file, not package. The driver, runner, smoke backend, bundle
implementation and exact test fixtures listed in [`scenariolint`](../dev/scenariolint/main.go)
may implement the capabilities scenarios consume. For example,
`home_fixture_test.go` writes theme state only for the fake session under test
storage; `agent_trigger.go` runs the separate [`dev/agenttrigger`](../dev/agenttrigger/)
process for `core.ActorAgent` runs; and `legacy_db.go` seeds disposable
pre-current `runs.db` fixtures before `Start`. Add a framework exemption only for a specific file with a reviewed
capability, a reason scenario APIs cannot provide it, and offline coverage. Do
not add a blanket test exclusion or move a scenario helper to bypass a rule.

## Registration validation and adoption

Run `task validate:e2e` (also in `task check`) from the checkout. This checks
metadata only: it does not build the app, start Jenkins, or create a tmux session.
Use `task test:e2e -- -coverage` to see which routes are still gaps.

1. Catalog each distinct entry point and observable outcome in
   [`coverage_routes.json`](../dev/e2e/coverage_routes.json) under its live recipe
   ID. Register the scenario in [`scenarios.go`](../dev/e2e/scenarios.go) with a
   unique ID, `Run`, the exact `Routes` it proves and a supported `SeedProfile`
   (`smoke` today). Set `Suite` to `smoke` for the default subset or `full` for
   regression-only cases. `-suite full` runs every registration exactly once.
2. Record the scenario's suite and exact route IDs in
   [`coverage_baseline.json`](../dev/e2e/coverage_baseline.json). Review this diff
   explicitly: deleting a scenario, demoting it from smoke, or dropping one of
   its route claims is a coverage change even if another scenario still covers
   the route. Restore unintended losses; for intentional changes, document what
   replaces or retires the behavior in the change summary.
3. `migration_gaps` is the initial ATM-52 backlog, not an exemption list for
   new routes. Leave unrelated legacy gaps visible; remove a gap when you
   register coverage for it. A new unaccounted route, an orphaned baseline
   registration, or a gap that is now covered fails validation.

### Temporary exceptions

Set `Scenario.Exception` only with a reason and a tracked ticket ID (e.g.
`ATM-123`). With no `Failure`, this is an explicit skip: the scenario is not
executed, and a selection containing only skips starts no Jenkins. An optional
`Expires` date bounds a skip; prefer setting one.

For an expected failure, set `Expires` (required; the exception stops working at
00:00 UTC on that `YYYY-MM-DD` date) and `Failure` with a stable `Check` ID, exact
`Region` label (e.g. `dialog("Favorites")`), and the exact failed `Clause`
description from the driver. Return `atScenarioCheck("check-id", err)` at that
assertion site. The original assertion and its failure evidence stay intact.
Only that check's single observed clause failure in a resolved region can
qualify. Wrong checks/clauses, capture or health errors, and cleanup failures
still fail. A scenario that passes fails the suite as an unexpected pass;
remove the stale exception rather than broadening it. `-validate` rejects
invalid or expired metadata without running the scenario.

For a nondeterministic flaky check inside an otherwise healthy scenario, use
`Scenario.SkippedChecks` with a stable `Check` ID, tracked `Issue` ID, `Reason`,
optional `Expires` (`YYYY-MM-DD` UTC), and the scenario `Routes` that depend on
that check. Guard the assertion with `if sc.SkipCheck("check-id") { ... }` so
every other assertion in the scenario stays mandatory and able to fail. Skipped
checks are recorded in `summary.json` (`skipped_checks`), printed in suite and
PR summaries, and reported as `skipped` (not `passed`) for their listed routes
in coverage reports (unless the scenario fails, in which case the failure wins).
A passing scenario with a declared `SkippedChecks` entry that was never consumed
by `sc.SkipCheck` (typo or stale skip) fails the run.
Remove the skip in the same change as the fix. Currently skipped:
`log-live-follow-and-my-runs` / `log-live-tail-track` (skips the
`Line: <final>` tail-tracking assertion and the on-screen `Finished: SUCCESS`
wait without `G`, because both depend on the tail being followed; pause freeze,
`F` resume, badge clearing, `Loaded` total vs `consoleText` line count, final
`consoleText` last line `== "Finished: SUCCESS"` via the Jenkins GET API, and
`log-live-03-drained` snapshot remain mandatory; route
`log-viewer/live-follow`, `ATM-76`, expires `2027-01-31` UTC).

## Route inventory and run evidence

```bash
task test:e2e -- -coverage                    # text inventory, no Jenkins or tmux
task test:e2e -- -coverage -format json       # versioned machine-readable inventory
task test:e2e -- -coverage -summary 'dist/e2e/<run-id>/summary.json'
```

Replace `<run-id>` with the actual run directory. `-format json` works with or without `-summary`. A report orders routes by catalog order and scenarios by registry order, regardless of the run's selection order. The JSON has a `version`, optional `run` verdict, and `routes`; each route has either a gap `status` and an empty `scenarios` array, or an array of scenario IDs, suites and individual statuses. There is no aggregate route pass when multiple scenarios share a route.

- `planned/missing`: no executable scenario is registered; follow the linked recipe where applicable. Use `task validate:e2e` to verify these gaps are inventoried.
- `registered/not-run`: the scenario has no result in this report. This includes omitted scenarios in partial, fail-fast, or canceled runs, and every registration in the inventory alone.
- `passed` / `failed`: an explicit normal success / failure result.
- `skipped`: an explicit skip, not merely an omitted scenario.
- `expected-failure` / `unexpected-pass`: an explicitly expected failure was observed / the scenario instead succeeded. Neither is a normal pass; unexpected pass fails the suite. The summary and coverage overlay show declared exception details; the inventory alone shows declarations as `registered/not-run`, not evidence.

A summary with a removed scenario or changed suite/route set is rejected rather than attaching old results to new routes. Rerun if an older summary lacks route snapshots. The suite verdict separately accounts for cancellation and startup or cleanup errors; inspect the original summary and artifacts for failure details. The offline command's exit code reports whether it could generate the report, not whether the supplied run passed. This is terminal-route evidence, **not Go code coverage**, and no scenario result covers every route in its recipe.

[`coverage_routes.json`](../dev/e2e/coverage_routes.json) owns stable `feature/entry` IDs, entry points and observable outcomes. A feature ID is the file stem of its [live recipe](../.agents/skills/verify-jenktui/features/README.md). Add new routes there, then reference the exact IDs in the scenario `Routes` field in [`scenarios.go`](../dev/e2e/scenarios.go); the executable registry selects suite members, and the baseline records reviewed membership. Use a new ID when the route contract materially changes. For example, `favorites/open-key` is registered by `favorites-lifecycle`, but `favorites/open-palette` and `favorites/open-scope-switch` are gaps. `trigger-my-runs` submits from the job page and observes the exact My Runs row's spinner before the re-trigger confirmation. It dismisses that confirmation, so `trigger-and-my-runs/my-runs-trigger-feedback` is covered but `trigger-and-my-runs/trigger-from-my-runs` (which includes submitting and tracking a second build) remains a gap.

## Watching a run locally

To watch a live `jt up` instance from another terminal without attaching a tmux
client, resizing it, or sending keys:

```bash
go run ./dev/jt attach <RUN>     # polls capture-pane -p -e; Ctrl+C stops
```

To follow an E2E suite run across scenario restarts (polls
`tmux capture-pane -p -e -t jt` on the newest live E2E runner socket matching
`jtv-<digits>-<8hex>-NN-<scenario>` owned by your user under
`${TMUX_TMPDIR:-/tmp}/tmux-<uid>/`, and switches automatically when the next
scenario starts):

```bash
go run ./dev/jt watch             # exits 1 if no E2E run is active
go run ./dev/jt watch --wait 60s  # wait up to 60s for the first scenario
go run ./dev/jt watch --gap 30s   # wait up to 30s between scenarios (default 15s)
go run ./dev/jt watch --all       # fall back to manual jtv-* sessions when no E2E run is live
```

Neither command attaches a tmux client (a read-only `tmux attach -r` client
causes `tmux send-keys` from the driver or E2E suite to fail with
`client is read-only`). Because viewing only polls `capture-pane`, `send-keys`
keeps working normally and `Ctrl+C` exits immediately and restores your
terminal.

Manual instances such as `jtv-demo` (from `jt up demo`) are ignored by default
so `watch` waits for real E2E scenarios instead of getting stuck on a
long-lived manual session. When manual sessions are ignored, `watch` logs them
with the `jt attach <RUN>` command to view one directly. With `--all`, `watch`
still prefers live E2E sessions over manual ones, and if it is viewing a
manual session when a live E2E session appears it switches to that E2E session
automatically (leaving the manual session running).

Each frame shows a one-line header with the socket name and pane size. If your
viewer terminal is smaller than the pane, output is cropped with a clear marker
and the target pane is never resized. Both commands only touch `jtv-*` sockets
owned by the current user
and never send keys, create, or kill tmux servers.

## Replay a recorded failure

Use `go run ./dev/jt inspect <failure-bundle>` for offline triage, or follow [investigate-jenktui-e2e](../.agents/skills/investigate-jenktui-e2e/SKILL.md) for the end-to-end failure-to-fix workflow. To check whether a supported failure recurs against fresh Jenkins and the current checkout:

```bash
task test:e2e -- -replay 'dist/e2e/<suite-run-id>/scenarios/<scenario-run-id>/failure-bundle'
```

Replay is opt-in. The v1 recipe supports only `replay-build-navigation` (full suite), not arbitrary v1 bundles or Jenkins' own Replay Script feature. The runner validates the manifest, fixture fingerprint, terminal profile and complete allowlisted trace through the first failing step before starting Docker. It does not execute recorded commands, use the recorded controller or recover arbitrary redacted inputs. The only typed text is the checked-in fixture job name. The fresh fixture must have the same seed digest; its successful `lastCompletedBuild` number is used to assert the exact selected build row and build header.

| Verdict | Meaning | Exit |
| --- | --- | --- |
| `reproduced` | The same step failed with the same supported observation class (e.g. a resolved pane whose contents did not match). | 0 |
| `not reproduced` | The originally failing step passed; steps beyond it were not run. | 0 |
| `divergent failure` | A different step failed first, or the same step failed differently or inconclusively. Lifecycle, cleanup or evidence failures can also make the run divergent. | 1 |
| `unmet precondition` | Input validation, startup or a required fixture/terminal condition prevented comparison. | 2 |

Replay prints the differing/failing step (or setup phase) and writes `dist/e2e-replay/replay-*/replay.json` with the original failure reference, observed steps and fresh run IDs once execution is attempted. Input rejected before setup has a diagnostic only; handled interruption exits 130. The report points to a new sanitized failure bundle or a sanitized passing capture when available. The input bundle is read-only. Same-class failure does not establish the same root cause; use both bundles to investigate. Replay uses bounded readiness polling rather than recorded sleeps or timestamps. It does not restore Jenkins build history, queues, prior terminal state, or original scheduling, so timing-dependent failures may not recur.

The shared runner removes its private tmux server, isolated state, Docker container and volume on success, failure and handled cancellation. It discards raw scratch output, retaining only the published evidence. After an abrupt kill, identify the exact owned IDs from `replay.json`, or from the replay directory's `.work-*/evidence/` suite and scenario directory names if no report was written. Use `go run ./dev/smoke down -id <suite-run-id>` for that controller and `tmux -L jtv-<scenario-run-id> kill-server` for that private terminal, then remove only that run's `.work-*` directory. Never reset a developer controller. See the [fault/correction control](../.agents/skills/verify-jenktui/features/job-and-build.md#live-replay-control).

## Advisory E2E on pull requests

The **terminal E2E (advisory)** job reports the selection, reason, and outcome on non-draft PRs to `main`, including `ready_for_review`. This job is not intended to be required in branch protection. A failure stays red; an intentional skip completes successfully and is labeled as a skip in the summary, not as a passing suite. Existing Go race/coverage and lint jobs still run regardless of the changed paths.

| PR change | Dedicated E2E validation | Live selection |
| --- | --- | --- |
| Only allowlisted documentation (repository guide Markdown files or Markdown under `docs/`) and/or the root `.release-please-manifest.json` | No | Intentional skip; no Docker or Jenkins startup |
| Application (`main.go` or `src/`), optionally with docs | No | Smoke |
| Scenarios, harness, seed, Docker, live recipes, dependencies, verification/toolchain configuration, or workflows | `go run ./dev/e2e -validate` | Full, including smoke once |
| Unknown paths or unavailable, empty, or incomplete diff | Same | Full |

The selector compares the PR head to its merge base with the event's base SHA. It considers both paths of a rename and picks the broadest required coverage. The workflow tests the PR merge checkout on a GitHub-hosted Docker runner with read-only repository permissions, no persisted checkout credentials, no production secrets, and no privileged containers. Eligible fork PRs use the same `pull_request` flow, subject to GitHub's fork approval policy.

From the repo root, reproduce the workflow's commands with Go, Docker, Bash, GNU `timeout` and tmux available. Use a fresh output directory for each run:

```bash
go run ./dev/pre2e /path/to/pr-event.json        # offline; defaults to GITHUB_EVENT_PATH
go run ./dev/e2e -validate                       # when validate=true
bash dev/pre2e/seeded-image.sh prepare           # pulls from GHCR if published, else builds locally
mkdir -p dist
bash dev/pre2e/run-live.sh smoke dist/pr-smoke    # or full dist/pr-full; run only the selected suite
```

In [`dev/docker/plugins.txt`](../dev/docker/plugins.txt), `uno-choice` is pinned to `2.8.11` (ATM-74) because `2.8.12+` removed `doUpdate` and changed `getChoicesForUI`, which breaks JenkTui. Raising this pin is a deliberate, reviewed change that must rerun the full E2E suite.

The wrapper leaves Jenkins and session state disposable, removes its raw scratch evidence, and reports wall time including builds and cleanup. The runner also logs Jenkins startup and fixture preparation time with the startup mode (`pre-seeded` or `cold-seeded`), the fixture image hash and any fallback reason that `dev/smoke` reported; image build time is separate. To force a cold start, set `JENKTUI_SMOKE_IMAGE` to a plain image such as `docker-jenkins-lts:latest`. The initial targets (not pass/fail thresholds) are five minutes for smoke (`E2E_TARGET_SECONDS=300`, `E2E_TIMEOUT=8m`) and 30 minutes for full (`E2E_TARGET_SECONDS=1800`, `E2E_TIMEOUT=35m`). The live executable has that deadline plus a teardown grace period; failures are not retried. A handled signal gives the runner a chance to clean up; an abrupt kill can interrupt teardown. Only use owned-run cleanup locally.

If a failed live scenario produces a sanitized bundle, the wrapper exports it under `NEW_OUTPUT_DIR/failure-bundles/`. It exports only allowlisted bundle files, with per-file and aggregate size caps (8 MiB total). The workflow uploads those files on live failure only, with requested 14-day retention. Setup or build failures may have no scenario bundle; consult the job log. Use `task test:e2e` directly for normal local evidence and route overlays.

### Seeded image in CI

Verified `main` images are stored in GitHub Container Registry (`ghcr.io/<owner>/jenktui-smoke-seeded`) under two tags per fixture hash and Docker platform (`<hash>-<os>-<arch>` and `<hash>-<os>-<arch>-base`, which share all base layers) through [`dev/pre2e/seeded-image.sh`](../dev/pre2e/seeded-image.sh):

1. **Read-only consumer runs (`pr.yaml`, `e2e-regression.yml`, `release.yaml`):** `prepare` computes the [seeded image](../README.md#seeded-image) hash and Docker platform and pulls both `<hash>-<os>-<arch>` and `<hash>-<os>-<arch>-base` from GHCR (`outcome=registry`). It tags them locally as `jenktui-smoke-seeded:<hash>` and `docker-jenkins-lts:latest` only after confirming both match the Docker platform, the seeded image carries the fixture hash label, and its layers extend the base image. If the image is missing or rejected (for example, on a PR that edits `dev/seed/` or `dev/docker/`), `prepare` builds both locally (`outcome=built`). If only the seeded build fails, the suite seeds from scratch (`outcome=none`). A failed plain build fails the job.
2. **Publishing from `main` ([`e2e-seeded-image.yml`](../.github/workflows/e2e-seeded-image.yml)):** Called by [`e2e-main.yml`](../.github/workflows/e2e-main.yml) on `push` to `main`, and run by manual `workflow_dispatch`, this job has `packages: write` and runs only on `refs/heads/main`. It logs into GHCR with `GITHUB_TOKEN` and runs `exists`. When both tags are already in GHCR (and `force` is not set), it exits immediately without building. Otherwise it builds both images (`JENKTUI_SEEDED_PULL=false`), verifies the seeded image by running the `smoke` suite, confirms via `summary.json` that the suite booted `pre-seeded` from that exact image ID and base layers, and pushes both tags.

3. **Regression after publishing:** on `push` to `main`, `e2e-main.yml` runs the full regression of the same commit only after the publish job succeeds. A failed publish leaves the regression skipped and the run red. This regression does not build the image again: it fails when it cannot pull and accept the published one, and also after a passing suite when Jenkins did not start from it. Dispatching `e2e-seeded-image.yml` with `force: true` replaces a bad image.

Apart from that regression on `main` and the [shards](#shards-in-ci), which must boot the images their plan pinned, registry pull failures never fail a test job. `pr.yaml`, `e2e-regression.yml`, and `release.yaml` stay `permissions: contents: read` with no registry credentials. The hash does not cover unpinned plugin versions in `plugins.txt`, so a published image keeps its plugins until a hashed file changes or `e2e-seeded-image.yml` is dispatched with `force: true`.

> **First-time GHCR setup:** GitHub creates new container packages as **private** by default even for public repositories. After the first push to `ghcr.io/<owner>/jenktui-smoke-seeded`, set the package visibility to **Public** once in GitHub Packages settings so PRs, fork PRs, releases, and local checkouts can pull it anonymously for free. Until then the regression on `main` fails, because it pulls without credentials. Re-run its failed jobs after the change.

## Full E2E regression on `main` and release tags

The **terminal E2E regression (advisory)** workflow ([`e2e-regression.yml`](../.github/workflows/e2e-regression.yml)) reuses the same runner (`dev/pre2e/run-live.sh`), single disposable Jenkins LTS image (`dev/docker/Dockerfile`), and evidence contract as the PR workflow:

- **Unconditional full selection on `main` and releases:** every push to `main` (through [`e2e-main.yml`](../.github/workflows/e2e-main.yml)) and every `workflow_call` from [`release.yaml`](../.github/workflows/release.yaml) runs `-suite full`, which includes each `smoke` scenario exactly once alongside full-only scenarios, with a disposable LTS controller that holds the union of needed fixtures (`smoke` profile today), as [shards on separate runners](#shards-in-ci) when the seeded image is published and as one sequential job otherwise. There is no separate image, nightly matrix, or external AI service. It gets the image the same way PR runs do, described in [Seeded image in CI](#seeded-image-in-ci).
- **Checkout-revision verification:** the `plan` job checks out the requested `ref` (or `github.sha` on `push`) with `fetch-depth: 0` and `persist-credentials: false`, then `bash dev/pre2e/verify-ref.sh` confirms `HEAD` resolves to that exact revision rather than silently falling back to the default branch. Every later job checks out the SHA that `plan` verified, so a branch that moves mid-run cannot split the run across revisions.
- **Manual smoke and full dispatch:** `workflow_dispatch` accepts an optional `ref` (branch, tag, or commit SHA) `suite` (`full` default, or `smoke`) and `sharding` (`auto` default, or `off`).
- **Reporting and initial target:** `summary.json` and `go run ./dev/pre2e -summary <summary.json>` report `selected`, `executed`, `missing` (with `missing_ids`), `passed`, `skipped`, `failed`, `expected_failure`, and `unexpected_pass` counts, resolved environment identity (Jenkins version, seed profile, fixture revision, image, container, volume, loopback URL), how Jenkins was started (`startup_mode`, `fixture_image_hash`, `fallback_reason`; absent in older summaries and when not reported), and phase timings (`build_ms`, `env_setup_ms`, `duration_ms`). The initial full-suite wall-time target is 30 minutes (`E2E_TARGET_SECONDS=1800`, `E2E_TIMEOUT=35m`, job timeout 45 minutes per suite job); the smoke target remains 5 minutes (`300s`, `8m`).
- **Least privilege and advisory rollout:** both `e2e-regression.yml` and the `e2e-regression` job in `release.yaml` run with `permissions: contents: read` and no persisted credentials or secrets. Failures stay red (no `continue-on-error` and no retries), and sanitized `failure-bundles/` (on failure only) plus `summary.json` (always) are retained for 14 days while raw scratch evidence is deleted by the wrapper.
- **Eventual release gate:** the `e2e-regression` job in `release.yaml` is intentionally not listed in `build-artifacts.needs` during advisory rollout. Once hosted runs demonstrate stable pass rates and reliable timing within the 30-minute target, promote it to a release gate by adding `e2e-regression` to `build-artifacts.needs` in `.github/workflows/release.yaml` (and optionally requiring the `main` regression check in branch protection).

Reproduce locally from the repo root with a fresh output directory per run:

```bash
bash dev/pre2e/verify-ref.sh HEAD
go run ./dev/e2e -validate
bash dev/pre2e/run-live.sh smoke dist/regression-smoke   # or: full dist/regression-full
```

## Sharding the full suite

The runner can split the full registry into duration-balanced shards. [The regression workflow](#shards-in-ci) uses them. Smoke, PR runs, the default local full run and `-scenario` selections are not sharded.

```bash
go run ./dev/e2e -shard-plan 4   # print the assignment as JSON; offline
go run ./dev/e2e -shard 1/4      # run shard 1 of 4 with its own disposable Jenkins
```

**`-shard-plan N`** must be the only flag. It starts no build or Docker work and prints:

```json
{
  "schema_version": 1,
  "shard_count": 4,
  "shards": [
    {"index": 1, "estimated_ms": 132018, "scenario_ids": ["home-restart-state", "..."]}
  ]
}
```

**`-shard i/N`** runs shard `i` (1-based) of the same plan. It cannot be combined with `-suite`, `-scenario` or `-list`, or with the standalone modes. Run flags such as `-timeout`, `-image`, `-state-root`, `-evidence-root`, `-failure-output` and `-fail-fast` work as usual. Invalid arguments exit 2 before any build or Docker work. `N` must be between 1 and the number of registered scenarios.

**Checking a sharded run.** This check is offline and needs the same commit as the run:

```bash
go run ./dev/e2e -shard-verify DIR -shard-count 4 -shard-image-hash HASH \
  -shard-seeded-digest sha256:... -shard-base-digest sha256:... \
  -shard-run-id RUN_ID -shard-run-attempt ATTEMPT -shard-sha SHA \
  -shard-result success -shard-output dist/combined.json
```

All ten flags are required and no others are allowed. `DIR` holds one folder per shard and nothing else, with a name that ends `-shard-<i>-of-<N>` (optionally followed by `-attempt-<A>`) and exactly `summary.json` and `leg.json` inside. `run-live.sh` writes `leg.json` for a shard, naming the CI run, run attempt, commit and shard; outside CI the run ID is `local` and the attempt `0`. `HASH` is the fixture image hash and `-shard-result` is the result of the shard jobs. The digests are those of the pinned seeded and base images. `bash dev/pre2e/seeded-image.sh resolve` prints them; export them as `JENKTUI_SEEDED_DIGEST` and `JENKTUI_BASE_DIGEST` before `prepare` and before `verify dist/<out>/summary.json`, which adds them to `leg.json` once it has proved that the suite booted those images. The check fails on:

- a missing, extra or repeated shard or scenario, or an assignment that differs from the plan;
- a `leg.json` from another run, attempt, commit or shard, whose summary is then not used;
- a summary that is malformed or lacks its run ID, times, durations, image or Jenkins version, or whose outcome fields contradict each other (a shard of only skipped scenarios needs no times, image or Jenkins);
- a shard that did not start pre-seeded from `HASH`;
- a booted shard whose `leg.json` lacks the two digests or names others;
- a real failure, an unexpected skip or pass, or a job result other than `success`.

 The registered expected failures and skips pass. It writes the combined report as JSON to `-shard-output`, prints it as Markdown, and exits 0 when the run passed, 1 when it failed and 2 on bad arguments.

**Assignment.** Scenarios are placed longest first on the shard with the least estimated time (then the fewest scenarios, then the lowest index), and each shard runs in registration order. Every registered scenario lands in exactly one shard. Weights are positive integer milliseconds keyed by scenario ID in [`dev/e2e/config/shard_timings.json`](../dev/e2e/config/shard_timings.json). The runner embeds this file and never rewrites it. A scenario without a weight, such as a new one, counts as 15 s; a scenario that its exception skips counts as zero. The same commit always produces the same plan. Adding a scenario or changing a weight can move others between shards, so do not hard-code the assignment.

**Timing source.** The checked-in weights come from the `terminal-e2e-regression-summary-full` artifact of GitHub Actions run [53141494168](https://github.com/atm1020/JenkTui/actions/runs/53141494168), commit `202b5d349bbf`, pre-seeded fixture image hash `7c80933e6cc336dc`.

**Refreshing timings.** When shard times drift apart, download `summary.json` from a newer passing, pre-seeded full-suite run (`sharding: off`) and run this from the repo root:

```bash
jq -eS '[.scenarios[] | select(.duration_ms > 0) | {key: .id, value: .duration_ms}]
  | from_entries | select(length > 0)' summary.json > dev/e2e/config/shard_timings.json.new &&
  mv dev/e2e/config/shard_timings.json.new dev/e2e/config/shard_timings.json
```

Review the diff, update the timing source above, and run `go test ./dev/e2e -run Shard` and `go run ./dev/e2e -shard-plan 4` before committing.

**Choice of shard count.** The original timing run selected 37 scenarios, executed 35, and spent 535 s on scenarios in a job of about 605 s. The projections below add the roughly 70 s that job spent outside scenarios (checkout, image, build and environment setup) to the longest shard.

| Shards | Longest shard | Projected job |
|-------:|--------------:|--------------:|
| 2 | 270 s | 340 s |
| 3 | 180 s | 250 s |
| 4 | 136 s | 206 s |
| 5 | 110 s | 180 s |
| 6 | 92 s | 162 s |
| 8 | 68 s | 138 s |

Use **4 shards**. Beyond that, each extra shard adds a whole Jenkins and about 70 s of setup to save less than 30 s. These are projections, not measured speedups: they ignore runner queueing and variance, and the durations of expected failures will change when they are fixed. The table records the original projection, not the current plan.

### Shards in CI

`e2e-regression.yml` runs three jobs:

1. **`plan`** verifies the ref and runs [`dev/pre2e/plan-legs.sh`](../dev/pre2e/plan-legs.sh). It plans 4 shards only for the `full` suite, with `sharding` at `auto`, when both seeded image tags for that revision are in GHCR. It resolves each tag to a registry digest once and hands both to every shard.
2. **`terminal E2E regression (advisory)-shard-<i>-of-4`** runs `-shard i/4` on its own runner with its own Jenkins. One failed shard does not cancel the others. Each shard pulls the two images by digest, so a tag that moves during the run changes nothing. The job fails when it cannot pull them (it never builds), and after the suite when Jenkins did not start from them. The check compares local image IDs, and the digests go into `leg.json` and the combined report (`provenance`).
3. **`terminal E2E regression verdict (advisory)`** always runs. It fails unless `plan` and every suite job succeeded, including steps after the tests. For a sharded run it also runs the check above on the downloaded summaries.

In every other case one job named `terminal E2E regression (advisory)` runs the whole suite as before: `smoke`, `sharding: off`, no published image for the revision, a registry that cannot be read, or a ref from before sharding. A caller that sets `require_seeded_image`, as `main` does, gets a failed `plan` instead in the two registry cases. `plan` prints the reason. That job may seed Jenkins from scratch unless the caller sets `require_seeded_image`, as `main` does. Release tags follow the same rule.

| Artifact | Content |
|----------|---------|
| `terminal-e2e-regression-summary-full-attempt-<A>` | `summary.json`. For a sharded run it is the combined report, with `provenance`, `shards` and `problems`. |
| `terminal-e2e-regression-summary-full-shard-<i>-of-4-attempt-<A>` | One shard's `summary.json` and `leg.json` |
| `terminal-e2e-regression-failure-full-shard-<i>-of-4-attempt-<A>` | One shard's sanitized failure bundles, on a live failure |
| `terminal-e2e-regression-{summary,failure}-<suite>-attempt-<A>` | The single job's files |

`<A>` is the run attempt. No artifact is overwritten, so earlier attempts stay available for diagnosis.

**Rerun a sharded run with "Re-run all jobs".** The verdict reads only the current attempt. After "Re-run failed jobs", the shards that did not run again have no evidence and the verdict fails.

**Comparing hosted timing.** Both runs must use the same SHA, with its image already published:

```bash
gh workflow run e2e-regression.yml --ref BRANCH -f ref=SHA -f sharding=off
gh workflow run e2e-regression.yml --ref BRANCH -f ref=SHA -f sharding=auto
gh run view RUN_ID --json createdAt,updatedAt,jobs
```

For each run compare the time from the start of `plan` to the end of the verdict job, the sum of job durations (runner minutes), each shard's `duration_ms`, and the scenario counts. Take the image hash and `startup_mode` from the summaries to confirm both started the same way. Queueing varies, so repeat each run before drawing a conclusion.

## Visual snapshot comparison

Visual snapshots supplement — never replace — behavioral terminal assertions. Both Go tests (`dev/driver`) and the CLI (`jt snapshot`) call the same cell-aware engine (`driver.CompareFrames` / `driver.CompareSnapshot`), which checks exact geometry, border glyphs, text, wide-character width/continuation alignment, and SGR foreground/background/emphasis styles.

- **Baseline layout:** each baseline stores three sibling files: `<name>.meta.json` (schema version, region, theme, locale, terminal capabilities, tmux version, width/height, capture timestamp, and explicit masks), `<name>.ansi` (exact SGR-encoded frame), and `<name>.txt` (plain-text review copy). Initial Favorites picker baselines live under [`dev/e2e/baselines/favorites/`](../dev/e2e/baselines/favorites/) at `160x45` (open and selected) and `120x35`. Terminals below the `80x24` minimum render the centered resize guard instead of app views/dialogs; a guard-message baseline lives under [`dev/e2e/baselines/guard/`](../dev/e2e/baselines/guard/).
- **Explicit masks:** only documented dynamic regions (such as relative clocks or build numbers) may be masked via `driver.SnapshotMask` or `--mask x,y,w,h:REASON`. Masks with empty reasons, empty/out-of-bounds rectangles, or full-frame coverage (individually or in union) are rejected. Changed selection highlights, missing borders, misplaced wide text, and clipping still fail when unrelated dynamic regions are masked.
- **Evidence on mismatch:** failed comparisons write `expected.txt`, `expected.ansi`, `actual.txt`, `actual.ansi`, `diff.txt` (with `B` border, `W` width/wide, `T` text, `S` style, `M` masked markers), `diff.ansi` (highlighted diff), and `summary.json` into `--evidence` (default `$JT_EVIDENCE_ROOT/<RUN>/snapshot-diff/<NAME>`).
- **Explicit local updates only:** baseline writes require `update=true` (Go) or `--update` (`jt snapshot`). `driver.SaveBaseline` refuses to write inside CI environments (`CI`, `GITHUB_ACTIONS`, `BUILDKITE`, `GITLAB_CI`, `CIRCLECI`, `JENKINS_URL`, `TRAVIS`, `TF_BUILD`); CI must never rewrite or automatically accept baselines.

```bash
jt snapshot demo favorites-open-160x45 --dir dev/e2e/baselines/favorites --dialog Favorites
jt snapshot demo favorites-open-160x45 --dir dev/e2e/baselines/favorites --dialog Favorites --evidence dist/verify/fav-diff
jt snapshot demo favorites-open-160x45 --dir dev/e2e/baselines/favorites --dialog Favorites --update   # local review only
```

### Reproduce a CI failure from the CLI

Use `jt repro` to resolve, validate, and replay an exported CI failure bundle without changing your branch, working tree, or Jenkins configuration. It defaults to `pr.yaml`'s `terminal-e2e-failure`; for `e2e-regression.yml` runs (`terminal-e2e-regression-failure-<suite>[-shard-<i>-of-4]-attempt-<A>`), list artifacts with `gh api repos/OWNER/REPO/actions/runs/RUN_ID/artifacts` and pass `--artifact ID` (the companion `summary` artifact with the same ending records expected failures and skips). Supply `--archive PATH` for offline verification without GitHub API access, or omit it to use read-only `gh api --method GET` resolution. `--rev` must be the full 40-character lowercase SHA, and `jt repro` accepts abbreviated (`>=7`-hex) manifest revisions matching its lowercase prefix:

```bash
go run ./dev/jt repro --repo OWNER/REPO --run RUN_ID --attempt 1 --rev <40-hex-sha> --archive ./failure.zip --dry-run
go run ./dev/jt repro --repo OWNER/REPO --run RUN_ID --attempt 1 --rev <40-hex-sha> --trust-pr-code
```

`--dry-run` validates the archive paths, types, sizes, manifest integrity, and compares recorded revision, image, Jenkins version, fixture digest, and terminal identity against available local values without running PR code. Unrecorded manifest fields, unverified local values (including image, Jenkins version, fixture digest when not checked locally, and v1 plugin digests, which v1 manifests do not record), or mismatches mark identity as non-exact (`exact: false`) and stop before replay unless `--allow-mismatch` is passed. Building or running PR code in the isolated detached git worktree requires explicit `--trust-pr-code` approval. The replay environment is filtered to an allowlist (excluding secrets such as `GH_TOKEN`, `JENKINS_*`, `SSH_AUTH_SOCK`, and `DOCKER_CONFIG`), though env filtering is not an OS sandbox: PR code still runs as the invoking user.

Both evidence sets (`ci-bundle/` and `replay-evidence/`) and `repro-report.json` are preserved under `--output` (default `dist/ci-repro/run-<run>-a<attempt>-<sha8>`). Partial output from an earlier `--dry-run`, identity-mismatch stop, archive-validation failure, infrastructure failure, or interrupted replay is cleared and reused on retry; a completed run, a partial directory holding an unknown entry, or an unrelated non-empty `--output` directory is refused without deletion so evidence and user files are not overwritten. On Unix, exit or handled interruption sends `SIGTERM` to the replay process group and waits a bounded grace period (60s, exceeding `dev/e2e`'s 45s teardown window) to give `dev/e2e`'s own handled-cancel cleanup a chance to remove its tmux server, state, Docker container, and volume before escalating to `SIGKILL`; cleanup is best-effort and not guaranteed if teardown hangs or exceeds the grace period. It then cleans up owned `jtv-*` tmux servers under the workspace's `TMUX_TMPDIR` (when the path fits Unix socket limits), the detached git worktree, and the disposable state directory. `SIGKILL` of `jt` itself cannot be caught; leftovers rely on the next non-`--dry-run` run's stale-state sweep (scoped to `jt`-owned `ci-repro-state-*` directories older than 24h; unrelated user worktrees are never pruned).

## Implementation roadmap (future)

1. Expand route automation by risk: state-changing and persistence regressions first, then alternate paths and layout variants. Add minimal separate seed profiles only when an existing fixture cannot represent the contract.
2. Measure the advisory check on hosted runners before considering required smoke coverage or a scheduled broader run. Do not retry failing scenarios into a green result.
