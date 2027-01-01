# Security Model

What isolation a `sandbar` VM provides, and what it doesn't.

A `sandbar` VM is a **disposable, single-purpose development environment**. It
is convenient to throw away and rebuild, not hardened against a hostile
tenant or a determined attacker.

!!! warning
    Do not use `sandbar` to provision a machine that holds sensitive data, or
    one exposed to the public internet. It is designed for an isolated LAN
    or virtual network where the VM is treated as disposable — assume
    anything a coding agent does inside it could be adversarial, and plan to
    delete and rebuild the VM rather than trust it after the fact.

## What's true about a `sandbar` VM

- **Passwordless sudo** is enabled for the configured user (default:
  `claude`). It is not intended to host multiple users or untrusted
  workloads alongside the intended one.
- **Nothing on your machine is writable from the guest.** On a Lima VM the
  only mount is the provisioning playbook, and it is read-only — not even
  the stock host-home share Lima would otherwise set up. On Proxmox there is
  no mount at all; the playbook is streamed in over SSH. Either way the VM
  cannot modify anything on your machine, and deleting the VM provably
  removes everything it produced. Move files in or out deliberately with the
  TUI's Upload/Download actions instead.
- **On a Lima VM, ports the guest listens on are forwarded to loopback, and
  the guest chooses which.** Lima forwards every TCP and UDP port a guest
  process listens on to the same port on `127.0.0.1` of the host that runs
  the VM, never a LAN interface, so a server inside the VM is not exposed to
  your network. `sandbar` adds no forwarding rules; this is Lima's default.
  Loopback is not a boundary between the VM and your workstation, though:
  - If a workstation service already holds a port on IPv4, it keeps it and
    the guest's port is not forwarded. If the guest binds first, a workstation
    service that then tries to bind that port on `127.0.0.1` fails to start,
    and clients of that port on `127.0.0.1` reach the guest.
  - On a local VM, the guest can also connect to services listening on your
    workstation's loopback, through Lima's `host.lima.internal` address.
  - With remote Lima, the forwards land on the remote host's loopback. Your
    workstation sees only what an SSH forward asks for: one you set up, or the
    one `sandbar` runs during a browser review or a VS Code session.
  - Publishing a port further (a cloudflared tunnel, an SSH forward) is
    always an explicit action.
- **Pages a guest serves are untrusted content in your browser.** The browser
  review, VS Code and any development site in the VM are served by the guest and
  loaded from a loopback address on your workstation. The browser's
  same-origin rules still apply: such a page can send simple requests to
  other services on your loopback, but cannot read their responses unless
  that service allows cross-origin reads. Browsers
  scope cookies by host name, not port, so a page at `127.0.0.1:<port>` shares
  cookies with other services you visit at `127.0.0.1`. Services under another
  name, such as `localhost` or a `*.ddev.site` name, are separate. Do not rely
  on "it only listens on localhost" to protect a workstation service from a
  VM: give it authentication, or do not run it while untrusted work is
  running in a VM.
- **A Proxmox VM is different: it has a real network address.** Its ports
  are not forwarded, so anything listening in the guest is reachable by
  anything that can route to the bridge network. Run Proxmox VMs on a
  network you trust — the same one you must already trust for `sandbar` to
  reach the guests at all. See
  [Open a web server in your browser](../using-sandbar/web-servers.md) for both cases.
- **Samba is forced off** for Lima-provisioned VMs: there is no host-home
  mount to share, so there is nothing for it to serve.
- **`sandbar` does not provision a Claude Code credential.** You log in inside
  the VM yourself; no host-side Claude Code token is copied in. See
  [Sign in to your coding agent](../getting-started/coding-agents.md#claude-code).
- **Claude Code runs without routine permission prompts.** The provisioned
  settings start sessions in [auto mode](https://code.claude.com/docs/en/permission-modes),
  where a classifier reviews each action instead of asking you. On the first
  bare interactive launch, `sandbar` asks whether to start in bypass
  permissions mode instead, which skips every check; the answer is stored as
  `permissions.defaultMode` and passed as `--dangerously-skip-permissions` to
  both `claude` and `claude agents`. Otherwise the launcher passes
  `--allow-dangerously-skip-permissions`, which keeps bypass one `Shift+Tab`
  away without starting in it. `skipDangerousModePermissionPrompt: true`
  pre-accepts bypass mode's warning. Either way this is deliberate, not an
  oversight: it's appropriate specifically because the VM is ephemeral and
  isolated, and can be torn down and reprovisioned at any time. Where auto
  mode is unavailable to your account or model, Claude Code starts in manual
  mode instead.
- **Claude Code Remote Control is off until you opt in.** The provisioned
  settings explicitly set `remoteControlAtStartup: false`. On the first bare
  interactive launch, `sandbar` explains Remote Control and asks whether to turn
  it on for future interactive sessions. If enabled, the session remains in
  the VM but its transcript and tool activity are synchronized through
  Anthropic so you can drive it from `claude.ai/code` or the Claude app. See
  [Sign in to your coding agent](../getting-started/coding-agents.md#claude-code).
- **Cross-machine session messaging stays isolated even when Remote Control is
  enabled.** The provisioned `isolatePeerMachines: true` setting requires your
  explicit approval before Claude's `SendMessage` can reach a session on
  another machine or in the cloud. Claude Code honors that prompt even in
  bypass-permissions mode. Same-machine session messaging is unaffected.
- **Claude Code sessions see the scoped secrets of the directory they work
  in**, via the provisioned direnv hooks (see
  [Secrets](../using-sandbar/secrets.md)). Scope your tokens accordingly — a
  secret placed at a scope is available to any agent working under it.
- **Codex runs with approvals off and sandbox disabled** (when selected). When
  you provision the VM with `--with-codex`, Codex is installed with
  `approval_policy = "never"` and `sandbox_mode = "danger-full-access"`, a
  deliberate choice because the ephemeral VM is the sandbox itself. Codex is
  initially off; a remembered selection or an explicit flag/checkbox can enable it.
- **No Codex credential is provisioned.** You log in to Codex inside the VM
  yourself with your ChatGPT account; no host-side token is copied in. See
  [Sign in to your coding agent](../getting-started/coding-agents.md#codex).
- **OpenCode and Pi also require credentials configured inside the VM.**
  Selecting them installs the CLI, without importing host authentication.
  Claude's session hooks remain Claude-specific; the image-only clipboard
  integration is shared by all four agents.
- **Credentials never touch argv inside the guest.** A clone token and every
  secret value are streamed into the guest over stdin into tmpfs and removed
  via an exit trap, so they cannot appear in a guest process listing. On your
  workstation, `--clone-token VALUE` is part of the `sandbar` process's command
  line, which other local users can read with `ps` for the length of the build.
  Pass the token with `--clone-token-file` (a file only you can read, or `-`
  for stdin) to keep it out of the host process listing.
- **Host-side secrets are stored unencrypted at `0600`.** See
  [Files and State](../reference/files-and-state.md) for the path and what deleting it
  costs. Treat that file as sensitive: anyone who can read your user
  account's files can read every VM's secrets.
- **Reset preserve options copy selected guest files to your workstation.**
  They are off by default and must be enabled for each reset. You can keep
  settings and files for all four coding agents, the project's checkout and
  `.env`, selected directories inside the guest home, or the whole home with
  `--preserve-home`. The data passes through a private (`0700`) host
  directory and is restored into the rebuilt VM. After a successful reset,
  `sandbar` removes the temporary copy. If a reset fails after attempting to
  delete the VM, it keeps the archives and reports their path for recovery.
  **Do not preserve data from a VM you suspect is compromised.** Preserving
  the whole home copies credentials and any files an agent wrote there onto
  your workstation. See [`sandbar reset`](../reference/cli.md#sandbar-reset-name).

Together these mean: assume a `sandbar` VM can be fully compromised by whatever
you run inside it, and rely on deletion — not defense — to recover. Nothing
you do inside the VM is expected to reach your host filesystem except
through the two deliberate exceptions above.

## VS Code in the browser

[VS Code in the browser](../using-sandbar/vscode.md) gives whoever can open it the VM's files and a terminal in the VM. Four things limit who that is and what the page can reach:

- **It listens only on the VM's loopback address.** On a Proxmox VM, other machines on the network can't connect to it. sandbar reaches it through an SSH forward to `127.0.0.1` on your workstation. With Lima, it uses Lima's loopback forward, plus an SSH forward from your workstation when Lima runs on another machine.
- **It requires a random token, new for each session.** Other users of your workstation, or of the machine that runs Lima, can reach the forwarded port but get a 403 without the token. The token also stops a web page you visit from reaching the server by pointing its own host name at `127.0.0.1` (DNS rebinding): without a token, the server accepts any host name.
- **Each VM has its own `*.localhost` name in the browser.** VS Code keeps the token in a cookie, and browsers scope cookies by host name, not port. The separate name keeps that cookie away from pages at `127.0.0.1`, including those other VMs serve, and keeps two sessions from signing each other out.
- **It ends with sandbar.** When sandbar exits, even if it is killed, the connection closes and the VM stops the server and deletes its copy of the token.

What this does not cover:

- **The token does not protect the session from the VM.** The token is in a file the VM's user can read, and that is the user your agent runs as. An agent can use the session, or change what the page shows you. Don't type a password or token into the page that you wouldn't give the VM.
- **The page is untrusted content.** What this page says above about pages a guest serves applies to VS Code too, including requests to services on your workstation.
- **The token is briefly visible on your workstation.** sandbar passes the full URL to the command that opens your browser, so other local users can see it with `ps` while that command runs. The URL also appears in sandbar's output. sandbar does not write the token to a file on your workstation.
- **The download is checked by HTTPS only.** sandbar installs Microsoft's current stable release, so there is no fixed checksum to compare it with. The download runs only inside the VM.

## Landing: the audited counterpart to the no-host-mount boundary

The no-host-mount boundary above means code inside a `sandbar` VM cannot write
to your host filesystem. **Landing** (`l` on a tile, or `sandbar land`) is the
one deliberate path code takes to *leave* the VM at all, and it is built to
match that boundary rather than undercut it: Landing moves **PR metadata —
a branch name, a compare URL, a PR number and state — never a file, a diff,
or a commit's contents**. It reads the guest's git state and, for `--pr`,
calls GitHub through your own workstation's `gh`; it does not copy the
guest's working tree anywhere, and nothing it produces auto-executes on the
host.

This is a genuine **two-token split**, not a formality: the VM's Claude Code
uses its own least-privilege token (above) to `git push` from inside the
guest; opening the draft PR is a *separate* action that runs the
**workstation's** `gh` and its own, human-held credentials. The guest's
token never touches PR creation, and the workstation's `gh` never touches
the guest.

The host decides where that `gh` connects. `gh` sends an enterprise token to any host it doesn't recognize, and a checkout's remote is the guest's to change, so Landing uses `gh` only with `github.com` and the GitHub Enterprise host in the repository URL you created the VM with. A remote naming any other host gets no pull request action.

**What this provably does and does not do:** Landing controls what PR
metadata reaches your host and records that action in its own ledger — it
does not, and cannot, stop the guest from using its own push token to push a
branch; that authority was already granted at create time by the token's
own scope (see the least-privilege token section below). Landing narrows
what happens *after* a push, not what the guest's token can do. Code from
that branch reaches your host only when you choose to bring it there
yourself — a `gh pr checkout` or `git pull` you run and review — never as a
side effect of Landing itself.

## Publishing to drupal.org: agent decides what, host decides where

[Publishing to drupal.org](../advanced/drupalorg-publishing.md) — replaying
a guest checkout's commits onto a drupal.org issue fork — splits authority
along one line: **the guest decides WHAT changes** (the commits, their
messages, and their file contents) and **the host decides WHERE they go**
(which fork, which branch, how the merge request is titled, whether one
follows at all). The merge request's title is on the host's side of that line
deliberately: it is read from the issue's own drupal.org page, never from the
commits, so a compromised agent's prose cannot become the headline of a
permanent public proposal — see
[How the merge request is titled](../advanced/drupalorg-publishing.md#how-the-merge-request-is-titled).

The guest never sees a drupal.org credential. The change set it produces, commits and file actions, cannot name a destination: the payload type has no field for one. The destination still comes from the guest, though, by another route. `sandbar` reads the module, and the issue when you don't give one, from the checkout's `origin` remote, which is read inside the VM. Anything running in the VM can change that remote, so a compromised agent can point a publish at a different module's issue fork.

The control over the destination is the confirmation you read before anything is written. It names the fork, the branch and the merge request target, and it warns when the module differs from the drupal.org project the VM was created for. That warning can't tell an attack from a second module you cloned later, so read the destination every time. `sandbar publish --yes` skips the prompt, so it requires an explicit `ISSUE`: the fork is then `issue/<module>-<ISSUE>`, and a changed remote can only name a fork for the issue you typed.

**No drupal.org credential ever enters a VM.** The guest clones and reads
drupal.org anonymously — anonymous requests already cover the entire
development loop, including CI results and merge-request feedback — and only
the host, using a personal access token that never leaves your workstation,
performs the one call that writes. This is a stricter version of the
least-privilege reasoning below, not a variant of it: a drupal.org account
PAT is not scoped to one repository the way a GitHub fine-grained token can
be — it is account-wide, and a working Drupal contributor's account may hold
push access to modules running on tens of thousands of sites. The only safe
credential to place in an agent-controlled VM for that kind of account is
none at all. See
[Files and State](../reference/files-and-state.md#host-paths) for where the token
actually lives and why its path is a convention rather than a config value.

**The limits, stated honestly.** This design does not make publication safe
in the abstract — it moves the one dangerous credential to the one place an
agent cannot directly reach, and stops there:

- **The host still holds a powerful, account-wide credential**, and it uses
  that credential to publish content an agent authored. The human-in-the-loop
  confirmation (see the publishing guide) is what stands between an agent's
  output and a public, permanent write — not any property of the credential
  itself. A compromised or careless human confirmation is still a compromise.
- **drupal.org's edge allowlist is not a containment boundary.** drupal.org
  runs a per-path, per-method allowlist in front of its GitLab API that
  blocks a few credential-minting endpoints (`POST /access_tokens`,
  `POST /deploy_tokens`, `POST /deploy_keys`) while routing every
  content-write endpoint this design uses straight through. It is tempting to
  read that as "drupal.org contains what an agent can do", but two things
  defeat that reading: `POST /api/graphql` is **not** blocked and returns 200
  unauthenticated — protecting GraphQL writes the same way "would require
  inspecting the request body, which is not a capability of our load balancer,
  as far as I know", per the infrastructure discussion in
  [#3379836](https://www.drupal.org/project/infrastructure/issues/3379836) —
  and `git push` over HTTPS reaches GitLab directly, bypassing the REST
  allowlist entirely. So the allowlist is a control on one specific REST
  path, not a barrier that would stop a leaked credential. **If a credential
  ever enters a guest, the allowlist will not save you** — the guarantee has
  to come from the credential's own boundary, or from its absence, exactly as
  above.

### Why publication is host-side

The obvious alternative — give the guest a drupal.org credential and let it
`git push` directly, the same way Landing lets a guest push to GitHub with
its own least-privilege token — does exist as a *manual* option: you can
create a drupal.org **fine-grained personal access token bounded to a
single issue fork** through GitLab's web UI and place it in the guest
yourself, the same way you'd hand-configure any other credential. That
narrower token genuinely works for the one fork it names.

`sandbar` does not automate that, for one concrete reason: **GitLab exposes no
API that can create a fine-grained token.** Its self-service endpoint,
`POST /user/personal_access_tokens`, accepts only the `k8s_proxy` and
`self_rotate` scopes and takes no access-boundary parameter at all, so there
is nothing for `sandbar` to call. Creation is a web-UI act; only *rotation* is
automatable. That is a property of GitLab itself, not of drupal.org.

Two other routes to a narrow token are closed as well, and they are closed
for different reasons worth keeping straight:

- A **project access token** is a different mechanism, and it does have a
  creation endpoint — but it requires Maintainer on the project, and
  drupal.org grants everyone only Developer on an issue fork, including a
  module's own maintainer on a fork they created themselves. drupal.org
  additionally blocks that endpoint at its edge, for every caller (along
  with deploy tokens and deploy keys — see the edge allowlist above).
- A **classic** personal access token cannot be scoped to a project at all.

So a fine-grained token has to be made by hand, in the web UI, one issue
fork at a time — and a manual web-UI trip per issue is exactly the friction
publication exists to remove. Host-side publication, with no drupal.org
credential in the guest at all, ever, is what `sandbar` builds instead.

This is worth stating precisely, because "the secure option exists but
cannot be automated" is a much less obvious conclusion than "the secure
option does not exist" — and because the condition for reopening the
decision follows from it: if GitLab ever exposes fine-grained token creation
by API, or makes a group-level boundary selectable by non-members, the
in-guest loop becomes cheap and this choice should be revisited.

The [publishing guide](../advanced/drupalorg-publishing.md) deliberately does **not** walk through setting up that manual,
per-fork token yourself as a supported escape hatch. Before that can be
written up as safe, a specific negative control needs to have been run and
passed: a token bounded to one issue fork must be shown to **fail** to push
to a canonical `project/<module>` (as opposed to only its own fork). That
control has not been run — it needs a real drupal.org account and a
hand-made fine-grained token — so the instructions are withheld rather than
published untested. If you set this up for yourself in the meantime, know
that you are relying on drupal.org's per-fork token scoping doing what it's
documented to do, unverified by this project.

## A least-privilege token: reasonable agent access

`sandbar` can hand an agent a GitHub or GitLab token at create time so it can
clone, pull, and push from inside the VM. An autonomous agent uses whatever
its token grants, so the token is itself a security boundary — and scoping it
well is a concrete, real-world exercise in giving an agent *reasonable*
access: enough to do the work, not enough to do damage that no human
reviewed. For the recommended permissions, and the branch protection that
keeps agents off `main`, see
[Create a GitHub token](../using-sandbar/secrets.md#create-a-github-token).

## Proxmox: a pool-scoped API token

The [Proxmox](../advanced/proxmox.md) backend applies the same
least-privilege idea to a different boundary: the API token `sandbar` uses to
drive a Proxmox host. The concern there is not an agent inside a VM — it's
`sandbar` itself, on a host that may run VMs you care about and never want `sandbar`
to touch.

The guarantee is **structural, not behavioural**. `sandbar` places every VM it
creates into a dedicated resource pool, and the token is granted a custom role
scoped to `/pool/<pool>`. Proxmox enforces pool permissions by *projecting* the
role onto the pool's member VMs and storage only — a VM outside the pool has no
projection, so the token is denied on it, with no wildcard or path that escapes.
This is not `sandbar` choosing to leave other VMs alone; it is Proxmox refusing the
token if it tried. The setup guide's
[verification step](../advanced/proxmox.md#verify-the-scope) is how you confirm
the token really did end up confined — if any grant lands at `/`, it hasn't.

Three privileges (`SDN.Use` for the bridge, `Sys.AccessNetwork` for the image
download, `Sys.Audit` for node stats) cannot be pool-scoped, because a pool
holds only VMs and storage. The guide grants each at the narrowest path that
works and names them explicitly rather than papering over the gap with a broad
role — none of the three grants any access to another VM.

The token is a secret, and `sandbar` handles it the way it handles every secret:
the [`profiles.yaml`](../reference/files-and-state.md#host-paths) file records only a **path**
to the token file (`token_file`), never the value, and `sandbar` refuses to read a
token file that is readable by group or other. The credential stays outside the
config that's safe to share.

### Guest SSH host keys are pinned per VM

`sandbar` records each Proxmox VM's SSH host key when it creates or resets the VM, and from then on connects to that VM only if the machine at its address proves it holds that key. Every connection is checked: commands, secrets, copies, `sandbar shell`, the Landing pane's commit and push, and the port forwards for a review or VS Code.

The pin is needed because of where the address comes from. `sandbar` learns a Proxmox guest's address from the QEMU guest agent, and the agent runs inside the VM. A guest with root, which an agent has, can report any address, including one that belongs to another machine. Without the pin, `sandbar` would log in there with your `identity_path` key and send it what it sends the VM: secrets, a provisioning run, your terminal.

With the pin, a connection to any other machine fails before `sandbar` logs in, and that machine receives nothing. `sandbar` reports that the host at the guest-reported address is not the VM, and refuses to continue. `sandbar reset NAME` builds a new VM and records its key.

`sandbar` stores the key in the VM's provenance marker, in the VM's Proxmox description. The guest cannot change it, and every controller connected to the Proxmox host reads the same one. The key is matched by VM, not by address, so a new DHCP lease, or an address a deleted VM used before, does not cause a mismatch.

What the pin does not cover:

- **The guest still chooses the address.** A guest can point `sandbar` at another machine. The connection then fails, so the guest can stop `sandbar` from reaching it, but cannot send `sandbar` anywhere else.
- **The guest can copy its own host key.** Root in the guest can read the host private key and run an SSH server with it on another machine. That machine then receives what `sandbar` would have sent the VM, which the guest could read anyway. The pin protects other machines, not the VM's own data.
- **VMs created before pinning are pinned on first use.** A VM whose marker has no key gets one on its next connection, and `sandbar` prints a note when it records it. That one connection trusts the reported address, as every connection did before. To avoid it, reset the VM: a reset records the key from a fresh clone.
- **The key is recorded from a fresh clone.** `sandbar` trusts the address a new clone's agent reports on its first boot. For a clone of `sandbar`'s base template, that agent is the one in the published image. A clone of a golden template is only as trustworthy as the VM the template was made from.
- **The base VM is not pinned.** While `sandbar` builds the base template, it reaches the base VM the way it reached every guest before: without checking its host key. The base VM is built from the published image and holds no secrets or project data.
- **New host keys mean a reset.** If something gives the VM new host keys (for example, cloud-init running again because the VM's cloud-init settings changed), `sandbar` refuses the VM until you reset it.

Lima VMs are not affected. Lima reaches its guests through its own SSH connection and forwarded port, not at an address the guest reports. The remote-Lima hop, SSH to a persistent host you configured, keeps OpenSSH's own trust-on-first-use pinning, because there the key is stable and a change is worth stopping for.

### Guests are offered only the `identity_path` key

The other half of the guest transport's SSH stance is which key it presents. A
guest trusts exactly one: the public half of `identity_path`, which `sandbar` has
cloud-init install for the login user. So the guest transport runs with
`IdentitiesOnly=yes` and offers that key alone — your SSH agent's other keys are
never presented to a guest, and never leave your machine's agent for it.

That is a privacy improvement, but the reason it is not optional is
availability. A guest's `sshd` disconnects after `MaxAuthTries` failed attempts
(6 by default), and every refused key burns one. Without this, an agent holding
six or more keys can exhaust the budget *before* `ssh` ever offers the right
one, so a correctly-provisioned guest and a perfectly good key still fail to
connect — and a single locked agent key turns a clean `Permission denied` into a
much more confusing `Too many authentication failures`.

The remote-Lima hop again keeps the opposite default: that host is a machine you
configured and authenticate to on your own terms, so an agent key or an
`ssh_config` `IdentityFile` is a legitimate way in, and `sandbar` does not restrict
it.

We recommend a key you use only for `sandbar`, not your everyday `~/.ssh/id_ed25519`. Every connection `sandbar` makes to a guest presents this key, and the agent in that guest has root. The host-key pin keeps those connections from reaching any machine except the VM; a dedicated key means that, if that check ever failed, the key would open nothing else you log in to. You can also replace it without touching your other logins.
