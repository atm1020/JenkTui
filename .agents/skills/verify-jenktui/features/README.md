# JenkTui verification map

This directory is the maintained source for verifying JenkTui's user-facing
behavior. Read this index before you drive the app. Then use the matching
feature file as your recipe. Every command assumes you are in the repo root
with `J=dist/bin/jt` (build it once per session with
`go build -o dist/bin/jt ./dev/jt`).

## Baseline preconditions

- The local Jenkins LTS answers at `http://127.0.0.1:8080` as `admin`/`admin`
  and has the seed data loaded. Use `task jenkins:lts` and then `task seed`.
  For minimal disposable smoke runs isolated from developer state, use
  `task jenkins:smoke:up` (provisions only `DevTeam/Frontend/mobile-app` and
  `QA/smoke-tests` on `127.0.0.1:18080`) and `task jenkins:smoke:down`. Once
  `QA/smoke-tests` has a build, `up` and `verify` fail on purpose until you
  reset disposable storage with `down` then `up` (or `up -fresh`).
- `$J up <RUN>` printed `ready`, and `$J doctor <RUN>` exits 0.
- Each RUN starts with an empty `runs.db`: no favorites, no My Runs history.
  Recipes that need prior state create it themselves through the UI.
- Never drive a tmux session or JenkTui process that this run did not start.
  In particular, never drive the developer's own `jenktui` window.

## Driving conventions

- Start each recipe from home unless its preconditions say otherwise.
  Back history retains only three views; if home is no longer reachable,
  run `down` and `up` rather than repeatedly pressing `b`.
- After **every** keypress that changes the view, wait for the next view's
  stable text with `$J wait` before you send the next key.
- Use `$J type` for text that goes into a search box. Use `$J keys` for named
  keys and single-character commands.
- Match the footer breadcrumb by its words joined with `.*`. Nerd-font glyphs
  sit between the parts.
- Seed job paths used throughout:
  - `DevTeam/Frontend/mobile-app`: pipeline, about 26s per build, 9 stages
  - `DevTeam/Frontend/webapp-build`: Declarative parallel pipeline (`Install` →
    `Parallel Tests { Unit, Integration, Lint }` → `Bundle`)
  - `DevTeam/Frontend/webapp-parallel-long`: longer-running staggered Declarative
    parallel pipeline (`Lint 10s`, `Unit 18s`, `Integration 26s`) for verifying
    live parallel grouping and elapsed durations while running
  - `complex-parallel-pipeline` (root): long multistage release matrix with 5
    parallel waves (25 parallel branches, 29 navigable stages) and `SCENARIO` /
    `SPEED` / `REQUIRE_APPROVAL` parameters for testing the Stage Timeline View
    under deep parallel flows, scrolling, unstable/failed branches, and live runs
  - `DevTeam/Backend/log-heavy-job`: 1,500+ log lines, including 500 lines of
    `Processing batch`
  - `DevTeam/Backend/timestamper-pipeline`: Pipeline with `options { timestamps() }`,
    ANSI colors, and parallel stages for verifying Timestamper log output
  - `DevTeam/Backend/timestamp-formats-log`: real-world tool/CI timestamp formats
    (ISO-8601, RFC 3339, Log4j, Go, Syslog, elapsed, and double-timestamped) for
    verifying `log_timestamp_mode` (`compact`/`hide`/`full`) and `cycle_timestamps`
  - `DevTeam/Backend`: currently 9 seeded children (`8 pipelines · 1 freestyle`);
    check the actual Jenkins count and row order rather than assuming a fixed
    fixture.

## Proof and skip reporting

- Capture the screen before and after the action with `$J snap`. The
  transcript records the keys in between.
- When the action mutates state, also capture a second, read-only view of
  that state: `$J db` for `runs.db`, or `$J jenkins` for Jenkins.
- Tag every snap name with the feature ID, e.g. `fav-toggle-after`.
- If an entry point cannot be reached, record the command you tried and the
  precondition that was not met with `$J note`. Do not report an entry point
  as verified because you reached the feature through a different one.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph that describes
the user-visible behavior. It then has exactly four H2 sections, in this
order:

1. `Sub-features`: short IDs, one line per behavior.
2. `How to get to it (user POV)`: every entry point a user has.
3. `Driving it with jt`: starts with `Preconditions:`, then labeled
   bullets. Each bullet pairs a user action with the exact command and the
   result you should see.
4. `Gotchas`: traps that can waste a verification run or make it invalid.

## Features

One row per feature file; related surfaces share a recipe. Historical
end-to-end evidence is in `dist/verify/proof-*` (2026-10-03, Jenkins 2.568.3).
All twelve feature files received source review and live coverage on 2026-12-21
against Jenkins 2.580.3 (`dist/verify/maint-main/`, `maint-srv/`, `maint-tls/`,
`maint-comp/`, `maint-err/`, `maint-crumb/`), including private-CA TLS on
`https://localhost:8443`, broken-D-Bus completion footer retry checks, real
deleted-build HTTP 404 HTML error diagnostics, and disposable API-token crumb
preflight. That maintenance pass does not establish every sub-feature or
optional external effect below.

| Surfaces | Recipe |
|---|---|
| API-token trigger/replay crumb preflight + strict routing | [crumb-preflight.md](./crumb-preflight.md) |
| Shared error dialog + explicit HTML copy | [error-details.md](./error-details.md) |
| Home splash, footer chrome, theme selector, two-tier help | [home-theme-help.md](./home-theme-help.md) |
| Command palette, notification-style popup, framed dialog shell styling, shortcuts, and action dispatch | [command-palette.md](./command-palette.md) |
| Global search dialog | [search-and-browse.md](./search-and-browse.md) |
| Automated Global Search → job → build → console → return (`search-job-build-log`) | [search and destinations](./search-and-browse.md#automated-e2e-scenario), [build and stages](./job-and-build.md#automated-e2e-scenario), [console](./log-viewer.md#automated-e2e-scenario) |
| Folder listing | [search-and-browse.md](./search-and-browse.md) |
| Job page (master-detail `[1] builds`, `insights`, vertical `[2] stages` timeline) + poll startup/failure/replay/unsupported-kind states | [job-and-build.md](./job-and-build.md) |
| Unified Build & inline Log page (Omaci-style framed `build`/`stages`/`steps`/`log`, 4 log scopes, zoom, `\` stages sidebar) | [job-and-build.md](./job-and-build.md) |
| Integrated console log viewer (zoomed full log, `\` stages sidebar, chunked scroll, search, `t` timestamp modes / `log_timestamp_mode` / `key_map.log_viewer.cycle_timestamps`, 4 scopes) | [log-viewer.md](./log-viewer.md) |
| Trigger loading feedback + confirm + My Runs (`trigger-my-runs` smoke), `agent` tag, changes by other processes, `runs.db` upgrade | [trigger-and-my-runs.md](./trigger-and-my-runs.md) |
| Completion footer expiry and delivery-retry deduplication | [completion-footer.md](./completion-footer.md) |
| Favorites scope, navigation hints, result focus, and saved items | [favorites.md](./favorites.md) |
| Build form, artifacts/open-folder confirmation, replay, cancellation | [build-actions.md](./build-actions.md) |
| Server picker, add/edit setup, confirmed delete (framed dialog shell), private-CA test/save | [server-selector.md](./server-selector.md) |

Trigger verification (2026-11-08): `dist/verify/trigger-1-all/` and
`trigger-1-params/` cover job/build/My Runs triggers; `trigger-1-dynamic-e2e/`
proves cascading Active Choices values reach Jenkins and a resolved `SUCCESS`
run is stored. See the trigger recipe for the required entry points.

Replay edit (`e` via `JT_EDITOR`) now has a safe non-interactive recipe in
[build-actions.md](./build-actions.md).

Not verified yet:

- Open in browser (`o`/`O`)
- Log yank (`y`, which writes the host clipboard)
- Node selector
- Multibranch (`merge-queue-test`)
- Desktop notifications

## Known app issues found while verifying

These are recorded in the recipes so that a run does not mistake them for
harness failures:

1. Build params: `j`, `k`, and `?` cannot be typed into string or text
   fields, `enter` is intercepted by `OpenPicker` before multiline `text`
   fields, and boolean fields display `(space to toggle)` while `Toggle`
   defaults to `h`/`l` ([build-actions.md](./build-actions.md)).
2. Global Search / Favorites picker: uppercase `S` (`toggle_scope`) is matched
   before text input and `/` result filtering, so typing `S` switches scopes
   instead of entering `S` ([search-and-browse.md](./search-and-browse.md)).
3. Favorites: `d` gives no feedback when nothing is selected, and an old toast
   can linger ([favorites.md](./favorites.md)).
4. Older seed data: `all-param-types` can retain empty `REGION` choices
   and return 500. Current seed XML is fixed; check/reseed the fixture
   ([build-actions.md](./build-actions.md)).
5. Logging and router evictions: ordinary history evictions log at `ERRO`
   (reported as info by `doctor`), while replay / eviction flows that emit
   `router bug:` lines in `jenktui.log` (e.g. evicting the current view or a
   view still in `backStack`/`forwardStack`) are treated as failures by `doctor`.
6. Build help (`build-help`): at `160×45`, `bubbles/help` overflows past
   column 160 on the Build page, clipping the rightmost column (`o`/`O`) and
   hiding `ctrl+g more` / merged global bindings
   ([job-and-build.md](./job-and-build.md)).
