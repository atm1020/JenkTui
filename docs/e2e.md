# Terminal E2E design and roadmap

**Status:** local terminal suites, Jenkins-free registration checks, and an advisory PR workflow are wired. See the [developer quickstart](../README.md#end-to-end-scenarios) to run the suites directly.

## Design in use

- **One driver, two clients.** [`dev/driver`](../dev/driver/) owns terminal I/O, frame parsing, scoped assertions, session lifecycle and health checks. [`jt`](../dev/jt/) exposes the driver to exploratory live recipes; [`dev/e2e`](../dev/e2e/) calls it in Go for repeatable scenarios. The scenario path drives the real binary by keystrokes and observes the rendered terminal, not Bubble Tea models, routes, or test-only setters. Read-only SQLite and Jenkins API observations complement terminal assertions when the contract includes a durable or remote effect.
- **Isolate at the right boundary.** A suite builds once and uses [`dev/smoke`](../dev/smoke/) to run one owned Docker Jenkins LTS with its own volume and loopback port. A scenario gets a private tmux server, isolated HOME/config/SQLite and its own evidence directory. `Restart` retains only that scenario's application state; Jenkins is shared within the suite and is not reset between scenarios.
- **Seed only what the suite needs.** `smoke` is the only supported profile. It prepares `DevTeam/Frontend/mobile-app` with a known successful pipeline build and `QA/smoke-tests` trigger-ready with no historical builds. Seed preparation checks fixture shape rather than assuming a developer's build history. New profiles are an extension point, not implemented alternatives to `smoke`.
- **Assert behavior on the right surface.** [`CheckSpec`](../dev/driver/clause.go) checks clauses together on one parsed frame within a resolved region. A missing or ambiguous dialog cannot satisfy a negative interior assertion; closing it is a separate `RegionGone` check. Selection is not text presence. [`AssertOptions`](../dev/driver/assert.go) distinguishes a single capture, bounded readiness polling and stability over sampled frames.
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
| `E2E-TMUX`, `E2E-APP` | Reject direct process APIs, application imports and raw driver setup. | `ScenarioContext.Start` owns the private tmux session and isolated app state. | Actions must be user input through the session, not fixture side effects or alternate wrappers. |
| `E2E-DB` | Reject direct SQL/SQLite and filesystem mutation APIs. | `QueryDB` on the real scenario session accepts one `SELECT` (optional final semicolon) and opens only the session database read-only. Statements with embedded semicolons are rejected. | Read only scenario-owned state; fixture setup must not fake the outcome under test. |
| `E2E-JENKINS` | Reject direct network/Jenkins clients. | `Session().Jenkins` sends only GETs to the suite controller; it checks the runtime path against the approved JSON, stage and console endpoints and never follows redirects. There is no direct mutation API for scenarios. | Actions under test go through the terminal. If a new fixture needs mutation, review a narrowly typed fixture operation that validates suite ownership and run-scoped targets and registers cleanup. |
| `E2E-SLEEP`, `E2E-WAIT`, `E2E-WAIT-CONTEXT` | Reject fixed sleeps, raw timers, manual `for` loops, channel/concurrency constructs, known blocking sync waits and detached contexts (`context.Background` remains allowed in offline tests). | Standard driver waits take timeouts. `driver.PollObservation` requires a positive interval and timeout of at most two minutes; the live scenario body gets a five-minute deadline before separate bounded diagnostics/cleanup. | Range over finite data, propagate the supplied context, and poll observations rather than retrying user actions. These checks are not a termination proof or a sandbox. |

Scope is by file, not package. The driver, runner, smoke backend, bundle
implementation and exact test fixtures listed in [`scenariolint`](../dev/scenariolint/main.go)
may implement the capabilities scenarios consume. For example,
`home_fixture_test.go` writes theme state only for the fake session under test
storage. Add a framework exemption only for a specific file with a reviewed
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

[`coverage_routes.json`](../dev/e2e/coverage_routes.json) owns stable `feature/entry` IDs, entry points and observable outcomes. A feature ID is the file stem of its [live recipe](../.agents/skills/verify-jenktui/features/README.md). Add new routes there, then reference the exact IDs in the scenario `Routes` field in [`scenarios.go`](../dev/e2e/scenarios.go); the executable registry selects suite members, and the baseline records reviewed membership. Use a new ID when the route contract materially changes. For example, `favorites/open-key` is registered by `favorites-lifecycle`, but `favorites/open-palette` and `favorites/open-scope-switch` are gaps. `trigger-my-runs` submits from the job page and observes My Runs afterward; it does not cover `trigger-and-my-runs/trigger-from-my-runs`.

## Replay a recorded failure

Use `go run ./dev/jt inspect <failure-bundle>` for offline triage. To check whether a supported failure recurs against fresh Jenkins and the current checkout:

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
| Only allowlisted documentation (repository guide Markdown files or Markdown under `docs/`) | No | Intentional skip; no Docker or Jenkins startup |
| Application (`main.go` or `src/`), optionally with docs | No | Smoke |
| Scenarios, harness, seed, Docker, live recipes, dependencies, verification/toolchain configuration, or workflows | `go run ./dev/e2e -validate` | Full, including smoke once |
| Unknown paths or unavailable, empty, or incomplete diff | Same | Full |

The selector compares the PR head to its merge base with the event's base SHA. It considers both paths of a rename and picks the broadest required coverage. The workflow tests the PR merge checkout on a GitHub-hosted Docker runner with read-only repository permissions, no persisted checkout credentials, no production secrets, and no privileged containers. Eligible fork PRs use the same `pull_request` flow, subject to GitHub's fork approval policy.

From the repo root, reproduce the workflow's commands with Go, Docker, Bash, GNU `timeout` and tmux available. Use a fresh output directory for each run:

```bash
go run ./dev/pre2e /path/to/pr-event.json        # offline; defaults to GITHUB_EVENT_PATH
go run ./dev/e2e -validate                       # when validate=true
time docker build -t docker-jenkins-lts:latest -f dev/docker/Dockerfile dev/docker
mkdir -p dist
bash dev/pre2e/run-live.sh smoke dist/pr-smoke    # or full dist/pr-full; run only the selected suite
```

The wrapper leaves Jenkins and session state disposable, removes its raw scratch evidence, and reports wall time including builds and cleanup. The runner also logs cold Jenkins startup and fixture preparation time; image build time is separate. The initial smoke target is five minutes, not a pass/fail threshold. The live executable has an eight-minute deadline plus a teardown grace period; failures are not retried. A handled signal gives the runner a chance to clean up; an abrupt kill can interrupt teardown. Only use owned-run cleanup locally.

If a failed live scenario produces a sanitized bundle, the wrapper exports it under `NEW_OUTPUT_DIR/failure-bundles/`. It exports only allowlisted bundle files, with per-file and aggregate size caps (8 MiB total). The workflow uploads those files on live failure only, with requested 14-day retention. Setup or build failures may have no scenario bundle; consult the job log. Use `task test:e2e` directly for normal local evidence and route overlays.

### Reproduce a CI failure from the CLI

Use `jt repro` to resolve, validate, and replay an exported `terminal-e2e-failure` artifact without changing your branch, working tree, or Jenkins configuration. Supply `--archive PATH` for offline verification without GitHub API access, or omit it to use read-only `gh api --method GET` resolution:

```bash
go run ./dev/jt repro --repo OWNER/REPO --run RUN_ID --attempt 1 --rev <40-hex-sha> --archive ./failure.zip --dry-run
go run ./dev/jt repro --repo OWNER/REPO --run RUN_ID --attempt 1 --rev <40-hex-sha> --trust-pr-code
```

`--dry-run` validates the archive paths, types, sizes, manifest integrity, and compares recorded revision, image, Jenkins version, fixture digest, and terminal identity against available local values without running PR code. Unrecorded manifest fields, unverified local values (including image, Jenkins version, fixture digest when not checked locally, and v1 plugin digests, which v1 manifests do not record), or mismatches mark identity as non-exact (`exact: false`) and stop before replay unless `--allow-mismatch` is passed. Building or running PR code in the isolated detached git worktree requires explicit `--trust-pr-code` approval. The replay environment is filtered to an allowlist (excluding secrets such as `GH_TOKEN`, `JENKINS_*`, `SSH_AUTH_SOCK`, and `DOCKER_CONFIG`), though env filtering is not an OS sandbox: PR code still runs as the invoking user.

Both evidence sets (`ci-bundle/` and `replay-evidence/`) and `repro-report.json` are preserved under `--output` (default `dist/ci-repro/run-<run>-a<attempt>-<sha8>`). Partial output from an earlier `--dry-run`, identity-mismatch stop, archive-validation failure, infrastructure failure, or interrupted replay is cleared and reused on retry; a completed run, a partial directory holding an unknown entry, or an unrelated non-empty `--output` directory is refused without deletion so evidence and user files are not overwritten. On Unix, exit or handled interruption sends `SIGTERM` to the replay process group and waits a bounded grace period (60s, exceeding `dev/e2e`'s 45s teardown window) to give `dev/e2e`'s own handled-cancel cleanup a chance to remove its tmux server, state, Docker container, and volume before escalating to `SIGKILL`; cleanup is best-effort and not guaranteed if teardown hangs or exceeds the grace period. It then cleans up owned `jtv-*` tmux servers under the workspace's `TMUX_TMPDIR` (when the path fits Unix socket limits), the detached git worktree, and the disposable state directory. `SIGKILL` of `jt` itself cannot be caught; leftovers rely on the next non-`--dry-run` run's stale-state sweep (scoped to `jt`-owned `ci-repro-state-*` directories older than 24h; unrelated user worktrees are never pruned).

## Implementation roadmap (future)

1. Expand route automation by risk: state-changing and persistence regressions first, then alternate paths and layout variants. Add minimal separate seed profiles only when an existing fixture cannot represent the contract.
2. Measure the advisory check on hosted runners before considering required smoke coverage or a scheduled broader run. Do not retry failing scenarios into a green result.
