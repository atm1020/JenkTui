# JenkTui VHS demo

The reproducible VHS source is [`jenktui-demo.tape`](jenktui-demo.tape). Its
rendered documentation asset is the optimized animated
[`README GIF`](../assets/jenktui-demo.gif).

## Render

Install [VHS](https://github.com/charmbracelet/vhs) and JetBrainsMono Nerd Font,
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

> **Note:** The scripted tour triggers one `mobile-app` build and replays that
> same run (which may still be running) on the configured Jenkins controller.
> Use the disposable local controller rather than a production server.
