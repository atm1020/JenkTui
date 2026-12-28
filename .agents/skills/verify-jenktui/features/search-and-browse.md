# Global search and folder browsing

Global search lets the user find any Jenkins job or folder by name with
Jenkins's own search. Selecting a result opens the job page or the folder
listing, and `b` walks back through navigation history.

## Sub-features

- `search-open`: `ctrl+p` (or `P` → `Search Jenkins`) opens the shared search
  picker in a transparent rounded frame titled `╭─ Global Search` with a
  single-line query input (`> Global Search...`) above a plain focus-colored
  horizontal divider. The divider below the input highlights when the input is
  focused, and the divider below the results highlights when the results list
  is focused (`Tab` or `ctrl+k`/`ctrl+j` switch focus). The top border shows
  `N item(s)` (or `shown/total items` while filtering, `Loading…` while
  searching), the bottom border shows `pos/total`, and the help area uses the
  standard `bubbles/help` view (`ctrl+g` toggles full multi-column help).
- `search-scope`: `S` (Shift+S) switches between Jenkins and [Favorites](./favorites.md), preserving the query. Switching to Jenkins submits a nonempty query.
- `search-query`: typing a name and pressing Enter lists matching items with
  `N item(s)`, a leaf name, and a parent `»` breadcrumb (or `(root)` for
  top-level items, or dimmed `group` label for non-item hits) on the next line;
  no URL is displayed. Each row is two lines separated from the next by a faint
  `─` rule; the selected row shows a `▸` pointer and full-width highlight, and
  the right side shows a status glyph (when Jenkins reports one) plus a type
  label (`Pipeline`, `Folder`, `Multibranch`, `Freestyle`, `Item`, or
  `Not openable` for nodes/views/users). When results are focused, `/` filters
  the returned rows locally (`Find: `); Enter keeps it (`Filter: "…"  (Esc
  clears)`), Esc clears it. Jenkins `< 2.492` shows
  `Legacy search enabled (server version < 2.492)` in its own section.
- `search-clear`: `ctrl+r` clears the input.
- `search-open-job`: Enter on a job result opens its loading page immediately,
  even when the result's class is unresolved. Unsupported kinds show the
  existing navigation notice in-page with a Back-key hint; non-item URLs stay
  in the dialog and emit footer warning `Navigation to "<label>" is not supported`.
  Navigating to the active view emits `Already on this page`.
- `search-open-folder`: Enter on a folder result opens the folder listing:
  a `╭─ folder` (or `╭─ multibranch`, with `─ <DisplayPath>` on nested
  containers) summary frame with the container's name, optional bookmark (`F`
  toggles favorite on the container itself), and breakdown such as
  `8 pipelines  ·  1 freestyle`, above an `╭─ items` (or `╭─ branches`) frame
  with faint `─` row separators whose top border ends in `N items` and whose
  bottom border shows `pos/total` (showing `Loading children...`,
  `Could not load children.`, `No items`, or `No matching items` as
  appropriate; orphaned/disabled pipelines render struck-through). Columns are
  `TYPE NAME STATUS W LAST SUCCESS LAST FAILURE LAST DURATION` on a wide
  terminal; narrower terminals drop last duration, then last failure, then
  the type label, last success, weather, and finally the status label (keeping
  status icon and `NAME`).
- `browse-folder`: in a folder, `j`/`k` move the selected `▸` row, and Enter
  opens the selected child, including a loading state for known pipelines.
  Back restores the selection on the child you left.
- `filter-folder`: `/` (`key_map.folder.search`) opens ` / ` (`name…`
  placeholder) in the listing header; fuzzy-typing narrows the rows and the
  readout becomes `shown/total items`. Enter (or `up`/`down` on a match) keeps
  the filter (`Filter: "…"  (Esc clears)`), Esc clears it.
- `nav-back`: `b` returns to the previous view. `]` goes forward again.

## How to get to it (user POV)

- Press `ctrl+p` (or `P` → `Search Jenkins`) from any page (home, job, build, My Runs).
- To open a folder or job, select a search result, a Favorites row, or a row
  in another folder listing.

## Driving it with jt

Preconditions:

- The instance is ready and on the home view (`$J screen RUN` shows the
  splash, and the footer reads `home`).

Steps:

- **Open search.**
  - Run `$J keys RUN C-p && $J wait RUN 'Global Search'`.
  - The search dialog appears over the current view with `╭─ Global Search`
    and `> Global Search...`.
- **Search for a job.**
  - Run `$J type RUN mobile-app && $J keys RUN Enter && $J wait RUN '1 item'`.
  - The result shows `mobile-app` above `DevTeam » Frontend`.
- **Open the job.**
  - Run `$J keys RUN Enter && $J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '│▸ .*#[0-9]+'`.
  - The footer breadcrumb matches `DevTeam.*Frontend.*mobile-app`, and
    the `[1] builds` pane is drawn, which means the page is ready for keys.
- **Search for a folder.**
  - Run `$J keys RUN C-p && $J wait RUN 'Global Search'`.
  - Then run `$J type RUN Backend && $J keys RUN Enter && $J wait RUN '[[:space:]]Backend'`.
- **Open the folder.**
  - Run `$J keys RUN Enter && $J crumb RUN 'DevTeam.*Backend' && $J wait RUN '[0-9]+ items'`.
  - The listing shows `ansi-color-log`, `api-service`, `log-heavy-job`, and
    so on. The footer matches `DevTeam.*Backend`.
- **Browse into a child.**
  - Inspect the child order first. With `ansi-color-log` first and
    `api-service` second, run `$J keys RUN j Enter && $J crumb RUN 'Backend.*api-service' && $J wait RUN '│▸ .*#[0-9]+'`.
    Otherwise use `j`/`k` to select the named child before Enter.
  - The footer matches `DevTeam.*Backend.*api-service`.
- **Back.**
  - Run `$J keys RUN b && $J wait RUN '[0-9]+ items' && $J wait RUN '▸ .*api-service'`.
  - The folder listing is back with `api-service` still selected.
- **Forward.**
  - Run `$J keys RUN ']' && $J crumb RUN 'Backend.*api-service'`.
  - Verified 2026-10-03 (`dist/verify/proof-search/`).
- **Filter the folder** (after Back, on the listing).
  - Run `$J keys RUN / && $J wait RUN ' / ' && $J type RUN api && $J wait RUN '[0-9]+/[0-9]+ items'`.
  - Then `$J keys RUN Enter && $J wait RUN 'Filter: "api"'`, and
    `$J keys RUN Escape` then wait for `Filter: "api"` to disappear and `NAME`
    to remain (`LAST SUCCESS` is dropped on narrower terminals).
  - Verified 2026-12-13 (`dist/verify/phase1-folder/`).
- **Proof.**
  - Run `$J snap RUN search-folder` after the folder opens.
  - Run `$J snap RUN search-back` after pressing `b`.

## Gotchas

- `Global Search` is both the dialog title (Jenkins scope) and the input's
  placeholder (`Global Search...`). The title stays while a query is typed;
  the Favorites scope titles the dialog `Favorites` instead.
- **App quirk:** uppercase `S` (`toggle_scope`) is matched before both text
  input and `/` local result filtering, so typing `S` switches scopes instead
  of entering `'S'` (lowercase `s` types normally).
- `Escape` does **not** close the search dialog. `ctrl+c` does, and it
  closes only the dialog. If no dialog is open, `ctrl+c` quits the app.
- Back history keeps only 3 views. After a longer path, `b` stops short of
  home. Note also that the Home footer reads lowercase `home` on initial boot
  and capitalized `Home` after returning via `b`.
- Each `ctrl+p` opens a fresh search dialog with an empty input; `ctrl+r`
  clears the query while the dialog is already open and the input is focused.
- Opening a pipeline or unknown-kind target first shows `Loading job...`, without job-page
  chrome. The breadcrumb identifies the destination, not readiness; keep
  waiting for `│▸ .*#[0-9]+` before sending job keys. The spinner can be too
  brief to capture on local Jenkins, so do not require it as a wait handle.
- Legacy HTML suggestions still need URL resolution before emitting a
  target; this change removes classification after resolution, not that lookup.
- Results come from Jenkins's search API, so a short query such as `app`
  can return many pages (`h`/`l` change page). Use exact seed names.
- The search box starts focused. Once results are shown, `j`/`k` (not arrow
  keys by default) move the selection instead of typing into the box. Press
  `Tab` (or `ctrl+k`) to move focus back to the input.
- `DevTeam/Backend` currently has 9 seeded jobs (`8 pipelines · 1 freestyle`).
  Use Jenkins's actual child count, not a fixed count or assumed ordering.
- The seed folders are `DevTeam`, `Ops`, `QA`, and `Dynamic`. The live
  Jenkins also holds extra top-level jobs from other work (such as
  `badge-*`). Do not count on exact top-level item counts.

## Automated E2E scenario

`search-job-build-log` in `dev/e2e/navigation_scenario.go` (suite `smoke`)
automates the Global Search (`C-p`) → exact `DevTeam/Frontend/mobile-app` job →
build → full console log (`L`, `z`) → back navigation (`z`, `1`, `b`, `b`) journey
without fixed build numbers, fixed sleeps, persistent mutations, or extra
fixture builds.

- Entry points: `C-p` (Global Search), `Enter` (submit search / open job /
  open build), `j` (move stage selection in `[1] stages`), `L` (focus the full
  console), `z` (zoom and unzoom), `/` (log search), `1` (return focus to
  stages), `b` (build → job → home).
- Named evidence snaps: `nav-01-home`, `nav-02-search-results`,
  `nav-03-job-page`, `nav-04-build-page`, `nav-05-build-stage-selected`,
  `nav-06-log-viewer`, `nav-07-back-build`, `nav-08-back-job`,
  `nav-09-back-home`.

```bash
task test:e2e -- -scenario search-job-build-log
task test:e2e -- -scenario search-shortcuts-palette-scope
task test:e2e -- -scenario folder-nested-navigation
```

Additional `full` suite scenarios (using the `smoke` profile, which includes `DevTeam/Backend/api-service` with zero builds alongside `DevTeam/Frontend/mobile-app` and `QA/smoke-tests`):

- `search-shortcuts-palette-scope` (`dev/e2e/search_scope_scenario.go`): covers `search-and-browse/open-palette`, `search-and-browse/query-folder`, `search-and-browse/scope-to-jenkins`, `favorites/open-key`, `favorites/open-palette`, and `favorites/open-scope-switch`. Verifies `No Jenkins results found` empty state, `Ctrl+R` query clearing, focus toggling (`Enter` / `Tab`), preserved queries across `S` scope switches, and selection without accidental navigation. Declares a scoped expected-failure exception for `ATM-71` (folder search hit renders `"Item"` instead of `"Folder"` when Jenkins omits class/group metadata).
- `folder-nested-navigation` (`dev/e2e/folder_scenario.go`): covers `search-and-browse/folder-from-search`, `search-and-browse/filter-folder`, `search-and-browse/folder-from-folder`, `job-and-build/job-from-folder`, and `search-and-browse/forward`. Uses `readyFolderCheck` to reject `Loading children...` and `Could not load children.` frames. Also opens the single-item `Ops` folder (which contains only `Monitoring`; `QA` now holds both `smoke-tests` and `all-param-types`) and declares a scoped expected-failure exception for `ATM-70` (single-item folder panes currently display `"1 items"` instead of `"1 item"` in the top border).
