# Favorites scope

`f` (or Command Palette `P` → `Favorites`, or `ctrl+p` → `S`) opens the shared
transparent framed search picker in Favorites (`╭─ Favorites` title,
`Search Favorites...` placeholder, `No saved favorites` when empty,
`Loading favorites...` while the store loads). The same list contains jobs, folders, and multibranch
pipelines; icons identify each type (`⚙` job, `` folder, `` multibranch), and
favorited items display a bookmark icon (``) in job headers, folder summary
headers, and parent folder child rows. Favorites are stored per server in
`runs.db`.

## Driving it with jt

Start from a fresh `jt up` and `jt doctor`. Check that `select count(*) from favorites`
returns `0` via `jt db`, and capture the initial screen with `jt snap`.

1. Open `mobile-app` via [Jenkins search](./search-and-browse.md) and wait for
   `│▸ .*#[0-9]+`. Press `F`, wait for `Added to favorites` (the job header
   shows ``; pressing `F` again unfavorites it in place with
   `Removed from favorites`), then press `f` and wait for `╭─ Favorites` and
   `1 item`. Check that the focus-colored divider spans the picker above the
   results without repeating a scope label on the right. The help row shows
   `S switch scope` and `enter focus results`. With the input focused, no row
   is highlighted. Press Enter to focus and highlight the first row (`▸`)
   without opening it. Verify the help rows show `enter navigate`,
   `d remove favorite`, and `r go to run history`, then Tab to return to the
   input.
2. Type `DevTeam/Frontend` without Enter; `mobile-app` should still match.
   Snap the picker. Verify `url`, `server_id`, and `kind` in `favorites`; expect
   `http://127.0.0.1:8080/job/DevTeam/job/Frontend/job/mobile-app/`, `local`, `job`.
3. Clear with `C-r`, type `Backend`, and wait for `No matching favorites`.
   Press `S` (Shift+S), wait for `╭─ Global Search` and `1 item`, then snapshot
   the preserved `Backend` query and its result. Enter opens the folder.
4. Wait for `$J crumb RUN 'DevTeam.*Backend'` and `$J wait RUN '[0-9]+ items'`
   (the folder page drops keys while loading), then press `F` from the Backend
   folder listing to favorite Backend itself, not its selected child. Press `f`
   and wait for `2 items`; snapshot the mixed results. Check for the gear on
   the job and folder icon on Backend, with names aligned and no star column.
   Verify SQLite contains both `folder` and `job`.
5. `Tab r` on Backend warns `Containers have no run history`. `j r` opens
   My Runs filtered to the job. Press `f` again, type `Backend`, then press
   Enter to focus results and Enter again to open the folder.
6. Open `f` again, then `Tab d` on Backend. Wait for `Removed from favorites`
   and `1 item`; verify only the job remains in SQLite and snap the result.
7. Close with `C-c`, reopen with `f`, and verify the remaining job is still listed.

Note: uppercase `S` (`toggle_scope`) is intercepted before text entry in the
picker, so typing `S` switches scopes rather than entering `'S'`.

See [server selection](./server-selector.md) for the server isolation check.
Finish with `jt down RUN`.

## Automated E2E scenario

`favorites-lifecycle` in `dev/e2e/favorites_scenario.go` (suite `smoke`)
automates the `f` Favorites entry point end to end: empty start, Global Search
for `DevTeam/Frontend/mobile-app`, selected build row, `F` add + toast/bookmark,
picker open state (title, `1 item`, focused input, no selection), `Enter`
selection + updated help without opening the job, overlay rejection of the
underlying job, read-only SQLite verification (`server_id`, `url`, `kind`),
state-retaining restart persistence, removal via `d`, close/reopen empty proof,
and named before/after snaps.

In `task test:e2e -- -coverage`:
- `favorites-lifecycle` (`smoke`, `dev/e2e/favorites_scenario.go`) covers `favorites/open-key`, `favorites/add-from-job`, `favorites/focus-results`, `favorites/filter`, `favorites/restart`, and `favorites/remove-from-picker`.
- `search-shortcuts-palette-scope` (`full`, `dev/e2e/search_scope_scenario.go`) covers `favorites/open-key`, `favorites/open-palette`, and `favorites/open-scope-switch` alongside Global Search palette/scope/query checks.
- `favorites-folder-and-job` (`full`, `dev/e2e/favorites_folder_scenario.go`) covers `favorites/remove-from-job`, `favorites/toggle-from-folder`, `favorites/open-result`, `favorites/history-job`, `favorites/history-container`, `search-and-browse/folder-from-favorites`, `job-and-build/job-from-favorites`, and `trigger-and-my-runs/my-runs-from-favorites`, including type icons (`⚙`, ``), aligned names, parent-path filtering, and read-only per-server SQLite rows (`folder` and `job`). It restarts cleanly before revisiting `Backend` from Favorites to avoid the pre-existing duplicate-ID eviction log in `Router.pushToStack` (`src/ui/router/router.go`, tracked as `ATM-69`).

```bash
task test:e2e -- -scenario favorites-lifecycle
task test:e2e -- -scenario favorites-folder-and-job
task test:e2e -- -scenario search-shortcuts-palette-scope
```

Visual baselines for the Favorites picker live in `dev/e2e/baselines/favorites/` (160x45 open/selected, 120x35, 80x24, 48x20); compare a live deterministic capture with `$J snapshot RUN <name> --dir dev/e2e/baselines/favorites --dialog Favorites`.
