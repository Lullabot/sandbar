# Connect with your own ssh client

sandbar writes an ssh config file with an entry for each running VM, so `ssh`, `scp`, `rsync` and `git` on your workstation can reach a VM by name. Use it when you want a plain SSH connection instead of [the shell sandbar opens](shells.md).

## Before you start

The VM must run on your own machine (local Lima) or on a Proxmox VE host. VMs on another machine over SSH don't get an entry; see [Which VMs get an entry](#which-vms-get-an-entry).

## Include the file in your ssh config

Add this line near the top of `~/.ssh/config`, before any `Host *` block:

```ssh-config
Include ~/.config/sandbar/ssh/config
```

If you set `XDG_CONFIG_HOME`, the file is at `$XDG_CONFIG_HOME/sandbar/ssh/config` instead. Use that path in the `Include` line.

The position matters. For each option, ssh uses the first value it finds. A `Host *` block above the `Include` line sets its options for sandbar's VMs too, and those win over the values sandbar wrote.

sandbar never edits `~/.ssh/config`. The `Include` line is the only change you make, and you make it once.

## Connect to a VM

Each entry is named `sb-` followed by the VM's name. For a VM called `mysite`:

```console
$ ssh sb-mysite
$ scp ./dump.sql sb-mysite:
```

The connection uses the same user and key that sandbar uses for that VM. This is a plain login shell, not the VM's tmux session. To attach to the tmux session that the board and `sandbar shell` open, run `tmux attach` after you connect.

### When two profiles have a VM with the same name

If two of your [connection profiles](../advanced/connection-profiles.md) each have a running VM with the same name, both entries include the profile's name: `sb-<profile>-<name>`. For example, a VM called `mysite` on the Local profile and another on a Proxmox profile called `Lab` become `sb-local-mysite` and `sb-lab-mysite`.

The profile name is lowercased, and each run of characters other than letters and digits becomes one `-`. If two profiles' names come out the same, the start of each profile's ID is added as well. The aliases go back to `sb-<name>` when only one VM with that name is running.

## Which VMs get an entry

| The VM runs on | Entry |
| --- | --- |
| Your own machine (local Lima) | Yes, while the VM is running. |
| A Proxmox VE host | Yes, while the VM is running, once sandbar has its address and its recorded host key. |
| Another machine over SSH (remote Lima) | No. Use `sandbar shell NAME`. |

A remote Lima VM accepts only Lima's own key, and that key is on the remote machine, not on your workstation. A jump through the remote machine doesn't help, because your workstation would still need that key to log in to the VM.

A VM you start or create appears once sandbar can reach it. A Proxmox VM appears when its guest agent reports an address, which can take a few seconds after it boots.

## When sandbar updates the file

sandbar updates the file at these times:

- After `sandbar create` and `sandbar reset`, for the VM they acted on.
- Each time the board refreshes its list of VMs, for every sandbar VM on every enabled profile. This picks up VMs you start or stop from the board, and VMs started or stopped outside sandbar, such as with `limactl` or the Proxmox web interface.

The board must be open for the second case. If you only use the command line, a VM you stop outside sandbar keeps its entry until the board next runs. A stale Proxmox entry can't reach another machine, because the host-key check refuses it. A stale local Lima entry can reach a different local VM, if Lima gave that VM the same port. We recommend keeping the board open while you use these entries, so they follow the VMs you start and stop.

If a profile's list of VMs fails to load, sandbar leaves that profile's entries as they are. When you disable or delete a profile, the board removes its entries.

sandbar doesn't create the file until there is a running VM to write. A rebuilt VM gets a new entry, so a local Lima VM's new port, or a Proxmox VM's new host key, needs nothing from you.

!!! warning "sandbar owns this file"
    sandbar generates the whole file and rewrites it when a VM starts, stops or is rebuilt. Changes you make to it are lost, and so is any file you kept at that path before. Put your own settings in `~/.ssh/config`, in a `Host sb-mysite` block above the `Include` line.

## Host-key checking

The two backends check the VM's host key differently:

- **Proxmox VE entries check strictly.** Each entry uses the host key sandbar recorded when it created or last reset the VM, with `StrictHostKeyChecking yes`. ssh refuses to connect if the machine at the VM's address doesn't hold that key. This is the same check sandbar makes on its own connections; see [Guest SSH host keys are pinned per VM](../background/security-model.md#guest-ssh-host-keys-are-pinned-per-vm).
- **Local Lima entries don't check.** They use `StrictHostKeyChecking no` and no known-hosts file, as Lima does itself. Lima reaches each VM through a port on `127.0.0.1`, and the next VM that starts can get the same port, so a recorded key would refuse every new VM.

A Proxmox VM created before sandbar recorded host keys has no key yet, so it has no entry. It gets one after sandbar first connects to it, which records the key: open the board while the VM runs, or run `sandbar shell NAME`. That first connection trusts the address the guest reports; to avoid it, reset the VM, which records the key from a fresh clone.

## Limits

- **No port forwarding, agent forwarding or X11 forwarding.** Each entry sets `ForwardAgent no`, `ForwardX11 no` and `ClearAllForwardings yes`. `ClearAllForwardings` also makes ssh ignore `-L`, `-R` and `-D` on the command line, so a tool that opens its own port forward over ssh doesn't get one. To reach a server in the VM, see [Open a web server in your browser](web-servers.md).
- **Only the VM's key.** Each entry sets `IdentitiesOnly yes`, so ssh offers only the key sandbar uses for that VM, not the other keys in your SSH agent.

## Related

- [Open a shell](shells.md): the tmux shell sandbar opens for you.
- [Files and state](../reference/files-and-state.md): where the file lives, and its permissions.
- [Security model](../background/security-model.md#the-managed-ssh-config): what the entries allow.
