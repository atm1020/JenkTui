# Command palette

From a healthy isolated home view (`jt up`, `jt doctor`):

1. Snap home. Press `?` and wait for `P +commands` in help; press `?`
   again. Press uppercase `P`, wait for `Command Palette`, and snap the initial list.
   Verify it renders inside the shared framed dialog shell (transparent canvas
   matching the terminal background, with only the selected row painting a
   highlight background): title embedded in the top rounded border
   (`╭─ Command Palette ─...─╮`), filter input, full-width selected row with
   right-aligned shortcuts, two edge-to-edge horizontal dividers (below the
   filter input and above the `·`-separated key-hint footer), and rounded bottom
   border. On short terminals (note: live terminals below `80×24` now show the
   minimum-size guard; `30×11`/`30×8` windowing applies in dialog unit tests), the list windows to keep
   the active row visible inside overlay bounds (showing a `start-end/total`
   indicator in the bottom border when scrolled, and omitting dividers/footer
   only when vertical space runs out); on narrow terminals, command titles take
   priority over shortcuts and truncate with `…`.
2. Type `zzzzz`; wait for `No matching commands`. Press Enter; the empty state
   should remain. Snap it, press Escape, and wait until `Command Palette`
   disappears from `$J screen RUN` before sending the next key (underlying Home
   lines like `Jenkins   2.x` stay visible under the top-anchored palette, and
   sending another key immediately after `Escape` can merge into an escape
   sequence).
3. Press `C-p` and wait for `Global Search`; snap and close with `C-c`.
4. For each row, start from home. Open with `P`, wait for `Command Palette`,
   type the query, snap the filtered palette, press Enter, then wait and snap
   the destination. Use `crumb` for page destinations; Back (`b`) returns home.

| Query | Destination | Return |
|---|---|---|
| `jobs` | `Global Search` | `C-c` |
| `starred` | Favorites search scope and `No saved favorites` (same picker as `f`) | `C-c` |
| `history` | My Runs breadcrumb and `No runs yet` | `b` |
| `connection` | `Select Jenkins server` | `C-c` |
| `apprnce` | `Select Theme` (fuzzy alias) | `C-c` |
| `keybindings` | Full global help (`HelpFull`; palette shows `ctrl+g` shortcut) | `?` |
| `notification` | Separate `Notification Style` popup | Escape or `C-c` (cancel) |

On Job and Build pages, the Command Palette also lists `Copy Node` (aliases
`executor agent pod host clipboard`, shortcut from `copy_node`, default `n`),
which copies the node directly (emitting footer toast `Copied node: <name>` or
`Copied node: built-in (empty)` — or a warning when no node info exists) when
one executor applies, or opens the framed `Select node to copy` dialog
(`╭─ Select node to copy ─...─ N nodes ─╮`, transparent canvas via
`Theme.DialogBackground` with only the selected 2-line node row highlighted,
middle-truncated node names + sanitized `Stages: ...` lines, `start-end/total`
bottom-right scroll indicator, compact 1-line fallback on ultra-short terminals,
and `enter` copying with footer toast feedback) when multiple nodes were used.
On a Job page with `[2] stages` focused, `Copy Node` targets only the focused
stage's executor. On Home, `Copy Node` is omitted. While any view is capturing
text input (`IsCapturingInput()`), `P` types into the view instead of opening
the palette.

In Notification Style, verify the framed `╭─ Notification Style ─...─╮` shell
and check that the current option is selected and marked `current` on the right.
Filter `silent` and press Enter: wait for the async save toast
`$J crumb RUN 'Notification style saved'` before inspecting `config.json` (the
save runs in a `tea.Cmd`); confirm the isolated `config.json` has
`desktop_enabled: true`, `sound_enabled: false`. Reopen via `P` → `notification`,
filter `sound`, confirm, and wait for `Notification style saved`; both fields
become true. Reopen, filter `Off`, confirm, and wait for `Notification style saved`;
both become false. Reopen once more, move the selection and press Escape:
neither field changes. Snap the palette before opening, the popup, and each
confirmation. Read only the `notification` object in the RUN's disposable
config; never inspect the developer's config or `server.json`. Choices reuse
`key_map.dialogs.command_palette` navigation and close bindings (`esc` or
`ctrl+c`). This checks settings, not delivery of desktop notifications.

Check read-only invariants: use `jt db` to compare run and favorite counts, and
`jt jenkins` to compare the seed job's last build before/after. Dismissal and
navigation alone should not write to Jenkins or add rows. Run `jt down`.

For rebinding, repeat `up` with `JT_CONFIG_JSON` setting
`key_map.global.command_palette` to `alt+k` and `key_map.dialogs.command_palette.close`
to `ctrl+q`. Check `M-k` opens and `C-q` dismisses; snap both states and `down`.

## Automated E2E scenarios

- `help-palette-controls` (full): `command-palette/open-key`, `command-palette/input-capture`, `command-palette/empty-filter`, `command-palette/notification-style`, `home-theme-help/help-palette` (plus transparency and `RegionGone` dismissal checks).
- `theme-selector-controls` (full): `command-palette/open-key`, `home-theme-help/theme-palette`.
- Remaining recipe-only gaps: `command-palette/open-custom-key`, `command-palette/copy-node-from-job`, `command-palette/copy-node-from-build`.
