# jenktui-cli verification map

Maintained source for verifying the user-facing behavior of `jenktui-cli`. Read this index before driving the CLI, then follow the matching feature recipe. Commands assume repo root with `J=dist/bin/jt` (built via `go build -o dist/bin/jt ./dev/jt`).

## Baseline preconditions

- A private, disposable Docker Jenkins container (`docker-jenkins-lts:latest`, `--rm`, no shared volumes) answers HTTP 200 on `127.0.0.1:$PORT` as `admin`/`admin`.
- `QA` seed jobs (`QA/smoke-tests`, `QA/integration-suite`) and `DevTeam/Backend/flaky-tests` are loaded via `go run ./dev/seed -url "$JT_JENKINS_URL" -user admin -pass admin -only QA jobs` and `-only flaky-tests jobs`.
- `JT_JENKINS_URL`, `JT_JENKINS_USER`, and `JT_JENKINS_TOKEN` are exported for the session.
- `$J cli "$RUN" version` exits `0` with valid JSON `ok: true`.
- Never drive a shared or developer Jenkins container, and never touch `~/.config/JenkTui`.

## Driving conventions

- Run every CLI invocation through `$J cli "$RUN" ...` so `HOME` is isolated and no host `XDG_*` or `JENKINS_*` env vars leak.
- Preserve exact exit codes (`$?`) alongside raw stdout JSON and stderr.
- Query `runs.db` read-only with `$J db "$RUN" '...'` and Jenkins state with `$J jenkins "$RUN" '/...'`.
- Treat flags and job paths as literal; in `jenktui-cli trigger`, flags must precede `<job>`.
- Clean up with `$J down "$RUN"` and `docker rm -f "$CONTAINER"` after every run, including failures.

## Proof and skip reporting

- Capture tested commit (`git rev-parse HEAD`) in `dist/verify/<RUN>/commit.txt`.
- Every CLI check captures stdout JSON, stderr, and exit code.
- Mutation proofs include both `runs.db` (`trigger_intents` and `completion_outbox`) and Jenkins build state (`queueId`, build number, parameters).
- If an exit path requires a synthetic transport/store fault (e.g. HTTP refusal `3`, timeout `4`, queued-save-failed `5`), state explicitly that it is covered by unit/contract tests rather than live Jenkins.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the user-visible behavior, followed by exactly four H2 sections in order:

1. `Sub-features` — short IDs, one line per behavior.
2. `How to get to it (user POV)` — every CLI entry point.
3. `Driving it with jt` — `Preconditions:` followed by labeled bullets pairing user action, exact command, and observable result.
4. `Gotchas` — traps that waste or invalidate a verification run.

## Features

- [Trigger a build](./trigger.md) covers plain trigger, parameterized trigger, `trigger --wait` (pass/fail/abort/timeout), no-database mode (`--no-db`, `JENKTUI_NO_DB`, `no_db`), missing-job lookup error, usage error, `runs.db` `trigger_intents`/`completion_outbox`, and Jenkins build state.
- [Abort a build](./abort.md) covers aborting a running build (exit `0`, Jenkins `ABORTED`), already-finished build (exit `6`), unknown build (exit `7`), and usage error (exit `2`).
- [Find failures in logs](./log.md) covers log search with context, failed-stage naming and log fetch, named stage fetch, outside-stage fetch, and failing-build error paths.
- [Version and help](./version-and-help.md) covers `version`/`--version`/`-v`, `help`/`--help`/`-h`, and unknown/missing subcommand errors.
