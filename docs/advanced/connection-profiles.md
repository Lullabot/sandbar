# Run VMs on another machine

A sandbar VM doesn't have to run on the machine you're typing on. If you want an agent to keep working after you close the lid of your laptop, or you want to run many agents in parallel, you can run your VMs on another machine and drive them from your laptop as if they were local.

Benefits of running your VM on another machine include:

- **Your laptop stays fast.** The VMs' CPU, memory and disk come from the other machine, so it doesn't slow down everything else you're doing, or drain your battery.
- **Agents keep working while you're away.** A VM on another machine keeps running when your laptop sleeps. You can reconnect later and pick up where the agent left off.
- **Every machine you work from sees the same VMs.** A VM's record of who created it lives on the machine it runs on, so two laptops with the same profile see and manage the same set of VMs.

The trade-off is that you need that machine, and a network connection to it, to reach your VMs. A VM's web servers also aren't forwarded to your laptop automatically. See [What changes when the VM isn't on your machine](#what-changes-when-the-vm-isnt-on-your-machine).

A VM can run in three places:

| Where | What it uses | What you need |
| --- | --- | --- |
| Your own machine (the default) | [Lima](https://lima-vm.io), locally | Nothing beyond installing sandbar |
| Another machine, over SSH | Lima on that machine | Passwordless SSH and Lima on the far end |
| A [Proxmox VE](https://www.proxmox.com/) host | The Proxmox REST API, with a pool-scoped token | A one-time [host setup](proxmox.md) |

Whichever one you pick, you use sandbar the same way. Only the machine underneath changes.

sandbar refers to the different places a VM can run as a _connection profile_.

The rest of this page covers connection profiles, and running the VM on another machine via SSH:

- Preparing a machine to run VMs over SSH.
- Adding a remote SSH profile on the board.
- Creating VMs on a profile, and addressing them from the command line.
- Enabling, disabling, renaming and deleting profiles.
- What changes when a VM isn't on your machine.

For a Proxmox VE host, see [Set up a Proxmox VE host](proxmox.md).

## Before you start

The machine you connect to needs:

- **Lima** (`limactl` on `PATH`). sandbar runs `limactl` on that machine instead of your workstation.
- **A hypervisor Lima can use.** macOS has one built in. On Linux, Lima uses QEMU with KVM, so the SSH user must be able to open `/dev/kvm`. See the [Lima installation docs](https://lima-vm.io/docs/installation/).
- **Passwordless SSH** from your machine, with key-based authentication. sandbar runs `limactl` over SSH without a terminal, so the connection mustn't stop to ask you for a password.

## What a connection profile is

A connection profile has:

- **A name:** a short label you pick, such as `work`, `home-server` or `local`, and can rename. Names don't have to be unique: they're only for display. We recommend names that make each profile easy to tell apart.
- **A type:** `local`, `remote-ssh` or `proxmox`.
- **Connection details:** for `remote-ssh`, the host, SSH user, port, an optional path to a private key file, and an optional remote `LIMA_HOME`. For `proxmox`, see [Set up a Proxmox VE host](proxmox.md).
- **An enabled flag.**

There is always exactly one Local profile. sandbar creates it the first time it runs, and you can rename it but not delete it. Every other profile is `remote-ssh` or `proxmox`, and you can create, edit, enable, disable or delete as many of those as you like.

## Add a remote SSH profile

1. On the board, press `p` to open the profile screen. It lists every profile, its type, and whether it's enabled.
2. Press `n`. A type picker asks whether to create a *Remote SSH* or a *Proxmox* profile. Choose *Remote SSH*. Local isn't offered, because there is always exactly one.
3. Fill in the form. It covers every field of the profile type, so nothing needs editing by hand afterwards. The description of the focused field appears below the form, including the default an optional field uses when you leave it blank.

    ![The New Connection Profile form for a Remote SSH profile, filled in with the name build-server, host build.example.com, user alex, port 22 and identity path ~/.ssh/sandbar_ed25519. The identity path has focus, and its description below the form says it's optional and what a blank value falls back to.](../images/advanced/profiles-remote-ssh-form.png)

4. Save the profile.

The new profile is live at once: sandbar connects to the machine and lists its VMs, and their tiles appear on the board.

You can also add a profile by editing `profiles.yaml`. See [`profiles.yaml`](#profilesyaml).

## `profiles.yaml`

Profiles are saved at:

```
${XDG_CONFIG_HOME:-~/.config}/sandbar/profiles.yaml
```

This file is secret-free: it holds a host, user, port and key path, never a password or key material. That makes it safe to check into a dotfiles repository or copy between machines, so the same `profiles.yaml` on your laptop and your desktop gives both the same set of named locations. It's plain YAML you can edit by hand:

```yaml
version: 1
last_used: a1b2c3d4e5f6a7b8
profiles:
  - id: local
    name: local
    type: local
    enabled: true
  - id: a1b2c3d4e5f6a7b8
    name: work
    type: remote-ssh
    enabled: true
    host: 192.168.1.100
    user: debian
    port: 22
    identity_path: /home/me/.ssh/id_work
    lima_home: /home/debian/.lima
```

`id` is assigned once, when the profile is created, and never changes, even when you rename the profile. sandbar uses it to track the last profile you used and which managed VMs belong to which profile. `name` is the label you see, and the one you use with `--profile` and on the board.

`lima_home` (optional, remote profiles only) is the remote machine's `LIMA_HOME` directory, where Lima stores instance state. If it's unset, it defaults to `.lima` (Lima's own default, relative to the remote user's home directory). It affects both discovery and file reads: every `limactl` command and provenance marker lookup on the remote machine uses this directory. Point different profiles at different `LIMA_HOME` paths to keep their instances apart on a shared machine.

Two enabled `remote-ssh` profiles can't point at the same `user@host:port`; sandbar refuses to save that, so the same machine is never counted twice. There can also only ever be one `local` profile.

## Create VMs on a profile

Once you've added a profile, you can create VMs on it:

**On the board:** use the *Profile* row on the form for adding a *New VM*. See [Create and manage VMs](../using-sandbar/manage-vms.md#create-a-vm-on-the-board).

**From the command line:** use `sandbar create --profile <name>`.

Every enabled profile is live at the same time. So the board shows tiles from this machine and every other enabled profile, side by side. A disabled profile, or one with an error, shows a banner instead of tiles, naming the profile and the reason. See [The board](../reference/board.md).

VMs are tracked per profile, so the same VM name can exist under two profiles: `claude` on your `local` profile and `claude` on your `work` profile are two independent VMs that share a name. `sandbar shell claude` is then ambiguous, and asks you to choose one with `--profile`:

```console
$ sandbar shell claude --profile work
```

See the [command line reference](../reference/cli.md) for how sandbar resolves a profile.

## Enable, disable, rename or delete a profile

On the profile screen (`p`):

| Key | Action |
| --- | --- |
| `↑` `↓` | Move between profiles |
| `enter` | Edit the selected profile (or create a new one from the ghost row) |
| `t` | Toggle enabled/disabled |
| `d` | Delete (not offered for Local) |

Changes take effect immediately:

- **Enabling** a profile connects to it and lists its VMs.
- **Disabling** a profile closes its connection and shows a banner in the header instead of its tiles. Its VMs keep running unless you stop them before you disable the profile.
- **Deleting** a profile other than Local removes it from `profiles.yaml` and drops its tiles from the board. Deleting a profile doesn't touch the remote machine, so none of its VMs are stopped or deleted. sandbar only forgets the connection. To manage the same machine again later, create a new profile for it.
- **Renaming** a profile changes only its label. Its connection and its VMs aren't affected.

You can edit a profile's connection fields, disable it or delete it only while it's idle, with no build or other job running against it.

## What changes when the VM isn't on your machine

!!! warning "Web servers in the VM aren't on your machine"
    On a `remote-ssh` profile, Lima forwards the VM's ports to the remote machine's loopback, not yours. `localhost:3000` on your workstation doesn't reach the VM, and sandbar doesn't forward the port for you. Use an SSH tunnel or cloudflared, as described in [VMs on another machine over SSH](../using-sandbar/web-servers.md#vms-on-another-machine-over-ssh).

    On a `proxmox` profile, the VM has its own address on your network, so you connect to it directly, and so can anyone else on that network. See [VMs on Proxmox VE](../using-sandbar/web-servers.md#vms-on-proxmox-ve).

Day-to-day features like `sandbar shell` and file copy work the same. Two more things to be aware of:

- **Shells.** `sandbar shell NAME` and `S` on a tile wrap the guest tmux attach in `ssh -t`. Detaching still leaves the session running, as with a local VM. See [Open a shell](../using-sandbar/shells.md).
- **File transfer** works in both directions, by a different route. On a `remote-ssh` profile, the remote `limactl copy` can't see your local files, so sandbar copies through the remote machine and keeps where the file lands in the VM. On a `proxmox` profile, sandbar copies straight to the VM with `scp`.

VMs created on a profile are tagged with that profile's connection in the [managed-VM index](../reference/files-and-state.md), so they never mix with another profile's VMs: a local `limactl list` and a remote profile's list never show each other's instances. The index records only a profile's `user@host:port` (or `host:node/pool`), never a private key, password or API token.

## More backends later

Other places to run VMs may be added in the future. For now, the three profile types above are the only ones.

## Related

- [Set up a Proxmox VE host](proxmox.md): run VMs on Proxmox VE.
- [Create and manage VMs](../using-sandbar/manage-vms.md): the *Profile* row on the *New VM* form.
- [Open a web server in your browser](../using-sandbar/web-servers.md): reach a VM's ports on each kind of profile.
- [Files and state](../reference/files-and-state.md): where profiles and the managed-VM index live.
