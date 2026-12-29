# Abort a build

`jenktui-cli abort` stops a running Jenkins build through `src/core`'s `Abort` operation, prints a single JSON object to stdout, and distinguishes running stop success (`0`), already-finished builds (`6`), and unknown builds (`7`).

## Sub-features

- `abort-running` stops an in-progress build (`building: true`), exits `0` with `ok: true` and `status: "aborted"`, and leaves Jenkins reporting `building: false` and `result: "ABORTED"`.
- `abort-finished` returns exit `6` with `status: "finished"` and `error.code: "build_finished"` when the target build is already finished or has nothing to stop.
- `abort-unknown` returns exit `7` with `status: "not_found"` and `error.code: "build_not_found"` when Jenkins returns `404` for the build number.
- `abort-usage` returns exit `2` with `status: "usage_error"` when `<job>` or `<build>` is missing, malformed, or non-positive.
- `abort-no-db` honors `--no-db`, `JENKTUI_NO_DB`, and `no_db`: the build is stopped (exit `0`) and no `runs.db` or data directory is created.
- `abort-fault-codes` returns exit `3` (`abort_refused`), exit `4` (`abort_timeout_unknown`), and exit `1` (`job_lookup_failed` / `build_lookup_failed`).

## How to get to it (user POV)

- Run `jenktui-cli abort <job> <build>` with a folder path (e.g. `QA/abort-sleep`) or job URL and a positive integer build number.
- Run `jenktui-cli abort --server <id> --timeout <duration> --json <job> <build>` (flags precede `<job>`).
- Add `--no-db`, set `JENKTUI_NO_DB=1`, or set `"no_db": true` in `config.json` to run without a database.

## Driving it with jt

Preconditions:

- Private Docker Jenkins is running on `$JT_JENKINS_URL` with `QA` jobs seeded and a disposable freestyle job `QA/abort-sleep` (`echo 'waiting to be aborted'; sleep 300`).
- `J=dist/bin/jt`, `RUN` is a fresh slug, and `EVID="dist/verify/$RUN"`.
- Doctor checks in [SKILL.md](../SKILL.md#doctor) pass.

- **Usage error.** Omit `<build>`. Run `$J cli "$RUN" abort QA/abort-sleep >"$EVID/abort-usage-error.json" 2>"$EVID/abort-usage-error.stderr"; echo $? >"$EVID/abort-usage-error.exit"`. Exit is `2`, stderr is empty, and JSON matches `.ok == false and .status == "usage_error" and .error.code == "usage_error"`.
- **Start a running build.** Trigger `QA/abort-sleep` with `$J cli "$RUN" trigger QA/abort-sleep` (exit `0`), then poll `$J jenkins "$RUN" '/job/QA/job/abort-sleep/api/json?tree=builds[number,queueId,result,building]'` until the build shows `building == true` and record its number as `$ABORT_BUILD`.
- **Abort running build.** Run `$J cli "$RUN" abort QA/abort-sleep "$ABORT_BUILD" >"$EVID/abort-running.json" 2>"$EVID/abort-running.stderr"; echo $? >"$EVID/abort-running.exit"`. Exit is `0`, stderr is empty, and JSON matches `.ok == true and .status == "aborted" and .server_id == "local" and .build == "$ABORT_BUILD"`.
- **Confirm Jenkins stopped.** Poll `$J jenkins "$RUN" "/job/QA/job/abort-sleep/${ABORT_BUILD}/api/json?tree=number,building,result" >"$EVID/jenkins-abort-stopped.json"` until `.number == $ABORT_BUILD and .building == false and .result == "ABORTED"`.
- **Abort finished build.** Run `$J cli "$RUN" abort QA/abort-sleep "$ABORT_BUILD" >"$EVID/abort-finished.json" 2>"$EVID/abort-finished.stderr"; echo $? >"$EVID/abort-finished.exit"`. Exit is `6`, stderr is empty, and JSON matches `.ok == false and .status == "finished" and .error.code == "build_finished"`.
- **Abort unknown build.** Run `$J cli "$RUN" abort QA/abort-sleep 99999 >"$EVID/abort-unknown.json" 2>"$EVID/abort-unknown.stderr"; echo $? >"$EVID/abort-unknown.exit"`. Exit is `7`, stderr is empty, and JSON matches `.ok == false and .status == "not_found" and .error.code == "build_not_found"`.

## Gotchas

- Flags must precede `<job>` and `<build>`.
- Wait for Jenkins to report `building == true` before calling `abort`; calling it immediately after `trigger` while the build is still queued returns exit `7` (`build_not_found`).
- After `POST .../stop` returns `200`, Jenkins may take a second or two to flip `building` to `false` and set `result` to `ABORTED`; poll before running the finished-build check.
- `abort-fault-codes` (exits `3` refused, `4` stop timeout, non-404 `build_lookup_failed`) are covered by `go test -race ./src/cli ./src/core`.
