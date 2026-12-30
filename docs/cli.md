# jenktui-cli

`jenktui-cli` is the headless companion binary to JenkTui. It shares
`server.json`, `runs.db`, `src/version`, and `src/core` with the TUI so scripts
and agents can trigger Jenkins builds safely with machine-readable JSON output
and distinct exit codes.

## Build

`task build` builds both binaries with shared version metadata:

- `./jenktui` (TUI)
- `./jenktui-cli` (CLI)

## Configuration

`jenktui-cli` reads the same configuration and data directories as JenkTui:

- `server.json` (read-only, via `src/serverconfig`)
- `config.json` (read-only; only `last_server_id`, `jenkins_request_timeout_seconds`, and `no_db` are read, and missing `config.json` is not created)
- `runs.db` (shared SQLite store, scoped by server ID; not opened or created in no-database mode)

Server selection order:

1. `--server <id>`
2. The only configured server in `server.json`
3. `last_server_id` from `config.json`

### Running without a database

Database mode can be turned off (or forced back on) at three levels. Precedence,
highest wins:

1. **Flag:** `--no-db` (or `--no-db=true`) turns the database off; `--no-db=false` turns it back on.
2. **Environment variable:** `JENKTUI_NO_DB` parsed with `strconv.ParseBool` (e.g. `true`/`false`, `1`/`0`). An empty or unset value falls through to `config.json`; an invalid non-empty value fails with exit `1` (`config_error`).
3. **Config file:** `"no_db": true` in `config.json` (default `false`).

In no-database mode, `jenktui-cli` does not resolve or create the data
directory, does not create or modify `runs.db` (or WAL/SHM files), and omits
`intent_id` from successful `trigger` JSON output. `version` and `help` never
open a database in either mode.

## Commands

### `jenktui-cli trigger [flags] <job>`

Starts a Jenkins build (actor `human` by default; pass `--agent` to label as
actor `agent`). `<job>` may be a folder path such as
`DevTeam/Frontend/mobile-app` or a full/relative Jenkins job URL.

Flags (must precede `<job>`):

| Flag | Description |
| --- | --- |
| `--server <id>` | Server ID from `server.json` |
| `--param KEY=VALUE`, `-p KEY=VALUE` | Build parameter (repeatable) |
| `--timeout <duration>` | Request timeout (defaults to `jenkins_request_timeout_seconds` or `15s`), or wait timeout when `--wait` is set (e.g. `15s`, `2m`) |
| `--wait` | Poll Jenkins until the triggered build finishes; never aborts the build on timeout or interrupt |
| `--agent` | Label the triggered run with actor `agent` (defaults to `human`) |
| `--no-db` | Run without opening or writing `runs.db` (use `--no-db=false` to force DB on; overrides `JENKTUI_NO_DB` and `config.json` `no_db`) |
| `--json` | Emit JSON output (enabled by default) |

Runs are saved to `runs.db` as `trigger_intents` with `actor = "human"` (or
`"agent"` when `--agent` is passed) unless
no-database mode is active (in which case no database file is created or
modified and `intent_id` is omitted). An
open JenkTui TUI watches SQLite change tokens, tracks the queued build to
completion, and shows `--agent` runs with the `󰚩` agent icon in **My Runs**,
the Job page's `[1] builds` list, and the Build page header. Without
`--wait`, the CLI does not run a completion poll loop; with `--wait`, it polls
the queue item and build status read-only until completion, timeout, or
interrupt (`SIGINT`/`SIGTERM`), and never marks finished builds as seen by the
user.

### `jenktui-cli abort [flags] <job> <build>`

Stops a running Jenkins build via `src/core`'s `Abort` operation. `<job>` may be
a folder path or Jenkins job URL, and `<build>` is the positive integer build
number.

Flags (must precede `<job>`):

| Flag | Description |
| --- | --- |
| `--server <id>` | Server ID from `server.json` |
| `--timeout <duration>` | Request timeout (e.g. `15s`, `500ms`; defaults to `jenkins_request_timeout_seconds` or `15s`) |
| `--no-db` | Run without opening or writing `runs.db` (use `--no-db=false` to force DB on; overrides `JENKTUI_NO_DB` and `config.json` `no_db`) |
| `--json` | Emit JSON output (enabled by default) |

### `jenktui-cli log [flags] <job> <build>`

Inspects a build's console log without modifying Jenkins or `runs.db`. Exactly
one mode flag must be supplied; flags must precede `<job> <build>`. `<build>`
accepts a positive build number (with an optional leading `#`).

| Flag | Description |
| --- | --- |
| `--server <id>` | Server ID from `server.json` |
| `--timeout <duration>` | Request timeout (defaults to `jenkins_request_timeout_seconds` or `15s`) |
| `--no-db` | Accepted for consistency with other commands; `log` never opens `runs.db` in either mode |
| `--json` | Emit JSON output (enabled by default) |
| `--search <pattern>` | Search the full build log (literal substring by default) |
| `--regex` | Treat `--search` as a Go regular expression |
| `--ignore-case`, `-i` | Case-insensitive matching for `--search` |
| `--context <n>`, `-C <n>` | Context lines before and after each match (default `2`, range `0..20`) |
| `--max-matches <n>` | Maximum matches to return (default `100`, range `1..1000`) |
| `--failed-stage` | Name the failed stage(s) and return the failed stage's log |
| `--stage <name-or-id>` | Fetch log lines for a specific stage by ID or name |
| `--outside` | Fetch log lines outside any pipeline stage (`pre_stage`, `between_stages`, `post_stage`) |

Log fetching prefers Jenkins' node-annotated `/logText/progressiveHtml` endpoint
(`"source": "progressive_html"`) and falls back to plain `/consoleText` marker
scanning (`"source": "console_text"`) when HTML annotations are unavailable.

### `jenktui-cli version`

Prints shared build version metadata as JSON:

```json
{"ok":true,"version":"v1.0.0","commit":"abc1234","date":"2026-12-27T00:00:00Z","full":"v1.0.0 (abc1234) built 2026-12-27T00:00:00Z"}
```

### `jenktui-cli help`

Prints usage text to `stderr` and exits `0`.

## JSON output

Every command writes a single JSON object to `stdout`. Logs and help text are
never mixed into `stdout`.

### Trigger success (`exit 0`)

```json
{
  "ok": true,
  "status": "triggered",
  "server_id": "local",
  "job": "mobile-app",
  "job_url": "http://127.0.0.1:8080/job/DevTeam/job/Frontend/job/mobile-app/",
  "intent_id": "...",
  "queue_id": 42,
  "actor": "agent"
}
```

### Queued, receipt save failed (`exit 5`)

Jenkins accepted and queued the build, so `queue_id` is included. **Do not
trigger a second build.**

```json
{
  "ok": false,
  "status": "queued_save_failed",
  "server_id": "local",
  "job": "mobile-app",
  "intent_id": "...",
  "queue_id": 42,
  "actor": "agent",
  "error": {
    "code": "queued_save_failed",
    "message": "Jenkins queued the build (queue_id=42), but saving the receipt failed; do not trigger a second build: ..."
  }
}
```

### Timeout with unknown outcome (`exit 4`)

The request timed out while triggering. The saved trigger intent may remain in
the `prepared` state, and Jenkins may have queued the build. Check Jenkins
before retrying.

```json
{
  "ok": false,
  "status": "unknown",
  "server_id": "local",
  "job": "mobile-app",
  "intent_id": "...",
  "actor": "agent",
  "error": {
    "code": "trigger_timeout_unknown",
    "message": "trigger timed out with an unknown outcome; the build may have been queued on Jenkins, do not blindly retry: ..."
  }
}
```

### Trigger refused (`exit 3`)

```json
{
  "ok": false,
  "status": "refused",
  "server_id": "local",
  "job": "mobile-app",
  "intent_id": "...",
  "actor": "agent",
  "error": {
    "code": "trigger_refused",
    "message": "..."
  }
}
```

### Abort success (`exit 0`)

```json
{
  "ok": true,
  "status": "aborted",
  "server_id": "local",
  "job": "long-running-scan",
  "job_url": "http://127.0.0.1:8080/job/Ops/job/Monitoring/job/long-running-scan/",
  "build": "42"
}
```

### Build already finished (`exit 6`)

```json
{
  "ok": false,
  "status": "finished",
  "server_id": "local",
  "job": "smoke-tests",
  "job_url": "http://127.0.0.1:8080/job/QA/job/smoke-tests/",
  "build": "7",
  "error": {
    "code": "build_finished",
    "message": "build has already finished"
  }
}
```

### Build not found (`exit 7`)

```json
{
  "ok": false,
  "status": "not_found",
  "server_id": "local",
  "job": "smoke-tests",
  "job_url": "http://127.0.0.1:8080/job/QA/job/smoke-tests/",
  "build": "99999",
  "error": {
    "code": "build_not_found",
    "message": "build 99999 not found for job smoke-tests: 404"
  }
}
```

### Usage error (`exit 2`) / general error (`exit 1`)

```json
{
  "ok": false,
  "status": "usage_error",
  "error": {
    "code": "usage_error",
    "message": "..."
  }
}
```

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Success |
| `1` | General error (config, store, job lookup, or unexpected failure) |
| `2` | Usage error (invalid command, flag, parameter, timeout, or missing job/build) |
| `3` | Request refused by Jenkins (trigger or abort) |
| `4` | Timeout with unknown outcome (do not blindly retry) |
| `5` | Build queued on Jenkins, but saving the receipt failed (`queue_id` included) |
| `6` | Build already finished or nothing to stop |
| `7` | Build not found on Jenkins |
| `8` | Waited build finished with a failure result (`FAILURE`, `FAILED`, `UNSTABLE`) |
| `9` | Waited build was aborted (or its queue item was canceled before starting) |
| `10` | Wait timed out or was interrupted (Jenkins build was not aborted; JSON names running build or queue item) |
