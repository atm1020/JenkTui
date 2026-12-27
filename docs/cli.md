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
- `config.json` (read-only; only `last_server_id` and `jenkins_request_timeout_seconds` are read, and missing `config.json` is not created)
- `runs.db` (shared SQLite store, scoped by server ID)

Server selection order:

1. `--server <id>`
2. The only configured server in `server.json`
3. `last_server_id` from `config.json`

## Commands

### `jenktui-cli trigger [flags] <job>`

Starts a Jenkins build with actor label `agent`. `<job>` may be a folder path
such as `DevTeam/Frontend/mobile-app` or a full/relative Jenkins job URL.

Flags (must precede `<job>`):

| Flag | Description |
| --- | --- |
| `--server <id>` | Server ID from `server.json` |
| `--param KEY=VALUE`, `-p KEY=VALUE` | Build parameter (repeatable) |
| `--timeout <duration>` | Request timeout (e.g. `15s`, `500ms`; defaults to `jenkins_request_timeout_seconds` or `15s`) |
| `--json` | Emit JSON output (enabled by default) |

Runs are saved to `runs.db` as `trigger_intents` with `actor = "agent"`. An
open JenkTui TUI watches SQLite change tokens, tracks the queued build to
completion, and shows it in **My Runs** with the `agent` label. The CLI does
not run a completion poll loop and never marks finished builds as seen by the
user.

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
| `2` | Usage error (invalid command, flag, parameter, timeout, or missing job) |
| `3` | Trigger refused by Jenkins |
| `4` | Timeout with unknown trigger outcome (do not blindly retry) |
| `5` | Build queued on Jenkins, but saving the receipt failed (`queue_id` included) |
