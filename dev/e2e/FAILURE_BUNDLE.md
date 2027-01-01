# Failure Bundle Contract (`v1.0.0`)

When an E2E scenario fails (or panics, or fails post-drive health checks), `dev/e2e`
writes a self-contained, sanitized diagnostic bundle to:

```text
dist/e2e/<suite-run-id>/scenarios/<scenario-run-id>/failure-bundle/
```

Collection runs **before** scenario cleanup hooks and session teardown so
screens, ANSI frames, logs, database observations, and Jenkins state reflect
the actual failure moment. Any collector error is recorded in
`manifest.json` (`collection_errors`) and **never** replaces or hides the
original failure.

## Directory Layout

| Path | Description |
| --- | --- |
| `manifest.json` | Versioned machine-readable manifest (`schema_version: "1.0.0"`). |
| `summary.md` | Human/agent-readable Markdown investigation summary. |
| `events.json` | Ordered, timestamped, sanitized diagnostic events (preconditions, actions, waits, assertions, lifecycle). Only an opt-in versioned recipe can replay a trace. |
| `screens/before.txt` / `.ansi` | Initial before screen (when captured). |
| `screens/failure.txt` / `.ansi` | Failure screen captured before teardown. |
| `screens/recent.json` | Optional ordered frame history frozen at the first failure, before post-failure snapshots and cleanup. |
| `screens/failure-cells.json` | Bounded cell/style summary parsed via `driver.ParseFrame`. |
| `screens/diff.txt` | Bounded line diff between `before.txt` and `failure.txt`. |
| `logs/jenktui.log` / `jenkins.log` | Allowlisted log tails only (ANSI-sanitized and bounded). |
| `db/observations.json` | Read-only SQLite row counts and bounded sample rows for allowlisted tables. |
| `jenkins/state.json` | Jenkins summary, queue state, relevant job/build state, and bounded console excerpts. |
| `diagnostics/health.json` | OS/arch/Go version, CPU count, free disk bytes, pane PID, and doctor checks. |

## Offline inspection

Run `go run ./dev/jt inspect --help` from the repo root. Pass the bundle
**directory** to `inspect` and choose `--frame before` or the default failure
frame. Use `--assertions` to find recorded assertion sequence numbers and
`--event SEQ` to reevaluate one on the selected frame. See the
[offline recipe](../../.agents/skills/verify-jenktui/SKILL.md#inspect-an-e2e-failure-bundle-offline).
The v1 writer may encode the event array as a JSON string; the inspector also
accepts a direct array. It does not recover the original assertion-time frames.

## Recent terminal frames

`screens/recent.json` lists samples in capture order with `at` (UTC), `kind`,
and optional `text`. Frames use the same screen sanitizer as failure captures;
key/type and assertion markers carry no input or arguments. See `events.json`
for the separate action and assertion trace. The driver retains up to 96
frames and markers, 192 KiB of frame text, and five seconds of history. Export
keeps whole entries under 128 KiB and the remaining bundle budget; dropped
entries (including expired entries) are counted in `dropped_frames` and
`dropped_markers`. No history file is written if nothing was ever recorded
or the remaining budget cannot hold even the metadata.

Normal capture only retains frames the driver already reads. A targeted
transition can sample faster around a single key. These are discrete samples,
not a video, and two outcomes must not be conflated: an **insufficient
observation window** (`ErrTimeout`) means the sampling window expired before the
destination was observed, whereas **cannot prove absence**
(`ErrTransitionNotObserved`) means the destination was sampled without seeing
the transient beforehand—a state shorter than the gap between samples (`MaxGap`)
can still have rendered and been missed. `jt inspect` still evaluates the
before/failure captures only.

## Live replay

See [replay prerequisites, verdicts and cleanup](../../docs/e2e.md#replay-a-recorded-failure).
`replay-build-navigation` records `replay-v1:<step-id>` assertion markers with
an outcome and, on failure, a coarse observation class (`mismatch`, `region`,
or `error`). The runner validates the ordered trace and original failure
reference, then uses the checked-in implementation of those steps. The bundle
is not an executable script. Recorded timestamps and assertion diagnostic
strings do not control replay.

## Manifest Schema (`v1.0.0`)

`manifest.json` contains:

- `schema_version`, `bundle_id`, `created_at`, `status`
- `classification`: `category`, `confidence`, `summary`, `signals`
- `scenario`: `id`, `recipe_id`, `suite`, `description`, `seed_profile`
- `revision`: `git_commit`, `git_describe`, `go_version`, `binary_name`, `binary_sha256`
- `invocation`: `suite_run_id`, `scenario_run_id`, `index`, `command_args`, `fail_fast`, `timeout_ms`, `poll_interval_ms`
- `environment`: `jenkins_url`, `jenkins_version`, `seed_profile`, `fixture_version`, `instance_id`, `container_name`, `volume_name`, `image`, `os`, `arch`, `startup_mode`, `fixture_image_hash`, `fallback_reason`
- `terminal`: `cols`, `rows`, `term`, `colorterm`, `second_server`, `has_editor`
- `timing`: `started_at`, `failed_at`, `bundle_started_at`, `bundle_finished_at`, `duration_ms`, `collection_ms`
- `last_passing_step` / `failed_step` (`seq`, `kind`, `name`, `at`, `detail`, `expected`, `actual`)
- `expected`, `actual`, `original_error`
- `collection_errors`, `omissions`, `artifacts` (each with `path`, `category`, `size_bytes`, `truncated`, `redacted`, `sha256`, `description`)

`command_args` comes from the suite invocation and is sanitized before export.
`fail_fast` is present when enabled. The disposable smoke backend reads `image`
(image reference and ID when available) and `fixture_version` (seed digest and
Git revision, when available) from the run's smoke provenance. These fields are
omitted if the backend did not report them.
`startup_mode` (`pre-seeded` or `cold-seeded`), `fixture_image_hash` and
`fallback_reason` come from the same provenance. The reason is sanitized and
kept on one line. A bundle without these fields says nothing about how Jenkins
started, and replay ignores them.

## Allowlists & Exclusions

- **Logs allowlist:** `jenktui.log`, `jenkins.log` only.
- **SQLite tables allowlist:** `runs`, `favorites`, `trigger_intents`, `completion_outbox` only (opened `mode=ro`).
- **Explicitly excluded:** `server.json`, API tokens/passwords/auth headers/cookies, raw environment dumps, raw user homes (`<HOME>`, `<USER_HOME>`, `<STATE>`, `<REPO>` placeholders are substituted), non-allowlisted logs, and whole `runs.db` copies inside `failure-bundle/`.

## Sanitization & Safety Gate

Before any artifact is written:

1. Known secrets and credential patterns (`Authorization`, `Cookie`/`JSESSIONID`, JSON secret fields, key/value secrets) are redacted with `[REDACTED]`.
2. ANSI output strips OSC/DCS/APC and non-SGR CSI sequences (including OSC 52 clipboard and OSC 8 hyperlinks) while keeping safe SGR colors. Secrets split across SGR boundaries are detected and redacted.
3. `Session.Type` and `Session.SendKeysSensitive` replace the action input with `[REDACTED_INPUT]` in exported bundle events and suppress tmux error output that could echo that input. In bundle events, plain `Session.SendKeys` redacts known secrets (the per-run Jenkins token and any supplied `ExtraSecrets`), including when a secret was split across keys in one call. Credential patterns are checked against the recorded key text as-is. This guarantee is for the bundle's action records, not the separate raw driver transcript or arbitrary text echoed by the app into screens or logs.
4. Structured JSON recursively redacts values under sensitive key names.
5. Filenames reject path traversal, separators, null bytes, and reserved credential names (`server.json`, `runs.db`).
6. A final `IsUnsafe` check runs on exported artifacts, `manifest.json`, and `summary.md` (before and after truncation). Any surviving secret or unredacted `"api_token"` causes the artifact or summary to be **omitted** with an entry in `omissions` (and unsafe manifest free-text fields to be redacted).

## Size Bounds (Defaults)

- Per-artifact cap: `256 KiB`
- Total bundle cap: `1 MiB`
- Log tail: `300` lines / `128 KiB`
- Console excerpt tail: `64 KiB`
- DB sample rows per table: `25`
- Diff cap: `64 KiB`
- Replay events cap: `200`
- Cell summary rows cap: `80`
- String / typed-input cap: `4096` bytes

## Failure Classification Taxonomy

Deterministic rule-based classification from observable signals:

- `panic` — panic or fatal runtime error in error text, log tail, or doctor checks
- `router_bug` — `router bug:` invariant violation in error text, log tail, or doctor checks
- `dead_app` — `ErrPaneDead`, `pane_dead=1`, exited process, or `outcome=dead` event
- `missing_fixture` — Jenkins HTTP 404 on job/fixture, `seed data present` doctor failure, or missing fixture error
- `assertion_failure` — `assertion failed`, failed `assert` event, or expected/actual mismatch
- `timeout` — `ErrTimeout`, `timed out`, `context deadline exceeded`, or `outcome=timeout` event
- `environment_error` — Jenkins unreachable, startup failure, HTTP 401/403/5xx
- `health_check_failure` — failed doctor check without a more specific cause
- `unknown` — fallback when no strong observable signal matches
