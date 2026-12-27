# E2E standards

Rules for repeatable terminal scenarios. See the [design and roadmap](docs/e2e.md) for what exists, the [authoring skill](.agents/skills/jenktui-e2e-tests/SKILL.md) for execution, and the [investigation skill](.agents/skills/investigate-jenktui-e2e/SKILL.md) for triaging failed runs. [Completion gates](CODING_STANDARDS.md#completion-gates), [verification maintenance](CODING_STANDARDS.md#verification-maintenance), and [live verification](CODING_STANDARDS.md#live-verification) still apply.

## Same-change coverage

- For a user-facing change, enumerate affected entry points and observable outcomes in the change summary: direct keys, palette actions, in-view actions, alternate routes and changed defaults as applicable. For each, cite the scenario and live recipe that cover it, or identify the gap and why that route is recipe-only. Do not count one entry point as proof of another.
- Add or update automated coverage for the changed journey or regression and update its matching [live recipe and index](.agents/skills/verify-jenktui/features/README.md) in the same change. Reuse scenarios for shared behavior; automate alternate entries when routing or key handling is itself at risk. If automation is blocked, document the uncovered behavior, reason, live evidence if available, and follow-up. Unavailable verification is not a pass.
- Keep scenario and route IDs stable. Add entry points and observable outcomes to the [route catalog](dev/e2e/coverage_routes.json), and register scenarios in [`registerDefaultScenarios`](dev/e2e/scenarios.go) with suite, seed profile, description, `Run` and exact `Routes` IDs. Update the reviewed registration baseline, run `task validate:e2e`, and inspect the mapping with `task test:e2e -- -coverage`. Follow the [adoption process](docs/e2e.md#registration-validation-and-adoption). `RecipeID`, if used, is a failure-bundle label, not a coverage claim. Document changed harness contracts and update their offline tests alongside the implementation.

## Scenario contract

- Drive the real binary through terminal input and assert rendered behavior using [`dev/driver`](dev/driver/). For side effects use separate read-only observations of scenario-owned SQLite/config or the disposable Jenkins API. Never mutate app internals, database rows or Jenkins to manufacture the expected result of a user action.
- Use the smallest supported fixture profile; verify its preconditions before driving. Keep application state in `ScenarioContext`; only use a state-retaining restart when that persistence is part of the proof. Scenarios must run alone and in suite order without depending on another scenario. Because Jenkins is suite-owned, do not assume a fresh controller per scenario. Scope new mutable Jenkins resources to the run (`OwnedJobName`) and register teardown (`DeferCleanup`) when acquiring them; preserve shared fixture contracts for subsequent scenarios. Never target developer or shared Jenkins.
- Assert the narrowest stable region, and match the semantic signal: selected row, active pane, scoped text, or style/layout only when it is the contract. Evaluate related clauses on the same frame. Use `Absent` or `NoSelection` inside a known region; use `RegionGone` for dismissal and verify the resulting destination when relevant. A matching background string does not prove a dialog's contents or selection.
- Wait for a bounded, observable condition rather than sleeping. Use a single-frame assertion for an immediate invariant, readiness polling for asynchronous transitions, and stability for a claim that must hold across samples. Poll observations, not the action. In particular, never repeat a trigger just because its confirmation was slow.

## Boundary checks

Run `task lint:e2e` before live runs. Put scenario implementations, their helpers
and offline assertions in `dev/e2e/*_scenario.go` and `*_scenario_test.go`
(the existing `scenarios.go` and `scenarios_test.go` are also checked). Keep
fixture writes and process setup in reviewed framework code, not in scenario
files. See the [enforcement table](docs/e2e.md#scenario-boundary-enforcement)
for checked capabilities and reviewer responsibilities.

## Evidence and intentional changes

- Name checks and milestone captures after the behavior. Preserve expected and observed evidence and the original failure; begin triage with the suite summary and [failure bundle](dev/e2e/FAILURE_BUNDLE.md) when present. Review artifacts before sharing and never commit run output, credentials or application state. Especially distinguish the sanitized bundle from raw transcripts and logs.
- If a change intentionally invalidates an expectation, record the old and new contract and compare the affected scoped checks and live evidence. Update only the expectations or fixtures that express the new contract, retaining unrelated negative and side-effect checks. Prefer semantic checks over full-screen goldens; if a tracked baseline changes, review its diff and explain why each changed expectation is correct. Captured screens are diagnostics, not automatically accepted goldens.
- Fix or report unexpected failures. Do not broaden matches, drop negative or persistence checks, add blind retries, or silently regenerate baselines to get a pass. Diagnose fixture, environment and product failures separately. If a check must be deferred or skipped, declare a [tracked exception](docs/e2e.md#temporary-exceptions) for a registered scenario and make the scope, reason, alternative evidence (or lack of it), and follow-up visible in the change summary; never report it as passing.
- Completion evidence includes offline checks, selected live scenario and matching recipe results for behavior changes, and confirmation that owned resources were cleaned up. Include scenario IDs, verdicts and artifact locations, plus any blocked checks. Use only owned-run cleanup; never reset a developer controller to recover an E2E run.
