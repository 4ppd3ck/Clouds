# clouds

**A k9s-style terminal UI for AWS and GCP, shipped as a single static binary.**

Like [k9s](https://k9scli.io/) does for Kubernetes, `clouds` gives you a fast,
keyboard-driven view of your cloud accounts without leaving the terminal: jump
between services with `:commands`, filter and sort live, drill into child
resources, download objects, and open the web console for whatever is under the
cursor.

Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea),
[aws-sdk-go-v2](https://github.com/aws/aws-sdk-go-v2) and
[google.golang.org/api](https://github.com/googleapis/google-api-go-client).
No venv, no pip, no runtime dependencies — build once, run anywhere.

![clouds browsing EC2 instances in the terminal — real output from `clouds --demo`](docs/screenshot-ec2.png)

## Contents

- [Quick start](#quick-start)
- [Keys](#keys)
- [The command bar](#the-command-bar)
- [Services](#services)
- [Downloading objects](#downloading-objects)
- [Following logs](#following-logs)
- [Connecting to instances](#connecting-to-instances)
- [Configuration](#configuration)
- [Authentication](#authentication)
- [Building from source](#building-from-source)
- [Releases](#releases)
- [Troubleshooting](#troubleshooting)
- [Project layout](#project-layout)
- [Roadmap](#roadmap)

## Quick start

### Try it first — no credentials, no network

```bash
clouds --demo
```

Runs the whole UI against a built-in sample catalog (a representative subset of
AWS and GCP services, with sample rows and downloadable fake objects). It is the
fastest way to see whether this tool is for you.

### Install a release

Substitute your GitHub account for `GITHUB_REPO` below (or set `CLOUDS_REPO`;
see the table further down).

```bash
# macOS / Linux — installs to ~/.local/bin, verifies the SHA256 checksum:
curl -fsSL https://raw.githubusercontent.com/GITHUB_REPO/clouds/main/scripts/install.sh | bash

# Windows (PowerShell) — installs to %LOCALAPPDATA%\Programs\clouds:
irm https://raw.githubusercontent.com/GITHUB_REPO/clouds/main/scripts/install.ps1 | iex
```

Both installers read the newest release from GitHub unless you pin one. On
Linux the installer also installs a desktop entry, so `clouds` shows up in the
applications menu (skip with `CLOUDS_NO_DESKTOP=1`). The shell installer adds
`~/.local/bin` to your zsh or bash startup files when needed, so you can
run `clouds` directly from Terminal. If you exported credentials in the
current shell, run `clouds` there instead of opening the `.app` from Finder.

| Variable | Effect |
|----------|--------|
| `CLOUDS_VERSION` | Pin a release, e.g. `v0.2.0` (default: `latest`) |
| `CLOUDS_BIN` | Install directory (default: `~/.local/bin`, or `%LOCALAPPDATA%\Programs\clouds` on Windows) |
| `CLOUDS_REPO` | Install from a fork, e.g. `you/clouds` |

Prefer a package manager? Scoop and Homebrew manifests live in
[`packaging/`](packaging/README.md).

### Run it

```bash
clouds                                   # browse with your default credentials
clouds --demo                            # sample data
clouds --profile prod --region us-west-2
clouds --project my-gcp-project
clouds --list-services                   # print every service shortcut
clouds --version
```

> Use a modern terminal — Windows Terminal, iTerm2, or any current Linux/BSD
> terminal. Legacy consoles render the table poorly.

## Keys

| Key | Action |
|-----|--------|
| `:` | command bar — `:ec2`, `:s3`, `:gcp`, `:q`, … |
| `/` | filter rows (live substring match; `esc` clears) |
| `s` / `S` | sort — `s` cycles the sort column, `S` flips ascending/descending |
| `enter` | open the detail view, or drill down (S3 bucket → objects, ECS cluster → services, log group → recent events) |
| `esc` / `q` | back — `q` at the top level quits |
| `p` | cycle provider (`aws` → `gcp` → `azure`) |
| `1` / `2` / `3` | jump straight to `aws` / `gcp` / `azure` |
| `b` / `B` | bookmark the current service and filter (`b`), or open bookmarks (`B` / `:bookmarks`) |
| `e` | export the current resource list or open detail view as `.yaml` in the download folder |
| `a` | run a confirmed resource action (EC2/Azure VM start/stop, Cloud Run/Web App restart) |
| `c` | open Connect/Auth to see each provider's connection state and recovery steps |
| `o` | change the persistent download folder |
| `r` | refresh the current view |
| `d` | open the selected resource in the web console |
| `g` | download the selected S3/GCS object (folder markers: recursive) |
| `f` | follow logs live — CloudWatch log groups (AWS), Cloud Logging logs (GCP); see [Following logs](#following-logs) |
| `x` | connect — ssh to the selected EC2/GCE instance (asks for a login name and key; GCE uses `gcloud compute ssh`) |
| `X` | connect — AWS Session Manager on the selected EC2 instance |
| `y` | copy the selected resource name to the clipboard |
| `?` | help |
| arrows / pgup / pgdn / mouse | navigate and scroll |

Views you come back to within **45 seconds** replay from an in-memory cache —
the status bar says so, and `r` always refetches.

![The built-in help screen, listing every key and every service the current catalogs actually expose](docs/screenshot-help.png)

## The command bar

Type `:` then a service id. Beyond the services, the command bar accepts:

| Command | Effect |
|---------|--------|
| `:q` / `:quit` / `:exit` | quit |
| `:?` / `:help` | help screen |
| `:aws` / `:gcp` / `:azure` | switch provider, returning to the last service you viewed there |
| `:bookmarks` | open saved views and bookmarks |

Service commands are resolved against the provider you are currently in, then
the other one — so `:ec2` works even while you are looking at GCP. Where an
alias exists in both clouds it follows the current provider: `:log` means
CloudWatch Logs under AWS and Cloud Logging under GCP. The explicit ids
(`:logs`, `:glogs`) are always unambiguous.

## Services

| AWS (aws-sdk-go-v2) | GCP (google.golang.org/api) | Azure (azure-sdk-for-go) |
|---------------------|------------------------------|--------------------------|
| `:ec2` instances | `:gce` Compute Engine VMs (`:compute`) | `:vm` Virtual Machines (`:vms`) |
| `:s3` buckets → objects (downloadable) | `:gcs` buckets → objects (downloadable) | `:storage` accounts → containers → blobs (`:sa`) |
| `:lambda` functions | `:gke` clusters | `:aks` AKS clusters |
| `:rds` instances | `:run` Cloud Run services | `:webapp` Web Apps (`:apps`) |
| `:logs` log groups → recent events (`:log`) | `:fn` Cloud Functions (`:functions`) | |
| `:ecs` clusters → services | `:bq` BigQuery datasets | |
| `:eks` clusters | `:pubsub` Pub/Sub topics | |
| `:sqs` queues (with message counts) | `:sql` Cloud SQL instances | |
| `:dynamodb` tables (`:ddb`) | `:glogs` Cloud Logging logs → entries (`:log`) | |

`clouds --list-services` prints this list from the live catalog, so it can never
drift from what the binary actually supports.

Multi-region AWS scans (`--all-regions`) apply to the regional services — EC2,
Lambda, RDS, CloudWatch Logs, ECS, EKS, SQS and DynamoDB. S3 is account-global
and unaffected.

![GKE clusters while browsing GCP — the accent colour follows the active provider](docs/screenshot-gke.png)

## Downloading objects

Press `g` on an S3 or GCS object row:

- **Single objects** stream to disk with live progress in the status bar
  (`4.2 MiB / 12.4 MiB  logs/app.log`, updated about seven times a second).
- **Folder markers** (keys ending in `/`, as the S3 console creates) download
  recursively — everything under that prefix, up to 200 files.
- Files land in `~/Downloads/clouds/<bucket>/<key>`, preserving the key
  structure. Override with `--download-dir` or the config file.
- Object keys are sanitized — `..`, `.` and colon-bearing path segments are
  dropped — so a hostile key cannot write outside the download directory.
- Works in `--demo` mode too: it writes small sample files so the whole flow can
  be exercised without a cloud account.

![Objects inside an S3 bucket; a folder marker downloads the whole prefix recursively](docs/screenshot-s3-objects.png)

## Following logs

Press `f` on a CloudWatch log group (`:logs`) or a Cloud Logging log
(`:glogs`; the first row, `(all logs)`, follows the whole project):

- **Recent lines load first, then new ones stream in** — like `tail -f`. The
  topbar shows a `● following` badge and the line count.
- The view keeps the **last 1000 lines**; older ones are dropped and counted.
- Long messages and stack traces **wrap under themselves**, and a message that
  arrived with control characters or escape sequences is cleaned up so it
  cannot corrupt the screen. In a project-wide GCP follow, each line is tagged
  with the log it came from.
- **Scrolling up detaches from the tail** — new lines keep arriving and a
  `↓ N new` counter appears in the topbar. `G` catches up and resumes; `g`
  jumps to the oldest line held.
- `esc` stops following and returns to the list. Lines that arrive while the
  help screen (`?`) is open over the view are buffered, not lost.
- Backing polls run every two seconds — AWS via `FilterLogEvents`, GCP via
  `Entries.List` — so there are no extra dependencies, and a failed poll is
  retried before the follow reports an error.
- Works in `--demo` mode too: sample lines keep arriving every 1.5 seconds, so
  the whole flow can be exercised without a cloud account.

## Connecting to instances

Press `x` on an EC2 instance or GCE VM to open a shell on it from the resource
view. The TUI suspends, the session runs directly in your terminal, and the
browser redraws when the session ends.

- **EC2 — ssh.** Clouds asks once for a login name and a key path (`enter`
  confirms, `ctrl+u` clears, `esc` cancels) and runs your local ssh client:
  `ssh -o ConnectTimeout=10 [-i key] user@host`. The public IP is used when the
  instance has one, otherwise the private IP — reachable only from inside the
  VPC or over a VPN. Key contents are never read, uploaded, or stored; only
  the path is passed to ssh.
- **EC2 — Session Manager (`X`).** Starts an SSM session with your AWS
  identity and hands it to the official `session-manager-plugin` (no AWS CLI
  required). The instance must run the SSM Agent with a managed instance
  profile (`AmazonSSMManagedInstanceCore`), and your identity needs
  `ssm:StartSession` and `ssmmessages` permissions.
- **GCE — `gcloud compute ssh`.** Runs the Google Cloud CLI, which handles the
  login itself (OS Login or metadata keys — no prompt). Without an external IP
  the connection goes through an Identity-Aware Proxy tunnel
  (`--tunnel-through-iap`).

The prompted login name and key path are saved as `ssh-user` and `ssh-key` in
the config file and prefill the prompt next time; clear the fields with
`ctrl+u` before pressing `enter` to fall back to ssh's own defaults (agent,
`~/.ssh/config`).

When a connection cannot start, the status bar says exactly why:

| Reason | What to do |
|--------|------------|
| `instance is stopped — start it before connecting` | start the instance first (its console: `d`) |
| `no reachable address …` | no public or private IP; try Session Manager (`X`) |
| `key file not found: …` | check the path you entered |
| `ssh client not found in PATH` | install OpenSSH |
| `session-manager-plugin not found in PATH` | install the AWS Session Manager plugin |
| `gcloud CLI not found in PATH` | install the Google Cloud CLI, then `gcloud auth application-default login` |
| `instance is not SSM-managed …` | enable the SSM Agent and attach a managed instance profile |
| `AWS identity lacks ssm:StartSession …` | grant SSM session permissions to your identity |

In `--demo` mode connecting opens a local demo shell with a banner, so the
whole flow works without a cloud account; the stopped demo instances show the
real failure reasons.

## Configuration

### Flags

| Flag | Meaning |
|------|---------|
| `--profile` | AWS shared-config profile (default: the AWS default credential chain) |
| `--region` | AWS region override |
| `--project` | GCP project override |
| `--download-dir` | Where `g` writes (default: `~/Downloads/clouds`) |
| `--demo` | Explore built-in sample data |
| `--all-regions` | AWS: scan every enabled region instead of just the configured one |
| `--config` | Load a specific config file instead of the default one |
| `--list-services` | Print providers/services and exit |
| `--version` | Print version, commit and build date, then exit |

### Config file

Skip repeating flags by writing a config file at
`os.UserConfigDir()/clouds/config`, or point at another file with
`--config <path>`:

| Platform | Path |
|----------|------|
| Linux / BSD | `~/.config/clouds/config` |
| macOS | `~/Library/Application Support/clouds/config` |
| Windows | `%AppData%\clouds\config` |

```ini
# clouds config — explicit flags always win over these values
profile = prod
region = us-west-2
project = my-gcp-project
download-dir = /data/s3
ssh-user = ubuntu
ssh-key = ~/.ssh/prod-key
all-regions = false
demo = false
```

Lines starting with `#` or `;` are comments. Booleans accept
`1`/`true`/`yes`/`on`. Precedence is: **explicit flag → config file → built-in
default**, and a flag counts as explicit only when you actually passed it — so
`--demo=false` on the command line overrides `demo = true` in the file.

### Limits worth knowing

| Limit | Value |
|-------|-------|
| Rows fetched per view | 1000 |
| S3 buckets listed (and files per recursive download) | 200 |
| Default fetch timeout | 90s |
| Fetch timeout with `--all-regions` | 5 minutes |
| Cached-view reuse | 45s |

`--all-regions` discovers the regions enabled for the account
(`ec2:DescribeRegions`) and scans six at a time. It is best-effort: regions that
error are skipped, and it only fails if every region does. Rows are sorted
afterwards, so the result is deterministic despite the parallel fan-out.

## Authentication

| Cloud | Credentials | Project / region |
|-------|-------------|------------------|
| AWS | Standard credential chain: `aws configure`, `aws sso login`, environment variables, or an instance role | `--profile` / `--region`, or `AWS_PROFILE` |
| GCP | Application Default Credentials: `gcloud auth application-default login` | `--project` or `GOOGLE_CLOUD_PROJECT` |

`clouds` stores no credentials of its own — it reads the standard SDK chains on
every run. AWS identity is resolved once at start-up
(`sts:GetCallerIdentity`) and shown in the top bar as
`profile=… account=… region=…`; with `--all-regions` the region reads `all`.
Press `c` (or enter `:auth`) for both providers' setup state and recovery
commands. AWS SSO profiles can be refreshed with `aws sso login --profile NAME`;
GCP ADC is created with `gcloud auth application-default login`. Clouds never
prompts for or stores secret keys. After changing exported environment
variables, run `clouds` directly from that same terminal; a Finder-launched
macOS app or another Terminal window will not inherit those temporary values.

Press `o` (or enter `:download-dir`) to change the default folder used by `g`.
The new path is saved to the Clouds config file and takes effect immediately;
press `Ctrl+U` to clear the field and restore `~/Downloads/clouds`. The
`--download-dir` flag still overrides the saved value for that launch.

## Building from source

Requires **Go 1.25 or newer** (the version pinned in `go.mod`) — only to build.
The resulting binary has no runtime dependencies.

```bash
git clone https://github.com/GITHUB_REPO/clouds.git
cd clouds
go build -trimpath -ldflags "-s -w" -o clouds .
./clouds --demo
```

`scripts/run.sh` and `scripts\run.bat` do the same thing and launch
automatically if the binary is missing.

### The Windows icon

Windows builds embed the app icon from a generated resource object. The release
scripts handle it; to do it for a local build:

```powershell
go run ./packaging ico packaging/icons   # packaging/icons/clouds.ico
go run ./packaging syso -arch amd64      # clouds_windows_amd64.syso in the project root
go build -trimpath -ldflags "-s -w" -o clouds.exe .
```

The `.syso` must sit in the project root — that is the main package directory,
and it is where `go build` looks for resources to link in. The file name's
`windows_<arch>` suffix is honoured by the Go toolchain, so the amd64 and arm64
objects coexist and each is linked only into its own target. Both the icon set
and the `.syso` files are build products and are gitignored.

## Releases

Releases are cut by the maintainer only — run `./release.sh` (or
`release.bat` on Windows with Git Bash installed), then publish the ZIP
packages and checksum file from `release/`:

| File | Runs on |
|------|---------|
| `cloud-darwin-amd64.zip`, `cloud-darwin-arm64.zip` | macOS `.app` bundles with an icon, Terminal launcher and local CLI installer; unsigned downloads may need Control-click → Open once |
| `cloud-linux-<arch>.zip` | Linux binary, local installer, desktop entry and SVG icon |
| `cloud-windows-<arch>.zip` | Windows executable, icon and local PowerShell installer |
| `SHA256SUMS` | Checksums for all ZIP packages |

Every binary is stamped with the version, commit and build date, so
`clouds --version` reports e.g. `clouds v0.2.0 (a1b2c3d, built 2026-09-25)`.
With no version argument the release scripts take the newest `v*` git tag,
falling back to the `0.1.0` baked into `ui/styles.go`.

Each platform ZIP also contains a local installer. After extracting a ZIP,
run `bash install.sh` on macOS or Linux, or `./install.ps1` in PowerShell on
Windows. This installs the CLI into your user command path; open a new terminal
afterward. The macOS ZIP still includes `clouds.app` for launching the UI.

Verify a downloaded release the same way the installers do:

```bash
sha256sum -c SHA256SUMS    # or: shasum -a 256 -c SHA256SUMS
```

Two more details the scripts take care of on your behalf:

- **Desktop integration.** The release script regenerates the icon set,
  `clouds.ico` and the per-architecture `.syso` objects first
  (`go run ./packaging …`). macOS gets real `.app` bundles with an `.icns`;
  Linux packages carry `clouds.desktop`
  plus an SVG icon, which `install.sh` installs into the applications menu.
- **Manifests.** After a release, refresh `packaging/clouds.json` (Scoop) and
  `packaging/clouds.rb` (Homebrew) from the new `SHA256SUMS` — the process is
  described in [`packaging/README.md`](packaging/README.md).


## Troubleshooting

| Symptom | Fix |
|---------|-----|
| AWS `Unable to locate credentials` | Run `aws configure`, or `aws sso login` for SSO |
| GCP `no GCP project` | Pass `--project` or set `GOOGLE_CLOUD_PROJECT` |
| GCP auth errors | `gcloud auth application-default login`, then retry |
| `y` does nothing on Linux | Clipboard needs `wl-copy` (Wayland), `xclip` or `xsel` installed |
| `session-manager-plugin not found` when connecting (`X`) | Install the AWS Session Manager plugin — see https://docs.aws.amazon.com/systems-manager/latest/userguide/session-manager-working-with-install-plugin.html |
| `gcloud CLI not found in PATH` when connecting | Install from https://cloud.google.com/sdk, then `gcloud auth application-default login` |
| Garbled or uncoloured output | Use a 256-colour terminal — Windows Terminal, iTerm2, or a modern Linux terminal |
| `go` not found | Install from https://go.dev/dl, or via `winget` / `apt` / `brew` |
| An empty view where you expected rows | Some services return nothing without a region, project or permission; check the status line for the error, and `--all-regions` for regional AWS services |

## Project layout

| Path | What lives there |
|------|------------------|
| `main.go` | Flags, config merge, `--list-services`, launches the TUI |
| `cloud/types.go` | The data model: `Resource`, `Service`, `Provider`, download-path safety, parallel fetch helper |
| `cloud/config.go` | The optional `key = value` config file |
| `providers/aws.go` | aws-sdk-go-v2 services: pagination, `--all-regions` fan-out, S3 downloads |
| `providers/gcp.go` | `google.golang.org/api` services, including GCS downloads |
| `providers/azure.go` | `azure-sdk-for-go` services, including Blob downloads and VM/Web App actions |
| `providers/tail.go` | The shared polling engine behind live log following (`f`) |
| `providers/demo.go` | Built-in sample data for `--demo` |
| `ui/model.go` | Bubble Tea model: table, filter, command bar, drill-down stack, view cache, log view |
| `ui/action.go` | Type-to-confirm resource action prompt (`a`) |
| `ui/bookmarks.go` | Saved views and bookmarks screen (`b`, `B`) |
| `ui/export.go` | YAML export for resource lists and detail views (`e`) |
| `ui/styles.go` | lipgloss theme, provider accents, version variables |
| `ui/clipboard.go` | Platform clipboard and browser helpers |
| `packaging/` | Icon generation (`.png`/`.icns`/`.ico`/`.syso`) and the macOS `.app` bundler, plus Scoop/Homebrew manifests |
| `release.sh`, `release.bat` | Cross-platform release packaging; the batch file delegates to the shell script |
| `scripts/` | `run`, `build` and one-line installers |

Design principles, mirroring k9s:

- **Everything is a `Resource` table** — services return rows, the UI is generic.
- **Drill-down is just another fetch** — `Resource.Sub` lazily loads children onto the nav stack.
- **API calls never block the UI** — every fetch runs on a goroutine and stale results are dropped.
- **Providers are pluggable** — adding a service means appending a `cloud.Service` to a catalog.
- **Capabilities travel with the row** — `Download`, `Tail` and `Connect` are closures on `Resource`, so the UI never knows which cloud produced them.

## Roadmap

See [`ROADMAP.md`](ROADMAP.md) for planned features, release follow-up, and
recently completed work.

## Related

- [`packaging/README.md`](packaging/README.md) — Scoop and Homebrew distribution
