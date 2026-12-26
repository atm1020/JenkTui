# Terminal E2E design and roadmap

**Status:** local, opt-in smoke suite implemented. The roadmap below is not a description of available commands or CI gates. See the [developer quickstart](../README.md#end-to-end-scenarios) to run it.

## Design in use

- **One driver, two clients.** [`dev/driver`](../dev/driver/) owns terminal I/O, frame parsing, scoped assertions, session lifecycle and health checks. [`jt`](../dev/jt/) exposes the driver to exploratory live recipes; [`dev/e2e`](../dev/e2e/) calls it in Go for repeatable scenarios. The scenario path drives the real binary by keystrokes and observes the rendered terminal, not Bubble Tea models, routes, or test-only setters. Read-only SQLite and Jenkins API observations complement terminal assertions when the contract includes a durable or remote effect.
- **Isolate at the right boundary.** A suite builds once and uses [`dev/smoke`](../dev/smoke/) to run one owned Docker Jenkins LTS with its own volume and loopback port. A scenario gets a private tmux server, isolated HOME/config/SQLite and its own evidence directory. `Restart` retains only that scenario's application state; Jenkins is shared within the suite and is not reset between scenarios.
- **Seed only what the suite needs.** `smoke` is the only supported profile. It prepares `DevTeam/Frontend/mobile-app` with a known successful pipeline build and `QA/smoke-tests` trigger-ready with no historical builds. Seed preparation checks fixture shape rather than assuming a developer's build history. New profiles are an extension point, not implemented alternatives to `smoke`.
- **Assert behavior on the right surface.** [`CheckSpec`](../dev/driver/clause.go) checks clauses together on one parsed frame within a resolved region. A missing or ambiguous dialog cannot satisfy a negative interior assertion; closing it is a separate `RegionGone` check. Selection is not text presence. [`AssertOptions`](../dev/driver/assert.go) distinguishes a single capture, bounded readiness polling and stability over sampled frames.
- **Keep the first failure and clean up owned resources.** Evidence under `dist/e2e/<suite-run-id>/` includes the suite summary, fixture provenance and per-scenario artifacts. Scenario failures collect the [sanitized failure bundle](../dev/e2e/FAILURE_BUNDLE.md) before cleanup mutates state. The runner checks session health and attempts owned cleanup on normal exit, failure and handled cancellation; it does not manage developer Jenkins or personal JenkTui state.

## Route inventory and run evidence

```bash
task test:e2e -- -coverage                    # text inventory, no Jenkins or tmux
task test:e2e -- -coverage -format json       # versioned machine-readable inventory
task test:e2e -- -coverage -summary 'dist/e2e/<run-id>/summary.json'
```

Replace `<run-id>` with the actual run directory. `-format json` works with or without `-summary`. A report orders routes by catalog order and scenarios by registry order, regardless of the run's selection order. The JSON has a `version`, optional `run` verdict, and `routes`; each route has either a gap `status` and an empty `scenarios` array, or an array of scenario IDs, suites and individual statuses. There is no aggregate route pass when multiple scenarios share a route.

- `planned/missing`: no executable scenario is registered; follow the linked recipe where applicable.
- `registered/not-run`: the scenario has no result in this report. This includes omitted scenarios in partial, fail-fast, or canceled runs, and every registration in the inventory alone.
- `passed` / `failed`: an explicit normal success / failure result.
- `skipped`: an explicit skip, not merely an omitted scenario.
- `expected-failure` / `unexpected-pass`: an explicitly expected failure was observed / the scenario instead succeeded. Neither is a normal pass; unexpected pass fails the suite. No current smoke scenario declares expected failures, and ordinary errors are never reclassified automatically.

A summary with a removed scenario or changed suite/route set is rejected rather than attaching old results to new routes. Rerun if an older summary lacks route snapshots. The suite verdict separately accounts for cancellation and startup or cleanup errors; inspect the original summary and artifacts for failure details. The offline command's exit code reports whether it could generate the report, not whether the supplied run passed. This is terminal-route evidence, **not Go code coverage**, and no scenario result covers every route in its recipe.

[`coverage_routes.json`](../dev/e2e/coverage_routes.json) owns stable `feature/entry` IDs, entry points and observable outcomes. A feature ID is the file stem of its [live recipe](../.agents/skills/verify-jenktui/features/README.md). Add new routes there, then reference the exact IDs in the scenario `Routes` field in [`scenarios.go`](../dev/e2e/scenarios.go); the executable registry remains the source of suite membership. Use a new ID when the route contract materially changes. For example, `favorites/open-key` is registered by `favorites-lifecycle`, but `favorites/open-palette` and `favorites/open-scope-switch` are gaps. `trigger-my-runs` submits from the job page and observes My Runs afterward; it does not cover `trigger-and-my-runs/trigger-from-my-runs`.

## Implementation roadmap (future)

1. Add offline bundle inspection, then replay tooling. Use the existing versioned bundle and recorded actions/observations to reproduce and diagnose failures without Jenkins where feasible. Today's bundle can be read by hand; neither offline inspect nor automated replay is available.
2. Expand route automation by risk: state-changing and persistence regressions first, then alternate paths and layout variants. Add minimal separate seed profiles only when an existing fixture cannot represent the contract.
3. Pilot opt-in live CI using the same `task test:e2e` entry point as local runs. Provision the LTS image and tmux on a Docker-capable runner, use isolated run resources, bound runtime, and upload reviewed sanitized failure diagnostics. Keep offline checks fast and Docker-free. After measuring reliability and runtime, consider gating changes on the small smoke suite and putting broader coverage on a scheduled or on-demand job. Do not retry failing scenarios into a green result. No live E2E CI job is wired today.
