# Reset or update a VM

VMs are meant to be disposable, and a reset is how you start one over without setting it up again. Reset a VM when:

- **sandbar has an update for it.**
- **Something has gone wrong in it**, or it's cluttered with experiments, and you want a clean start.
- **It needs a different disk size, more or less memory, or a different number of CPUs.**

A reset deletes the VM and builds it again under the same name, from the same project, with the settings it was built with. Its secrets and saved token stay on your workstation, so the rebuilt VM gets them back. To work on a different project, create a new VM instead.

This page covers:

- Resetting a VM from the board or the command line.
- Choosing what to keep from the old VM.
- Acting on an update notice.
- Finishing a reset that failed partway.

!!! warning "A reset deletes everything you don't choose to keep"
    When you reset a VM, everything in it is deleted unless you choose to keep it.

## Before you start

Push any work you want to keep, or plan to keep it with a [preserve option](#choose-what-to-keep). The *Landing* pane shows what isn't pushed. See [Push your work and open a pull request](landing.md).

## Reset a VM on the board

1. Move to the VM's tile and press `R`. The *Reset VM* form opens with the VM's current settings.
2. Change any settings you want, such as *CPUs*, *Memory* or *Disk*. *Disk* can be smaller than before, down to 20 GiB. *Name*, *Repository URL* and *Git service* are locked.
3. Check or clear the *Install* boxes to add or remove coding agents.
4. Choose what to keep. See [Choose what to keep](#choose-what-to-keep).
5. Press `ctrl+s` to reset the VM.

The tile shows the reset's progress.

If the VM cloned a private repository and the reset clones it again, leave *Clone token* blank to reuse the token sandbar saved. A token you enter replaces the saved one once the reset succeeds. See [Give a VM tokens and secrets](secrets.md).


## Reset a VM from the command line

You can also reset a VM with `sandbar reset`, without opening the board:

```console
$ sandbar reset web                                # clean rebuild, same settings
$ sandbar reset web --preserve-agents              # keep coding-agent sign-ins and settings
$ sandbar reset web --preserve-home                # keep the whole home folder
$ sandbar reset web --preserve '~/src/app'         # keep one folder
$ sandbar reset web --cpus 8 --memory 16GiB        # change the size
$ sandbar reset web --with-pi --with-codex=false   # change the agents
```

Settings you don't pass keep the VM's current values. Quote a path that starts with `~`, so your workstation's shell doesn't replace it with your own home folder.

For details on every flag, see [`sandbar reset`](../reference/cli.md#sandbar-reset-name).

## Choose what to keep

We recommend:

- **To apply an update to a VM you're working in**, keep the whole home folder. You keep your files and settings, and get sandbar's new setup.
- **For a clean start**, keep nothing, or only the agent settings so you don't need to sign in again.

All preserve options are off by default. On the board, move to an option and press `space` to check it.

| Option on the board | Flag | What it keeps |
| --- | --- | --- |
| *Preserve the entire home directory* | `--preserve-home` | Your whole home folder in the VM, including everything below |
| *Preserve agent settings and files* | `--preserve-agents` | Sign-ins, settings, sessions and history for Claude Code, Codex, OpenCode and Pi |
| *Preserve ~/&lt;host&gt;/&lt;owner&gt;* | `--preserve-project` | The folder that holds your project, with its checkout, uncommitted work and `.env` file |
| *Preserve ~/src/app*, one per checkout | `--preserve PATH` | One checkout or other folder in your home folder |

![The Reset VM form for the drupal VM, scrolled to its options. Install Claude Code and Preserve the entire home directory are checked; Preserve agent settings and files and Preserve ~/github.com/acme are checked and marked (locked). Below them are the warning that preserving copies data out of the VM, and the help for the whole-home option.](../images/using-sandbar/reset-preserve-options.png)

What each option does:

- **The whole home folder** is copied back before sandbar sets the VM up again. sandbar then updates only the files in it that you haven't changed since sandbar created them. It leaves your changed files alone, and saves its new versions of them in `~/.config/sandbar/proposed-defaults/` for you to compare. While this option is on, the options below it are checked and locked.
- **Agent settings** cover all four agents, whichever ones the VM installs. The agents themselves are installed fresh. See [Preserved agent state](../reference/files-and-state.md#preserved-agent-state) for the exact paths.
- **The project folder** is shown only when the VM cloned a project. If the checkout comes back, the reset doesn't clone it again, so it doesn't need a token.
- **A checkout** row is shown for each checkout sandbar's last scan of the VM found, with its branch and when it was last seen. Checkouts inside the project folder are covered by that option. A VM sandbar hasn't scanned has no checkout rows; keep the whole home folder instead.

Every option leaves out folders named `.cache`. Keeping the whole home folder also leaves out `~/.ssh/authorized_keys`, so sandbar can still connect to the rebuilt VM.

!!! warning "A reset deletes anything outside your home folder"
    You can keep only folders inside your home folder in the VM. Everything else is deleted, such as `/srv`, `/opt` and Docker's data, so a DDEV site's database is lost even if you keep the whole home folder. Before you reset, run `ddev snapshot` in the project: it saves the database in the project's `.ddev/db_snapshots` folder, which a kept project folder brings back. After the reset, run `ddev start` and `ddev snapshot restore --latest`.

!!! warning "Kept data passes through your workstation"
    sandbar copies what you keep to a private folder on your workstation, then into the new VM, and deletes the copy when the reset succeeds. It can include credentials, such as agent sign-ins, and anything an agent wrote. Don't keep anything from a VM you think is compromised. See the [Security model](../background/security-model.md).

## Act on an update notice

A VM's tile shows a notice when the VM is out of date with your version of sandbar:

- *base update available*: a newer base image is available. The base image holds the operating system and tools.
- *setup update available*: sandbar's setup for a VM has changed, for example its tmux or agent settings.
- *versions unknown*, *base version unknown*, *setup version unknown*: the VM doesn't record what it was built with, usually because an older sandbar built it.

When both parts have news, the notice combines them, for example *base and setup updates*. The notice takes the place of the tile's bottom line:

![The board with the stopped nextjs-app tile selected. Its bottom line reads "base update available · R reset" in place of "last used".](../images/using-sandbar/reset-update-notice.png)

The notice is only a notice. sandbar never resets or changes a VM on its own; the VM keeps working as it is. To apply the update, reset the VM. We recommend keeping the whole home folder.

To check a VM from the command line:

```console
$ sandbar updates web
web [local]
  base: update available
  setup: current
To apply updates, explicitly reset with: sandbar reset web --profile local --preserve-home
```

Add `--json` for a script. Each of `base` and `setup` is `current`, `update_available` or `unknown`. `sandbar updates` only reads; it doesn't start or change the VM.

*current* means the VM was built from what this version of sandbar would use. It doesn't mean the VM's packages or agents are at their latest releases, or that the files you changed match sandbar's.

A VM created from a [template](../advanced/templates.md) resets from that template. To give it a newer base image, update the template first.

## What happens during a reset

1. sandbar makes sure the base image is ready, downloading a new one if it's out of date. If that fails, for example because you're offline, sandbar stops and the VM is untouched.
2. It copies what you chose to keep to your workstation.
3. It deletes the VM and builds a new one under the same name.
4. It copies your kept data back, sets the VM up, and applies the VM's secrets.

Copying a large home folder can take a few minutes. The tile and the command line show progress, for example:

```text
==> Backed up home: 1.6 GB in 24s, 68 MB/s
==> Restoring home: 59% of 1.6 GB, 82 MB/s
```

While a reset runs, sandbar asks your workstation not to sleep when it's idle, so the connection to the VM stays open. Your screen still locks, and closing a laptop's lid still puts it to sleep.

## If something goes wrong

### The connection drops

If the SSH connection to the VM drops during a reset, for example because your SSH agent locked with your screen, sandbar waits instead of failing. It checks the connection every 30 seconds for up to two hours, then finishes the reset. Press `ctrl+c` to stop waiting. If the VM was already deleted, the error then gives you the command to finish the reset; see [A reset fails after the VM was deleted](#a-reset-fails-after-the-vm-was-deleted).

### A reset fails after the VM was deleted

The VM is gone, and the only copy of the data you kept is in a backup folder on your workstation. The error names the folder and the command to finish the reset, for example:

```console
$ sandbar reset web --from-backup ~/.local/state/sandbar/staging/sand-reset-123456789
```

Fix the cause, such as a full disk, then run that command. It builds the VM again with the settings the failed reset recorded, restores the backup, and deletes the folder once everything is back. If it fails again, the folder stays and you can try again. On the board, the same error appears; finish the reset from a terminal.

See [If a reset fails after the VM was deleted](../reference/cli.md#if-a-reset-fails-after-the-vm-was-deleted) for the details.

### The build fails

Press `L` on the tile to read the log, then see [Troubleshooting](../reference/troubleshooting.md).

## Related

- [Create and manage VMs](manage-vms.md): create, start, stop and delete VMs.
- [How sandbar builds VMs](../background/how-it-works.md): base images, setup and templates.
- [`sandbar reset`](../reference/cli.md#sandbar-reset-name) and [`sandbar updates`](../reference/cli.md#sandbar-updates-name): every flag.
