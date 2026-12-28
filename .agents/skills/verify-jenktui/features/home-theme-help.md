# Home, theme selector, and help

The home view is a splash that shows the connected server, the Jenkins
version, and the JenkTui version. `ctrl+t` opens a live theme picker that
is saved to config. `?` toggles a two-tier help panel rendered below the footer.

## Sub-features

- `home-splash`: the JENKTUI logo above a rounded border box with `Server <url>`,
  `Jenkins <version>`, and `JenkTui <version>`. The bottom footer renders on a
  single themed line with the identity badge (` admin · Local`, degrading on
  narrow terminals), `│`, the current route (`home`, truncating parent segments
  to preserve the leaf), optional transient toast pill, and the configured help
  hint (`? help`, compacting to `?` at widths 12–23 and hiding below 12).
  Missing `Server` or `Jenkins` rows are omitted cleanly with no blank gaps,
  and the Home surface stays transparent (OSC 11; zero `[48;` background escapes
  above the footer).
- `home-version`: while connecting to a configured server before Jenkins
  authentication completes, the `Jenkins` row renders an inline spinner with
  `Connecting...` (stopped cleanly on success, connection failure, or view
  cleanup). Once authentication succeeds, it switches to the Jenkins version.
  The `JenkTui` line displays `version.Version`; do not require a `+dirty`
  suffix. The harness records its separate Git stamp in `build.txt`.
- `theme-open`: `ctrl+t` (or `P` → `Change Theme`) asynchronously reloads the
  11 built-in themes plus any valid custom JSON themes in
  `<configDir>/themes/*.json`, opening `Select Theme` inside the shared framed
  dialog shell (`╭─ Select Theme ─...─ N themes ─╮`, transparent canvas via
  `Theme.DialogBackground` where only the selected row paints a highlight
  background) sorted alphabetically with `▸ ● <theme>` + `current` on the active
  one (default `GitHub Dark`) and `○` on non-current themes. On short terminals,
  rows scroll cleanly with a bottom-right `start-end/total` border readout.
- `theme-apply`: `j`/`k`/`up`/`down` preview colors immediately, and `/`
  opens an inline filter input row (`enter apply · esc clear · ctrl+c close`)
  where typed letters go to the filter input with live preview while `ctrl+c`
  still cancels. `Enter` while typing applies the filter (or clears if blank)
  and a second `Enter` commits and closes; `esc` clears the filter; `ctrl+c`
  cancels the preview and restores the original theme.
- `theme-persist`: the choice is written to `config.json` `theme` (display name;
  on load, both display names and filename slugs are accepted).
- `help-toggle`: `?` toggles a help panel rendered *below* the footer with the
  page's full binding list (on a build page with the default Stages pane
  focused: `< prev stage`, `L toggle full log`, `s log scope`, `z zoom stages`,
  `d choose artifacts`, `x cancel build`, and so on; press `3` to focus Log and
  check `z zoom log`). `?` again collapses it. While expanded, `ctrl+g` toggles
  between local help (with `ctrl+g more` / `P commands` hints) and full merged
  local+global help (`ctrl+g` is a no-op when help is hidden; `P` → `Show Help`
  opens full merged help directly).

## How to get to it (user POV)

- Home: app start (single server, or multi-server with a matching `last_server_id`),
  or after picking a server. `b` returns there only within 3 steps of history
  (crumb shows `home` at startup and `Home` after returning via `b`).
- Theme: `ctrl+t` or Command Palette `P` → `Change Theme` from any page (when
  no dialog is open or capturing text).
- Help: `?` on any page, or `P` → `Show Help` to jump straight to full merged
  help (when no dialog is open or capturing text).

## Driving it with jt

Preconditions:

- A fresh RUN (`$J up RUN` prints `state=home`).
- `CFG=${TMPDIR:-/tmp}/jenktui-verify/RUN/home/.config/JenkTui/config.json`

Steps:

- **Home splash.**
  - Run `$J screen RUN | grep -E 'Server|Jenkins |JenkTui '`. Expect three
    lines inside the rounded border box, including the configured local URL and
    actual Jenkins version.
  - Run `$J crumb RUN 'admin.*home'`, then `$J snap RUN home`.
  - Confirm `head -n -1 dist/verify/RUN/home.ansi | grep -c '\[48;'` prints `0`
    (no per-cell base background leaks above the footer).
- **Minimum terminal size guard (80x24).**
  - Terminals smaller than `80x24` in either dimension (`styles.MinTerminalWidth`
    × `styles.MinTerminalHeight`) replace the active UI (including open dialogs)
    with a centered, styled guard message:
    `Terminal too small: need at least 80x24, have WxH. Resize to continue.`
  - Nothing else is drawn (no header, footer, or SGR 48 background escapes),
    and only the configured Quit key and `Ctrl+C` are active. Resizing back to
    `≥ 80x24` restores the previous view/dialog state intact.
  - Launch `JT_COLS=48 JT_ROWS=20 $J up RUN` (reports state
    `terminal-too-small`) and verify the guard message is shown cleanly with no
    chrome. Also verify `JT_COLS=20 JT_ROWS=20` wraps cleanly without
    overflowing, and verify boundary checks: `80x24` is usable home, `79x24` and
    `80x23` show the guard, and resizing back to `80x24` recovers home.
- **Theme.**
  - Record the colors with
    `before=$(tmux -L jtv-RUN capture-pane -p -e -t jt | md5sum)`.
  - Run `$J keys RUN C-t && $J wait RUN 'Select Theme'`, then
    `$J snap RUN theme-picker`. Expect the framed `╭─ Select Theme ─...─ 11 themes ─╮`
    dialog with `▸ ● GitHub Dark` and `current`, and confirm
    `head -n -1 dist/verify/RUN/theme-picker.ansi | grep -cE '\[48;|;48;'`
    prints `1` (only the selected theme row paints a background above the footer).
  - Run `$J keys RUN j`, then `$J snap RUN theme-preview`. Cancel with
    `C-c`, wait until `Select Theme` disappears from `$J screen RUN`, and
    confirm `config.json` stays unchanged (`json.load(open('$CFG')).get('theme')`
    is `None` or `'GitHub Dark'`; `jt up`'s default config omits `"theme"` until
    first save). Reopen with `C-t`, wait for `Select Theme`, optionally filter
    with `/` (`gruv` + `Enter`) or move with `j`, press `Enter`, and wait until
    `Select Theme` disappears before reading `config.json` (do not use
    `$J crumb RUN 'admin.*home'` to wait for close, as the footer stays visible
    above the open dialog).
  - Proof: `python3 -c "import json;print(json.load(open('$CFG'))['theme'])"`
    prints `Gruvbox`. Capture `$J snap RUN theme-after`; compare actual
    palette escapes on the same home surface, not only the whole-screen
    md5 (dialog/selection changes also alter that hash).
- **Help.**
  - On any page, run `$J keys RUN '?' && $J wait RUN 'ctrl\+g more|toggle full log|zoom log'`,
    then `$J snap RUN help`.
  - Run `$J keys RUN C-g` and snap the global help tier, then run
    `$J keys RUN '?'` to collapse it.

Verified 2026-12-22 (`dist/verify/theme-node-wide/` and
`dist/verify/theme-node-short/`: framed `Select Theme` open via `ctrl+t` and
`P` → `apprnce`, transparent canvas check `bg_lines=1`, live `j` preview +
`ctrl+c` bit-identical ANSI revert, inline `/` filter + `Enter`/`Enter` persist
for built-in `Gruvbox` and custom `ocean-test.json`, plus narrow/short `48×20`
and `48×13` scroll clamping `1-8/11` / `2-4/11` / `9-11/11` prior to the `80×24`
minimum-size guard; plus 2026-12-21
`dist/verify/home-loader/`, `footer-redesign/`, and `footer-narrow/`).

## Gotchas

- The theme list order is alphabetical. With the default `GitHub Dark`, one
  `j` lands on `Gruvbox`. If `JT_CONFIG_JSON` sets another theme, re-check
  where the `●` marker is.
- Theme proof needs the `.ansi` capture or the md5 of `capture-pane -e`.
  The plain text does not change.
- Expanded help renders **below** the footer row. Because `$J crumb` inspects
  only the last non-blank row, `$J crumb` will not match the footer breadcrumb
  while help is expanded — use `$J wait` instead until `?` collapses help.
- `ctrl+t` writes `config.json` in the isolated HOME only. Never copy
  that file over the developer's config.

## Automated E2E scenarios

- `home-authenticated` (smoke): `home-theme-help/start-single-server` (`160×45` baseline).
- `home-restart-state` (smoke): `home-theme-help/theme-key`, `home-theme-help/theme-restart`.
- `home-layout-120x35`, `home-layout-80x24` (full): Home splash, footer identity/route/`? help`, and zero SGR-48 leaks above the footer.
- `home-layout-48x20`, `home-layout-20x20`, `terminal-min-size-boundaries` (full): `home-theme-help/min-terminal-size` (guard below `80x24`, `79x24` / `80x23` boundaries, and resize recovery to `80x24`).
- `theme-selector-controls` (full): `home-theme-help/theme-key`, `home-theme-help/theme-palette`, `home-theme-help/theme-restart`, `command-palette/open-key`.
- `help-palette-controls` (full): `home-theme-help/help-key`, `home-theme-help/help-palette`, `job-and-build/build-help` (pane-sensitive `zoom stages` vs `zoom log`).
- Remaining recipe-only gaps: `home-theme-help/start-remembered-server`, `home-theme-help/start-from-picker`.
