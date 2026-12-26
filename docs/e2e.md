# Terminal E2E design and roadmap

**Status:** local, opt-in smoke suite implemented. The roadmap below is not a description of available commands or CI gates. See the [developer quickstart](../README.md#end-to-end-scenarios) to run it.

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

## Coverage today

Use `task test:e2e -- -list` for the registry, not this table as a coverage manifest.

| Scenario | User journey covered |
| --- | --- |
| `home-authenticated` | Authenticated home and clean local state |
| `home-restart-state` | A new process retains the scenario's own config and database |
| `favorites-lifecycle` | `f` entry point, add, select, filter/overlay isolation, persist, remove |
| `search-job-build-log` | Global Search to exact job, build/stage, console, and back navigation |
| `trigger-my-runs` | Cancel without a build, confirm once, correlate and follow completion in My Runs and SQLite |

A journey is not comprehensive feature coverage. For example, Favorites via the palette and the in-picker scope switch are addressed by the [live recipe](../.agents/skills/verify-jenktui/features/favorites.md), not proved by the `f` scenario. Unit tests cover driver and scenario logic without Docker or tmux; they do not prove a running application. Exploratory live recipes cover alternative entry points, edge cases and visual investigation without becoming a second automation stack.

## Implementation roadmap (future)

1. Add offline bundle inspection, then replay tooling. Use the existing versioned bundle and recorded actions/observations to reproduce and diagnose failures without Jenkins where feasible. Today's bundle can be read by hand; neither offline inspect nor automated replay is available.
2. Add a coverage manifest mapping user entry points and effects to scenarios, live recipes and explicit gaps. Expand by risk: state-changing and persistence regressions first, then alternate paths and layout variants. Add minimal separate seed profiles only when an existing fixture cannot represent the contract. Add E2E-specific lint for registry/recipe consistency once the manifest format is established.
3. Pilot opt-in live CI using the same `task test:e2e` entry point as local runs. Provision the LTS image and tmux on a Docker-capable runner, use isolated run resources, bound runtime, and upload reviewed sanitized failure diagnostics. Keep offline checks fast and Docker-free. After measuring reliability and runtime, consider gating changes on the small smoke suite and putting broader coverage on a scheduled or on-demand job. Do not retry failing scenarios into a green result. No live E2E CI job is wired today.
