#!/usr/bin/env bash
set -euo pipefail

# End-to-end verification script for jenktui-cli against a private, disposable
# Docker Jenkins instance using the isolated `jt cli` helper.
#
# Never touches shared Jenkins containers or the developer's ~/.config/JenkTui.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

for cmd in docker go jq curl python3; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "verify-cli: missing required command: $cmd" >&2
    exit 2
  fi
done

RUN_ID="${RUN_ID:-cli-e2e-$(date -u +%Y%m%d-%H%M%S)-$$}"
if [[ ! "$RUN_ID" =~ ^[A-Za-z0-9_-]+$ ]]; then
  echo "verify-cli: invalid RUN_ID '$RUN_ID' (expected [A-Za-z0-9_-]+)" >&2
  exit 2
fi

JENKINS_IMAGE="${JENKINS_IMAGE:-docker-jenkins-lts:latest}"
JENKINS_USER="${JT_JENKINS_USER:-admin}"
JENKINS_TOKEN="${JT_JENKINS_TOKEN:-admin}"
JT_STATE_ROOT="${JT_STATE_ROOT:-${TMPDIR:-/tmp}/jenktui-verify}"
JT_EVIDENCE_ROOT="${JT_EVIDENCE_ROOT:-${REPO_ROOT}/dist/verify}"
STATE_DIR="${JT_STATE_ROOT}/${RUN_ID}"
EVID_DIR="${JT_EVIDENCE_ROOT}/${RUN_ID}"
JT_BIN="${REPO_ROOT}/dist/bin/jt"
CONTAINER_NAME="${CONTAINER_NAME:-jenktui-cli-verify-${RUN_ID}}"
READY_TIMEOUT="${READY_TIMEOUT:-120}"
BUILD_TIMEOUT="${BUILD_TIMEOUT:-60}"

OWNED_STATE=0
OWNED_EVID=0
JT_USED=0
CREATED_CONTAINER=0
CLEANED_UP=0

cleanup() {
  if [ "$CLEANED_UP" -eq 1 ]; then
    return
  fi
  CLEANED_UP=1
  if [ "$OWNED_STATE" -eq 1 ]; then
    if [ "$JT_USED" -eq 1 ] && [ -x "$JT_BIN" ]; then
      "$JT_BIN" down "$RUN_ID" || true
    else
      rmdir "$STATE_DIR" 2>/dev/null || true
    fi
  fi
  if [ "$CREATED_CONTAINER" -eq 1 ]; then
    docker rm -f "$CONTAINER_NAME" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT

if ! docker image inspect "$JENKINS_IMAGE" >/dev/null 2>&1; then
  echo "verify-cli: Docker image '$JENKINS_IMAGE' not found." >&2
  echo "Build it first: docker build -t $JENKINS_IMAGE dev/docker" >&2
  exit 1
fi

if docker container inspect "$CONTAINER_NAME" >/dev/null 2>&1; then
  echo "verify-cli: container '$CONTAINER_NAME' already exists; refusing to reuse or remove it." >&2
  exit 1
fi

pick_free_port() {
  python3 - <<'PY'
import socket
with socket.socket() as s:
    s.bind(("127.0.0.1", 0))
    print(s.getsockname()[1])
PY
}

JENKINS_PORT="${JENKINS_PORT:-$(pick_free_port)}"
JENKINS_URL="http://127.0.0.1:${JENKINS_PORT}"

export JT_JENKINS_URL="$JENKINS_URL"
export JT_JENKINS_USER="$JENKINS_USER"
export JT_JENKINS_TOKEN="$JENKINS_TOKEN"
export JT_STATE_ROOT
export JT_EVIDENCE_ROOT

# Atomically reserve exclusive per-run state and evidence directories so
# collisions fail loudly without deleting preexisting state or overwriting evidence.
mkdir -p "$JT_STATE_ROOT"
if ! mkdir -m 0700 "$STATE_DIR" 2>/dev/null; then
  echo "verify-cli: state directory already exists: $STATE_DIR (refusing to touch preexisting jt state)" >&2
  exit 1
fi
OWNED_STATE=1

mkdir -p "$JT_EVIDENCE_ROOT"
if ! mkdir "$EVID_DIR" 2>/dev/null; then
  echo "verify-cli: evidence directory already exists: $EVID_DIR (refusing to overwrite existing evidence)" >&2
  exit 1
fi
OWNED_EVID=1

mkdir -p "${REPO_ROOT}/dist/bin"
{
  git rev-parse HEAD
  git describe --always --dirty
  git status --short
} >"${EVID_DIR}/commit.txt"

echo "verify-cli: building jt helper -> $JT_BIN"
go build -o "$JT_BIN" ./dev/jt

echo "verify-cli: starting private Jenkins container $CONTAINER_NAME on $JENKINS_URL"
docker run -d --rm \
  --name "$CONTAINER_NAME" \
  -p "127.0.0.1:${JENKINS_PORT}:8080" \
  -e "JAVA_OPTS=-Djenkins.install.runSetupWizard=false" \
  -e "JENKINS_ADMIN_ID=${JENKINS_USER}" \
  -e "JENKINS_ADMIN_PASSWORD=${JENKINS_TOKEN}" \
  "$JENKINS_IMAGE" >/dev/null
CREATED_CONTAINER=1

echo "verify-cli: waiting up to ${READY_TIMEOUT}s for Jenkins HTTP 200"
deadline=$((SECONDS + READY_TIMEOUT))
while true; do
  if curl -fsS -u "${JENKINS_USER}:${JENKINS_TOKEN}" "${JENKINS_URL}/api/json" >/dev/null 2>&1; then
    break
  fi
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "verify-cli: Jenkins did not become ready in ${READY_TIMEOUT}s" >&2
    docker logs --tail 40 "$CONTAINER_NAME" >&2 || true
    exit 1
  fi
  sleep 2
done

echo "verify-cli: seeding QA and flaky-tests jobs into private Jenkins"
go run ./dev/seed -url "$JENKINS_URL" -user "$JENKINS_USER" -pass "$JENKINS_TOKEN" -only QA jobs \
  >"${EVID_DIR}/seed.log" 2>&1
go run ./dev/seed -url "$JENKINS_URL" -user "$JENKINS_USER" -pass "$JENKINS_TOKEN" -only flaky-tests jobs \
  >>"${EVID_DIR}/seed.log" 2>&1

echo "verify-cli: creating disposable QA/abort-sleep freestyle job"
abort_job_xml='<?xml version="1.1" encoding="UTF-8"?>
<project>
  <actions/>
  <description>Disposable long-running freestyle job for CLI abort verification</description>
  <keepDependencies>false</keepDependencies>
  <properties/>
  <scm class="hudson.scm.NullSCM"/>
  <canRoam>true</canRoam>
  <disabled>false</disabled>
  <blockBuildWhenDownstreamBuilding>false</blockBuildWhenDownstreamBuilding>
  <blockBuildWhenUpstreamBuilding>false</blockBuildWhenUpstreamBuilding>
  <triggers/>
  <concurrentBuild>false</concurrentBuild>
  <builders>
    <hudson.tasks.Shell>
      <command>echo '\''waiting to be aborted'\''
sleep 300</command>
    </hudson.tasks.Shell>
  </builders>
  <publishers/>
  <buildWrappers/>
</project>'
abort_crumb="$(curl -fsS -c "${STATE_DIR}/cookies.txt" -u "${JENKINS_USER}:${JENKINS_TOKEN}" \
  "${JENKINS_URL}/crumbIssuer/api/json" | jq -r '.crumbRequestField + ":" + .crumb')"
curl -fsS -b "${STATE_DIR}/cookies.txt" -u "${JENKINS_USER}:${JENKINS_TOKEN}" \
  -H "$abort_crumb" \
  -H "Content-Type: application/xml" \
  --data-binary "$abort_job_xml" \
  "${JENKINS_URL}/job/QA/createItem?name=abort-sleep" >/dev/null
rm -f "${STATE_DIR}/cookies.txt"

echo "verify-cli: creating private failing pipeline job QA/cli-failing-build"
fail_job_xml="$(cat <<'XML'
<?xml version='1.1' encoding='UTF-8'?>
<flow-definition plugin="workflow-job">
  <description>Private failing pipeline for jenktui-cli log verification</description>
  <keepDependencies>false</keepDependencies>
  <properties/>
  <definition class="org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition" plugin="workflow-cps">
    <script>pipeline {
    agent any
    stages {
        stage('Prepare') {
            steps {
                echo 'prepare ok'
            }
        }
        stage('Test') {
            steps {
                echo 'Running test suite...'
                echo 'FAILURE: TestUserAuth - expected 200, got 503'
                echo 'FAILURE: TestPaymentFlow - timeout after 30s'
                sh 'exit 1'
            }
        }
        stage('Deploy') {
            steps {
                echo 'This stage should not run.'
            }
        }
    }
}</script>
    <sandbox>true</sandbox>
  </definition>
  <triggers/>
  <disabled>false</disabled>
</flow-definition>
XML
)"
crumb_jar="${STATE_DIR}/jenkins-cookies.txt"
crumb_json="$(curl -fsS -c "$crumb_jar" -u "${JENKINS_USER}:${JENKINS_TOKEN}" "${JENKINS_URL}/crumbIssuer/api/json" || true)"
crumb_field="$(printf '%s' "$crumb_json" | jq -r '.crumbRequestField // empty')"
crumb_value="$(printf '%s' "$crumb_json" | jq -r '.crumb // empty')"
crumb_args=()
if [ -n "$crumb_field" ] && [ -n "$crumb_value" ]; then
  crumb_args=(-b "$crumb_jar" -H "${crumb_field}: ${crumb_value}")
fi
curl -fsS -u "${JENKINS_USER}:${JENKINS_TOKEN}" \
  "${crumb_args[@]}" \
  -H "Content-Type: application/xml" \
  --data-binary "$fail_job_xml" \
  "${JENKINS_URL}/job/QA/createItem?name=cli-failing-build" >/dev/null
rm -f "$crumb_jar"

run_cli_capture() {
  local label="$1"
  local expected_exit="$2"
  shift 2
  local stdout_file="${EVID_DIR}/${label}.json"
  local stderr_file="${EVID_DIR}/${label}.stderr"
  local exit_file="${EVID_DIR}/${label}.exit"
  local actual_exit=0
  JT_USED=1
  "$JT_BIN" cli "$RUN_ID" "$@" >"$stdout_file" 2>"$stderr_file" || actual_exit=$?
  echo "$actual_exit" >"$exit_file"
  if [ "$actual_exit" -ne "$expected_exit" ]; then
    echo "verify-cli: FAIL [$label] expected exit $expected_exit, got $actual_exit" >&2
    cat "$stdout_file" >&2
    cat "$stderr_file" >&2
    exit 1
  fi
  if ! jq -e '.' "$stdout_file" >/dev/null 2>&1; then
    echo "verify-cli: FAIL [$label] stdout is not valid JSON" >&2
    cat "$stdout_file" >&2
    exit 1
  fi
  echo "verify-cli: ok   [$label] exit=$actual_exit"
}

assert_jq() {
  local label="$1"
  local file="$2"
  local expr="$3"
  if ! jq -e "$expr" "$file" >/dev/null; then
    echo "verify-cli: FAIL [$label] jq assertion failed: $expr" >&2
    cat "$file" >&2
    exit 1
  fi
}

assert_intent_row() {
  local label="$1"
  local file="$2"
  local intent_id="$3"
  local server_id="$4"
  local queue_id="$5"
  local state="$6"
  local actor="$7"
  if ! awk -v id="$intent_id" -v srv="$server_id" -v q="$queue_id" -v st="$state" -v ac="$actor" '
    NR >= 3 && NF >= 5 && $1 == id && $2 == srv && $3 == q && $4 == st && $5 == ac { found++ }
    END { exit (found == 1 ? 0 : 1) }
  ' "$file"; then
    echo "verify-cli: FAIL [$label] missing exact trigger_intents row ($intent_id, $server_id, $queue_id, $state, $actor):" >&2
    cat "$file" >&2
    exit 1
  fi
}

assert_outbox_zero() {
  local file="$1"
  if ! awk '
    BEGIN { seen = 0; bad = 0; val = "" }
    NR == 3 && NF == 1 && $1 ~ /^[0-9]+$/ { seen++; val = $1 }
    NR == 3 && !(NF == 1 && $1 ~ /^[0-9]+$/) { bad = 1 }
    NR > 3 && NF > 0 { bad = 1 }
    END { exit (seen == 1 && !bad && val == "0" ? 0 : 1) }
  ' "$file"; then
    echo "verify-cli: FAIL completion_outbox is not strictly zero:" >&2
    cat "$file" >&2
    exit 1
  fi
}

echo "verify-cli: running CLI scenarios (RUN_ID=$RUN_ID)"

run_cli_capture "version" 0 version
assert_jq "version" "${EVID_DIR}/version.json" '.ok == true and (.version | length > 0) and (.full | length > 0)'

run_cli_capture "usage-error" 2 trigger
assert_jq "usage-error" "${EVID_DIR}/usage-error.json" '.ok == false and .status == "usage_error" and .error.code == "usage_error"'

run_cli_capture "missing-job" 1 trigger QA/does-not-exist
assert_jq "missing-job" "${EVID_DIR}/missing-job.json" '.ok == false and .status == "error" and .error.code == "job_lookup_failed"'

plain_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/smoke-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_cli_capture "trigger-plain" 0 trigger QA/smoke-tests
assert_jq "trigger-plain" "${EVID_DIR}/trigger-plain.json" \
  '.ok == true and .status == "triggered" and .server_id == "local" and .actor == "agent" and (.queue_id > 0) and (.intent_id | length > 0) and (.job_url | length > 0)'

params_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/integration-suite/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_cli_capture "trigger-params" 0 trigger --param BROWSER=firefox --param HEADLESS=true QA/integration-suite
assert_jq "trigger-params" "${EVID_DIR}/trigger-params.json" \
  '.ok == true and .status == "triggered" and .server_id == "local" and .actor == "agent" and (.queue_id > 0) and (.intent_id | length > 0) and (.job_url | length > 0)'

wait_pass_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/smoke-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_cli_capture "trigger-wait-pass" 0 trigger --wait --timeout "${BUILD_TIMEOUT}s" QA/smoke-tests
assert_jq "trigger-wait-pass" "${EVID_DIR}/trigger-wait-pass.json" \
  ".ok == true and .status == \"completed\" and .server_id == \"local\" and .actor == \"agent\" and (.queue_id > 0) and (.build_number >= ${wait_pass_baseline}) and .result == \"SUCCESS\" and (.intent_id | length > 0) and (.job_url | length > 0) and (.build_url | length > 0)"

wait_fail_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/DevTeam/job/Backend/job/flaky-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_cli_capture "trigger-wait-fail" 8 trigger --wait --timeout "${BUILD_TIMEOUT}s" DevTeam/Backend/flaky-tests
assert_jq "trigger-wait-fail" "${EVID_DIR}/trigger-wait-fail.json" \
  ".ok == false and .status == \"failed\" and .server_id == \"local\" and .actor == \"agent\" and (.queue_id > 0) and (.build_number >= ${wait_fail_baseline}) and .result == \"FAILURE\" and (.intent_id | length > 0) and (.job_url | length > 0) and (.build_url | length > 0) and .error.code == \"build_failed\""

run_cli_capture "abort-usage-error" 2 abort QA/abort-sleep
assert_jq "abort-usage-error" "${EVID_DIR}/abort-usage-error.json" \
  '.ok == false and .status == "usage_error" and .error.code == "usage_error"'

abort_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/abort-sleep/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_cli_capture "trigger-abort-target" 0 trigger QA/abort-sleep
assert_jq "trigger-abort-target" "${EVID_DIR}/trigger-abort-target.json" \
  '.ok == true and .status == "triggered" and .server_id == "local" and .actor == "agent" and (.queue_id > 0) and (.intent_id | length > 0) and (.job_url | length > 0)'

plain_intent="$(jq -r '.intent_id' "${EVID_DIR}/trigger-plain.json")"
plain_server="$(jq -r '.server_id' "${EVID_DIR}/trigger-plain.json")"
plain_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-plain.json")"
plain_actor="$(jq -r '.actor' "${EVID_DIR}/trigger-plain.json")"
params_intent="$(jq -r '.intent_id' "${EVID_DIR}/trigger-params.json")"
params_server="$(jq -r '.server_id' "${EVID_DIR}/trigger-params.json")"
params_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-params.json")"
params_actor="$(jq -r '.actor' "${EVID_DIR}/trigger-params.json")"
abort_intent="$(jq -r '.intent_id' "${EVID_DIR}/trigger-abort-target.json")"
abort_server="$(jq -r '.server_id' "${EVID_DIR}/trigger-abort-target.json")"
abort_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-abort-target.json")"
abort_actor="$(jq -r '.actor' "${EVID_DIR}/trigger-abort-target.json")"
wait_pass_intent="$(jq -r '.intent_id' "${EVID_DIR}/trigger-wait-pass.json")"
wait_pass_server="$(jq -r '.server_id' "${EVID_DIR}/trigger-wait-pass.json")"
wait_pass_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-wait-pass.json")"
wait_pass_build="$(jq -r '.build_number' "${EVID_DIR}/trigger-wait-pass.json")"
wait_pass_actor="$(jq -r '.actor' "${EVID_DIR}/trigger-wait-pass.json")"
wait_fail_intent="$(jq -r '.intent_id' "${EVID_DIR}/trigger-wait-fail.json")"
wait_fail_server="$(jq -r '.server_id' "${EVID_DIR}/trigger-wait-fail.json")"
wait_fail_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-wait-fail.json")"
wait_fail_build="$(jq -r '.build_number' "${EVID_DIR}/trigger-wait-fail.json")"
wait_fail_actor="$(jq -r '.actor' "${EVID_DIR}/trigger-wait-fail.json")"

echo "verify-cli: verifying saved trigger_intents and empty completion_outbox in runs.db"
"$JT_BIN" db "$RUN_ID" \
  "SELECT intent_id, server_id, queue_id, state, actor, baseline_build FROM trigger_intents ORDER BY created_at" \
  >"${EVID_DIR}/db-trigger-intents.txt"
"$JT_BIN" db "$RUN_ID" \
  "SELECT count(*) AS count FROM completion_outbox" \
  >"${EVID_DIR}/db-completion-outbox.txt"

assert_intent_row "trigger-plain" "${EVID_DIR}/db-trigger-intents.txt" "$plain_intent" "$plain_server" "$plain_queue" "accepted" "$plain_actor"
assert_intent_row "trigger-params" "${EVID_DIR}/db-trigger-intents.txt" "$params_intent" "$params_server" "$params_queue" "accepted" "$params_actor"
assert_intent_row "trigger-abort-target" "${EVID_DIR}/db-trigger-intents.txt" "$abort_intent" "$abort_server" "$abort_queue" "accepted" "$abort_actor"
assert_intent_row "trigger-wait-pass" "${EVID_DIR}/db-trigger-intents.txt" "$wait_pass_intent" "$wait_pass_server" "$wait_pass_queue" "accepted" "$wait_pass_actor"
assert_intent_row "trigger-wait-fail" "${EVID_DIR}/db-trigger-intents.txt" "$wait_fail_intent" "$wait_fail_server" "$wait_fail_queue" "accepted" "$wait_fail_actor"
assert_outbox_zero "${EVID_DIR}/db-completion-outbox.txt"
echo "verify-cli: ok   [runs.db] exact rows matched for all 5 intents (accepted/agent); completion_outbox=0"

wait_for_jenkins_build() {
  local label="$1"
  local job_path="$2"
  local queue_id="$3"
  local baseline="$4"
  local out_file="$5"
  local deadline=$((SECONDS + BUILD_TIMEOUT))

  while true; do
    if "$JT_BIN" jenkins "$RUN_ID" "${job_path}/api/json?tree=builds[number,queueId,result,building,actions[parameters[name,value]]]" \
      >"$out_file" 2>/dev/null; then
      if jq -e --argjson q "$queue_id" --argjson b "$baseline" \
        '.builds | any(.queueId == $q and .number >= $b)' "$out_file" >/dev/null; then
        echo "verify-cli: ok   [jenkins:$label] found build for queue_id=$queue_id (>= #$baseline)"
        return 0
      fi
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "verify-cli: FAIL [jenkins:$label] timed out waiting for build queue_id=$queue_id" >&2
      cat "$out_file" >&2 || true
      exit 1
    fi
    sleep 2
  done
}

wait_for_jenkins_building() {
  local job_path="$1"
  local queue_id="$2"
  local baseline="$3"
  local out_file="$4"
  local deadline=$((SECONDS + BUILD_TIMEOUT))

  while true; do
    if "$JT_BIN" jenkins "$RUN_ID" "${job_path}/api/json?tree=builds[number,queueId,result,building]" \
      >"$out_file" 2>/dev/null; then
      if jq -e --argjson q "$queue_id" --argjson b "$baseline" \
        '.builds | any(.queueId == $q and .number >= $b and .building == true)' "$out_file" >/dev/null; then
        echo "verify-cli: ok   [jenkins:abort-running] build is running for queue_id=$queue_id"
        return 0
      fi
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "verify-cli: FAIL [jenkins:abort-running] timed out waiting for running build queue_id=$queue_id" >&2
      cat "$out_file" >&2 || true
      exit 1
    fi
    sleep 1
  done
}

wait_for_jenkins_aborted() {
  local job_path="$1"
  local build_num="$2"
  local out_file="$3"
  local deadline=$((SECONDS + BUILD_TIMEOUT))

  while true; do
    if "$JT_BIN" jenkins "$RUN_ID" "${job_path}/${build_num}/api/json?tree=number,building,result" \
      >"$out_file" 2>/dev/null; then
      if jq -e --argjson n "$build_num" \
        '.number == $n and .building == false and .result == "ABORTED"' "$out_file" >/dev/null; then
        echo "verify-cli: ok   [jenkins:abort-stopped] build #$build_num stopped with result=ABORTED"
        return 0
      fi
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "verify-cli: FAIL [jenkins:abort-stopped] timed out waiting for build #$build_num to stop as ABORTED" >&2
      cat "$out_file" >&2 || true
      exit 1
    fi
    sleep 1
  done
}

wait_for_jenkins_build "plain" "/job/QA/job/smoke-tests" "$plain_queue" "$plain_baseline" "${EVID_DIR}/jenkins-plain.json"
wait_for_jenkins_build "params" "/job/QA/job/integration-suite" "$params_queue" "$params_baseline" "${EVID_DIR}/jenkins-params.json"
wait_for_jenkins_building "/job/QA/job/abort-sleep" "$abort_queue" "$abort_baseline" "${EVID_DIR}/jenkins-abort-running.json"

abort_build="$(jq -r ".builds[] | select(.queueId == ${abort_queue}) | .number" "${EVID_DIR}/jenkins-abort-running.json")"
run_cli_capture "abort-running" 0 abort QA/abort-sleep "$abort_build"
assert_jq "abort-running" "${EVID_DIR}/abort-running.json" \
  ".ok == true and .status == \"aborted\" and .server_id == \"local\" and .build == \"${abort_build}\" and (.job_url | length > 0)"

wait_for_jenkins_aborted "/job/QA/job/abort-sleep" "$abort_build" "${EVID_DIR}/jenkins-abort-stopped.json"

run_cli_capture "abort-finished" 6 abort QA/abort-sleep "$abort_build"
assert_jq "abort-finished" "${EVID_DIR}/abort-finished.json" \
  ".ok == false and .status == \"finished\" and .build == \"${abort_build}\" and .error.code == \"build_finished\""

run_cli_capture "abort-unknown" 7 abort QA/abort-sleep 99999
assert_jq "abort-unknown" "${EVID_DIR}/abort-unknown.json" \
  '.ok == false and .status == "not_found" and .build == "99999" and .error.code == "build_not_found"'

"$JT_BIN" jenkins "$RUN_ID" "/job/QA/job/smoke-tests/${wait_pass_build}/api/json?tree=number,queueId,result,building" \
  >"${EVID_DIR}/jenkins-wait-pass.json"
assert_jq "jenkins-wait-pass" "${EVID_DIR}/jenkins-wait-pass.json" \
  ".number == ${wait_pass_build} and .queueId == ${wait_pass_queue} and .building == false and .result == \"SUCCESS\""
echo "verify-cli: ok   [jenkins:wait-pass] verified build #${wait_pass_build} queue_id=${wait_pass_queue} result=SUCCESS"

"$JT_BIN" jenkins "$RUN_ID" "/job/DevTeam/job/Backend/job/flaky-tests/${wait_fail_build}/api/json?tree=number,queueId,result,building" \
  >"${EVID_DIR}/jenkins-wait-fail.json"
assert_jq "jenkins-wait-fail" "${EVID_DIR}/jenkins-wait-fail.json" \
  ".number == ${wait_fail_build} and .queueId == ${wait_fail_queue} and .building == false and .result == \"FAILURE\""
echo "verify-cli: ok   [jenkins:wait-fail] verified build #${wait_fail_build} queue_id=${wait_fail_queue} result=FAILURE"

assert_jq "jenkins-params-values" "${EVID_DIR}/jenkins-params.json" \
  "(.builds[] | select(.queueId == ${params_queue}) | [.actions[]?.parameters[]? | {(.name): (.value | tostring)}] | add) as \$p | \$p.BROWSER == \"firefox\" and \$p.HEADLESS == \"true\""
echo "verify-cli: ok   [jenkins:params] verified BROWSER=firefox and HEADLESS=true"

plain_build="$(jq -r ".builds[] | select(.queueId == ${plain_queue}) | .number" "${EVID_DIR}/jenkins-plain.json")"
params_build="$(jq -r ".builds[] | select(.queueId == ${params_queue}) | .number" "${EVID_DIR}/jenkins-params.json")"

# Verify no-database mode in a separate isolated HOME with no preexisting data dir.
echo "verify-cli: verifying no-database mode (flag, env, config) creates no runs.db"
CLI_BIN="${STATE_DIR}/jenktui-cli"
NODB_HOME="${STATE_DIR}/nodb-home"
NODB_CFG="${NODB_HOME}/.config/JenkTui"
mkdir -p -m 0700 "$NODB_HOME" "$NODB_CFG"
cp "${STATE_DIR}/home/.config/JenkTui/server.json" "${NODB_CFG}/server.json"
chmod 0600 "${NODB_CFG}/server.json"

assert_no_db() {
  local label="$1"
  local found
  found="$(find "$NODB_HOME" -name 'runs.db*' -print)"
  if [ -n "$found" ]; then
    echo "verify-cli: FAIL [$label] database file created in no-db mode: $found" >&2
    exit 1
  fi
  if [ -e "${NODB_HOME}/.local/share/JenkTui" ]; then
    echo "verify-cli: FAIL [$label] data directory created in no-db mode" >&2
    exit 1
  fi
}

run_nodb_capture() {
  local label="$1"
  local env_val="$2"
  shift 2
  local stdout_file="${EVID_DIR}/${label}.json"
  local stderr_file="${EVID_DIR}/${label}.stderr"
  local exit_file="${EVID_DIR}/${label}.exit"
  local actual_exit=0
  if [ -n "$env_val" ]; then
    env -i HOME="$NODB_HOME" PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" JENKTUI_NO_DB="$env_val" \
      "$CLI_BIN" "$@" >"$stdout_file" 2>"$stderr_file" || actual_exit=$?
  else
    env -i HOME="$NODB_HOME" PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" \
      "$CLI_BIN" "$@" >"$stdout_file" 2>"$stderr_file" || actual_exit=$?
  fi
  echo "$actual_exit" >"$exit_file"
  if [ "$actual_exit" -ne 0 ]; then
    echo "verify-cli: FAIL [$label] expected exit 0, got $actual_exit" >&2
    cat "$stdout_file" >&2
    cat "$stderr_file" >&2
    exit 1
  fi
  assert_jq "$label" "$stdout_file" \
    '.ok == true and .status == "triggered" and .server_id == "local" and .actor == "agent" and (.queue_id > 0) and (has("intent_id") | not)'
  assert_no_db "$label"
  echo "verify-cli: ok   [$label] exit=0 no intent_id no runs.db"
}

nodb_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/smoke-tests/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_nodb_capture "trigger-nodb-flag" "" trigger --no-db QA/smoke-tests

printf '{"no_db":false}\n' >"${NODB_CFG}/config.json"
chmod 0600 "${NODB_CFG}/config.json"
run_nodb_capture "trigger-nodb-env" "1" trigger QA/smoke-tests

printf '{"no_db":true}\n' >"${NODB_CFG}/config.json"
chmod 0600 "${NODB_CFG}/config.json"
run_nodb_capture "trigger-nodb-config" "" trigger QA/smoke-tests

nodb_flag_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-nodb-flag.json")"
nodb_env_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-nodb-env.json")"
nodb_cfg_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-nodb-config.json")"

wait_for_jenkins_build "nodb-flag" "/job/QA/job/smoke-tests" "$nodb_flag_queue" "$nodb_baseline" "${EVID_DIR}/jenkins-nodb.json"
wait_for_jenkins_build "nodb-env" "/job/QA/job/smoke-tests" "$nodb_env_queue" "$nodb_baseline" "${EVID_DIR}/jenkins-nodb.json"
wait_for_jenkins_build "nodb-config" "/job/QA/job/smoke-tests" "$nodb_cfg_queue" "$nodb_baseline" "${EVID_DIR}/jenkins-nodb.json"

{
  echo "nodb_flag_queue_id=${nodb_flag_queue}"
  echo "nodb_env_queue_id=${nodb_env_queue}"
  echo "nodb_config_queue_id=${nodb_cfg_queue}"
  echo "runs_db_created=false"
  echo "data_dir_created=false"
} >"${EVID_DIR}/nodb-check.txt"

wait_for_build_result() {
  local label="$1"
  local job_path="$2"
  local build_num="$3"
  local expected_result="$4"
  local out_file="$5"
  local deadline=$((SECONDS + BUILD_TIMEOUT))

  while true; do
    if "$JT_BIN" jenkins "$RUN_ID" "${job_path}/${build_num}/api/json?tree=number,building,result" \
      >"$out_file" 2>/dev/null; then
      if jq -e --arg r "$expected_result" '.building == false and .result == $r' "$out_file" >/dev/null; then
        echo "verify-cli: ok   [jenkins:$label] build #${build_num} finished with ${expected_result}"
        return 0
      fi
    fi
    if [ "$SECONDS" -ge "$deadline" ]; then
      echo "verify-cli: FAIL [jenkins:$label] timed out waiting for build #${build_num} result=${expected_result}" >&2
      cat "$out_file" >&2 || true
      exit 1
    fi
    sleep 2
  done
}

echo "verify-cli: triggering and verifying failing build log commands"
fail_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/cli-failing-build/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_cli_capture "trigger-failing" 0 trigger QA/cli-failing-build
assert_jq "trigger-failing" "${EVID_DIR}/trigger-failing.json" \
  '.ok == true and .status == "triggered" and .server_id == "local" and .actor == "agent" and (.queue_id > 0) and (.intent_id | length > 0)'
fail_queue="$(jq -r '.queue_id' "${EVID_DIR}/trigger-failing.json")"
fail_intent="$(jq -r '.intent_id' "${EVID_DIR}/trigger-failing.json")"
wait_for_jenkins_build "failing" "/job/QA/job/cli-failing-build" "$fail_queue" "$fail_baseline" "${EVID_DIR}/jenkins-failing.json"
fail_build="$(jq -r ".builds[] | select(.queueId == ${fail_queue}) | .number" "${EVID_DIR}/jenkins-failing.json")"
wait_for_build_result "failing" "/job/QA/job/cli-failing-build" "$fail_build" "FAILURE" "${EVID_DIR}/jenkins-failing-result.json"
wait_for_build_result "plain" "/job/QA/job/smoke-tests" "$plain_build" "SUCCESS" "${EVID_DIR}/jenkins-plain-result.json"

run_cli_capture "log-usage-error" 2 log QA/cli-failing-build "$fail_build"
assert_jq "log-usage-error" "${EVID_DIR}/log-usage-error.json" '.ok == false and .status == "usage_error" and .error.code == "usage_error"'

run_cli_capture "log-search" 0 log --search "FAILURE:" -C 1 QA/cli-failing-build "$fail_build"
assert_jq "log-search" "${EVID_DIR}/log-search.json" \
  '.ok == true and .mode == "search" and .match_count >= 2 and (.matches[0].stage_name == "Test") and ((.matches[0].before | length) == 1) and ((.matches[0].after | length) == 1)'

run_cli_capture "log-failed-stage" 0 log --failed-stage QA/cli-failing-build "$fail_build"
assert_jq "log-failed-stage" "${EVID_DIR}/log-failed-stage.json" \
  '.ok == true and .mode == "failed_stage" and .stage.name == "Test" and (.failed_stages | length >= 1) and (.lines | any(.text | contains("FAILURE: TestUserAuth"))) and (.lines | all(.text | contains("prepare ok") | not))'

run_cli_capture "log-stage" 0 log --stage Prepare QA/cli-failing-build "$fail_build"
assert_jq "log-stage" "${EVID_DIR}/log-stage.json" \
  '.ok == true and .mode == "stage" and .stage.name == "Prepare" and (.lines | any(.text | contains("prepare ok")))'

run_cli_capture "log-outside" 0 log --outside QA/cli-failing-build "$fail_build"
assert_jq "log-outside" "${EVID_DIR}/log-outside.json" \
  '.ok == true and .mode == "outside" and .outside_lines > 0 and (.regions | any(.region == "pre_stage")) and (.regions | any(.region == "post_stage" and (.lines | any(.text | contains("Finished: FAILURE")))))'

run_cli_capture "log-no-failed-stage" 1 log --failed-stage QA/smoke-tests "$plain_build"
assert_jq "log-no-failed-stage" "${EVID_DIR}/log-no-failed-stage.json" \
  '.ok == false and .status == "error" and .error.code == "no_failed_stage"'

# Cross-feature: trigger --wait, abort, and log must all honor no-database mode.
# Reuses NODB_HOME, whose config.json currently sets no_db=true; each check also
# proves no runs.db or data directory appeared.
echo "verify-cli: verifying no-database mode for trigger --wait, abort, and log"

run_nodb_any() {
  local label="$1"
  local env_val="$2"
  local expected_exit="$3"
  shift 3
  local stdout_file="${EVID_DIR}/${label}.json"
  local stderr_file="${EVID_DIR}/${label}.stderr"
  local exit_file="${EVID_DIR}/${label}.exit"
  local actual_exit=0
  env -i HOME="$NODB_HOME" PATH="$PATH" TMPDIR="${TMPDIR:-/tmp}" JENKTUI_NO_DB="$env_val" \
    "$CLI_BIN" "$@" >"$stdout_file" 2>"$stderr_file" || actual_exit=$?
  echo "$actual_exit" >"$exit_file"
  if [ "$actual_exit" -ne "$expected_exit" ]; then
    echo "verify-cli: FAIL [$label] expected exit $expected_exit, got $actual_exit" >&2
    cat "$stdout_file" >&2
    cat "$stderr_file" >&2
    exit 1
  fi
  if ! jq -e '.' "$stdout_file" >/dev/null 2>&1; then
    echo "verify-cli: FAIL [$label] stdout is not valid JSON" >&2
    cat "$stdout_file" >&2
    exit 1
  fi
  assert_no_db "$label"
  echo "verify-cli: ok   [$label] exit=$actual_exit no runs.db"
}

# trigger --wait, no-db activated by config.json only.
run_nodb_any "nodb-wait" "" 0 trigger --wait --timeout "${BUILD_TIMEOUT}s" QA/smoke-tests
assert_jq "nodb-wait" "${EVID_DIR}/nodb-wait.json" \
  '.ok == true and .status == "completed" and .result == "SUCCESS" and (.build_number > 0) and (.queue_id > 0) and (has("intent_id") | not)'

# abort, no-db activated by --no-db (trigger the target without a database too).
nodb_abort_baseline="$("$JT_BIN" jenkins "$RUN_ID" '/job/QA/job/abort-sleep/api/json?tree=nextBuildNumber' | jq -r '.nextBuildNumber')"
run_nodb_any "nodb-abort-target" "" 0 trigger QA/abort-sleep
nodb_abort_queue="$(jq -r '.queue_id' "${EVID_DIR}/nodb-abort-target.json")"
wait_for_jenkins_building "/job/QA/job/abort-sleep" "$nodb_abort_queue" "$nodb_abort_baseline" "${EVID_DIR}/jenkins-nodb-abort-running.json"
nodb_abort_build="$(jq -r ".builds[] | select(.queueId == ${nodb_abort_queue}) | .number" "${EVID_DIR}/jenkins-nodb-abort-running.json")"
run_nodb_any "nodb-abort" "" 0 abort --no-db QA/abort-sleep "$nodb_abort_build"
assert_jq "nodb-abort" "${EVID_DIR}/nodb-abort.json" \
  ".ok == true and .status == \"aborted\" and .build == \"${nodb_abort_build}\""
wait_for_jenkins_aborted "/job/QA/job/abort-sleep" "$nodb_abort_build" "${EVID_DIR}/jenkins-nodb-abort-stopped.json"

# log, no-db activated by JENKTUI_NO_DB=1.
run_nodb_any "nodb-log-search" "1" 0 log --search "FAILURE:" QA/cli-failing-build "$fail_build"
assert_jq "nodb-log-search" "${EVID_DIR}/nodb-log-search.json" '.ok == true and .mode == "search" and .match_count >= 2'
run_nodb_any "nodb-log-failed-stage" "1" 0 log --failed-stage QA/cli-failing-build "$fail_build"
assert_jq "nodb-log-failed-stage" "${EVID_DIR}/nodb-log-failed-stage.json" '.ok == true and .mode == "failed_stage" and .stage.name == "Test"'

{
  echo "nodb_wait_queue_id=$(jq -r '.queue_id' "${EVID_DIR}/nodb-wait.json")"
  echo "nodb_abort_queue_id=${nodb_abort_queue} nodb_abort_build=${nodb_abort_build}"
  echo "runs_db_created=false"
  echo "data_dir_created=false"
} >"${EVID_DIR}/nodb-cross-feature-check.txt"
rm -rf "$NODB_HOME"

{
  echo "run_id=${RUN_ID}"
  echo "commit=$(head -n 1 "${EVID_DIR}/commit.txt")"
  echo "jenkins_url=${JENKINS_URL}"
  echo "jenkins_image=${JENKINS_IMAGE}"
  echo "plain_job=QA/smoke-tests baseline=${plain_baseline} queue_id=${plain_queue} build=${plain_build} intent_id=${plain_intent}"
  echo "params_job=QA/integration-suite baseline=${params_baseline} queue_id=${params_queue} build=${params_build} intent_id=${params_intent} params=BROWSER=firefox,HEADLESS=true"
  echo "abort_job=QA/abort-sleep baseline=${abort_baseline} queue_id=${abort_queue} build=${abort_build} intent_id=${abort_intent} stopped_result=ABORTED finished_exit=6 unknown_exit=7"
  echo "wait_pass_job=QA/smoke-tests baseline=${wait_pass_baseline} queue_id=${wait_pass_queue} build=${wait_pass_build} result=SUCCESS intent_id=${wait_pass_intent}"
  echo "wait_fail_job=DevTeam/Backend/flaky-tests baseline=${wait_fail_baseline} queue_id=${wait_fail_queue} build=${wait_fail_build} result=FAILURE intent_id=${wait_fail_intent}"
  echo "nodb_queues=flag:${nodb_flag_queue},env:${nodb_env_queue},config:${nodb_cfg_queue}"
  echo "failing_job=QA/cli-failing-build baseline=${fail_baseline} queue_id=${fail_queue} build=${fail_build} intent_id=${fail_intent}"
  echo "completion_outbox_rows=0"
  echo "status=PASS"
} >"${EVID_DIR}/summary.txt"

cleanup

# Confirm retained evidence survives cleanup and never contains credentials.
for req in commit.txt build.txt transcript.log runs.db version.json usage-error.json missing-job.json trigger-plain.json trigger-params.json trigger-wait-pass.json trigger-wait-fail.json abort-usage-error.json trigger-abort-target.json abort-running.json abort-finished.json abort-unknown.json db-trigger-intents.txt db-completion-outbox.txt jenkins-plain.json jenkins-params.json jenkins-wait-pass.json jenkins-wait-fail.json jenkins-abort-running.json jenkins-abort-stopped.json trigger-nodb-flag.json trigger-nodb-env.json trigger-nodb-config.json jenkins-nodb.json nodb-check.txt nodb-cross-feature-check.txt nodb-wait.json nodb-abort-target.json nodb-abort.json nodb-log-search.json nodb-log-failed-stage.json trigger-failing.json jenkins-failing.json jenkins-failing-result.json jenkins-plain-result.json log-usage-error.json log-search.json log-failed-stage.json log-stage.json log-outside.json log-no-failed-stage.json summary.txt; do
  if [ ! -s "${EVID_DIR}/${req}" ]; then
    echo "verify-cli: FAIL missing or empty retained evidence file: ${EVID_DIR}/${req}" >&2
    exit 1
  fi
done
if [ -e "${EVID_DIR}/server.json" ]; then
  echo "verify-cli: FAIL server.json leaked into evidence directory!" >&2
  exit 1
fi

echo "verify-cli: PASS RUN_ID=${RUN_ID} evidence=${EVID_DIR}"
