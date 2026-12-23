# Run your own scripts in a VM

Put an executable script in `~/.config/sandbar/scripts/post-create/` on your workstation, and sandbar runs it inside every new VM once the build succeeds. Use lifecycle scripts for setup that sandbar's provisioning doesn't do for you, such as installing a tool, adding a terminal definition or starting a coding agent.

## Choose a script or a template

A [template](templates.md) can also give new VMs your own setup. Choose by how often the setup changes and how long it takes:

| | Script | Template |
| --- | --- | --- |
| **Best for** | Small or personal setup, and anything that should be current, such as dotfiles or a repository of agent skills. | Setup that is slow to repeat and rarely changes, such as extra toolchains or a large repository. |
| **Runs or copies** | Runs again at each lifecycle you add it to. | Copies the disk as it was when you saved the template. |
| **To change it** | Edit the script. The next run uses the new version. | Save a new template. |
| **Applies to** | Every VM, including VMs created from a template. | Only VMs you create from that template. |

We recommend starting with a script, because it is quicker to change. Move a step into a template when it makes every create slow. You can use both: a template for the large installs, and a script that updates the parts that change often.

For example, to keep a clone of [lullabot-skills](https://github.com/Lullabot/lullabot-skills) current, use a script that clones the repository if it is missing and pulls if it isn't. Put it in all three lifecycle directories, because a create or reset doesn't run `post-start`. A template would keep the version it was saved with.

## Add a script

1. Make the directory for the lifecycle you want. sandbar runs scripts at three points:

    | Directory | Runs after |
    | --- | --- |
    | `post-create` | A successful create: `n` on the board or `sandbar create`. |
    | `post-reset` | A successful reset: `R` on the board, `sandbar reset`, a completed `sandbar reset --from-backup` and `sandbar create --recreate`. |
    | `post-start` | The board starts (`s`) or restarts (`r`) the VM. |

    ```console
    $ mkdir -p ~/.config/sandbar/scripts/post-create
    ```

    If you set `XDG_CONFIG_HOME`, the directory is `$XDG_CONFIG_HOME/sandbar/scripts/` instead.

2. Write the script. Start it with a shebang line, such as `#!/bin/sh` or `#!/bin/bash`; sandbar runs the file as it is, so the shebang chooses the interpreter.

3. Make it executable:

    ```console
    $ chmod +x ~/.config/sandbar/scripts/post-create/10-my-setup
    ```

The next create runs it. A reset runs only `post-reset` scripts, not `post-create` ones, because a reset rebuilds the VM from the base image: put a script you need in both directories, or link one to the other.

## How sandbar runs scripts

- **Which files.** sandbar runs every executable regular file directly inside the lifecycle directory. It skips names that start with `.`, files without an execute bit, and subdirectories. A symbolic link to an executable file counts, so you can keep scripts in a dotfiles repository. To turn a script off without deleting it, remove its execute bit (`chmod -x`).
- **Order.** Scripts run one at a time, in name order. Prefix names with numbers, such as `10-terminfo` and `20-claude`, to choose the order.
- **Where.** sandbar reads each script on the workstation where you run `sandbar`, copies it into the VM and runs it there as the VM's user, with `HOME` set to that user's home. This is the same for a VM on another machine or on Proxmox VE. `sudo` works without a password.
- **When.** Scripts run after sandbar applies the VM's [saved secrets](../using-sandbar/secrets.md), so a script can use them.
- **Input and output.** A script has no terminal and reads no input, so it can't ask questions. `sandbar create` and `sandbar reset` print each script's output after it finishes. The board doesn't show script output; when a script fails, it shows a warning in the *Messages* pane.
- **Files.** sandbar copies the script into a private temporary directory in the VM and deletes it afterwards. Don't rely on the script's own location to find other files, and don't assume a working directory: `cd` to the directory you need.

### Environment variables

| Variable | Value |
| --- | --- |
| `SANDBAR_VM_NAME` | The VM's name. |
| `SANDBAR_PROFILE` | The name of the [connection profile](connection-profiles.md) the VM belongs to. |
| `SANDBAR_LIFECYCLE` | `post-create`, `post-reset` or `post-start`. |

All scripts apply to every VM. To run a step for some VMs only, test `SANDBAR_VM_NAME` or `SANDBAR_PROFILE` in the script.

### Time limit

Each script has five minutes. The limit exists because sandbar runs scripts as part of the create, reset or start, and waits for each one to finish: without a limit, a script that never exits would leave the operation unfinished. At the limit sandbar stops it (`SIGTERM`), then kills it ten seconds later if it is still running, and reports that the script timed out.

Start long-running work, such as a dev server or a coding agent, in the background so the script can exit. We recommend a detached tmux session (`tmux new-session -d`), because you can attach to it later with `sandbar shell`.

### When a script fails

A script that exits with a nonzero status, or times out, produces a warning. The create, reset or start still succeeds, and the scripts after it still run. The VM is built and usable; fix the script and run its steps by hand, or reset the VM.

### What `post-start` doesn't cover

`post-start` runs only when the board starts or restarts the VM. It doesn't run when a VM starts at boot, when you run `limactl start`, or when you start the VM from the Proxmox VE web interface. A create or reset doesn't run it either. There is no `sandbar start` command.

## Example: install the Ghostty terminfo entry

The [Ghostty](https://ghostty.org) terminal sets `TERM=xterm-ghostty`. The VM's Debian packages don't include a terminfo entry for it, so programs in the VM can't look up your terminal's features. This script installs the entry from your workstation's copy.

On the workstation, in Ghostty, build the script from `infocmp`'s output:

```console
$ cd ~/.config/sandbar/scripts/post-create
$ printf '#!/bin/sh\nsudo tic -x - <<"EOF"\n' > 10-ghostty-terminfo
$ infocmp -x xterm-ghostty >> 10-ghostty-terminfo
$ echo EOF >> 10-ghostty-terminfo
$ chmod +x 10-ghostty-terminfo
```

The result looks like this:

```sh
#!/bin/sh
sudo tic -x - <<"EOF"
#	Reconstructed via infocmp from file: ...
xterm-ghostty|ghostty|Ghostty,
	...
EOF
```

The quotes around the first `EOF` stop the shell from changing the `$` and `\` characters in the entry. `sudo tic` installs it for every user in the VM.

A reset rebuilds the VM, so run the script after a reset too:

```console
$ mkdir -p ../post-reset
$ ln -s ../post-create/10-ghostty-terminfo ../post-reset/10-ghostty-terminfo
```

## Example: start Claude Code with Remote Control

This script starts Claude Code in a tmux session named `main`, with Remote Control on and permission prompts off, so you can work with it from claude.ai/code or the Claude app without opening a shell first. `sandbar shell` attaches to the same `main` session.

Save it as `~/.config/sandbar/scripts/post-create/20-claude`:

```bash
#!/bin/bash
# Do nothing if a session named main is already running.
tmux has-session -t =main 2>/dev/null && exit 0

# A login shell sets PATH and loads the VM's secrets. The VM name is passed
# as an argument so the session uses it as the Remote Control name.
tmux new-session -d -s main -c "$HOME" \
  bash -lc 'exec claude --dangerously-skip-permissions --remote-control "$1"' \
  bash "$SANDBAR_VM_NAME"
```

Then make it executable, and link it into the other lifecycles you want:

```console
$ chmod +x ~/.config/sandbar/scripts/post-create/20-claude
$ mkdir -p ~/.config/sandbar/scripts/post-reset ~/.config/sandbar/scripts/post-start
$ ln -s ../post-create/20-claude ~/.config/sandbar/scripts/post-reset/20-claude
$ ln -s ../post-create/20-claude ~/.config/sandbar/scripts/post-start/20-claude
```

Know these limits before you rely on it:

- A new VM isn't signed in to Claude Code. The session waits at the sign-in prompt until you attach with `sandbar shell` and sign in. A reset that [kept the agent settings](../using-sandbar/reset.md#choose-what-to-keep) is already signed in.
- `--dangerously-skip-permissions` lets Claude Code run any command in the VM without asking you. See the [Security model](../background/security-model.md) for what the VM does and doesn't isolate.
- When Claude Code exits, the `main` session closes with it. The next `sandbar shell` opens a new one.

You may not need this script. The first time you run `claude` in a shell, sandbar asks once whether to turn on Remote Control and whether to skip permission prompts, and every later session uses your answers. The script adds only the automatic start. See [Sign in to your coding agent](../getting-started/coding-agents.md#remote-control).

## Related

- [Save a VM as a template](templates.md)
- [Give a VM tokens and secrets](../using-sandbar/secrets.md)
- [Open a shell](../using-sandbar/shells.md)
- [Reset or update a VM](../using-sandbar/reset.md)
- [Files and state](../reference/files-and-state.md)
