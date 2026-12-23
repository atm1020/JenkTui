# JenkTui VHS demo

The reproducible VHS source is [`jenktui-demo.tape`](jenktui-demo.tape). Its
rendered documentation asset is the optimized animated
[`README GIF`](../assets/jenktui-demo.gif).

## Render

Install [VHS](https://github.com/charmbracelet/vhs) and DroidSansM Nerd Font,
then prepare the repository's local Jenkins data. The full render is verified
with VHS **0.11.0**; VHS 0.12.0 has an upstream render-context cancellation bug
that can report success without creating the MP4. If affected, install 0.11.0
and put it first on `PATH` before running `task demo`:

```bash
go install github.com/charmbracelet/vhs@v0.11.0
export PATH="$(go env GOPATH)/bin:$PATH"
```

```bash
task jenkins:lts
task seed
task demo
```

`task demo` builds JenkTui, records a temporary MP4 in `dist/`, uses FFmpeg to
create the animated GIF embedded in the README, and then deletes the MP4.

The job-page waits use the `[1] builds` pane and its selected row (`▸ … #123`),
not the old boxed build-number layout. Keep these selectors aligned with the UI
when changing the design; a full `task demo` run checks every scripted wait.

The tour uses the seeded `complex-parallel-pipeline` job (5 parallel waves, 25
branches). If your local Jenkins predates that fixture, or its recent builds are
all failures from earlier renders, seed just that job and let its builds finish:

```bash
go run ./dev/seed -only complex-parallel-pipeline jobs
```

Jenkins takes its built-in node offline when less than 1 GiB of disk is free. The
triggered build then stays `queued` and the tape times out.

> **Note:** The scripted tour triggers one `complex-parallel-pipeline` build with
> `SCENARIO=fail-parallel`, so it fails on purpose, then opens that failed run.
> Use the disposable local controller rather than a production server.
