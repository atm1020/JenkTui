---
name: jenktui-perf-test
description: Measure JenkTui rendering performance on your own, with no human-run `task dev`. Interleaved before/after A/B with benchstat, CPU/alloc/terminal-output profiles, noise verdicts, and a work-happened sanity check, all through the non-interactive `go run ./dev/perf` CLI. Use it for any perf claim (PR before/after, regression check, "is this faster?"), after changing rendering, View, stage/job page, animation, or lipgloss-heavy code, or to profile a live screen against local Jenkins.
argument-hint: "[ab NAME --base REF | capture LABEL | live LABEL]"
---

# JenkTui performance test

Everything runs through `go run ./dev/perf` (also `task perf -- ...`), a Go
command in this repo. It is non-interactive and prints `key: value` lines
(`--json` on `summary`, `compare`, `capture`, and `ab`). It exits 0 on success,
2 on a usage error (the message includes a correct example invocation), and 3
when a sanity check shows the measured work did not happen. Every subcommand
takes `--help` with examples. Its logic is unit-tested in `dev/perf/`.

Write each call in full (`go run ./dev/perf ...`). A `P="go run ./dev/perf"`
variable does not word-split in zsh.

```bash
go run ./dev/perf doctor                                   # toolchain, load, dirty tree, :6060 status
go run ./dev/perf ab my-change --base HEAD                 # before/after of your uncommitted change
go run ./dev/perf ab pr-110 --base a4766d7 --head e38bbc5  # between two commits
go run ./dev/perf capture my-change                        # one side only
go run ./dev/perf summary my-change                        # re-read a capture
go run ./dev/perf compare job-113 my-change --json         # any two captures
go run ./dev/perf ab my-change --base HEAD --page build    # build-page workload instead of the job page
go run ./dev/perf capture error-dialog --page error        # HTML error dialog resize workload
go run ./dev/perf ab my-change --base HEAD --page folder   # folder listing scroll workload
go run ./dev/perf ab my-change --base HEAD --page myruns   # My Runs listing scroll workload
go run ./dev/perf ab my-change --base HEAD --page scriptview # Replay Script scroll workload
go run ./dev/perf ab my-change --base HEAD --page logviewer # log viewer highlight drawing workload
go run ./dev/perf ab my-change --base HEAD --page home     # Home page resize + theme-switch workload
go run ./dev/perf ab my-change --base HEAD --page footer   # Footer chrome resize/theme/toast workload
go run ./dev/perf capture my-change --page globalsearch    # Global Search / Favorites dialog scroll workload
go run ./dev/perf list
```

## What it measures

Most measurements use the offline `job-animation-v1` workload. The page is 160×50,
with 20 builds and one running stage, rendered by Bubble Tea's real renderer into
a counting sink. It needs no Jenkins, no TTY, and no personal config.
`newAnimationPage` in `src/ui/components/job/animation_bench_test.go` defines
it. `--page build` measures `build-animation-v1` instead: a 160×50 build page
with a running stage and step, defined by `newAnimationPage` in
`src/ui/components/build/animation_workload_test.go`. `--page error` measures `error-dialog-resize-v1`: a dialog retaining a synthetic
256 KiB HTML response, with alternating 150/160-column resize input every 100 ms.
`BenchmarkErrorDialogResizeFrame` measures one resize Update/View pair;
`TestErrorDialogProfile` uses the shared harness. The HTML is not rendered or
copied. This workload is not comparable to job/build animation or idle-dialog
profiles; check its visible-frame regression test before trusting captures.
A baseline predating this workload cannot provide an error-page A/B; capture
it separately and use the existing job workload for a broad non-regression A/B.

`--page palette` measures `command-palette-filter-v1`: a 100×30 dialog
alternating a fuzzy alias query and an empty query every 100 ms.
`BenchmarkPaletteFrame` measures one filter Update/View pair; `TestPaletteProfile`
uses the shared harness. Capture this standalone when the baseline predates
it, and use the job workload for A/B.

`--page globalsearch` measures `globalsearch-scroll-v1`: a 160×45 Favorites
dialog listing 100 mixed job/folder/multibranch rows with results focused, the
cursor stepping down 24 rows then back up every 50 ms.
`BenchmarkGlobalSearchScrollFrame` measures one step's Update/View pair;
`TestGlobalSearchScrollProfile` uses the shared harness, and
`TestGlobalSearchScrollProfileChangesVisibleFrame` guards that each step
changes the screen. The workload only drives the dialog's message API, so the
same `src/ui/components/dialogs/globalsearch/profile_test.go` also runs against
Global Search dialogs that predate it via `git commit-tree` on top of the base
ref.

Reference (2026-12-22, transparent rounded frame + classic scope divider +
custom windowed rows + `bubbles/help` vs `1f719c4` + workload, 5 rounds,
`globalsearch-clean`): `bench_ns_per_op` 2.13 ms → 1.02 ms (−52.1%,
`ranges-separate`), `bench_bytes_per_op` 327 KB → 95.9 KB (−70.7%,
`ranges-separate`), `bench_allocs_per_op` 9956 → 1449 (−85.4%,
`ranges-separate`), `cpu_model_view_ms` 560 → 310 ms (−44.6%,
`ranges-separate`), `terminal_bytes_per_second` 5.91 KB → 18.8 KB (+218.2%,
`ranges-separate`, larger visible row window with row separators + type badges +
live `pos/total` readout).

`--page folder` measures `folder-scroll-v1`: a 160×50 folder page listing
200 pipeline children, the cursor stepping down one row every 50 ms and
jumping back to the top after the last row. `BenchmarkFolderScrollFrame`
measures one step's Update/View pair; `TestFolderScrollProfile` uses the
shared harness, and `TestFolderScrollProfileChangesVisibleFrame` guards that
each step changes the screen. The workload only drives the page's message
API, so the same `src/ui/components/folder/profile_test.go` also runs
against folder pages that predate it: for an A/B against such a base, commit
that one file on top of the base (`git commit-tree`, no branch needed) and
pass the resulting SHA as `--base`.

Reference (2026-12-13, table redesign vs `16a1744` + workload, 5 rounds):
`bench_ns_per_op` 7.46 ms → 4.74 ms (−36.4%, ranges-separate),
`bench_allocs_per_op` 27551 → 7587, `terminal_bytes_per_second`
33.5 KB → 17.9 KB.

Reference (2026-12-29, memoized rows, allocation-free column layout and
cached breakdown (ATM-123) vs `3c12124`, 5 rounds, `atm123-folder`):
`bench_ns_per_op` 1.10 ms → 290 µs (−73.8%, ranges-separate),
`bench_bytes_per_op` 157 KB → 88 KB (−43.8%, ranges-separate),
`bench_allocs_per_op` 2502 → 593 (−76.3%, ranges-separate),
`cpu_model_view_ms` 350 → 100 ms (ranges-separate), renderer CPU and terminal
bytes/s unchanged; the renderer is now the limiter. The workload wraps over the
same 200 rows, so most head frames hit the row memo.

`--page myruns` measures `myruns-scroll-v1`: a 160×50 My Runs page listing
200 runs (including live in-progress runs), the cursor stepping down one row
every 50 ms and jumping back to the top after the last row.
`BenchmarkMyRunsScrollFrame` measures one step's Update/View pair;
`TestMyRunsScrollProfile` uses the shared harness, and
`TestMyRunsScrollProfileChangesVisibleFrame` guards that each step changes the
screen. The workload only drives the page's message API, so the same
`src/ui/components/myruns/profile_test.go` also runs against My Runs pages
that predate it via `git commit-tree` on top of the base ref.

Reference (2026-12-20, framed summary + table redesign vs `55527be` + workload,
5 rounds, `myruns-redesign`): `bench_ns_per_op` 6.37 ms → 2.40 ms (−62.4%,
ranges-separate), `bench_allocs_per_op` 23409 → 3083 (−86.8%, ranges-separate),
`cpu_model_view_ms` 1620 → 690 ms (−57.4%, ranges-separate),
`terminal_bytes_per_second` 31.0 KB → 24.7 KB (−20.3%, ranges-separate).

Reference (2026-12-29, memoized rows and allocation-free column layout
(ATM-124) vs `b1e55d4`, 7 rounds, `atm124-myruns2`):
`cpu_model_view_ms` 390 → 140 ms (−64.1%, ranges-separate),
`bench_bytes_per_op` 135 KB → 82 KB (−38.8%, ranges-separate),
`bench_allocs_per_op` 1858 → 495 (−73.4%, ranges-separate), renderer CPU and
terminal bytes/s unchanged. `bench_ns_per_op` medians were 885 µs → 271 µs,
but the harness verdict was ranges-overlap (load spikes on a shared host), so
no replay-time claim is made. The workload wraps over the same 200 rows, so
most head frames hit the row memo.

`--page scriptview` measures `scriptview-scroll-v1`: a 160×50 Replay Script
page displaying a 200-line Groovy pipeline script, scrolling down one line
every 50 ms and then back up. `BenchmarkScriptViewScrollFrame` measures one
step's Update/View pair; `TestScriptViewScrollProfile` uses the shared harness,
and `TestScriptViewScrollProfileChangesVisibleFrame` guards that each step
changes the screen. The workload only drives the page's message API, so the
same `src/ui/components/scriptview/profile_test.go` also runs against Replay
Script pages that predate it via `git commit-tree` on top of the base ref.

Reference (2026-12-20, framed panel redesign vs `51cd658` + workload, 5 rounds,
`scriptview-redesign`): `bench_ns_per_op` 4.03 ms → 3.22 ms (−20.1%,
ranges-separate), `bench_bytes_per_op` 1.43 MB → 747 KB (−47.9%,
ranges-separate), `cpu_model_view_ms` 1020 → 820 ms (−19.6%, ranges-separate),
`terminal_bytes_per_second` 10.3 KB → 13.0 KB (+26.9%, ranges-separate, live
bottom-right scroll readout + side borders).

Reference (2026-12-29, pre-fitted viewport lines + cached frame chrome, `ea10607`
(code from `09b6eb5`) vs `3c12124`, Go 1.26.7, 5 rounds, `atm120-scriptview`): `bench_ns_per_op`
2.17 ms → 34.4 µs (−98.4%, ranges-separate), `bench_bytes_per_op`
723 KiB → 45.4 KiB (−93.7%, ranges-separate), `bench_allocs_per_op`
30668 → 43 (−99.9%, ranges-separate), `cpu_model_view_ms` 550 → 20 ms
(−96.4%, ranges-separate), `cpu_sampled_ms` 990 → 400 ms (ranges-separate),
`cpu_renderer_ms` 370 → 350 ms (ranges-overlap), `terminal_bytes_per_second`
13.1 KB → 13.1 KB (negligible). The renderer is now the limiter. In the page,
the bottom border redraw on each vertical scroll is the largest cost.

`--page logviewer` measures `logviewer-highlight-v1`: a 160×50 log viewer with
an active `error` search, appending one chunk (`PageSize`, 100 lines) of
matching lines every 50 ms and drawing the frame. `AppendLines` highlights
that fixed batch, then caps the in-memory window, so a step costs the same
however long the run continues. `BenchmarkLogViewerHighlightFrame` measures
one step's Update/View pair; `TestLogViewerHighlightProfile` uses the shared
harness, and `TestLogViewerHighlightProfileChangesVisibleFrame` guards that
each step changes the screen and that highlighted matches are drawn. The
workload only uses Model methods that predate the highlight change, so the
same `src/ui/components/logviewer/profile_test.go` also runs against log
viewers that predate it via `git commit-tree` on top of the base ref. It
measures drawing with highlights, not `SearchFile`.

Reference (2026-12-29, compile-once highlight vs `4272e84` + workload, 5 rounds,
`atm-122-logviewer`): `bench_ns_per_op` 4.66 ms → 4.65 ms (−0.3%, negligible),
`bench_bytes_per_op` 1.08 MB → 943 KB (−12.7%, ranges-separate),
`bench_allocs_per_op` 18704 → 17119 (−8.5%, ranges-separate),
`cpu_model_view_ms` 1130 → 1080 (−4.4%, ranges-overlap). No measurable
frame-time difference. Grapheme width and lipgloss border work limit the frame,
not the highlight regexp.

`--page home` measures `home-resize-theme-v1`: a Home page alternating between
160×50 (`GitHub Dark`) and 120×36 (`Gruvbox`) every 50 ms.
`BenchmarkHomeResizeFrame` measures one resize/theme Update/View pair;
`TestHomeResizeProfile` uses the shared harness, and
`TestHomeResizeProfileChangesVisibleFrame` guards that each step changes the
screen. The workload only drives the page's public API, so the same
`src/ui/components/home/profile_test.go` also runs against Home pages that
predate it via `git commit-tree` on top of the base ref.

Reference (2026-12-21, Home version loader vs `cde5e15` + workload, 5 rounds,
`home-loader`): no measurable rendering difference (`bench_ns_per_op`
707.9 µs → 692.7 µs, `ranges-overlap`; `bench_allocs_per_op` 2153 → 2153,
`negligible`; `cpu_model_view_ms` 210 → 240 ms, `ranges-overlap`;
`cpu_renderer_ms` 430 → 450 ms, `ranges-overlap`; `terminal_bytes_per_second`
34.7 KB → 34.7 KB, `negligible`). Renderer cell/style work
(`ultraviolet.(*Cell).Equal`, `(*Style).Equal`, `Line.Set`) remains the limiter.

`--page footer` measures `footer-chrome-v1`: a Footer cycling across wide/narrow
widths (160, 120, 80), themes (`GitHub Dark`, `Gruvbox`, `Nord`), long
breadcrumbs, and transient notifications every 50 ms.
`BenchmarkFooterChromeFrame` measures one step's Update/View pair;
`TestFooterChromeProfile` uses the shared harness, and
`TestFooterChromeProfileChangesVisibleFrame` guards that each step changes the
screen. The workload only drives the component's public API, so the same
`src/ui/components/footer/profile_test.go` also runs against Footer versions
that predate it via `git commit-tree` on top of the base ref.

Reference (2026-12-21, Footer chrome redesign vs `d2e2ec9` + workload, 5 rounds,
`footer-redesign`): no frame-time or CPU regression (`bench_ns_per_op`
241.2 µs → 241.4 µs, `negligible(<2%)`; `cpu_model_view_ms` 70 → 70 ms,
`negligible(<2%)`; `cpu_sampled_ms` 180 → 190 ms, `ranges-overlap`;
`cpu_renderer_ms` 20 → 30 ms, `ranges-overlap`), while allocations dropped
(`bench_allocs_per_op` 769 → 434, −43.6%, `ranges-separate`; live 10 s
`allocations` 169.3k → 119.6k, −29.3%, `ranges-separate`) and
`terminal_bytes_per_second` rose 3.16 KB → 8.02 KB (`ranges-separate`, styled
themed badges, breadcrumb hierarchy, and full-width bar surface).
`lipgloss/v2.Style.Render` and `styles.(*Theme).buildStyles` (from theme
switches in the workload) remain the limiter.

Each round runs:

- **Replay benchmark** `BenchmarkJobPageAnimationFrame`: ns/B/allocs per
  Update/View frame. This is the micro number.
- **Live profile**: 10 s of real command delivery. It records sampled CPU, focused
  CPU for the page (`Model.View`) and the renderer (`cursedRenderer`), views/s,
  terminal writes/s and bytes/s, allocations, and goroutines. This is the
  end-to-end number.

`ab` builds both sources: a detached temporary git worktree for a ref, or the
current files for `worktree`. It then alternates rounds base, head, base, head,
so warmup and machine drift affect both sides equally. Defaults are 5 rounds,
10 benchmark samples per side, and about 2.5 min total. Output goes to
`dist/profiles/<LABEL>/` (override with `PERF_ROOT`), laid out for the pprof
command in step 5 below.

## Procedure

1. Run `go run ./dev/perf doctor`. If it warns about load, report it, and rely on the
   interleaving rather than on a quiet machine.
2. Write the claim you expect to make before you measure.
3. Run `go run ./dev/perf ab NAME --base <before-ref>`. It takes over 2 minutes, so run it in
   the background if your tool would time out. Use `--quick` only for a stated
   ballpark (1 round). `--bench-only` or `--profile-only` narrows the run.
4. Read the comparison:
   - benchstat `~` or `ranges-overlap` means **no measurable difference**.
     `negligible(<2%)` is the same.
   - `ranges-separate` means every run on one side beat every run on the other.
     It is the only median verdict that supports a claim.
   - `too-few-runs` means n<3. Rerun with more `--rounds`.
   - `sanity_fail` or exit 3 means views or terminal writes were missing, so the
     number is not about the work. Do not report it.
5. Name the limiter. Print the per-round hot list with
   `go run ./dev/perf summary LABEL --json | jq .hot_flat`, or dig in with
   `go tool pprof -top -focus '<regex>' dist/profiles/LABEL/job.test dist/profiles/LABEL/profile-1/cpu.pprof`.
   Separate page CPU (`cpu_model_view_ms`) from renderer CPU (`cpu_renderer_ms`).
   A page-only optimization cannot cut more than the page's share.
6. Report the verdict first, then one primary number with its unit, the run
   count, the range, and the limiter. Example: "page View CPU 170 → 90 ms per
   10 s, median of 5 interleaved rounds, ranges separate; renderer `Draw` now
   dominates."

If the change touches a screen neither offline workload covers, add one on the
shared `src/ui/perfprofile` harness (see
`src/ui/components/build/animation_workload_test.go`), register it in `pages`
in `dev/perf/capture.go`, or profile the real app (next section).

## Live app profiling (local Jenkins)

pprof is served on `localhost:6060` only when `DEVELOPMENT` is set. Start an
isolated instance with the verify-jenktui harness. No human terminal is needed.

```bash
go build -o dist/bin/jt ./dev/jt && J=dist/bin/jt
JT_DEVELOPMENT=1 $J up perf          # needs `task jenkins:lts` + `task seed`
$J keys perf ...                     # drive to the screen to profile
go run ./dev/perf live perf-job --duration 15s      # cpu/heap/allocs/goroutine pprof + summary
$J down perf
```

Only one DEVELOPMENT instance can own :6060 at a time. A live profile is a
single run with no A/B. Use it to locate hot spots, not to claim a delta.

## Reference points

Absolute numbers depend on the machine. Compare A/B on one machine, and do not
reuse these numbers across hosts. Each label below is a capture under
`dist/profiles/` if it is present locally, so
`go run ./dev/perf compare <label> my-change` works against it. All live
numbers are medians per 10 s run.

### Job page (`--page job`)

| | Baseline `job-113` (2026-09-27) | Current `job-current` (2026-10-03, 314c31e) |
| --- | ---: | ---: |
| Replay | 555 µs/op, 170 KiB/op, 2.137k allocs/op | 702 µs/op, 173 KiB/op, 2.137k allocs/op |
| Views/s, terminal writes/s | 10.6, 10.4 | 10.6, 10.3 |
| Terminal bytes/s | about 3.4 KB | 3.36 KB |
| Sampled CPU | 560 ms | 390 ms |
| `Model.View` / renderer | 170 ms / 310 ms | 120 ms / 220 ms |

The job page's rendering code did not change between the two captures, and
allocations match exactly. The replay time difference is machine load
(load1 1.5 to 2, with a range of 591 µs to 1.0 ms), not a regression. The
renderer (`StyledString.Draw`, then the ultraviolet cell diff) is the larger
cost.

### Job navigation non-regression (`nav-1`, 2026-11-07)

Go 1.26.8; `nav-1-base` is commit `f675c59`,
`nav-1-head` is the uncommitted navigation change on that commit. Five
interleaved 10 s rounds, ten replay samples per side; both sanity checks pass.
These numbers were captured on a different host and are not comparable to the
earlier reference points above.

| Metric | `nav-1-base` | `nav-1-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 846 µs/op (712–897) | 777 µs/op (740–863) | ranges-overlap |
| `Model.View` CPU / 10 s | 200 ms (150–220) | 190 ms (150–210) | ranges-overlap |
| Renderer CPU / 10 s | 290 ms (280–320) | 280 ms (260–310) | ranges-overlap |
| Terminal writes/s | 12.29 | 12.29 | negligible |

No measurable rendering difference; renderer cell/ANSI work remains the
limiter. The navigation claim is instead pinned by request-count tests:
zero requests before the loading paint, then one job query and one runs query.
The animation workload does not measure navigation latency.

### Unknown-kind navigation (`nav-2-final`, 2026-11-08)

Go 1.26.8; base is `f675c59`, head is the
uncommitted nav-1 + nav-2 worktree. Five interleaved 10 s rounds and ten
replay samples per side; both sanity checks pass. Benchstat was unavailable;
these are the CLI's median/range verdicts.

| Metric | `nav-2-final-base` | `nav-2-final-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 787 µs/op (734–914) | 779 µs/op (731–1120) | negligible |
| `Model.View` CPU / 10 s | 190 ms (140–210) | 170 ms (150–170) | ranges-overlap |
| Renderer CPU / 10 s | 290 ms (270–320) | 290 ms (280–330) | negligible |
| Terminal writes/s | 12.29 | 12.29 | negligible |

No measurable rendering difference. Renderer ANSI decoding/cell work remains
the limiter; this workload does not measure navigation latency. A separate
150 ms/request fake-Jenkins measurement with a **real poll manager** measured
My Runs first paint at 157.677 → 1.145 ms and unresolved-class search at
155.273 → 1.259 ms. Each fell from 5 requests to 4: two job queries and two
runs queries remain because the page fetch and initial poll are independent.
The earlier nav-1 request-count test excludes polling. Legacy search's URL
resolution is separate from classification and is not included in these numbers.

### Trigger feedback (`trigger-1`, 2026-11-08)

Go 1.26.8; base `f675c59`, head is the uncommitted
nav-1 + nav-2 + trigger-1 worktree. Five interleaved 10 s rounds, ten replay
samples per side; both sanity checks pass. Benchstat unavailable.

| Metric | `trigger-1-base` | `trigger-1-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 814 µs/op (764–868) | 763 µs/op (694–802) | ranges-overlap |
| `Model.View` CPU / 10 s | 170 ms (170–210) | 170 ms (140–190) | negligible |
| Renderer CPU / 10 s | 280 ms (230–300) | 300 ms (270–340) | ranges-overlap |
| Terminal writes/s | 12.29 | 12.29 | negligible |

No measurable rendering difference; renderer ANSI/grapheme/cell work remains
the limiter. This animation workload does not measure trigger latency.
A separate 150 ms/request message-chain measurement, with a running real poll
manager (`PollInterval=1h`) and settled initial page demand, measured first
feedback: job 150.804 → 0.015 ms, completed-build page 151.094 → 0.014 ms,
My Runs 301.700 → 0.010 ms. Incremental trigger GET counts were 1 → 0,
1 → 0, and 2 → 1 respectively. Initial job loading still costs four requests
(two job, two runs); the completed build loads with three and has no active
run watch. The shared seam reads parameter definitions from the already-polled job.

Superseded 2026-11-08 (same worktree): the footer notice, and the sized
loading popup that replaced it, are both gone. A resolved page opens its
trigger dialog on the keypress with no request; My Runs animates the row it
was pressed on and opens nothing until its one resolve request answers. First
feedback stays synchronous, so these latency numbers still hold; only where
the wait is drawn changed. Request counts are unchanged.

### Shared job startup runs (`fetchjob-poll-1-final`, 2026-11-08)

Go 1.26.8; base `f675c59`, head is the uncommitted
nav-1 + nav-2 + trigger-1 + fetchjob-poll-1 worktree, including routed startup
failure feedback. Five interleaved 10 s rounds, ten replay samples per side;
both sanity checks pass. Benchstat unavailable.

| Metric | `fetchjob-poll-1-final-base` | `fetchjob-poll-1-final-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 838 µs/op (788–1349) | 748 µs/op (740–867) | ranges-overlap |
| `Model.View` CPU / 10 s | 170 ms (160–220) | 170 ms (140–180) | negligible |
| Renderer CPU / 10 s | 270 ms (250–290) | 300 ms (270–320) | ranges-overlap |
| Terminal writes/s | 12.29 | 12.29 | negligible |

No measurable rendering difference; renderer string/cell/grapheme work remains
the limiter. This workload does not measure startup latency. The separate
150 ms/request regression harness with a real manager (`PollInterval=1h`)
measured four requests before (two job, two runs) versus three after (two job,
one runs with `fullStages=true`). First ready paint now contains stage detail;
loading waits for both the complete destination job and poll runs state.
Startup failures are routed by the shell with watch generation identity and
replace loading with an error/Back hint; a newer successful snapshot recovers.
There is no timed fallback or additional happy-path runs query.
The standalone nil-manager path retains one job + one full-stage runs query.
Earlier navigation/trigger reference counts above describe their historical
startup behavior before this coordination change.

### Fast job startup and classic stage view (`job-fast-load-v2`, 2026-11-26)

Go 1.27.4; base is `d2952df`, head is the uncommitted
fast-load worktree (`JobRef` in poller, classic `/wfapi/runs` without
`fullStages=true`, projected `?tree=` job details without `builds`,
live-synced 10-run `Builds` column, and stale-while-revalidate instant revisit
from a resolved pipeline job + poll replay). Five interleaved 10 s rounds, ten
replay samples per side (`load1` 2.47 → 1.05); both sanity checks pass.
Benchstat was unavailable; these are the CLI's median/range verdicts.

| Metric | `job-fast-load-v2-base` | `job-fast-load-v2-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 653.4 µs/op (620.4–820.9) | 627.6 µs/op (608.8–735.6) | ranges-overlap |
| `Model.View` CPU / 10 s | 90 ms (70–120) | 110 ms (60–140) | ranges-overlap |
| Renderer CPU / 10 s | 220 ms (170–260) | 220 ms (190–260) | negligible |
| Terminal writes/s | 12.19 | 12.20 | negligible |

No measurable rendering difference; renderer cell/style/buffer work
(`ultraviolet.(*Style).Equal`, `(*Cell).Equal`, `(*RenderBuffer).TouchLine`)
remains the limiter. The startup improvement is pinned by
`TestJobStartupSharesPollRuns` (150 ms/req fake Jenkins with a real poll
manager): total requests dropped from 3 (2 serial RTTs, ~305 ms) to 2 parallel
requests (1 RTT, 154.3 ms ready paint). Revisiting a resolved pipeline job
(`Back`/`Forward` or `ctrl+j` from the build page) with a warm poll replay
renders immediately in 0 ms while refreshing metadata in the background
(`TestResolvedPipelineRevisitRendersImmediatelyFromReplay`). Against local
Jenkins LTS (`DevTeam/Frontend/mobile-app`, 46 builds), `/api/json` shrank
from 8,620 B (×2) to 374 B (×1) and `/wfapi/runs` shrank from 102,372 B
(`fullStages=true`) to 22,576 B (classic), cutting initial transfer by 80.8%
(119.6 KB → 23.0 KB).

### Parallel stage view & timeline (`parallel-job` and `parallel-build`, 2026-11-27)

Go 1.27.4 (`greenteagc`); base is `3546fe4`, head is the uncommitted
parallel-stage-view worktree (unified `src/stagegraph` domain package, Job page
Parallel Group Cards, Build page Stage Timeline View inside memoized
`sections.flow`, and optional `pipeline-graph-view` client with per-server
capability cache). Five interleaved 10 s rounds and ten replay samples per side;
all sanity checks pass; benchstat unavailable (medians/ranges from CLI).

**Job page (`--page job`):**

| Metric | `parallel-job-base` | `parallel-job-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 534.8 µs/op (528.7–573.1) | 542.9 µs/op (537.0–601.8) | negligible(<2%) |
| `Model.View` CPU / 10 s | 90 ms (80–100) | 90 ms (80–120) | negligible(<2%) |
| Renderer CPU / 10 s | 180 ms (160–200) | 190 ms (180–220) | ranges-overlap |
| Terminal writes/s | 12.20 | 12.20 | negligible(<2%) |

**Build page (`--page build`):**

| Metric | `parallel-build-base` | `parallel-build-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 12.29 µs/op (11.77–13.39) | 12.04 µs/op (11.86–12.31) | ranges-overlap |
| Replay bytes/op | 23.7 KiB (23.7–23.8) | 21.7 KiB (21.7–21.7) | ranges-separate (-8.7%) |
| Sampled CPU / 10 s | 260 ms (260–270) | 240 ms (240–250) | ranges-separate (-7.7%) |
| `Model.View` CPU / 10 s | 30 ms (20–40) | 30 ms (30–40) | negligible(<2%) |
| Renderer CPU / 10 s | 190 ms (150–200) | 190 ms (140–190) | negligible(<2%) |
| Terminal writes/s | 12.19 | 12.19 | negligible(<2%) |

No rendering regression on either page; renderer cell/grapheme/buffer work
(`ultraviolet.printString`, `(*Buffer).Clear`, `(*Cell).Equal`) remains the
limiter. On the build page, live 10 s allocations dropped from 211.9k to 157.0k
(-25.9%, ranges-separate) while terminal bytes/s rose from 2.51 to 4.28 KB/s
because the animated running bar spans the timeline width rather than a 14-char
stage box.

### Unified Build & inline Log page (`integrated-build-log`, 2026-11-27)

Go 1.27.4 (`greenteagc`); base is `3546fe4`, head is the uncommitted
unified Build + inline Log worktree (Omaci-inspired framed `build`/`stages`/
`steps`/`log` layout, embedded `logviewer` with `/logText/progressiveHtml`
indexing and 4 log scopes, memoized `sections.log` and framed `detailsSections`).
Five interleaved 10 s rounds and ten replay samples per side (`load1` 3.12 → 1.24);
both sanity checks pass; benchstat unavailable (medians/ranges from CLI).

| Metric | `integrated-build-log-base` | `integrated-build-log-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 31.1 µs/op (23.2–39.7) | 39.3 µs/op (33.5–62.4) | ranges-overlap |
| Replay bytes/op | 23.8 KiB (23.8–23.8) | 37.8 KiB (37.8–37.8) | ranges-separate (+58.7%) |
| Sampled CPU / 10 s | 840 ms (780–900) | 750 ms (710–780) | ranges-overlap |
| `Model.View` CPU / 10 s | 100 ms (80–120) | 80 ms (70–90) | ranges-overlap |
| Renderer CPU / 10 s | 600 ms (560–670) | 530 ms (510–580) | ranges-overlap |
| Live allocations / 10 s | 212.4k (212.3k–216.0k) | 189.1k (188.9k–189.8k) | ranges-separate (-11.0%) |
| Terminal writes/s | 12.28 | 12.19 | negligible(<2%) |
| Terminal bytes/s | 2.52 KB | 4.90 KB | ranges-separate (+94.4%) |

No rendering CPU regression (`Model.View` and renderer CPU ranges overlap while
live 10 s allocations fell 11.0%, ranges-separate); renderer cell/buffer work
(`ultraviolet.Line.Set`, `(*Cell).Equal`, `(*RenderBuffer).SetCell`) remains
the limiter. Terminal bytes/s rose because the running stage pulse spans the
framed timeline width and the compact header spinner updates both top-edge and
row status badges.

### Master-detail Job page (`job-view-refactor`, 2026-11-28)

Go 1.26.7 (`greenteagc`); base is `2d1f4c2`, head is the uncommitted
master-detail Job page refactor worktree (compact framed `job` header, left
`[1] builds` single-line list with stage-status dots & `/` filter, right
`[2] stages` shared Stage Timeline View, and `block.Memo` section caching
matching the Build page). Five interleaved 10 s rounds and ten replay samples
per side (`load1` 4.38 → 1.16); both sanity checks pass; benchstat unavailable
(medians/ranges from CLI).

| Metric | `job-view-refactor-base` | `job-view-refactor-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 761.7 µs/op (719.1–811.1) | 46.2 µs/op (44.9–48.0) | ranges-separate (-93.9%) |
| Replay bytes/op | 174.4 KiB (173.7–175.1) | 79.1 KiB (79.1–79.1) | ranges-separate (-54.6%) |
| Replay allocs/op | 2,145 (2,145–2,145) | 130 (129–130) | ranges-separate (-93.9%) |
| Sampled CPU / 10 s | 490 ms (490–510) | 400 ms (360–410) | ranges-separate (-18.4%) |
| `Model.View` CPU / 10 s | 180 ms (160–190) | 70 ms (30–100) | ranges-separate (-61.1%) |
| Renderer CPU / 10 s | 270 ms (240–300) | 250 ms (220–280) | ranges-overlap |
| Live allocations / 10 s | 442.7k (431.1k–442.8k) | 236.6k (235.6k–236.8k) | ranges-separate (-46.6%) |
| Terminal writes/s | 12.19 | 12.29 | negligible(<2%) |
| Terminal bytes/s | 3.54 KB | 3.29 KB | ranges-separate (-7.0%) |

`Model.View` CPU dropped 61.1% and replay dropped 93.9% (`ranges-separate`)
because section memoization (`src/ui/components/job/sections.go` on
`src/ui/block`) caches static rows and animated spinner/pulse frames. Renderer
ANSI/cell work (`ultraviolet.printString`, `ansi.decodeSequence`,
`(*RenderBuffer).SetCell`) now dominates CPU.

### Build page (`--page build`)

| | Baseline `build-115` (two spinner chains) | `build-116` (one frame clock) | `build-117` (placeholder frame cache) | Current `build-sections2` (section cache) |
| --- | ---: | ---: | ---: | ---: |
| Replay | 4.28 ms/op, 844 KiB/op, 18.4k allocs/op | 4.47 ms/op, same | 17.4 µs/op, 19 KiB/op, 28 allocs/op | 12.3 µs/op, 23 KiB/op, 46 allocs/op |
| Views/s, terminal writes/s | 20.5, 18.6 | 10.6, 10.4 | 10.5, 10.4 | 10.6, 10.3 |
| Terminal bytes/s | 1.84 KB | 1.85 KB | 1.85 KB | 1.84 KB |
| Sampled CPU | 1910 ms | 1020 ms | 380 ms | 280 ms |
| `Model.View` / renderer | 1430 ms / 320 ms | 710 ms / 200 ms | 100 ms / 220 ms | 10 ms / 240 ms |

`build-sections2` was measured on 2026-10-03 against `build-117`'s code in
the same interleaved run, where `build-117` replayed at 8.9 µs/op. The section
cache's replay is about 38% slower than splicing placeholders, but the live
run allocates half as much and page `View` CPU fell from 50 to 10 ms (ranges
separate), because startup messages no longer force full re-renders. The
renderer is now nearly all of the CPU.

The build page caches by section (`src/ui/components/build/sections.go` on
`src/ui/block`). A frame re-renders only the sections that show a spinner,
and each of those keeps one entry per spinner frame, so after one spinner
cycle every frame is a cache hit. A build-page replay above about 100 µs/op
means sections are missing on every frame; `TestFrameRerendersOnlyAnimatedSections`
pins which sections may re-render.

At 20 FPS instead of 10 (`FrameInterval`), views and terminal writes double
on both pages. Sampled CPU rises 68% on the build page and 83% on the job
page, mostly in the renderer. The spinners are 10 FPS designs, so they would
also spin twice as fast.

### Fast build startup (`build-fast-load`, 2026-11-26)

Go 1.27.4; base is `44171a0`, head is the uncommitted build fast-load worktree
(minimal `?tree=` build details projection replacing `depth=1`, parallel build
and initial stage-node fetch on job→build open, projected `?tree=` job details
without `builds`, and parallel discovery of job details, `wfapi/describe`, and
projected build details before `GetNode` on URL-only / My Runs open). Five
interleaved 10 s rounds, ten replay samples per side (`load1` 2.74 → 4.16);
both sanity checks pass. Benchstat was unavailable; these are the CLI's
median/range verdicts.

| Metric | `build-fast-load-base` | `build-fast-load-head` | Verdict |
| --- | ---: | ---: | --- |
| Replay | 15.89 µs/op (12.58–107.14) | 15.69 µs/op (13.53–40.89) | negligible |
| `Model.View` CPU / 10 s | 60 ms (30–70) | 50 ms (20–100) | ranges-overlap |
| Renderer CPU / 10 s | 240 ms (170–290) | 230 ms (200–340) | ranges-overlap |
| Terminal writes/s | 12.19 | 12.19 | negligible |

No measurable rendering difference; renderer buffer/cell/hash work
(`ultraviolet.hash`, `Line.Set`, `(*Buffer).Clear`, `(*RenderBuffer).SetCell`)
remains the limiter. The loading improvement is pinned by 150 ms/req fake
Jenkins regression tests in `src/ui/components/build/loading_test.go`:
- `TestBuildLoadFromJobParallelizesBuildAndStageFetch`: job→build runs projected
  build details and initial `GetNode` concurrently (2 requests, peak in-flight
  2), cutting 2 serial RTTs to 1 RTT (`157.0 ms` ready).
- `TestBuildLoadFromURLParallelizesDiscoveryBeforeStageFetch`: My Runs /
  URL-only open runs projected job details, `wfapi/describe`, and projected
  build details concurrently (peak in-flight 3) before `GetNode` (4 requests
  total), cutting 4 serial RTTs to 2 RTTs (`307.1 ms` ready).

Against local Jenkins LTS, build `/api/json` shrank from `6,876 B` (`depth=1`)
to `598 B` (-91.3%) on `DevTeam/Frontend/mobile-app` and from `4,908 B`
(`depth=1`) to `977 B` (-80.1%) on `DevTeam/Backend/artifact-generator` (5
artifacts), while job `/api/json` on the URL-only path shrank from `9,203 B`
(unfiltered) to `373 B` (-95.9%).
