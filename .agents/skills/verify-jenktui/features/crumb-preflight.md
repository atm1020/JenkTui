# API-token trigger and replay preflight

Trigger, replay, and build cancellation use the canonical
`/crumbIssuer/api/json` preflight URL (`Requester.SetCrumb`). An unavailable
issuer may return HTML 404 without preventing an API-token write. Existing HTML
error diagnostics remain available for genuine JSON-response failures. (Active
Choices `BuildForm.Resolve` is an explicit exception: it uses the HTML build
form's embedded crumb and session cookie instead of `SetCrumb`.)

## Sub-features

- `crumb-url`: request `/crumbIssuer/api/json` once, including under a Jenkins context path.
- `crumb-token`: API-token auth reaches the preflight and the subsequent write.
- `crumb-unavailable`: a non-200 issuer response without an `X-Error` header permits a crumbless write; transport errors, responses carrying `X-Error`, and invalid HTTP 200 JSON still fail.
- `crumb-trigger-replay`: successful writes create Jenkins builds and tracked intents.

## How to get to it (user POV)

Trigger with `ctrl+b` from a job, build, or My Runs row. Replay with `r` from each of those entry points, then `r` again after the script loads.

## Driving it with jt

Preconditions: follow `SKILL.md`; provision a disposable API token through local Jenkins administration and export it as `JT_JENKINS_TOKEN` without printing it. Use an isolated RUN per server. Seed data must exist. Repeat against LTS on port 8080 (and Jenkins 2.479.3 on port 8081 using `JT_JENKINS_URL` once its Docker plugins are pinned).

- **Strict-routing regressions:** run `go test ./src/ui/buildaction ./src/ui/components/scriptview`. The API-token tests require the exact crumb URL and assert one write, for both a valid crumb and HTML 404. Run the dependency's `TestAPITokenTriggerAndReplayCrumbPreflight` for context-path coverage. Docker success alone cannot prove canonical routing: some Jenkins versions accept duplicated `/api/json` segments.
- **Start:** `$J up RUN && $J doctor RUN`. Record Jenkins version and API-token auth (not its value) with `$J note`.
- **Trigger entry points:** follow the non-parameterized job/build/My Runs steps in [trigger-and-my-runs.md](trigger-and-my-runs.md) (wait for `Started by:` on the Build page before `C-b`). Snap before confirmation and after the success toast. Verify each intent resolves to its Jenkins queue/build. Repeat the three entry points with `deploy-service` and verify its `ENVIRONMENT` parameter reaches Jenkins.
- **Replay entry points:** open the selected completed build's script from the job page, build page, and My Runs. After each `r`, wait for `╭─ replay ─ .*mainScript\.groovy` **and** `[0-9]+ lines?` before the second `r` (`mainScript.groovy` paints immediately while loading, and keys are dropped until loading finishes). Snap before submission and after `Build triggered, polling started`. Verify the new Jenkins build has `Replayed #N` in its cause and that its queue-less intent resolves in `runs.db`.
- **Diagnostics non-regression:** follow [error-details.md](error-details.md) using a disposable deleted build; verify HTTP 404, the sensitive-data warning, and the copy action without rendering HTML. Clipboard dispatch bytes are also covered by `go test ./src/ui/components/dialogs/errorpage`.
- **Cleanup:** `$J doctor RUN && $J down RUN` after every attempt. Revoke only the disposable token, unset `JT_JENKINS_TOKEN`, and remove only disposable diagnostic jobs. Preserve `dist/verify/RUN/` as evidence without credentials.

Verified 2026-11-20 with published gojenkins `.15` on Docker Jenkins 2.568.2 (`dist/verify/crumb-token-lts/`, `crumb-html-lts/`) and re-verified 2026-12-21 with `gojenkins v1.2.0-jenktui.16` on Docker Jenkins 2.580.3 (`dist/verify/maint-crumb/`, disposable API token revoked after teardown; `go test ./src/ui/buildaction ./src/ui/components/scriptview ./src/ui/components/dialogs/errorpage` passed). The 2.479.3 build remains blocked because unpinned plugins in `dev/docker/plugins.txt` require newer core; see `dist/verify/crumb-token-2479/docker-build.log`. This is not evidence of older-version live compatibility.

## Gotchas

- `JT_JENKINS_TOKEN` defaults to the local account password, not a generated API token. Set it explicitly for this recipe; keep the same environment for `up`, `doctor`, and Jenkins probes.
- Match test paths exactly. Prefix matches accept the malformed `/crumbIssuer/api/json/api/json` URL and hide this regression.
- Successful replay returns HTML after its redirect; that response is not a JSON-decoding failure.

## Automated E2E scenario

`crumb-preflight-flows` (suite `full`, [`dev/e2e/crumb_preflight_scenario.go`](../../../../dev/e2e/crumb_preflight_scenario.go)) covers `crumb-preflight/trigger-from-job` (normal issuer returning HTTP 200) and `crumb-preflight/replay-from-job` (synthetic unavailable HTML 404 issuer) through `FaultProxy`, recording only non-sensitive metadata (`Method`, `Path`, `Status`, `HasAuthHeader`, `HasCrumbHeader`; no tokens, headers, or bodies). It asserts exactly one `/crumbIssuer/api/json` GET (rejecting `/crumbIssuer/api/json/api/json`) preceding the write POST, exact write path suffixes (`/build` and `/replay/run`), crumb presence on normal trigger POST `/build`, crumbless replay POST `/replay/run`, build completion on Jenkins, and 2 persisted `trigger_intents` rows. The `*-from-build` and `*-from-my-runs` entry points remain gaps. Run with `task test:e2e -- -scenario crumb-preflight-flows`.
