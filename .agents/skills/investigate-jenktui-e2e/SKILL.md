---
name: investigate-jenktui-e2e
description: Investigate a failed JenkTui E2E run URL, CI failure artifact, or failure-bundle directory from first observed failure to a verified fix or precise blocker. Use for debugging failures; use jenktui-e2e-tests to author scenarios and verify-jenktui for exploratory live checks.
---

# Investigate failed JenkTui E2E runs

Diagnose failures from evidence to a verified fix or a concrete blocker without guessing. Keep the three workflows distinct:

- **Debug a failure** (this skill): given a failed run URL, exported CI failure archive, or `failure-bundle/`, isolate the first divergent step and prove the fix or report the blocker.
- **Author or maintain scenarios:** use [jenktui-e2e-tests](../jenktui-e2e-tests/SKILL.md).
- **Exploratory live verification and feature recipes:** use [verify-jenktui](../verify-jenktui/SKILL.md).

Follow the [E2E standards](../../../E2E_STANDARDS.md#evidence-and-intentional-changes) and the [failure bundle contract](../../../dev/e2e/FAILURE_BUNDLE.md).

## 1. Establish the first failure offline

When given only a failed GitHub Actions run URL (or local `.zip` archive), resolve and validate it offline before touching Docker or Jenkins. Build `jt` once per session (`go build -o dist/bin/jt ./dev/jt && J=dist/bin/jt`) or invoke `go run ./dev/jt`:

```bash
$J repro --repo OWNER/REPO --run RUN_ID --attempt ATTEMPT --rev <40-hex-sha> \
  [--archive ./failure.zip] --dry-run --format json
```

`--dry-run` validates archive paths, sizes, and manifest integrity, and checks recorded revision, image, Jenkins version, fixture digest, and terminal identity without running PR code. Record any `exact: false` reason from `repro-report.json`. For a local bundle already on disk, point directly at `failure-bundle/`.

Read these files first, in order:

1. `summary.md` — human/agent investigation summary and deterministic `classification`.
2. `manifest.json` — `original_error`, `last_passing_step`, `failed_step` (`seq`, `kind`, `name`, `expected`, `actual`), `scenario`, `revision`, `environment`, `terminal`, `timing`, `collection_errors`, and `omissions`.
3. `events.json` — ordered timeline of preconditions, actions, waits, assertions, and lifecycle markers to identify the **first divergent step** (note: v1 may encode the event array as a JSON string).
4. `logs/jenktui.log`, `logs/jenkins.log`, `db/observations.json`, `jenkins/state.json`, and `diagnostics/health.json` — correlate side effects, auth/HTTP errors, panics, `router bug:` lines, and disk/host health.

Done when you have recorded the original failing assertion/error, the first divergent step and last passing step, the exact revision/environment/terminal tuple, and any `collection_errors` or `omissions`.

## 2. Inspect saved frames and cells offline

Run `jt inspect` against the `failure-bundle/` directory before starting Jenkins. It requires no Docker, Jenkins, tmux, or live config, quotes untrusted text, and accepts only SGR styling:

```bash
B='<path-to>/failure-bundle'
$J inspect "$B"                                               # failure frame, text, and regions
$J inspect "$B" --frame before --dialog Favorites --cell 12,40 # saved region, highlight, and cell style
$J inspect "$B" --assertions                                  # discover recorded assertion sequence numbers
$J inspect "$B" --event SEQ                                   # evaluate recorded assertion on failure frame
$J inspect "$B" --event SEQ --frame before                    # compare against the before frame
```

Check `screens/diff.txt` and `screens/recent.json` alongside `inspect` output. Keep these v1 limits explicit:

- `PASS`/`FAIL` from `--event` evaluates the recorded predicate on the **selected saved frame**, not the original assertion-time frame or timing window.
- `screens/recent.json` holds discrete sampled frames frozen at the first failure, not a continuous video. Distinguish **insufficient observation window** (`ErrTimeout`) from **cannot prove absence** (`ErrTransitionNotObserved`, where a transient shorter than `MaxGap` may have been missed).
- Cell coordinates are zero-based `ROW,COL` in display columns; style and highlight observations require an ANSI capture.
- Exit `1` covers failed assertions, no verdict (missing/truncated/redacted capture or non-terminal predicate), and invalid bundles; read the diagnostic to tell them apart.

Done when you can cite the exact region, text, highlight/style (when ANSI is present), and timeline evidence for the failure frame — or record the exact omission/truncation that blocked offline evaluation.

## 3. Separate symptoms from confirmed causes

Record the bundle's `classification.category` ([taxonomy](../../../dev/e2e/FAILURE_BUNDLE.md#failure-classification-taxonomy)) as an **observable symptom**, not the root cause. Assign each piece of evidence to one bucket before proposing a fix:

| Bucket | Typical signals | What confirms it |
| --- | --- | --- |
| **Product** | `panic`, `router_bug`, wrong selection/style/layout in an intact region, wrong `db/observations.json` or `jenkins/state.json` effect | Reproducible wrong behavior in `src/` with valid fixture and matching assertion contract |
| **Assertion** | Scoped region/text changed intentionally, overly broad/narrow match, missing wait on a valid async transition | Rendered screen and side effects match the documented contract in `E2E_STANDARDS.md` / live recipe |
| **Fixture** | `missing_fixture`, HTTP 404 on seed job, `fixture_version` mismatch, unexpected pre-existing build state | Seed/container contract in `dev/seed/` or `dev/docker/` disagrees with the scenario precondition |
| **Infrastructure** | `environment_error`, `health_check_failure`, HTTP 401/403/5xx, dead container/tmux, low disk, `collection_errors` | Host/Docker/Jenkins/tmux failure independent of app behavior |

Do not guess a cause from the category alone. If evidence cannot separate two buckets, state the competing hypotheses and the exact next check that distinguishes them.

Done when symptom, confirmed cause (or explicit competing hypotheses), and missing evidence are written down separately.
