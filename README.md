<div align="center">
<img src="docs/assets/jenktui-logo.png" alt="JenkTui" width="662">
<br>
<b>JenkTui - TUI for Jenkins</b>
<br><br>
<br>
</div>

<br>

> **Beta Software**: This project is currently in beta. Expect breaking changes in future releases as the configuration and features stabilize.

## Demo

<div align="center">
<img src="docs/assets/jenktui-demo.gif" alt="JenkTui feature demo" width="1280">
<br>
</div>

## Features

* Multiple Jenkins servers
* Folders, pipeline jobs, and multibranch pipelines
* Trigger, replay, and abort builds
* Pipeline stages and artifact downloads
* Console log viewer with incremental loading and search, built for large logs
* One search picker: `Ctrl+P` for Jenkins, `f` for Favorites, and `Shift+S` to switch scopes without retyping
* Command palette (`P`, uppercase): type an action or alias, use the arrows to choose, then press Enter. Try `appearance` to open the theme picker.
* My Runs history of builds you trigger
* Optional desktop notifications when your builds end
* Favorites for jobs, multibranch pipelines, and folders
* Built-in themes, plus custom JSON themes
* Configurable keybindings
* Error dialogs can copy captured HTML responses with `y` when the Jenkins client supplies diagnostics. HTML is kept only in memory, capped at 256 KiB, and may contain sensitive information—review it before sharing.

## Installation

### Jenkins Requirements

JenkTui requires the Jenkins [Pipeline: REST API](https://plugins.jenkins.io/pipeline-rest-api/) plugin (`pipeline-rest-api`). It provides the WFAPI endpoints used to retrieve pipeline runs and stage information.

### Install with Go

```bash
go install github.com/atm1020/jenktui@latest
```

### Build from source

Requires [Go](https://go.dev/dl/) and [Task](https://taskfile.dev/installation/):

```bash
git clone https://github.com/atm1020/jenktui.git
cd jenktui
task build
```

### Nix development environment

With [Nix](https://nixos.org/download/) installed and `nix-command` and `flakes`
enabled, enter the development shell:

```bash
nix develop
task build
task check
```

The flake follows [Crush's development setup](https://github.com/charmbracelet/crush/blob/main/flake.nix)
and pins its inputs in `flake.lock`. It provides Go 1.26, Task, gopls,
golangci-lint, gofumpt, Delve, and tmux on Linux and macOS
(x86_64 and aarch64). The shell matches the Taskfile's Go build environment;
race-test tasks enable CGO and use the shell's C compiler.

For automatic shell activation, install [direnv](https://direnv.net/) with
[nix-direnv](https://github.com/nix-community/nix-direnv) and run `direnv allow`.
Docker-based Jenkins development still requires a separately installed Docker
daemon and Compose.

## Configuration

JenkTui uses two separate JSON configuration files. Application settings are created on first run; server credentials are saved only after setup succeeds:

- **`server.json`** — Jenkins connection credentials
- **`config.json`** — Application settings (polling, theme, keybindings)

### Config File Locations

| Platform | Path |
|----------|------|
| Linux | `~/.config/JenkTui/` |
| macOS | `~/Library/Application Support/JenkTui/` |
| Windows | `%APPDATA%\JenkTui\` |

### Server Configuration (`server.json`)

With no servers configured, JenkTui opens an interactive setup form instead of exiting.
Enter a name, Jenkins URL, username, and API token. Use `tab` / `shift+tab` to
move between fields, `ctrl+a` for the optional CA certificate, and `enter` to
test and save. The read-only connection test checks authentication, TLS, and
Jenkins read access with a five-second timeout. Errors remain in the form for
retry; `esc` or `ctrl+c` cancels. Canceling first-run setup exits without saving.

Press `ctrl+s` to select a server, `a` to add one, or `e` to edit the selected
server. Editing shows a fixed `**..` token placeholder, never the stored token.
Leave it untouched to retain the credential; type a replacement to change it.
Successful setup connects immediately and remembers the server. Server files
are private (`0600`); tokens and server response bodies are excluded from setup
errors and logs. Malformed JSON remains an explicit error and is not replaced.

JenkTui supports multiple servers and still accepts manually managed configuration:

```json
{
  "servers": [
    {
      "id": "jenkins1",
      "name": "Jenkins1",
      "jenkins_url": "https://jenkins1.example.com",
      "username": "your-username",
      "api_token": "your-api-token",
      "ca_cert_path": "/path/to/optional-company-ca.pem"
    },
    {
      "id": "jenkins2",
      "name": "jenkins2",
      "jenkins_url": "https://jenkins2.example.com",
      "username": "your-username",
      "api_token": "your-api-token"
    }
  ]
}
```

`ca_cert_path` is optional and accepts a PEM-encoded CA certificate or bundle.

### Application Configuration (`config.json`)

Only the fields you want to override need to be specified — missing fields are merged with defaults.


#### Desktop notifications

Desktop build-completion notifications are disabled by default. Enable them with the `notification` block:

```json
{
  "notification": {
    "desktop_enabled": true,
    "sound_enabled": false
  }
}
```

When `sound_enabled` is `true`, failed builds use a critical alert while other results use a normal-urgency notification with a system beep. When sound is disabled, all notifications remain normal urgency and silent. `desktop_enabled` is the master switch, so no notification or sound is sent when it is `false`. Configuration changes take effect after restarting JenkTui.

#### Themes

Set `theme` in `config.json` to a built-in name (`GitHub Dark`, `Dracula`, `Nord`, `Tokyo Night`, and others), or pick one at runtime with the theme selector. Custom palettes are JSON files in `<config-dir>/themes/`:

```json
{
  "bg": "#0D1117",
  "accent": "#58A6FF",
  "bright_fg": "#E6EDF3",
  "fg": "#7D8590",
  "green": "#3FB950",
  "yellow": "#D29922",
  "red": "#F85149"
}
```

The filename without `.json` is the theme name. A file whose name matches a built-in theme (display name or id, case-insensitive) overrides that palette. Colors must be `#RRGGBB`.

<details>
<summary><strong>Key map override example</strong></summary>

```json
{
  "poll_interval": 3,
  "theme": "GitHub Dark",
  "log_timestamp_mode": "compact",
  "notification": {
    "desktop_enabled": false,
    "sound_enabled": false
  },
  "key_map": {
    "global": {
      "global_search": ["ctrl+p"],
      "command_palette": ["P"],
      "back": ["b"],
      "forward": ["]"],
      "quit": ["ctrl+c"],
      "help_toggle": ["?"],
      "help": ["ctrl+g"],
      "theme_selector": ["ctrl+t"],
      "server_selector": ["ctrl+s"],
      "my_runs": ["m"],
      "favorites": ["f"]
    },
    "dialogs": {
      "command_palette": {
        "select": ["enter"],
        "up": ["up"],
        "down": ["down"],
        "close": ["esc", "ctrl+c"]
      },
      "global_search": {
        "toggle_scope": ["S"],
        "help": ["ctrl+g"],
        "quit": ["ctrl+c"],
        "toggle_focus": ["tab"],
        "focus_up": ["ctrl+k"],
        "focus_down": ["ctrl+j"],
        "search": ["enter"],
        "clear_input": ["ctrl+r"],
        "down": ["j"],
        "up": ["k"],
        "next_page": ["l"],
        "prev_page": ["h"],
        "select": ["enter"]
      },
      "theme_selector": {
        "select": ["enter"],
        "up": ["up", "k"],
        "down": ["down", "j"],
        "filter": ["/"],
        "close": ["ctrl+c"]
      },
      "node_selector": {
        "select": ["enter"],
        "up": ["up", "k"],
        "down": ["down", "j"],
        "close": ["ctrl+c"]
      },
      "server_selector": {
        "select": ["enter"],
        "up": ["up", "k"],
        "down": ["down", "j"],
        "add": ["a"],
        "edit": ["e"],
        "close": ["ctrl+c"]
      },
      "server_setup": {
        "next": ["tab"],
        "previous": ["shift+tab"],
        "submit": ["enter"],
        "advanced": ["ctrl+a"],
        "close": ["esc", "ctrl+c"]
      },
      "confirm": {
        "left_right": ["h", "l"],
        "confirm": ["enter", " "],
        "yes": ["y", "Y"],
        "no": ["n", "N"],
        "tab": ["tab"],
        "close": ["esc"]
      },
      "error": {
        "copy_html": ["y"],
        "close": ["esc"]
      },
      "params_view": {
        "close": ["esc", "q"]
      },
      "build_params": {
        "up": ["up", "shift+tab", "k"],
        "down": ["down", "j"],
        "tab": ["tab"],
        "toggle": ["h", "l"],
        "open_picker": ["enter"],
        "toggle_choice": ["space"],
        "reload": ["ctrl+r"],
        "filter": ["/"],
        "next_page": ["right", "pgdown"],
        "prev_page": ["left", "pgup"],
        "go_to_start": ["home"],
        "go_to_end": ["end"],
        "confirm": ["ctrl+s"],
        "close": ["esc", "ctrl+c"]
      },
      "artifact_selector": {
        "up": ["up", "k"],
        "down": ["down", "j"],
        "toggle": ["space"],
        "download": ["enter"],
        "download_all": ["a"],
        "close": ["esc", "ctrl+c"]
      }
    },
    "job": {
      "focus_builds": ["1"],
      "focus_stages": ["2"],
      "next_pane": ["tab"],
      "prev_pane": ["shift+tab"],
      "back_pane": ["esc"],
      "up": ["up", "k"],
      "down": ["down", "j"],
      "builds_view": ["B"],
      "stages_view": ["S"],
      "replay": ["r"],
      "logs": ["L"],
      "open_build_browser": ["o"],
      "open_job_browser": ["O"],
      "download_attachment": ["A"],
      "open_build_view": ["enter"],
      "cancel_build": ["x"],
      "trigger_build": ["ctrl+b"],
      "search": ["/"],
      "favorite": ["F"],
      "copy_node": ["n"]
    },
    "build": {
      "focus_stages": ["1"],
      "focus_steps": ["2"],
      "focus_log": ["3"],
      "next_pane": ["tab"],
      "prev_pane": ["shift+tab"],
      "up": ["k", "up"],
      "down": ["j", "down"],
      "select": ["enter"],
      "back_pane": ["esc"],
      "next_stage": [">"],
      "prev_stage": ["<"],
      "cycle_log_scope": ["s"],
      "prev_log_scope": ["S"],
      "zoom_log": ["z"],
      "open_full_log": ["L"],
      "retry_log": ["R"],
      "follow_log": ["F"],
      "download_artifacts": ["d"],
      "download_all_artifacts": ["D"],
      "copy_node": ["n"],
      "open_job": ["ctrl+j"],
      "replay": ["r"],
      "show_params": ["p"],
      "open_build_browser": ["o"],
      "open_job_browser": ["O"],
      "trigger_build": ["ctrl+b"],
      "cancel_build": ["x"]
    },
    "folder": {
      "down": ["down", "j"],
      "up": ["up", "k"],
      "enter": ["enter"],
      "favorite": ["F"],
      "search": ["/"]
    },
    "log_viewer": {
      "up": ["k", "up"],
      "down": ["j", "down"],
      "right": ["l", "right"],
      "left": ["h", "left"],
      "page_up": ["}"],
      "page_down": ["{"],
      "search": ["/"],
      "enter": ["enter"],
      "component_up": ["ctrl+k"],
      "component_down": ["ctrl+j"],
      "next": ["n"],
      "prev": ["p"],
      "wrap": ["w"],
      "cycle_timestamps": ["t"]
    },
    "script_view": {
      "run": ["r"],
      "edit": ["e"],
      "up": ["up", "k"],
      "down": ["down", "j"],
      "left": ["left", "h"],
      "right": ["right", "l"]
    },
    "my_runs": {
      "down": ["down", "j"],
      "up": ["up", "k"],
      "enter": ["enter"],
      "open_job": ["ctrl+j"],
      "logs": ["L"],
      "open_build_browser": ["o"],
      "open_job_browser": ["O"],
      "replay": ["r"],
      "trigger_build": ["ctrl+b"],
      "cancel_build": ["x"],
      "delete": ["d"],
      "filter": ["/"],
      "next_field": ["tab"],
      "cancel": ["esc"],
      "sort_cycle": ["s"],
      "direction": ["S"],
      "status_cycle": ["t"],
      "reset_filter": ["R"]
    }
  }
}
```

</details>

In the build view, `d` downloads the artifact immediately when there is only one. For builds with multiple artifacts, it opens a checkbox selector; use `space` to toggle files and `enter` to download the checked files. Use `D` from the build view, or `a` inside the selector, to download every artifact.

### Data Directories

JenkTui stores data in platform-appropriate locations. On Linux, the default locations are:

| Directory | Linux Path example | Purpose |
|-----------|------------|---------|
| Config | `~/.config/JenkTui/` | `server.json`, `config.json` |
| Data | `~/.local/share/JenkTui/` | Logs, artifacts, run store |
| Cache | `~/.cache/JenkTui/` | Temporary files |

Data subdirectories:

| Linux Path example | Purpose |
|------|---------|
| `~/.local/share/JenkTui/logs/` | Application and Jenkins API logs |
| `~/.local/share/JenkTui/artifacts/` | Downloaded build artifacts |
| `~/.local/share/JenkTui/runs.db` | SQLite store of runs, favorites, and completions |


## Jenkins permissions

Read-only browsing requires Jenkins `Overall/Read`, plus `Job/Read` for the jobs
and folders in scope. Actions need their matching permissions: `Job/Build` to
trigger or replay, `Job/Cancel` to abort, and `Run/Replay` where Jenkins exposes
it. Artifact and console-log access can also be restricted by your Jenkins
security realm. Ask an administrator for the smallest role needed; do not use an
administrator token solely for JenkTui.

## Development

Local workflows are driven by [Task](https://taskfile.dev) (`Taskfile.yml`).

### Requirements

| Tool | Used for |
|------|----------|
| [Go](https://go.dev/dl/) 1.25.13+ | build, test, run |
| [Task](https://taskfile.dev/installation/) | every `task …` command below |
| [Docker](https://docs.docker.com/get-docker/) | local Jenkins, disposable E2E Jenkins, and the SQLite admin UI |
| `tmux` | isolated terminal sessions for `task test:e2e` and `dev/jt` |
| [Delve](https://github.com/go-delve/delve) (`dlv`) | `task debug` |

Install Task, then the Go lint/format tools:

```bash
# Linux/macOS; see https://taskfile.dev/installation/ for other methods
sh -c "$(curl --location https://taskfile.dev/install.sh)" -- -d -b ~/.local/bin

task tools:install   # golangci-lint + gofumpt
task check           # fmt:check + lint + test
task build           # ./jenktui
```

### Local Jenkins

The stack in `dev/docker/` is a disposable Jenkins for TUI work. Setup wizard is disabled; default login is `admin` / `admin`.

| Service | URL | Notes |
|---------|-----|-------|
| LTS | http://localhost:8080 | default target for `task seed` |
| 2.479.3 | http://localhost:8081 | older controller; seed with `task seed:2479` |
| LTS over HTTPS | https://localhost:8443 | private CA; opt-in, see [HTTPS with a private CA](#https-with-a-private-ca) |

```bash
task jenkins          # start both controllers
task jenkins:lts      # LTS only
task jenkins:2479     # 2.479 only
task jenkins:tls      # LTS behind the HTTPS proxy on :8443
task jenkins:stop
task jenkins:reset    # wipe volumes and restart
```

Point `~/.config/JenkTui/server.json` at the local controller. The password is also accepted as `api_token` on this stack:

```json
{
  "servers": [
    {
      "id": "local-lts",
      "name": "Local LTS",
      "jenkins_url": "http://localhost:8080",
      "username": "admin",
      "api_token": "admin"
    }
  ]
}
```

`task config` opens the config directory in `$EDITOR`.

### HTTPS with a private CA

Most company Jenkins instances are served over HTTPS with a certificate issued
by an internal CA that no system trust store knows, which is exactly what
`ca_cert_path` exists for. Plain `http://localhost:8080` never exercises that
path, so the stack can also run behind a TLS proxy using a generated CA.

```bash
task certs            # issue dev/docker/tls/{ca,server}.pem (+ keys)
task jenkins:tls      # start LTS + the HTTPS proxy on :8443
task seed:tls         # seed over HTTPS, trusting the generated CA
task certs:path       # print the absolute ca_cert_path to paste below
```

Then add `ca_cert_path` to the server entry:

```json
{
  "servers": [
    {
      "id": "local-tls",
      "name": "Local TLS",
      "jenkins_url": "https://localhost:8443",
      "username": "admin",
      "api_token": "admin",
      "ca_cert_path": "/abs/path/to/jenktui/dev/docker/tls/ca.pem"
    }
  ]
}
```

Leaving `ca_cert_path` out is a useful test in itself: the connection must be
refused, because the CA is genuinely untrusted.

The generated material lives in `dev/docker/tls/` and is gitignored — the keys
are unprotected development material and must never be committed.

To check how JenkTui reports a broken certificate, reissue a deliberately bad
one. Both keep the CA, so a saved `ca_cert_path` stays valid:

```bash
task certs:broken MODE=expired      # past its NotAfter
task certs:broken MODE=wrong-host   # covers jenkins.internal only
task certs:renew                    # back to a working certificate
```

| Situation | What JenkTui reports |
|-----------|----------------------|
| `ca_cert_path` unset | the server's certificate was issued by an unknown authority; set `ca_cert_path` … |
| `MODE=expired` | the server's certificate has expired; contact your Jenkins administrator |
| `MODE=wrong-host` | the server's certificate does not cover this hostname; check that `jenkins_url` matches … |
| `https://` against `:8080` | the server answered with plain HTTP; change `jenkins_url` to use `http://` |

`task jenkins:tls:stop` removes the proxy and leaves Jenkins on `:8080`;
`task certs:clean` deletes the generated material.

### Seed test data

After Jenkins is up, load users, folders, and jobs:

```bash
task seed             # users + jobs on :8080
task seed:users
task seed:jobs
task seed:2479        # same fixtures on :8081
task seed:tls         # same fixtures over HTTPS on :8443
```

Extra users (`developer`, `qa`, `ops`) use matching passwords. Jobs cover the cases the TUI needs: long logs, flaky failures, in-progress pulse, parameters, artifacts, approvals, and a long build history. `dev/seed` accepts `users`, `jobs`, `smoke`, or no target (which seeds users and jobs as before); unknown targets or extra arguments exit with status `2` instead of falling back to seeding everything.

### Disposable smoke Jenkins

For automated smoke runs on fresh disposable storage without touching the developer `jenkins-lts` container (`:8080`) or `jenkins_lts_home` volume, reuse the existing `docker-jenkins-lts:latest` image with owned resources (`jenktui-smoke-<id>` container and `jenktui-smoke-<id>-home` volume, bound to `127.0.0.1:18080`):

```bash
task jenkins:smoke:up                          # start/reuse disposable LTS + prepare minimal smoke fixtures
task jenkins:smoke:up -- -fresh                # reset owned disposable storage and re-prepare cleanly
task jenkins:smoke:up -- -provenance-out p.json # also record version, plugins, image ID, and fixture digest
task jenkins:smoke:verify                      # verify readiness and fixture state without mutating builds
task jenkins:smoke:down                        # remove only the owned smoke container and volume
```

Smoke mode (`task seed:smoke` / `go run ./dev/seed smoke`) selects only `DevTeam/Frontend/mobile-app` (one completed, verified `SUCCESS` build with expected stages and console log), `DevTeam/Frontend/webapp-build` (two completed, verified `SUCCESS` builds with parallel branches), `DevTeam/Backend/api-service` (trigger-ready job, zero historical builds), `QA/smoke-tests` (trigger-ready pipeline, zero historical builds), `quick-health-check` (root freestyle job, zero historical builds), `DevTeam/Backend/log-heavy-job` (one completed `SUCCESS` build with 1,500+ log lines), `DevTeam/Backend/timestamp-formats-log` (one completed `SUCCESS` build with timestamp format varieties), `QA/all-param-types` (ordinary parameterized pipeline: string, text, bool, choice, password), `Dynamic/dynamic-reference-summary` (Active Choices cascading checkboxes and `DynamicReferenceParameter` read-only/degraded fields), `DevTeam/Backend/artifact-generator` (one completed `SUCCESS` build with 5 archived artifacts), and `Ops/Monitoring/long-running-scan` (idle cancellable pipeline, zero initial builds; completed historical builds permitted), suppresses startup demo jobs so job selection is unambiguous, and skips re-triggering builds on repeated preparation. Once `QA/smoke-tests` or `quick-health-check` has a build (for example after running a smoke suite), `up` and `verify` fail on purpose until you reset disposable storage with `task jenkins:smoke:down` then `task jenkins:smoke:up` (or `task jenkins:smoke:up -- -fresh`).

#### Seeded image

`task jenkins:smoke:image` builds a local Jenkins image that already holds the smoke baseline. It builds a base from `dev/docker/Dockerfile`, boots a throwaway Jenkins, seeds it once, stops it cleanly and saves the Jenkins home into `jenktui-smoke-seeded:<hash>`. The hash covers `dev/docker/` files that shape the image, the Go code of `dev/seed` and `dev/smoke` with the repository packages they import, and the versions of the modules they use (`go run ./dev/smoke tag` prints the tag). A module replaced by a local directory cannot be hashed, so both commands refuse it. If that tag already exists the task does nothing. Use `-- -force` to rebuild it. The build needs a local Docker daemon and refuses a remote `DOCKER_HOST` or context. It removes only the container, volume and temporary image that it created itself. The tag appears, or with `-force` moves to the new image, only as the last step, and not at all if a hashed file changed during the build.

```bash
task jenkins:smoke:image
go run ./dev/smoke up -id seeded -port 18081
go run ./dev/smoke down -id seeded
```

Without `-image` or `JENKTUI_SMOKE_IMAGE`, `up` starts a new container from the image whose tag, fixture hash label and platform all match, on a new home volume, and only checks the baseline. In every other case, including a matching image that fails to start or verify, it prints why and seeds from scratch. That reason is a short fixed message, because it is also kept on the container, in the provenance and in the E2E summary. What Docker or the seed said is only in the console output. A home volume left without its container is never removed without `-fresh`: `up` reuses it and seeds it from scratch, and `up -fresh` starts from the seeded image instead. The seeded start, container start and baseline check together, gets 2 minutes (less if `-timeout` is shorter) before `up` gives up on it and seeds from scratch. Interrupting `up` with Ctrl-C does not clean up: run `go run ./dev/smoke down -id <id>` with the same ID, then start again. When the seeded start fails, `up` removes only the container and volume that it created itself. If another `up` with the same `-id` created either one, it stops with an error and leaves it. `-image docker-jenkins-lts:latest` forces a seed from scratch. The provenance JSON records `startup_mode` (`pre-seeded` or `cold-seeded`, describing how the container was first started), `fixture_image_hash` and, after a fallback, `fallback_reason`. `build-image` stays local; CI [publishes verified `main` images to GHCR](docs/e2e.md#seeded-image-in-ci) (`ghcr.io/atm1020/jenktui-smoke-seeded`), which PRs, regression runs, and local checkouts can pull with `bash dev/pre2e/seeded-image.sh prepare`. Its only login is the disposable `admin`/`admin` one, and it holds the secret keys Jenkins generated for its own home, which protect nothing but that test login. Old tags stay until you remove them with `docker rmi`. The E2E suite starts its Jenkins through `up`, so it uses a matching image too.

### End-to-end scenarios

Ordinary unit and race tests (`task test`, `task check`) run completely offline and require neither Docker nor `tmux`. Run the opt-in end-to-end suite locally against disposable Jenkins LTS. The [advisory PR check](docs/e2e.md#advisory-e2e-on-pull-requests) selects smoke, full, or an intentional skip based on the changed paths.

```bash
task lint:e2e                                                  # check scenario boundaries (offline)
task validate:e2e                                              # validate routes, suites, fixtures and exceptions (offline)
task test:e2e -- -list                                          # list suites and scenario IDs (offline)
task test:e2e -- -coverage                                      # list routes, registrations and gaps (offline)
task test:e2e                                                   # run default smoke suite sequentially
task test:e2e -- -suite full                                    # run every registered scenario once
task test:e2e -- -shard 1/4                                     # run one duration-balanced quarter (see docs/e2e.md)
task test:e2e -- -scenario home-authenticated                   # run one scenario by stable ID
task test:e2e -- -scenario trigger-my-runs                      # follow one UI trigger to completion
task test:e2e -- -scenario home-restart-state,home-authenticated # run scenarios in explicit order
```

Prerequisites: Go, Task, `tmux`, and access to Docker with the local `docker-jenkins-lts:latest` image (a matching [seeded image](#seeded-image) makes startup faster). If the image is missing, build it with `docker build -t docker-jenkins-lts:latest -f dev/docker/Dockerfile dev/docker`; there is no need to start the developer Jenkins stack. `nix develop` provides Go, Task, and `tmux`.

Each invocation:

- validates selection first (unknown IDs, unknown suites, duplicates, and empty runs exit `2` offline before building or starting Docker)
- unless all selected scenarios are explicitly skipped, builds JenkTui once and starts one owned disposable Jenkins LTS via `dev/smoke` on a free loopback port (never touching developer `jenkins-lts` on `:8080`, `jenkins_lts_home`, or `~/.config/JenkTui`)
- gives each scenario a fresh JenkTui process, private `tmux` server (`jtv-<run>`), isolated `HOME`, config, `runs.db`, and evidence folder under `dist/e2e/<run-id>/`
- supports explicit state-retaining restart within a scenario (`sc.Restart(ctx)`) without leaking state to other scenarios
- verifies health (`Doctor`, failing on crashes, panics, or `router bug:` lines) before and after driving, captures before/after evidence without `server.json` or API tokens, and cleans up only its owned container, volume, tmux server, and temporary state on success, failure, or `SIGINT`

See the [E2E design](docs/e2e.md) for architecture, coverage, and roadmap, or the [E2E standards](E2E_STANDARDS.md) to add or change a scenario.

### Run and debug the TUI

The TUI owns the terminal, so a normal in-process debugger in the same pane will fight Bubble Tea. Use headless Delve and attach from another terminal or your IDE.

```bash
task run              # go run .
task run:dev          # same, plus pprof on localhost:6060
task debug            # headless Delve on 127.0.0.1:2345
```

In a second terminal:

```bash
dlv connect 127.0.0.1:2345
```

Or attach an IDE debugger to `127.0.0.1:2345` (Delve API v2). `task debug` accepts extra args via `task debug -- <flags>`.

`dev/jt` drives a real instance in an isolated `$HOME`. It targets the plain
HTTP stack by default and the HTTPS one when given a CA:

```bash
go run ./dev/jt up demo

JT_JENKINS_URL=https://localhost:8443 \
JT_CA_CERT=$(task certs:path) \
  go run ./dev/jt up tls
```

The CA path is written into the instance's `server.json` as `ca_cert_path`, so
the app under test resolves trust exactly as a user's install would.

Profiling (`task run:dev` first):

```bash
task profile:cpu      # 10s CPU profile in the browser
task profile:heap
task profile:allocs
```

### Inspect the SQLite store

The run store is `~/.local/share/JenkTui/runs.db` (created on first launch). `task db` starts [sqlite-web](https://github.com/coleifer/sqlite-web) against that file:

```bash
task db               # http://localhost:8090
task db:stop
```

Browse tables, rows, and ad-hoc SQL. The file uses WAL, so you can inspect it while JenkTui is running.

### Logs

```bash
task log              # jenktui + gojenkins
task log:jenktui
task log:gojenkins
```

## Dependencies

- [Bubble Tea v2](https://github.com/charmbracelet/bubbletea) — TUI framework
- [Bubbles v2](https://github.com/charmbracelet/bubbles) — Reusable TUI components
- [Lipgloss v2](https://github.com/charmbracelet/lipgloss) — Styling and layout
- [gojenkins](https://github.com/atm1020/gojenkins) — Jenkins API client
- [Chroma](https://github.com/alecthomas/chroma) — Syntax highlighting
- [beeep](https://github.com/gen2brain/beeep) — Native desktop notifications

## References

- **Omaci** — Design inspiration for the framed master-detail job and build views, Stage Timeline View, smart stage/step focus, and inline log viewer.

## License

[MIT](LICENSE). Third-party notices are in [NOTICE](NOTICE).
