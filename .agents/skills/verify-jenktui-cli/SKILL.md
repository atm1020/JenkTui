---
name: verify-jenktui-cli
description: Drive the real jenktui-cli headless binary against a private, disposable Docker Jenkins in an isolated $HOME via `jt cli` or `dev/verify-cli.sh` to verify JSON output, exit codes, `runs.db` trigger intents, and Jenkins builds. Use after changing `cmd/jenktui-cli/`, `src/cli/`, `src/core/`, `src/serverconfig/`, or `dev/jt/` CLI support, or whenever a CLI behavior claim needs live end-to-end evidence.
---

# Verify jenktui-cli

`jenktui-cli` is JenkTui's headless companion binary. Its user surface is CLI arguments, stdout JSON, stderr usage text, exit codes (`0`–`10`), `runs.db` rows, and Jenkins build state. Contract details live in [`docs/cli.md`](../../../docs/cli.md).

Drive it through `jt` (`dev/jt/`) so every run gets an isolated `$HOME`, clean environment (no leaked `XDG_*` or `JENKINS_*` variables), private `server.json`/`config.json` (mode `0600`), and persistent evidence under `dist/verify/<RUN>/`.

Build the helper once per session from the repo root:

```bash
go build -o dist/bin/jt ./dev/jt && J=dist/bin/jt
```

For the full automated pass (private Jenkins lifecycle, seeding, assertions, evidence, cleanup), run:

```bash
./dev/verify-cli.sh
```

## Launch

Prerequisites: `docker`, `go`, `jq`, `curl`, `python3`, and the local image `docker-jenkins-lts:latest` (build if missing: `docker build -t docker-jenkins-lts:latest dev/docker`).

Start a **private, disposable** Jenkins container on a free loopback port with no shared volumes. Reserve exclusive per-run state/evidence directories and fail on any collision so preexisting `jt` state or evidence is never deleted or overwritten. Never reuse a shared or developer container (`jenkins-lts`, `jenkins-tls`, etc.):

```bash
RUN="cli-proof-$(date -u +%Y%m%d-%H%M%S)-$$"
STATE_ROOT="${JT_STATE_ROOT:-${TMPDIR:-/tmp}/jenktui-verify}"
EVID_ROOT="${JT_EVIDENCE_ROOT:-$PWD/dist/verify}"
EVID="$EVID_ROOT/$RUN"
CONTAINER="jenktui-cli-verify-$RUN"

mkdir -p "$STATE_ROOT" "$EVID_ROOT"
mkdir -m 0700 "$STATE_ROOT/$RUN"   # fails if state for RUN already exists
mkdir "$EVID"                      # fails if evidence for RUN already exists
docker container inspect "$CONTAINER" >/dev/null 2>&1 && { echo "container $CONTAINER already exists" >&2; exit 1; }

PORT=$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')
export JT_JENKINS_URL="http://127.0.0.1:$PORT"
export JT_JENKINS_USER=admin
export JT_JENKINS_TOKEN=admin

docker run -d --rm --name "$CONTAINER" \
  -p "127.0.0.1:${PORT}:8080" \
  -e "JAVA_OPTS=-Djenkins.install.runSetupWizard=false" \
  -e "JENKINS_ADMIN_ID=admin" \
  -e "JENKINS_ADMIN_PASSWORD=admin" \
  docker-jenkins-lts:latest
```

Wait until authenticated Jenkins answers HTTP 200 (first boot takes ~15–60s), then seed `QA` jobs:

```bash
until curl -fsS -u admin:admin "$JT_JENKINS_URL/api/json" >/dev/null; do sleep 2; done
go run ./dev/seed -url "$JT_JENKINS_URL" -user admin -pass admin -only QA jobs
```

Ready means Jenkins answers HTTP 200 and `QA/smoke-tests` and `QA/integration-suite` exist. `jt cli "$RUN" ...` builds `./cmd/jenktui-cli` into `$JT_STATE_ROOT/$RUN/jenktui-cli` on first call and prepares isolated config automatically; no TUI process is required.

Teardown is in [Cleanup](#cleanup).

## Doctor

Run before driving a manual recipe. All checks are read-only against Jenkins:

```bash
curl -fsS -u admin:admin "$JT_JENKINS_URL/api/json" >/dev/null && echo "ok   jenkins auth"
$J jenkins "$RUN" '/job/QA/job/smoke-tests/api/json?tree=nextBuildNumber'
$J jenkins "$RUN" '/job/QA/job/integration-suite/api/json?tree=nextBuildNumber'
$J cli "$RUN" version | jq -e '.ok == true and (.version | length > 0)'
```

If any check fails, stop and fix the container or seed state before driving a feature recipe.

## Drive

| Command | Use |
|---|---|
| `$J cli RUN ARG...` | Run isolated `jenktui-cli` and preserve raw stdout JSON, stderr, and exact exit code (`0`–`10`) |
| `$J jenkins RUN PATH` | Read-only GET against the private Jenkins instance |
| `$J db RUN SQL` | Read-only SQLite query against the RUN's `runs.db` (copied to `transcript.log`) |
| `$J note RUN 'text'` | Append a timestamped note to `dist/verify/<RUN>/transcript.log` |
| `$J down RUN` | Back up `runs.db` and logs into evidence, then delete isolated state and `server.json` |

Keep `JT_JENKINS_URL`, `JT_JENKINS_USER`, and `JT_JENKINS_TOKEN` exported for the whole session because `jt jenkins` reads the current environment.

Follow the recipes in [`features/`](features/README.md). Each file lists every entry point and the exact assertions to run.

## Evidence

Evidence survives teardown in `dist/verify/<RUN>/` (override with `JT_EVIDENCE_ROOT`):

- `commit.txt`: tested `git rev-parse HEAD`, `git describe --always --dirty`, and `git status --short`
- `build.txt`: written by `jt`
- `transcript.log`: every `jt cli` command, exit code, stdout/stderr, and `jt db` output
- `runs.db`: consistent SQLite backup written by `jt down`
- Per-command files saved by the script or recipe: `<label>.json`, `<label>.stderr`, `<label>.exit`, `jenkins-*.json`, `db-*.txt`, `summary.txt`

Proof standards:

- Drive the real `jenktui-cli` binary against real private Docker Jenkins.
- Capture command stdout, stderr, exit code, and `commit.txt`.
- Verify every mutation in **two** read-only views: `runs.db` (`trigger_intents`, `completion_outbox`) via `$J db` and Jenkins build state via `$J jenkins`.
- Confirm `server.json` is never copied into `dist/verify/<RUN>/`.

## Cleanup

Tear down only the run state and container created by this session, including after failed attempts:

```bash
$J down "$RUN"
docker rm -f "$CONTAINER"
```

After cleanup, verify that `dist/verify/<RUN>/` still contains the proof files (`commit.txt`, `transcript.log`, `runs.db`, saved JSON/DB outputs) and that `server.json` is absent. Confirm `$J list` does not show `$RUN` and `docker ps` does not show `$CONTAINER`.

## Helpers

- `dist/bin/jt` (`dev/jt/`): isolated CLI runner, read-only SQLite query helper, Jenkins HTTP helper, and safe cleanup. Run `$J cli --help` for details.
- `dev/verify-cli.sh`: executable end-to-end runner that creates a private Docker Jenkins on a free loopback port, seeds `QA` jobs, `DevTeam/Backend/flaky-tests`, a disposable `QA/abort-sleep` freestyle job, plus a private failing pipeline (`QA/cli-failing-build`), checks `version`, `usage_error` (exit `2`), `job_lookup_failed` (exit `1`), plain and parameterized `trigger` (exit `0`), `trigger --wait` passing (exit `0`, `result: "SUCCESS"`) and failing (exit `8`, `result: "FAILURE"`), `abort` running (exit `0`, Jenkins `ABORTED`), `abort` finished (exit `6`), `abort` unknown (exit `7`), `log` (`--search`, `--failed-stage`, `--stage`, `--outside`, `no_failed_stage`, and usage error), `runs.db`, Jenkins builds, and no-database mode (`--no-db`, `JENKTUI_NO_DB`, `no_db` creating no `runs.db` or data dir) for `trigger`, `trigger --wait`, `abort`, and `log`, cleans up on `EXIT`, and verifies retained evidence. Configurable via `RUN_ID`, `CONTAINER_NAME`, `JENKINS_IMAGE`, `JENKINS_PORT`, `JT_EVIDENCE_ROOT`, and `JT_STATE_ROOT`.
