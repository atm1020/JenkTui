# Global search and folder browsing

Global search lets the user find any Jenkins job or folder by name with
Jenkins's own search. Selecting a result opens the job page or the folder
listing, and `b` walks back through navigation history.

## Sub-features

- `search-open`: `ctrl+p` opens the shared search picker with `─ Jenkins` above the results.
- `search-scope`: `S` (Shift+S) switches between Jenkins and [Favorites](./favorites.md), preserving the query. Switching to Jenkins submits a nonempty query.
- `search-query`: typing a name and pressing Enter lists matching items with
  `N item(s)`, a leaf name, and a parent `»` breadcrumb on the next line;
  no URL is displayed.
- `search-clear`: `ctrl+r` clears the input.
- `search-open-job`: Enter on a job result opens its loading page immediately,
  even when the result's class is unresolved. Unsupported kinds show the
  existing navigation notice in-page with a Back-key hint.
- `search-open-folder`: Enter on a folder result opens the folder listing,
  with columns `TYPE NAME STATUS W LAST SUCCESS LAST FAILURE LAST DURATION`.
- `browse-folder`: in a folder, `j`/`k` move the selection, and Enter opens
  the selected child, including a loading state for known pipelines.
- `nav-back`: `b` returns to the previous view. `]` goes forward again.

## How to get to it (user POV)

- Press `ctrl+p` from any page (home, job, build, My Runs).
- To open a folder or job, select a search result, a Favorites row, or a row
  in another folder listing.

## Driving it with jt

Preconditions:

- The instance is ready and on the home view (`$J screen RUN` shows the
  splash, and the footer reads `home`).

Steps:

- **Open search.**
  - Run `$J keys RUN C-p && $J wait RUN 'Global Search'`.
  - The search dialog appears over the current view.
- **Search for a job.**
  - Run `$J type RUN mobile-app && $J keys RUN Enter && $J wait RUN '1 item'`.
  - The result shows `mobile-app` above `DevTeam » Frontend`.
- **Open the job.**
  - Run `$J keys RUN Enter && $J crumb RUN 'Frontend.*mobile-app' && $J wait RUN '\[1\] builds' && $J wait RUN '#[0-9]+'`.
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
    `api-service` second, run `$J keys RUN j Enter && $J crumb RUN 'Backend.*api-service' && $J wait RUN '\[1\] builds' && $J wait RUN '#[0-9]+'`.
    Otherwise use `j`/`k` to select the named child before Enter.
  - The footer matches `DevTeam.*Backend.*api-service`.
- **Back.**
  - Run `$J keys RUN b && $J wait RUN '[0-9]+ items'`.
  - The folder listing is back.
- **Forward.**
  - Run `$J keys RUN ']' && $J crumb RUN 'Backend.*api-service'`.
  - Verified 2026-10-03 (`dist/verify/proof-search/`).
- **Proof.**
  - Run `$J snap RUN search-folder` after the folder opens.
  - Run `$J snap RUN search-back` after pressing `b`.

## Gotchas

- `Global Search` is the input's **placeholder**, not a title. It
  disappears once a query is typed, so wait for it only right after `C-p`
  or `C-r`.
- `Escape` does **not** close the search dialog. `ctrl+c` does, and it
  closes only the dialog. If no dialog is open, `ctrl+c` quits the app.
- Back history keeps only 3 views. After a longer path, `b` stops short of
  home.
- Each `ctrl+p` opens a fresh search dialog with an empty input; `ctrl+r`
  clears the query while the dialog is already open and the input is focused.
- Opening a pipeline or unknown-kind target first shows `Loading job...`, without job-page
  chrome. The breadcrumb identifies the destination, not readiness; keep
  waiting for `\[1\] builds` before sending job keys. The spinner can be too
  brief to capture on local Jenkins, so do not require it as a wait handle.
- Legacy HTML suggestions still need URL resolution before emitting a
  target; this change removes classification after resolution, not that lookup.
- Results come from Jenkins's search API, so a short query such as `app`
  can return many pages (`h`/`l` change page). Use exact seed names.
- The search box starts focused. Once results are shown, `j`/`k` move the
  selection instead of typing into the box. Press `Tab` to move focus back
  to the input.
- Backend currently has five seeded jobs. Use Jenkins's actual child count,
  not a fixed count or assumed ordering.
- The seed folders are `DevTeam`, `Ops`, `QA`, and `Dynamic`. The live
  Jenkins also holds extra top-level jobs from other work (such as
  `badge-*`). Do not count on exact top-level item counts.
