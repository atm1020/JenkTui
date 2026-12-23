# JenkTui showcase
#
# Prerequisites:
#   - Install VHS and DroidSansM Nerd Font.
#   - Configure JenkTui against the repository's local Jenkins controller.
#   - Seed the demo jobs with `task jenkins:lts` and `task seed`.
#   - Use JenkTui's default keybindings.
#   - Do not trigger other jobs concurrently during the recording.
#
# The tape triggers one failing build of `complex-parallel-pipeline` (~30s) and
# opens it from the top row of the job-scoped My Runs view.
#
# Render from the repository root with `task demo`.

# Intermediate recording; `task demo` converts it to the README GIF and removes it.
Output dist/jenktui-demo.mp4

Require ./jenktui

Set Shell "bash"
Set Theme "GitHub Dark"
Set FontFamily "DroidSansM Nerd Font"
Set FontSize 28
Set LineHeight 1.1
Set Width 2560
Set Height 1440
Set Padding 0
Set Framerate 20
Set PlaybackSpeed 1.0
Set LoopOffset 0%
Set CursorBlink false
Set TypingSpeed 50ms
Set WaitTimeout 30s

# Start directly in the TUI; do not record the shell command or startup redraws.
Hide
Type "./jenktui"
Enter
Wait+Screen /Jenkins/
Sleep 500ms
Show
Sleep 1s

# Find the seeded parallel release pipeline and open its job page: build list,
# insights, and the stage timeline with its nested parallel branches.
Ctrl+P
Wait+Screen /Global Search/
Ctrl+R
Wait+Screen /Global Search/
Type@50ms "complex-parallel"
Enter
Wait+Screen /‣ .*complex-parallel-pipeline/
Sleep 500ms
Enter
Wait+Screen /\[1\] builds/
Wait+Screen /▸ .*#[0-9]+/
Wait+Screen /Go Lint/
Sleep 2s

# Preview other builds; the timeline and insights follow the selection.
Type "j"
Sleep 1s
Type "j"
Sleep 1s

# Trigger a run that fails in one parallel branch, chosen in the picker.
Ctrl+B
Wait+Screen /╭─ Build complex/
Sleep 1s
Enter
Wait+Screen /fail-late/
Sleep 500ms
Type "j"
Sleep 500ms
Enter
Wait+Screen /▾ fail-parallel/
Sleep 500ms

# A short BUILD_NAME keeps Status: visible; the fixture's default name is long.
Tab 3
Type@50ms "release-2.14"
Wait+Screen /> release-2.14/
Sleep 700ms
Ctrl+S
Wait+Screen /Build triggered/
Wait+Screen /[0-9]+ running/

# The selection stays on the previous build, so jump to the new live row.
Type "g"
Wait+Screen /\[2\] stages .*running/
Sleep 3s

# Open the live build, then zoom the stages while parallel branches progress.
Enter
Wait+Screen /Status: In progress/
Wait+Screen /LIVE/
Sleep 2s
Type "1"
# Stage data refreshes on the poll interval; zoom once the next wave has begun.
Wait+Screen /API Server/
Type "z"
Wait+Screen /zoomed/
Sleep 7s

# Cut the remaining build time out of the recording.
Hide
Wait+Screen@90s /\[1\] stages .*failed/
Type "z"
Sleep 500ms
Type "m"
Wait+Screen /My Runs/
Wait+Screen@60s /▸ .*Failed/
Show
Sleep 1500ms

# Opening the failed run focuses the failed branch and its log.
Enter
Wait+Screen /Status: Failed/
Wait+Screen /Stage: Integration: Postgres/
Sleep 2500ms

# Zoom the log and search for the failing tests.
Type "3"
Type "z"
Wait+Screen /zoomed/
Sleep 500ms
Type "/"
Type@50ms "FAIL Test"
Sleep 300ms
Enter
Wait+Screen /Matches: [0-9]+\//
Sleep 1s
Type@400ms "nn"
Sleep 1s
Type "z"
Sleep 300ms
Type "1"
Sleep 300ms

# Show the replay script page without starting another build.
Type "r"
Wait+Screen /mainScript\.groovy/
Wait+Screen /pipeline/
Sleep 2s

# Exit without exposing the shell prompt in the recording.
Hide
Ctrl+C
Sleep 1s
