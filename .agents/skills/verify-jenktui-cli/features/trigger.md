# Trigger a build

`jenktui-cli trigger` starts a Jenkins build (actor `human` by default, or `agent` with `--agent`), prints a single JSON object to stdout, exits with a distinct status code, and records a durable `trigger_intents` row in `runs.db` without polling completions or marking builds seen.

## Sub-features

- `trigger-plain` triggers an unparameterized pipeline job (`QA/smoke-tests`) and returns `ok: true`, `status: "triggered"`, `actor: "human"` (or `actor: "agent"` with `--agent`), `intent_id`, and `queue_id`.
- `trigger-params` triggers a parameterized job (`QA/integration-suite`) with repeatable `--param` / `-p` flags (and `--agent` when labelled as an agent run) and delivers those parameter values to Jenkins.
- `trigger-wait-pass` waits for a passing build (`QA/smoke-tests`) and exits `0` with `status: "completed"`, `build_number`, `build_url`, and `result: "SUCCESS"`.
- `trigger-wait-fail` waits for a failing build (`DevTeam/Backend/flaky-tests`) and exits `8` with `status: "failed"`, `build_number`, `build_url`, `result: "FAILURE"`, and `error.code: "build_failed"`.
- `trigger-wait-abort-timeout` defines exit `9` (`aborted`) and exit `10` (`timeout` / `interrupted`, build not aborted, JSON names running build or `queue_id`).
- `trigger-missing` fails with exit `1` and `error.code: "job_lookup_failed"` for a nonexistent job.
- `trigger-usage` fails with exit `2` and `status: "usage_error"` when `<job>` or required flag values are missing or malformed.
- `trigger-store` persists `trigger_intents` with `server_id='local'`, `actor='human'` (or `'agent'` with `--agent`), `state='accepted'`, and matching `queue_id`, while leaving `completion_outbox` empty (`0` rows).
- `trigger-wait-no-db` runs `trigger --wait` in no-database mode: the wait completes with `status: "completed"` and no `intent_id`, and no `runs.db` or data directory is created.
- `trigger-no-db` runs without creating or modifying `runs.db` or the data directory via `--no-db` flag (highest priority), `JENKTUI_NO_DB` env var, or `config.json` `"no_db": true`, omitting `intent_id` from stdout JSON while still queuing the Jenkins build.
- `trigger-fault-codes` defines exit codes `3` (`refused`), `4` (`unknown` timeout, intent left `prepared`), and `5` (`queued_save_failed`, `queue_id` included) in [`docs/cli.md`](../../../../docs/cli.md).

## How to get to it (user POV)

- Run `jenktui-cli trigger <job>` with a folder path (e.g. `QA/smoke-tests`) or job URL.
- Run `jenktui-cli trigger --param KEY=VALUE -p KEY=VALUE <job>` (flags precede `<job>`).
- Run `jenktui-cli trigger --wait [--timeout <duration>] <job>`.
- Run `jenktui-cli trigger --server <id> --timeout <duration> --no-db --json <job>`.
- Set `JENKTUI_NO_DB=true` (or `1`) or add `"no_db": true` in `config.json`.

## Driving it with jt

Preconditions:

- Private Docker Jenkins is running on `$JT_JENKINS_URL` with `QA` jobs seeded (`QA/smoke-tests` and `QA/integration-suite`).
- `J=dist/bin/jt`, `RUN` is a fresh slug (e.g. `cli-proof`), and `EVID="dist/verify/$RUN"`.
- Doctor checks in [SKILL.md](../SKILL.md#doctor) pass.
- Record the tested commit: `git rev-parse HEAD > "$EVID/commit.txt"` (using the exclusive `$EVID` reserved in [SKILL.md](../SKILL.md#launch)).

- **Usage error.** Omit `<job>`. Run `$J cli "$RUN" trigger >"$EVID/usage-error.json" 2>"$EVID/usage-error.stderr"; echo $? >"$EVID/usage-error.exit"`. Exit is `2`, stderr is empty, and JSON matches `.ok == false and .status == "usage_error" and .error.code == "usage_error"`.
- **Missing job.** Trigger a nonexistent job. Run `$J cli "$RUN" trigger QA/does-not-exist >"$EVID/missing-job.json" 2>"$EVID/missing-job.stderr"; echo $? >"$EVID/missing-job.exit"`. Exit is `1`, stderr is empty, and JSON matches `.ok == false and .status == "error" and .error.code == "job_lookup_failed"`.
- **Plain trigger.** Record baseline `BASE_PLAIN=$($J jenkins "$RUN" '/job/QA/job/smoke-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')`, then run `$J cli "$RUN" trigger QA/smoke-tests >"$EVID/trigger-plain.json" 2>"$EVID/trigger-plain.stderr"; echo $? >"$EVID/trigger-plain.exit"`. Exit is `0`, JSON has `ok: true`, `status: "triggered"`, `server_id: "local"`, `actor: "human"`, `queue_id > 0`, and non-empty `intent_id` and `job_url`.
- **Parameterized trigger (`--agent`).** Record baseline `BASE_PARAMS=$($J jenkins "$RUN" '/job/QA/job/integration-suite/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')`, then run `$J cli "$RUN" trigger --agent --param BROWSER=firefox --param HEADLESS=true QA/integration-suite >"$EVID/trigger-params.json" 2>"$EVID/trigger-params.stderr"; echo $? >"$EVID/trigger-params.exit"`. Exit is `0` with `actor: "agent"` and the same success fields.
- **Wait for passing build.** Record baseline `BASE_WP=$($J jenkins "$RUN" '/job/QA/job/smoke-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')`, then run `$J cli "$RUN" trigger --wait --agent --timeout 60s QA/smoke-tests >"$EVID/trigger-wait-pass.json" 2>"$EVID/trigger-wait-pass.stderr"; echo $? >"$EVID/trigger-wait-pass.exit"`. Exit is `0`, JSON has `ok: true`, `status: "completed"`, `actor: "agent"`, `build_number >= BASE_WP`, non-empty `build_url`, and `result: "SUCCESS"`.
- **Wait for failing build.** Record baseline `BASE_WF=$($J jenkins "$RUN" '/job/DevTeam/job/Backend/job/flaky-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')`, then run `$J cli "$RUN" trigger --wait --timeout 60s DevTeam/Backend/flaky-tests >"$EVID/trigger-wait-fail.json" 2>"$EVID/trigger-wait-fail.stderr"; echo $? >"$EVID/trigger-wait-fail.exit"`. Exit is `8`, JSON has `ok: false`, `status: "failed"`, `actor: "human"`, `build_number >= BASE_WF`, non-empty `build_url`, `result: "FAILURE"`, and `error.code: "build_failed"`.
- **Verify `runs.db`.** Run `$J db "$RUN" "SELECT intent_id, server_id, queue_id, state, actor, baseline_build FROM trigger_intents ORDER BY created_at" >"$EVID/db-trigger-intents.txt"` and `$J db "$RUN" "SELECT count(*) AS count FROM completion_outbox" >"$EVID/db-completion-outbox.txt"`. Assert the exact persisted row `(intent_id, server_id, queue_id, state="accepted", actor)` matching each JSON receipt and strict zero outbox count (missing/empty/non-zero result fails):
  ```bash
  for f in "$EVID/trigger-plain.json" "$EVID/trigger-params.json"; do
    ID=$(jq -r '.intent_id' "$f"); SRV=$(jq -r '.server_id' "$f"); Q=$(jq -r '.queue_id' "$f"); AC=$(jq -r '.actor' "$f")
    awk -v id="$ID" -v srv="$SRV" -v q="$Q" -v ac="$AC" \
      'NR>=3 && NF>=5 && $1==id && $2==srv && $3==q && $4=="accepted" && $5==ac {n++} END{exit (n==1?0:1)}' \
      "$EVID/db-trigger-intents.txt"
  done
  awk 'BEGIN{s=0;b=0;v=""} NR==3 && NF==1 && $1~/^[0-9]+$/ {s++;v=$1} NR==3 && !(NF==1 && $1~/^[0-9]+$/){b=1} NR>3 && NF>0 {b=1} END{exit (s==1 && !b && v=="0"?0:1)}' \
    "$EVID/db-completion-outbox.txt"
  ```
- **Verify Jenkins builds.** Poll `$J jenkins "$RUN" '/job/QA/job/smoke-tests/api/json?tree=builds[number,queueId,result,building]' >"$EVID/jenkins-plain.json"` until `.builds | any(.queueId == Q_PLAIN and .number >= BASE_PLAIN)`. Poll `$J jenkins "$RUN" '/job/QA/job/integration-suite/api/json?tree=builds[number,queueId,result,building,actions[parameters[name,value]]]' >"$EVID/jenkins-params.json"` until the matching build appears and verify `BROWSER == "firefox"` and `HEADLESS == "true"`.
- **No-database mode.** `./dev/verify-cli.sh` exercises `--no-db` (no config), `JENKTUI_NO_DB=1` (overriding `"no_db": false`), and `"no_db": true` in a fresh isolated `HOME`, asserting `exit 0`, `ok: true`, `queue_id > 0`, absent `intent_id`, no `runs.db*` or data directory created, and matching builds on Jenkins (`trigger-nodb-{flag,env,config}.json`, `jenkins-nodb.json`, `nodb-check.txt`).
- **Clean up and verify retention.** Run `$J down "$RUN"` and `docker rm -f "$CONTAINER"`. Confirm `$EVID` still contains `commit.txt`, `transcript.log`, `runs.db`, `trigger-plain.json`, `trigger-params.json`, `trigger-nodb-flag.json`, `trigger-nodb-env.json`, `trigger-nodb-config.json`, `db-trigger-intents.txt`, `db-completion-outbox.txt`, `jenkins-plain.json`, `jenkins-params.json`, `jenkins-nodb.json`, `nodb-check.txt`, and no `server.json`.

## Gotchas

- Flags must precede `<job>`; putting `--param` after `<job>` causes Go's `flag` parser to ignore it as a positional argument.
- Without a running TUI, `trigger_intents.state` stays `accepted` (not `resolved`) because `jenktui-cli` has no completion poll loop.
- Do not assert `completion_outbox` is populated by the CLI; `0` rows proves the CLI never marks builds as seen.
- `trigger-fault-codes` (exits `3`, `4`, `5`) are not forced against healthy Jenkins; verify them via `go test -race ./src/cli ./src/core`.
- Use `jt cli` rather than calling `./jenktui-cli` directly so host `XDG_*` and `JENKINS_*` variables cannot leak.
