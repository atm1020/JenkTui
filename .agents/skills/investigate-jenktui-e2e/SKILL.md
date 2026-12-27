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

## Workflow

1. **Read the bundle offline.** Start with `summary.md`, `manifest.json`, and `events.json` before starting Docker or Jenkins.
2. **Inspect saved frames and cells offline.** Run `jt inspect` against the bundle directory to check regions, cells, and recorded assertions.
3. **Classify symptoms before causes.** Separate product, assertion, fixture, and infrastructure signals from confirmed root causes.
4. **Reproduce live with trusted code only.** Gate untrusted PR artifacts behind `--dry-run` first and explicit `--trust-pr-code` approval before running code.
5. **Apply a fix, rerun targeted checks, and compare evidence.** Report before/after verdicts and related regression checks; keep retry-only passes and offline inspection distinct from a verified live fix.
