# Terminal E2E design and roadmap

**Status:** local, opt-in smoke suite implemented. The roadmap below is not a description of available commands or CI gates. See the [developer quickstart](../README.md#end-to-end-scenarios) to run it.

## Design in use

- **One driver, two clients.** [`dev/driver`](../dev/driver/) owns terminal I/O, frame parsing, scoped assertions, session lifecycle and health checks. [`jt`](../dev/jt/) exposes the driver to exploratory live recipes; [`dev/e2e`](../dev/e2e/) calls it in Go for repeatable scenarios. The scenario path drives the real binary by keystrokes and observes the rendered terminal, not Bubble Tea models, routes, or test-only setters. Read-only SQLite and Jenkins API observations complement terminal assertions when the contract includes a durable or remote effect.
- **Isolate at the right boundary.** A suite builds once and uses [`dev/smoke`](../dev/smoke/) to run one owned Docker Jenkins LTS with its own volume and loopback port. A scenario gets a private tmux server, isolated HOME/config/SQLite and its own evidence directory. `Restart` retains only that scenario's application state; Jenkins is shared within the suite and is not reset between scenarios.
- **Seed only what the suite needs.** `smoke` is the only supported profile. It prepares `DevTeam/Frontend/mobile-app` with a known successful pipeline build and `QA/smoke-tests` trigger-ready with no historical builds. Seed preparation checks fixture shape rather than assuming a developer's build history. New profiles are an extension point, not implemented alternatives to `smoke`.
- **Assert behavior on the right surface.** [`CheckSpec`](../dev/driver/clause.go) checks clauses together on one parsed frame within a resolved region. A missing or ambiguous dialog cannot satisfy a negative interior assertion; closing it is a separate `RegionGone` check. Selection is not text presence. [`AssertOptions`](../dev/driver/assert.go) distinguishes a single capture, bounded readiness polling and stability over sampled frames.
- **Keep the first failure and clean up owned resources.** Evidence under `dist/e2e/<suite-run-id>/` includes the suite summary, fixture provenance and per-scenario artifacts. Scenario failures collect the [sanitized failure bundle](../dev/e2e/FAILURE_BUNDLE.md) before cleanup mutates state. The runner checks session health and attempts owned cleanup on normal exit, failure and handled cancellation; it does not manage developer Jenkins or personal JenkTui state.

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
