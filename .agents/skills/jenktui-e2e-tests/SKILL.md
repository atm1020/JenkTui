---
name: jenktui-e2e-tests
description: Author or maintain JenkTui terminal E2E scenarios for user-facing feature changes, regression fixes, and test maintenance. Use to choose fixtures, assert terminal behavior and side effects, and review offline and live results.
---

# Author JenkTui E2E scenarios

Follow the [E2E standards](../../../E2E_STANDARDS.md). Use [verify-jenktui](../verify-jenktui/SKILL.md) separately for exploratory verification and the matching live recipe; a scripted pass does not replace that gate.

1. **Map the journey.** Run `task test:e2e -- -coverage` and find the matching [live recipe](../verify-jenktui/features/README.md). Update the catalog and reviewed baseline, and register only the exact `Routes` asserted by the scenario. Follow the [adoption process](../../../docs/e2e.md#registration-validation-and-adoption). Extend the smallest scenario that owns the journey, or register a new one. Pick the smallest supported seed profile in the [design](../../../docs/e2e.md#design-in-use); use `VerifyBaseline` and scenario-local setup. Done when each changed entry point maps to a scenario or an explicitly justified recipe-only check, and the fixture already has (or deterministically creates) the starting state.
2. **Prove the transition.** Start with `ScenarioContext.Start`, send user keys, and check a bounded `driver.CheckSpec` on the dialog, pane, or footer that owns the behavior. For example, [Favorites](../../../dev/e2e/favorites_scenario.go) checks no selected row on open, then `Selected(favoritesJobName)` and updated help in the same dialog after `Enter`. It also demonstrates how to reject matching text behind the overlay. For [CLI prototyping](../verify-jenktui/SKILL.md#drive) use `go run ./dev/jt assert --help`; for Go timing see [`AssertOptions`](../../../dev/driver/assert.go). Done when the check distinguishes correct behavior from a plausible wrong result, not just text appearing somewhere.
3. **Prove the effect.** Check actual app-owned state read-only after the terminal action: Favorites checks the row's server, URL and kind; [trigger/My Runs](../../../dev/e2e/trigger_scenario.go) correlates a single accepted action with Jenkins before [following it to completion](../../../dev/e2e/trigger_follow.go). Take named snapshots at useful milestones. Done when the UI and each promised durable/remote effect have separate evidence, and any owned mutable resources have registered cleanup.
4. **Run offline, then live.** From the repo root in the dev shell, check the following. Provision the image as described in the [developer quickstart](../../../README.md#end-to-end-scenarios); `task test:e2e -- -help` is the authoritative runner flag reference.

   ```bash
   go test ./dev/driver ./dev/jt ./dev/e2e
   task lint:e2e
   task validate:e2e
   task test:e2e -- -list
   task test:e2e -- -scenario favorites-lifecycle  # substitute the changed scenario ID
   ```

   For a fresh-checkout walkthrough, use the commands above as-is and compare the result with the [Favorites recipe](../verify-jenktui/features/favorites.md#automated-e2e-scenario). Try `go run ./dev/e2e -scenario no-such-scenario`: expect `unknown scenario` and `exit status 2` from the runner (the `go run` wrapper itself exits 1), with no Jenkins startup. For a selection-assertion negative control in a disposable checkout, temporarily replace `driver.Selected(favoritesJobName)` in `verifyFavoritesOpenAndSelect` with `driver.Selected("no-such-favorite")`, then rerun the live scenario. It must fail at the scoped selection check even though the correct row is rendered. Restore the original and do not commit the probe. Done when offline checks pass, the targeted live scenario and any relevant combined selection have a verdict, and unavailable prerequisites are reported rather than inferred away.
5. **Review and report.** Compare changed expectations against the old and new behavior per the [evidence rules](../../../E2E_STANDARDS.md#evidence-and-intentional-changes). Read `summary.json` in the printed evidence directory (including `counts`, `missing_ids`, `build_ms`, and `env_setup_ms`; format it with `go run ./dev/pre2e -summary <summary.json>`) and [overlay it on the route inventory](../../../docs/e2e.md#route-inventory-and-run-evidence). For failures, check the scenario's `failure-bundle/summary.md` and `manifest.json` if present. Run the separate live recipe when applicable and the [completion gates](../../../CODING_STANDARDS.md#completion-gates). Done when the change summary accounts for entry points, baseline changes, check verdicts, evidence paths, cleanup and any gaps.
