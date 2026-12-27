# Server selector and connection setup

With several Jenkins servers configured, JenkTui asks which one to use at
startup unless it remembers a last server. `ctrl+s` switches servers at any
time outside dialogs/text input. Each server has its own favorites and My
Runs. The picker also opens connection setup, including an optional private
CA certificate and a read-only test before saving.

## Sub-features

- `server-startup-picker`: with 2 or more servers and no `last_server_id`,
  the app starts on the framed `╭─ Select Jenkins server` dialog (with top-right
  server count, top/bottom vertical breathing padding, and `·`-separated footer
  hints), which aligns server name and URL columns with a full-width selection
  highlight and `▸` pointer (scrolling with a bottom-right range readout on
  short windows). Dismissing the startup picker with `ctrl+c` falls back to the
  first server without writing `last_server_id`.
- `server-pick`: Enter connects. The home splash shows that server's URL and
  Jenkins version, and the footer identity badge shows `<user> · <ServerName>`.
- `server-remember`: the choice is written to `config.json` as
  `last_server_id`, so the next start skips the picker.
- `server-switch`: `ctrl+s` (or Command Palette `P` → `Switch Server`) reopens
  the framed picker from any page and marks the active server row with a
  right-aligned `current` badge when width allows. Picking another server
  returns to home, updates the footer identity badge, and updates
  `last_server_id`.
- `server-scope`: favorites and My Runs rows are keyed by server id. Data
  created on one server does not show on another.
- `server-setup`: `a` opens the framed `╭─ Set up Jenkins server` dialog and
  `e` opens `╭─ Edit Jenkins server` for the selected connection. Active fields
  show a `▸` label pointer and themed input focus; Tab and Shift+Tab change
  fields; `ctrl+a` reveals the optional `CA certificate (PEM)` field (and adds
  `advanced` in the top border). Enter shows a pinned `● Testing connection…` /
  `● Saving server…` status banner or wrapped `×` validation error banner; `esc`
  or `ctrl+c` cancels (including an in-flight test, though keys are ignored
  while saving), returning to the picker when servers exist or quitting cleanly
  without creating `server.json` on 0-server first-run.
- `server-delete`: `d` (configurable via `key_map.dialogs.server_selector.delete`)
  opens the framed `Confirm` dialog (defaulting to `No`, showing only the server
  name and never exposing credentials). Cancelling (`n`/`esc`) returns to the
  picker with the cursor and config unchanged. Confirming (`y`) removes the
  server from `server.json` atomically, clears `last_server_id` when it matched
  the deleted server, shows a `Deleted server "<name>"` toast, and:
  - for a non-current server, reopens the picker with the cursor clamped and the
    active server intact;
  - for the active server when others remain, disconnects and reopens the picker
    (dismissing with `ctrl+c` switches safely to the first remaining server);
  - for the last configured server, clears all connection state and opens
    first-run `Set up Jenkins server` (where `esc`/`ctrl+c` quits cleanly).
- `server-token`: editing never loads the stored token into the form;
  leaving its placeholder (`**..`) unchanged keeps the credential behind the
  setup boundary, with inline guidance directly beneath the `API token` field.
- `server-ca`: a private-CA HTTPS endpoint requires a readable PEM CA path.
  A failed connection test keeps the form open without saving; a successful
  test saves and connects to the edited server.

## How to get to it (user POV)

- Start the app with several servers in `server.json`.
- Press `ctrl+s` (or open Command Palette `P` → `Switch Server`) from a normal,
  non-modal page.
- In the picker, `a` opens new setup, `e` edits the selected row, and `d`
  prompts to delete the selected row (gated behind confirmation).
- With no configured servers, startup opens setup directly. Ordinary
  `jt up` always provisions a server; that first-run route needs a separate
  isolated no-server launch, not deletion of a developer's configuration.

## Driving it with jt

Preconditions:

- Start with `JT_SECOND_SERVER=1 $J up RUN`, which prints
  `state=server-picker`. Both servers point at the same local Jenkins URL, but
  the footer identity badge distinguishes them (`admin · Local` vs
  `admin · Local B` on wide terminals). Combine that with `last_server_id` and
  server-scoped data as proof.
- `CFG=${TMPDIR:-/tmp}/jenktui-verify/RUN/home/.config/JenkTui/config.json`

Steps:

- **Startup picker.**
  - Run `$J snap RUN server-startup-picker`. It shows the framed
    `╭─ Select Jenkins server` dialog with top/bottom breathing padding,
    aligned `Local` and `Local B` rows, and no `current` badge yet.
- **Pick the first server.**
  - Run `$J keys RUN Enter && $J crumb RUN 'Local.*home' && $J wait RUN 'Jenkins +[0-9]+\.[0-9]+'`.
  - Proof: `python3 -c "import json;print(json.load(open('$CFG'))['last_server_id'])"`
    prints `local`.
- **Switch.**
  - Run `$J keys RUN C-s && $J wait RUN '╭─ Select Jenkins server'`. Confirm the
    `Local` row shows `current`.
  - Run `$J keys RUN j Enter && $J crumb RUN 'Local B.*home' && $J wait RUN 'Jenkins +[0-9]+\.[0-9]+'`
    (do not wait on bare `home` alone: the footer keeps showing `Local │ home`
    while the picker is still open).
  - `last_server_id` is now `local-b`.
- **Scoped data.**
  - On Local B, open `mobile-app` (the canonical sequence), press `F`, then
    `f`, and wait for `$J wait RUN '1 item'`.
  - Close the Favorites dialog with `$J keys RUN C-c` and wait until
    `╭─ Favorites` disappears from `$J screen RUN` (modal dialogs swallow `C-s`,
    and the centered dialog leaves the left `│▸ .*#[0-9]+` column visible while
    still open), then run `$J keys RUN C-s && $J wait RUN 'Select Jenkins server'`,
    then `$J keys RUN Enter && $J crumb RUN 'Local │ home' && $J wait RUN 'Jenkins +[0-9]+\.[0-9]+'`,
    then `$J keys RUN f` and wait for `$J wait RUN 'No saved favorites'`.
  - Run `$J db RUN 'select server_id,name from favorites'`. The only row
    is `local-b`.

- **Setup and private-CA trust.**
  - For the local TLS fixture, run `task certs` and `task jenkins:tls`.
    Export `JT_JENKINS_URL=https://localhost:8443` and
    `JT_CA_CERT="$PWD/dev/docker/tls/ca.pem"` for **all** harness commands,
    then start a fresh RUN with `JT_SECOND_SERVER=1` and run `doctor`.
  - From the picker, `a`, wait for `Set up Jenkins server`, then `C-a`,
    wait for `CA certificate`, and snap. `Escape` or `C-c` returns to the picker.
  - Press `e`, wait for `Edit Jenkins server`, then `C-a` and wait for
    `CA certificate`. Snap only the form (stored credentials are not loaded).
    Enter tests the unchanged fields, saves, and returns to authenticated
    home. Do not read or copy `server.json` as evidence.
  - Reopen the picker and edit its first row. Reveal CA with `C-a`; from
    the initial Name field, `Tab Tab Tab Tab C-u` clears the CA field.
    Enter must show `unknown authority`, not save. Snap the error.
  - Type the absolute CA path into that still-focused field, press Enter,
    and wait for the home breadcrumb and Jenkins version. Snap recovery.
- **Delete server (cancel, non-current, and last-server guard).**
  - With `JT_SECOND_SERVER=1`, open the picker (`C-s`), move to `Local B` (`j`),
    and press `d`. Wait for `Confirm` and verify the prompt names `Local B`
    without exposing credentials and defaults to `No`. Snap.
  - Press `Escape` to cancel and confirm the picker reopens with both servers
    still present and `Local B` still selected.
  - Press `d`, wait for `Confirm`, then press `y`. Wait for
    `╭─ Select Jenkins server` and `1 server`, confirm `Local B` is gone and
    `Local` remains `current` with toast `Deleted server "Local B"`. Snap.
  - Deleting the active server when another remains warns that you will
    disconnect and return to the selector; deleting the last server warns that
    you will return to Server Setup and clears `last_server_id`.
- **Remembered startup.**
  - `jt` has no built-in `restart` command; to test remembered startup directly,
    select Local B, confirm `last_server_id == "local-b"` in the isolated
    `config.json`, then start the RUN's binary in a fresh tmux pane with the
    same isolated `HOME` (or pre-seed `last_server_id` via `JT_CONFIG_JSON` with
    `JT_SECOND_SERVER=1 $J up RUN` and confirm `state=home` without a picker).

Historical verification: 2026-10-03 (`dist/verify/proof-server/`). Setup,
private-CA failure/recovery, Favorites scope, and remembered restart were
re-driven 2026-11-08 (`dist/verify/maintain-server/`). Automated coverage:
`task test:e2e -- -scenario server-identity-lifecycle` covers startup picker,
`Local`/`Local B` switching by `ctrl+s` and palette (`P` → `Switch Server`),
scoped Favorites and empty My Runs isolation, local add/edit/delete confirmation
(default `No`, cancel, confirm), and remembered startup on restart. TLS/private
CA and 0-server first-run setup remain recipe-only.

## Gotchas

- A failed `up` with two servers used to look like "app did not reach the
  home view". The picker is now accepted as ready, so check `state=` in the
  `up` output.
- Switching servers always returns to home and clears history.
- Each fresh picker initially selects the first row, not the active server.
- `doctor` and `jenkins` take connection options from the current environment;
  keep the TLS exports set even though the app has its own saved CA path.
- Never point the second entry at a real server. `jt` reuses the local
  Jenkins URL and credentials for both entries.
