# Find failures in logs

`jenktui-cli log` searches a build's console log with surrounding context, names and fetches the failed stage's log, fetches a named stage's log, and fetches lines outside any pipeline stage, emitting a single JSON object to stdout without modifying Jenkins or `runs.db`.

## Sub-features

- `log-search` — literal or `--regex` search with `-i`/`--ignore-case`, `-C`/`--context`, and `--max-matches`, returning matching lines, context, and stage metadata.
- `log-failed-stage` — names the failed stage (and all `failed_stages`) and returns its log lines with 1-based line numbers.
- `log-stage` — fetches log lines for a stage selected by ID or name (case-insensitive fallback).
- `log-outside` — fetches lines outside any stage grouped into `pre_stage`, `between_stages`, and `post_stage`.
- `log-no-db` — runs in no-database mode (`--no-db`, `JENKTUI_NO_DB`, `no_db`) like every other command; `log` never opens `runs.db`, so no database or data directory is created in either mode.
- `log-errors` — missing/conflicting mode flags exit `2` (`usage_error`); no failed stage exits `1` (`no_failed_stage`).

## How to get to it (user POV)

- Run `jenktui-cli log --search <pattern> [-C N] [-i] [--regex] [--max-matches N] <job> <build>`.
- Run `jenktui-cli log --failed-stage <job> <build>`.
- Run `jenktui-cli log --stage <name-or-id> <job> <build>`.
- Run `jenktui-cli log --outside <job> <build>`.
- Flags precede `<job> <build>`. Optional `--server <id>`, `--timeout <duration>`, `--json`.

## Driving it with jt

Preconditions:
- Private disposable Jenkins container is running with `QA` seed jobs and a completed failing pipeline build `QA/cli-failing-build #<N>` (created automatically by `dev/verify-cli.sh`).
- `QA/smoke-tests #<M>` has completed with `SUCCESS`.

- **Search failure lines.** Run `$J cli "$RUN" log --search "FAILURE:" -C 1 QA/cli-failing-build "$N"`. Exit is `0`, `mode == "search"`, `match_count >= 2`, `matches[0].stage_name == "Test"`, and `before`/`after` each have 1 line.
- **Failed stage log.** Run `$J cli "$RUN" log --failed-stage QA/cli-failing-build "$N"`. Exit is `0`, `mode == "failed_stage"`, `stage.name == "Test"`, `failed_stages` is non-empty, lines contain `FAILURE: TestUserAuth`, and lines do not contain `prepare ok`.
- **Named stage log.** Run `$J cli "$RUN" log --stage Prepare QA/cli-failing-build "$N"`. Exit is `0`, `mode == "stage"`, `stage.name == "Prepare"`, and lines contain `prepare ok`.
- **Outside-stage lines.** Run `$J cli "$RUN" log --outside QA/cli-failing-build "$N"`. Exit is `0`, `mode == "outside"`, `outside_lines > 0`, and `regions` contains `pre_stage` and `post_stage` (with `Finished: FAILURE`).
- **Passing build has no failed stage.** Run `$J cli "$RUN" log --failed-stage QA/smoke-tests "$M"`. Exit is `1`, `ok == false`, and `error.code == "no_failed_stage"`.
- **Missing mode flag.** Run `$J cli "$RUN" log QA/cli-failing-build "$N"`. Exit is `2`, `ok == false`, and `error.code == "usage_error"`.

## Gotchas

- `jenktui-cli log` is read-only and does not open or modify `runs.db`.
- Jenkins `progressiveHtml` provides exact node-level stage attribution (`"source": "progressive_html"`); builds without HTML annotations fall back to `/consoleText` marker scanning (`"source": "console_text"`).
- Wait for the failing build to finish (`building == false` and `result == "FAILURE"`) before asserting on `post_stage` (`Finished: FAILURE`) or `failed_stages`.
