# Version and help

`jenktui-cli` reports shared build version metadata as JSON and prints usage text to stderr without touching Jenkins or creating config files.

## Sub-features

- `version-json` returns `ok: true`, `version`, `commit`, `date`, and `full` from `src/version` with exit `0`.
- `help-text` prints subcommands and exit code documentation to stderr with exit `0` and empty stdout.
- `unknown-subcommand` returns exit `2` with `status: "usage_error"` JSON on stdout for missing or unknown subcommands.

## How to get to it (user POV)

- Run `jenktui-cli version`, `jenktui-cli --version`, or `jenktui-cli -v`.
- Run `jenktui-cli help`, `jenktui-cli --help`, or `jenktui-cli -h`.
- Run `jenktui-cli` with no args or an unknown subcommand (e.g. `jenktui-cli bogus`).

## Driving it with jt

Preconditions:

- `J=dist/bin/jt` is built and `RUN` is any fresh slug (no Jenkins call is made for these subcommands).

- **Version.** Run `$J cli "$RUN" version`. Exit is `0`, stderr is empty, and stdout JSON has `ok: true`, non-empty `version`, and non-empty `full`.
- **Help.** Run `$J cli "$RUN" --help`. Exit is `0`, stdout is empty, and stderr contains `jenktui-cli` and the exit code table.
- **Unknown subcommand.** Run `$J cli "$RUN" bogus`. Exit is `2`, stderr is empty, and stdout JSON has `ok: false`, `status: "usage_error"`, and `error.code: "usage_error"`.
- **Clean up.** Run `$J down "$RUN"`. Confirm `dist/verify/$RUN/transcript.log` records all three exit codes.

## Gotchas

- `jt cli --help` prints `jt`'s own help for the `cli` wrapper; pass a `RUN` id (`jt cli demo --help`) to forward `--help` to `jenktui-cli`.
- `jenktui-cli version` rejects extra positional arguments with exit `2` (`usage_error`).
- `jenktui-cli` itself does not require Jenkins to run for `version`/`help`, though `jt cli` still writes an isolated `server.json` pointing at `JT_JENKINS_URL` (default `http://127.0.0.1:8080`).
