# Home, theme selector, and help

The home view is a splash that shows the connected server, the Jenkins
version, and the JenkTui version. `ctrl+t` opens a live theme picker that
is saved to config. `?` expands any page's footer into its full key list.

## Sub-features

- `home-splash`: the JENKTUI logo above a rounded border box with `Server <url>`,
  `Jenkins <version>`, and `JenkTui <version>`. The bottom footer renders on a
  single themed line with the identity badge (` admin · Local`), `│`, the
  current route (`home`), and the configured help hint (`? help`, without
  brackets). Missing `Server` or `Jenkins` rows are omitted cleanly with no
  blank gaps, and the Home surface stays transparent (OSC 11; zero `[48;`
  background escapes above the footer).
- `home-version`: while connecting to a configured server before Jenkins
  authentication completes, the `Jenkins` row renders an inline spinner with
  `Connecting...` (stopped cleanly on success, connection failure, or view
  cleanup). Once authentication succeeds, it switches to the Jenkins version.
  The `JenkTui` line displays `version.Version`; do not require a `+dirty`
  suffix. The harness records its separate Git stamp in `build.txt`.
- `theme-open`: `ctrl+t` opens `Select Theme`, a list of themes with `●`
  on the current one (default `GitHub Dark`).
- `theme-apply`: `j`/`k` previews colors immediately. Enter commits and
  closes; `ctrl+c` cancels the preview and restores the original theme.
- `theme-persist`: the choice is written to `config.json` `theme`.
- `help-toggle`: `?` expands the footer to the page's full binding list
  (on a build page with the default Stages pane focused: `< prev stage`,
  `L toggle full log`, `s log scope`, `z zoom stages`, `d choose artifacts`,
  `x cancel build`, and so on; press `3` to focus Log and check `z zoom log`).
  `?` again collapses it. While expanded, `ctrl+g` toggles between local help
  (with `ctrl+g more` / `P commands` hints) and full merged local+global help.

## How to get to it (user POV)

- Home: app start (single server, or multi-server with a matching `last_server_id`),
  or after picking a server. `b` returns there only within 3 steps of history
  (crumb shows `home` at startup and `Home` after returning via `b`).
- Theme: `ctrl+t` from any page (when no dialog is open or capturing text).
- Help: `?` on any page (when no dialog is open or capturing text).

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
- **Theme.**
  - Record the colors with
    `before=$(tmux -L jtv-RUN capture-pane -p -e -t jt | md5sum)`.
  - Run `$J keys RUN C-t && $J wait RUN 'Select Theme'`, then
    `$J snap RUN theme-picker`. `● GitHub Dark` is marked.
  - Run `$J keys RUN j`, then `$J snap RUN theme-preview`. Cancel with
    `C-c` and confirm the original theme/config remain. Reopen with `C-t`,
    wait for `Select Theme`, then run `$J keys RUN j Enter`.
  - Proof: `python3 -c "import json;print(json.load(open('$CFG'))['theme'])"`
    prints `Gruvbox`. Capture `$J snap RUN theme-after`; compare actual
    palette escapes on the same home surface, not only the whole-screen
    md5 (dialog/selection changes also alter that hash).
- **Help.**
  - On any page, run `$J keys RUN '?' && $J wait RUN 'ctrl\+g more|toggle full log|zoom log'`,
    then `$J snap RUN help`.
  - Run `$J keys RUN C-g` and snap the global help tier, then run
    `$J keys RUN '?'` to collapse it.

Verified 2026-12-21 (`dist/verify/home-loader/`: `home`, `theme-picker`,
`theme-preview`, `theme-after`, `help-local`, `help-full`; and
`dist/verify/footer-redesign/` + `dist/verify/footer-narrow/` for themed
single-line footer chrome across wide `160×45` and narrow `52×24` terminals,
theme switching, help toggle, and transient toast expiry).

## Gotchas

- The theme list order is alphabetical. With the default `GitHub Dark`, one
  `j` lands on `Gruvbox`. If `JT_CONFIG_JSON` sets another theme, re-check
  where the `●` marker is.
- Theme proof needs the `.ansi` capture or the md5 of `capture-pane -e`.
  The plain text does not change.
- `ctrl+t` writes `config.json` in the isolated HOME only. Never copy
  that file over the developer's config.
