# Completion footer

A build completion shows one colored footer toast per completion per server session. Retrying a failed desktop notification or acknowledgement must not redisplay that toast.

## Sub-features

- `completion-footer-once`: the semantic colored toast pill (`NotiSuccess`/`NotiError`/`NotiWarning`/`NotiSkipped`/`NotiInfo`, 5s TTL with generation-guarded cleanup, visible over dialogs) expires and stays absent on delivery retries; deduplication resets on server switch.
- `completion-footer-recovery`: delivery retries still run after the toast expires (desktop/sound settings can also be toggled live via Command Palette `P` → `Notification Style`).

## How to get to it (user POV)

Trigger `DevTeam/Frontend/mobile-app` from its job page and keep the page open through completion. The app shell handles completions independently of the active page.

## Driving it with jt

Preconditions: local seeded Jenkins; a fresh isolated RUN. This recipe deliberately makes desktop delivery fail without launching host popups.

- **Launch:** run `env -u DISPLAY -u WAYLAND_DISPLAY DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/jenktui-no-notification-bus JT_CONFIG_JSON='{"poll_interval":3,"notification":{"desktop_enabled":true,"sound_enabled":false}}' $J up RUN`, then `$J doctor RUN`. The bus path must not exist. If installed fallback tools deliver a real popup, this is not a failure-path proof.
- **Trigger:** use the canonical mobile-app search sequence in the live skill; wait for `│▸ .*#[0-9]+` and `Checkout`, `$J snap RUN before`, then `$J keys RUN C-b && $J wait RUN 'Are you sure' && $J keys RUN y && $J crumb RUN 'Build triggered'`.
- **Completion:** `$J crumb RUN 'Build #[0-9]+ completed: Success' 90 && $J snap RUN completion` (check the colored toast pill in `completion.ansi`; the toast renders to the left of `? help` and only matches `$J crumb` while help is collapsed). Record the actual build number.
- **Retries:** inspect `$J log RUN 40` for repeated `WARN` entries containing `completion delivery was not acknowledged`. Poll `$J screen RUN` until the toast disappears (~5s TTL), then sample for at least 10 seconds across multiple retries. Fail if the same completion toast reappears. Save samples and `$J snap RUN after-retries`.
- **Side effects:** `$J db RUN 'select build_id,status from runs'`, `$J db RUN 'select build_id,delivered_at from completion_outbox'`, and `$J jenkins RUN '/job/DevTeam/job/Frontend/job/mobile-app/lastBuild/api/json?tree=number,result,building'`. Jenkins and the stored run must agree on the completed build. Record acknowledgement state separately from footer behavior.
- **Cleanup:** `$J down RUN`, including after failures.

## Gotchas

- The footer is deduplicated independently of desktop delivery. Its absence does not prove that desktop delivery succeeded or that the outbox was acknowledged correctly.
- `ackCallback` releases and signals redelivery immediately without backoff before `completionDeliveryDoneMsg` is processed; retries log at `WARN` (not `ERRO`) rapidly while unacknowledged, and an async race with `forgetCompletionNotification` can occasionally acknowledge `delivered_at` early on desktop failure.
- `TestCompletionRetryDoesNotRepeatFooter` covers both desktop and acknowledgement failures, plus recovery, without requiring a broken host service.
- Verified footer expiry/no reappearance against local Jenkins in `dist/verify/footer-retry-live/` (mobile-app #95) and re-verified 2026-12-21 in `dist/verify/maint-comp/` (mobile-app #124, forced D-Bus failure, `WARN` retries logged, toast stayed absent over 11s post-expiry). This proves the footer behavior, not outbox acknowledgement semantics.

## Automated E2E scenario

`completion-footer-retry` (suite `full`, [`dev/e2e/completion_scenario.go`](../../../../dev/e2e/completion_scenario.go)) covers `completion-footer/trigger-from-job` and `completion-footer/delivery-retry` with `WithIsolatedNotifications()` (`DISPLAY`/`WAYLAND_DISPLAY` unset, `DBUS_SESSION_BUS_ADDRESS` pointed at a nonexistent per-scenario socket), verifying footer placement left of `? help`, the semantic success background SGR (`\x1b[48;2;63;185;80m`) wrapping the toast text, TTL expiry within 10s, at least 2 `completion delivery was not acknowledged` warnings in `jenktui.log` (failing on log read errors), 10s post-expiry absence, and Jenkins/SQLite agreement (`runs`, `trigger_intents`, and exactly 1 `completion_outbox` row for the build with `status=SUCCESS` and `delivered_at=0`). Run with `task test:e2e -- -scenario completion-footer-retry`.
