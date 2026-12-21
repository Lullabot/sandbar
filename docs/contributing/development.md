# Development

How to build, test, and iterate on `sandbar` locally.

## Repository layout

`sandbar` has two halves that share one repo:

- **A Go TUI/CLI** (`cmd/sandbar`, `internal/…`) that creates, clones, resets,
  and manages VMs — on this machine or another one with
  [Lima](https://lima-vm.io), or on a Proxmox host through its API — plus a
  host-side secrets store.
- **An Ansible provisioner** (`site.yml`, `roles/…`, `group_vars/`) that
  configures a VM once it boots. The Go side embeds and runs it — see
  [The Embedded Playbook](ansible-playbook.md) for how that actually works.

Inside `internal/`:

| Package | What it does |
|---|---|
| `lima` | Typed wrapper over the `limactl` CLI. All subprocess execution goes through a `Runner` interface so code is testable without a real binary. |
| `provider` | The seam behind "where a VM runs": one implementation each for local Lima, Lima on a remote host over SSH, and Proxmox. Everything above this layer is written once. |
| `profiles` | The `profiles.yaml` store — the named connections a provider is built from. |
| `provision` | Orchestrates create/reset (base build, clone, finalize) and the Ansible run; `staging.go` moves data across a reset. |
| `ui` | The Bubble Tea model, views, and commands (board/form/secrets/progress/…). |
| `secrets`, `registry`, `manage`, `browse`, `vm` | Host-side secrets store, managed-VM index, shared registry bookkeeping, file browser, domain types. |

Entrypoint: `cmd/sandbar/main.go`. There are three paths: a headless `sandbar create`
(`internal/manage`), the TUI, and a standalone `sandbar shell`
(`cmd/sandbar/shell.go`).

### Why the `limactl` CLI, not a Go API

Lima is written in Go, but it doesn't publish a stable public Go API — its
`pkg/…` packages are internal and change between releases, and importing
them would pull Lima's whole dependency tree into `sandbar` and pin it to a
single Lima version. `internal/lima` instead wraps the `limactl` CLI itself,
using its structured output (`--format json` for `list`, `--format
'{{ .Field }}'` templates for single values) as the supported, documented
integration surface. Because `limactl` logs to **stderr**
(`time=… level=… msg=…` lines) and writes its JSON/template output to
**stdout**, the runner captures the two streams separately — only stdout is
parsed, stderr is surfaced as diagnostics on failure — and the list parser
skips any stdout line that isn't a JSON object, so a stray notice degrades
to "ignored" rather than failing the listing.

## Build, run, format, vet

```
go build ./cmd/sandbar      # build the binary
go run ./cmd/sandbar        # run the TUI
gofmt -l .               # must print nothing; format before committing
go vet ./...
```

There is deliberately **no Makefile**, and no Node/npm toolchain anywhere in
this repository — including for the docs, below. A contributor who assumes
`make build` works should be corrected here rather than by a failing command.

## Testing

```
go test ./...                                  # unit + integration, no VM needed
go test ./internal/ui -run TestTUI -update     # regenerate TUI golden snapshots
go test -tags limae2e ./...                    # real-VM end-to-end (needs limactl + KVM)
go test -tags proxmoxe2e ./internal/provider   # real-VM end-to-end on Proxmox
```

`go test ./...` covers unit tests and the `teatest`-based TUI golden
snapshots and never boots a real VM. Real-VM end-to-end tests are gated
behind a build tag, so plain `go test ./...` skips them:

- `limae2e` — run these on a host with Lima, or dispatch the `test.yml`
  workflow, whose `lima-e2e` job runs them under QEMU+KVM.
- `proxmoxe2e` — run these against a Proxmox host with a test pool set up.
  They also need `PROXMOX_E2E=1` and the other `PROXMOX_E2E_*` variables, and
  skip without them. See [A separate pool for automated
  tests](#a-separate-pool-for-automated-tests) for the pool and the full
  variable list.

### A separate pool for automated tests

If you run `sandbar`'s opt-in end-to-end test suite (or otherwise want a throwaway
pool that can never touch your day-to-day VMs), set up a **second** pool and
token exactly as in [Set up a Proxmox VE host](../advanced/proxmox.md), but with different names — `sandbar-test`, its own user,
and its own token. The two pools are fully isolated from each other, so
automated runs create and destroy VMs freely in `sandbar-test` with no
possibility of affecting the VMs in `sandbar`.

[`proxmox-setup.sh`](../advanced/proxmox-setup.sh) does this for you — it is the same run
you did for the everyday pool, with one variable changed:

```bash
SAND_POOL=sandbar-test ./proxmox-setup.sh
```

It derives the user (`sandbar-test@pve`) and every ACL from that name, so the
second scope shares nothing with the first, and it prints the `PROXMOX_E2E_*`
block below already filled in. If you override `SAND_USER` to a user that
already owns another pool, the script's verification step says so rather than
letting you build two pools one token can see.

The test suite is gated
behind the `proxmoxe2e` build tag and skips unless you configure it, and it reads its target
from these environment variables (which mirror the [profile fields](../reference/profiles.md#proxmox)):

```bash
export PROXMOX_E2E=1
export PROXMOX_E2E_HOST=pve1.example.com
export PROXMOX_E2E_NODE=pve1
export PROXMOX_E2E_POOL=sandbar-test          # the ISOLATED test pool
export PROXMOX_E2E_STORAGE=local-lvm
# export PROXMOX_E2E_IMAGE_STORAGE=local       # file-based; defaults to "local"
export PROXMOX_E2E_BRIDGE=vmbr0
export PROXMOX_E2E_TOKEN_FILE=~/.config/sandbar/pve-test.token
export PROXMOX_E2E_SSH_USER=debian            # the cloud-init guest login user
export PROXMOX_E2E_SSH_IDENTITY=~/.ssh/sandbar_ed25519
# export PROXMOX_E2E_IMAGE=https://…/my-base.qcow2   # optional; unset uses the
                                                     # default golden image, the
                                                     # only one with the guest
                                                     # agent the suite needs
# export PROXMOX_E2E_INSECURE=1               # if the PVE cert is self-signed

# Optional: a VMID OUTSIDE the test pool, to prove the token cannot touch it.
# The isolation test never creates or deletes this VM — you own it.
export PROXMOX_E2E_FOREIGN_VMID=100
```

Setting `PROXMOX_E2E_FOREIGN_VMID` enables the **pool-isolation test**, which
takes a VMID *outside* the test pool and asserts that the pool-scoped token is
refused (with a permission error) when it tries to read, stop, or delete it —
the live proof of the pool-scoped token's isolation guarantee. To confirm the
other half by hand — that the foreign VM is *unchanged* afterward — check its
status as an admin before and after; the test deliberately can't, because its
token can't see the VM at all, which is the point.

## Docs

Before you write or review docs, read the [writing guide](writing-guide.md).

The documentation site (the one you are reading) is built with MkDocs
Material, invoked entirely through [`uv`](https://docs.astral.sh/uv/)'s
`uvx` — no global Python, no virtualenv, and no Node toolchain:

```
uvx --with-requirements docs/requirements.txt mkdocs serve          # live preview
uvx --with-requirements docs/requirements.txt mkdocs build --strict # check
```

`--strict` is the only quality gate this toolchain offers — it fails the
build on any broken link or nav entry pointing at a missing page — and it
runs on every pull request. A contributor changing docs should run it
locally before pushing.

## CI

`.github/workflows/test.yml` triggers on `pull_request` (including release PRs),
on `merge_group` (the merge queue), on `workflow_dispatch`, and on a weekly schedule. Main pushes run release
automation without repeating the test suite; see [Release CI](releases.md#release-ci).
A plain feature-branch push runs
**no** CI by itself — only once a pull request exists, or via an explicit
dispatch:

```
gh workflow run test.yml --ref <branch>
gh run list --workflow test.yml --branch <branch> --limit 1   # get the run id
gh run watch <id> --exit-status
```

That dispatch run is distinct from the `pull_request` run that fires (on the
same SHA) once a PR is opened against the branch.

## Test a pull request's build

To try a pull request without Go or a checkout, open the PR and find the comment headed *Try this pull request*. It links to a build of the PR's newest commit for macOS and Linux, on amd64 and arm64, and gives the steps to unpack and run each one. The `PR binaries` workflow (`.github/workflows/pr-binaries.yml`) edits that one comment on every push, so its links always match the newest commit. If that commit fails to build, the comment says so and drops the links to earlier builds.

- **Who gets builds:** only pull requests from a branch in this repository, including bot PRs. A pull request from a fork compiles but gets no downloads and no comment, because its workflow run has a read-only token. Merge-queue runs also compile without publishing.
- **Where they are:** each platform is a separate artifact of the workflow run, a tar.gz archive with the same layout as a release archive. Downloading one needs a GitHub login, and it expires after 14 days. To get a fresh build, push a commit or re-run the workflow.
- **Which version it reports:** `sandbar version` prints `pr-<number>-<short sha>`, for example `pr-482-1a2b3c4`. Ask testers to quote it in bug reports, so you know which commit they ran.
- **What it doesn't include:** a PR build uses the published base image, so changes to the base image's Ansible roles aren't in it. Changes to the setup that runs on each new VM are.

A PR build uses the same profiles, VM records and secrets as an installed sandbar, so it acts on your real VMs.

The `pr-binaries` check fails when any of the four platforms fails to build or archive. It is meant to be a required check; see [One-time human prerequisites](releases.md#one-time-human-prerequisites) for the setting.

## Conventions

- Commits use [Conventional Commits](https://www.conventionalcommits.org)
  (`feat:`, `fix:`, `test:`, `ci:`, `docs:`, `chore:`, scopes like
  `fix(reset):`). Releases are automated by release-please, which parses
  them — see [Releases](releases.md).
- Match the surrounding code's comment density and idiom: this codebase
  favours explanatory comments on the *why*, not the *what*.
- When you change TUI rendering, update the affected golden snapshots
  (`-update`) and confirm the text diff is the change you intended.

## Regenerating the home-page screenshot

The board image on the site's home page lives at `docs/images/board.png`. It is
rendered deterministically from a committed generator, so it can be re-shot
whenever the TUI's colours or layout change — no live VM required.

The generator is `TestGenerateHomeBoardShot` in `internal/ui/boardshot_test.go`.
It hand-seeds a fixed fleet (the `drupal-contrib` / `lullabotdotcom` board you
see on the home page — filled gauges, `up 3h42m`, a Messages log, version
`0.5.0`) and writes the board's **coloured** render to the file named in
`BOARD_SHOT_OUT`. It skips when that variable is unset, so a normal `go test`
never runs it. Turn that render into the PNG with
[`freeze`](https://github.com/charmbracelet/freeze) (JetBrains Mono ships inside
the freeze module, so no font install is needed):

```
BOARD_SHOT_OUT=/tmp/board.ansi go test ./internal/ui/ -run TestGenerateHomeBoardShot -count=1
freeze /tmp/board.ansi -o docs/images/board.png \
  --font.file "$(go env GOMODCACHE)"/github.com/charmbracelet/freeze@*/font/JetBrainsMono-Regular.ttf \
  --font.family "JetBrains Mono" --font.size 20 --line-height 1.6 \
  --background "#0d1117" --padding 24 --window --border.radius 8
```

To change what the board shows, edit the seeded values in the generator — that
keeps the image reproducible instead of hand-captured. If you would rather shoot
a *live* board with your own VMs and real host stats, the
[VHS](https://github.com/charmbracelet/vhs) tape next to the image still works
(`cd docs/images && vhs board.tape`); it drives a real `sandbar` session, so keep a
VM or two around first.

## Regenerating the docs screenshots

The board and form images on docs pages, such as the quickstart's, live under
`docs/images/<section>/`. They come from `TestGenerateDocShots` in
`internal/ui/docshots_test.go`, which renders sandbar's real screens with a fake
provider and fixed values, so they never show your own VMs or host stats. Each
scene reaches its screen with the same keys a reader presses, so a change that
breaks that path fails the generator instead of leaving a stale image.

Regenerate them all when the TUI's look changes, or when you add a scene:

```
go install github.com/charmbracelet/freeze@v0.2.2
DOC_SHOTS_DIR=/tmp/docshots go test ./internal/ui/ -run TestGenerateDocShots -count=1
font="$(go env GOMODCACHE)"/github.com/charmbracelet/freeze@v0.2.2/font/JetBrainsMono-Regular.ttf
for f in /tmp/docshots/*.ansi; do
  name=$(basename "$f" .ansi)
  case "$name" in
    manage-vms-*|files-*|secrets-*|landing-*|reset-*) out=docs/images/using-sandbar/$name.png ;;
    profiles-*|templates-*) out=docs/images/advanced/$name.png ;;
    *) out=docs/images/getting-started/$name.png ;;
  esac
  rm -f "$out"  # freeze asks before overwriting
  freeze "$f" -o "$out" --font.file "$font" \
    --font.family "JetBrains Mono" --font.size 20 --line-height 1.6 \
    --background "#0d1117" --padding 24 --window --border.radius 8
done
```

Every scene uses a 100×30 terminal so the images line up across pages. When
you add a scene for another section, write it to that section's folder under
`docs/images/`.
