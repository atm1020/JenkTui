# Error dialog HTML diagnostics

JSON-response errors can offer the original HTML through an explicit clipboard action. The error overlay renders on the shared framed dialog shell (`╭─ <title> ─── error ─╮`, error-accent border without a raw emoji prefix, shared transparent dialog surface, wrapped details, and a divider-separated footer hint row). It renders only the error summary and a sensitive-data warning. Captured HTML stays in memory, is limited to 256 KiB, and is released when the dialog closes.

## Sub-features

- `error-framed-shell`: error overlays use the rounded titled frame with error accent styling (no `❌` prefix), readable wrapped details, and a footer key-hint row (`esc close`, plus `y copy HTML` when HTML is captured) while dimming focus accents on the covered page.
- `error-html-copy`: `y` (`key_map.dialogs.error.copy_html`) sends the captured HTML bytes, not the summary, through Bubble Tea's clipboard command.
- `error-html-warning`: warn about sensitive data and identify incomplete captures.
- `error-no-html`: ordinary errors have no copy action.
- `error-close`: `esc` (`key_map.dialogs.error.close`) closes without copying; copy does not close the dialog.

## How to get to it (user POV)

The shared error overlay appears when an operation reports an error. A reproducible HTML case is opening a build deleted from Jenkins after its job page loaded. Trigger/replay errors use the same overlay when they retain the HTML-response error.

## Driving it with jt

Preconditions: local Jenkins and seed data; `up` and `doctor` passed. Use a disposable pipeline named `html-copy-diagnostic` with one completed build. Set `JT_CONFIG_JSON='{"poll_interval":3600,"notification":{"desktop_enabled":false}}'` before `up` so the selected build remains in the loaded job window. Use the gojenkins version pinned in `go.mod`, without a local workspace override.

- **Open disposable job:** `$J keys RUN C-p && $J wait RUN 'Global Search' && $J type RUN html-copy-diagnostic && $J keys RUN Enter && $J wait RUN '1 item' && $J keys RUN Enter && $J crumb RUN html-copy-diagnostic && $J wait RUN '│▸ .*#1'`. Snapshot with `$J snap RUN error-before`.
- **Cause a real HTML failure:** delete only that disposable build using local Jenkins administration, then `$J keys RUN Enter && $J wait RUN 'copy HTML' && $J snap RUN error-html`. Expect HTTP 404, an HTML explanation (note the summary wraps across lines in the dialog, so wait on `'copy HTML'` or `'HTML may contain sensitive data'` rather than an unwrapped single-line phrase), without rendering the page source.
- **Copy:** `$J keys RUN y && $J wait RUN 'HTML sent to clipboard' && $J snap RUN error-copied`. This writes the clipboard. Inspect the terminal's OSC 52 transfer without logging its body; record decoded byte count and an HTML-signature assertion only. The confirmation inside the dialog hint block proves dispatch, not acceptance by the host clipboard.
- **Close:** `$J keys RUN Escape`, wait until `'HTML may contain sensitive data'` disappears from `$J screen RUN` before snapping `$J snap RUN error-closed` (closing happens asynchronously via `CloseDialogMsg`). Run `doctor`, then `down`, and delete the disposable job.
- **Unavailable and truncated captures:** the deterministic dialog tests cover no-body errors, truncation, custom bindings, and exact clipboard-message bytes: `go test ./src/ui/components/dialogs/errorpage`. These are unit evidence, not live clipboard evidence.

Verified 2026-12-21 (`dist/verify/maint-err/`): disposable `html-copy-diagnostic` build #1 deleted, real HTTP 404 HTML overlay shown, `y` displayed `HTML sent to clipboard`, `Escape` closed cleanly, disposable job removed.

## Gotchas

- HTML can contain private data or credentials. Review it locally before sharing; keep actual HTML out of screenshots, logs, and verification artifacts.
- The runtime capability uses `errors.As`, so `%w` wrappers preserve copying; errors recreated with `%v` do not.
- Capture applies to HTML JSON-decoding failures; it does not change successful HTML replay responses or imply that every HTTP failure retains a body.
- Clipboard support depends on the terminal's OSC 52 policy. `y` sends a request; it cannot verify the host clipboard.

## Automated E2E scenario

`error-details-dialogs` (suite `full`, [`dev/e2e/error_details_scenario.go`](../../../../dev/e2e/error_details_scenario.go)) covers `error-details/open-deleted-build`, `error-details/ordinary-error`, `error-details/copy-html`, and `error-details/close` using `FaultProxy.SetPathResponse` with synthetic HTML/plain-text bodies (never real Jenkins HTML) and the private detached tmux server's `set-clipboard on` buffer to capture OSC 52 writes without touching the host clipboard. It verifies the framed `error` subtitle, 404 HTML warning without rendering the body marker, `y` copy confirmation keeping the dialog open, exact synthetic HTML match in `Session.PasteBuffer`, `Escape` dismissal back to the `mobile-app` job view, and a non-HTML 500 trigger error without warning or `copy HTML`. `error-details/trigger-error` and `error-details/replay-error` remain gaps because `job.InvokeSimple` does not retain an HTML body on HTTP 500 `/build`. Run with `task test:e2e -- -scenario error-details-dialogs`.
