# Create and manage VMs

This page covers managing sandbar VMs: creating them, running them, resizing them and deleting them. If this is your first sandbar VM, start with the [quickstart](../getting-started/quickstart.md), then come back here when you need a specific field, flag or key.

It covers:

- What the board shows when you run `sandbar`.
- Creating a VM on the board, and what each field on the *New VM* form does.
- Creating a VM from the command line with `sandbar create`.
- Which VM names Lima and Proxmox VE accept.
- Starting, stopping and restarting a VM.
- Changing a VM's CPUs, memory or disk.
- Deleting a VM, and what the confirmation warns you about.

We recommend one VM per project, and a separate VM for each client or organization. Each VM then holds only that project's code and tokens.

## Before you start

- Install sandbar. See [Install sandbar](../getting-started/installation.md).
- To clone a private repository, create a token for it. See [Give a VM tokens and secrets](secrets.md#github-and-gitlab-tokens).

## The board

Run `sandbar` in a terminal to open the board, where you create and manage your VMs.

![The board with two VMs: "drupal" marked Running with CPU, memory and disk gauges, and "nextjs-app" marked Stopped with its disk use and "last used 2d ago". Below them are the empty "press enter to add a VM" tile, the Messages pane and the keys.](../images/using-sandbar/manage-vms-board.png)

From top to bottom, the board shows:

- **The header:** how many VMs you have and how many are running, the CPU and memory they're using, and the free disk on your machine. If you run VMs in [more than one place](../advanced/connection-profiles.md), each place gets its own line.
- **Tiles:** one for each VM sandbar manages, sorted by name. Each tile shows its VM's status, such as *● Running* or *○ Stopped*. A running VM's tile also shows its CPU, memory and disk use and how long it has been up.

    A tile can also show that an update is available (see [Reset or update a VM](reset.md)), or that the VM has work you haven't pushed (see [Push your work and open a pull request](landing.md)). The last tile is empty and says *press enter to add a VM*.
- **Messages:** what sandbar just did, such as starting a VM or saving its secrets, and any errors.
- **Keys:** at the bottom, the keys you can use on the selected tile. Press `?` to see them all.

Move between tiles with the arrow keys. The selected tile has a thicker border, and keys act on that VM. Press `/` to filter the tiles by name. Press `q` to quit the sandbar board; your VMs keep running.

For every key and the details of each gauge, see [The board](../reference/board.md).

## Create a VM on the board

1. Run `sandbar` to open the board.
2. Press `n`, or press `enter` on the empty tile, to open the *New VM* form.
3. Fill in the fields. Move between them with `↑`, `↓` and `enter`.
4. Press `ctrl+s` to create the VM. Press `esc` to leave without creating one.

The form's fields:

| Field | What to enter |
| --- | --- |
| *Name* | Required. The VM's name on the board and in `sandbar` commands. See [VM names](#vm-names). |
| *Hostname* | The hostname inside the VM. Blank uses the name. |
| *User* | The VM's user. Blank uses your workstation username. |
| *Git name*, *Git email* | Required. The identity for commits made in the VM. sandbar fills them in from your workstation's `git config`. |
| *CPUs*, *Memory*, *Disk* | The VM's size. sandbar suggests half your machine's CPU cores (at least 2), 8 GiB of memory (or half your machine's memory, if that's less) and a 100 GiB disk. |
| *Start at boot* | Shown only for a Proxmox VE profile. See [Start at host boot](../reference/proxmox.md#start-at-host-boot). |
| *Repository URL* | Optional. An HTTPS URL to clone into the VM. With a clone token, the URL needs a host name with no port number. sandbar clones it to `~/<host>/<owner>/<repository>`, for example `~/github.com/acme/mysite`. |
| *Git service* | GitHub, including GitHub Enterprise Cloud at `*.ghe.com`, and GitLab.com are detected from the URL. For GitLab or GitHub Enterprise Server on your own domain, press `space` or `←`/`→` to choose the service. |
| *Clone token* | A token that can clone the repository. Leave it blank for a public repository. See [Give a VM tokens and secrets](secrets.md#github-and-gitlab-tokens). |
| *Docker proxy host* | Optional. A Docker registry pull-through proxy for the VM to use. |

Below the fields is a checkbox for each coding agent, such as *Install Claude Code*. Press `space` to check one. The form remembers your choices for the next VM. To sign in to an agent after the VM is built, see [Sign in to your coding agent](../getting-started/coding-agents.md).

Above *Name* are two rows you reach by moving up from *Name*:

- *Profile*: where the VM runs. It's your own machine unless you've added another. See [Run VMs on another machine](../advanced/connection-profiles.md).
- *Source*: what sandbar builds the VM from. Choose `base`, sandbar's published base image, or a template you saved. See [Save a VM as a template](../advanced/templates.md).

Press `ctrl+s` to create the VM. A tile for it appears with a progress bar. The VM is ready when its tile shows *● Running*.

If the tile turns red, the build failed. Press `L` on the tile to read its log, then see [Troubleshooting](../reference/troubleshooting.md).

## Create a VM from the command line

You can also create a VM with `sandbar create`, without opening the board. It never prompts and every flag has a default, so you can use it in scripts. The command line can create, reset and open a shell in a VM; to start, stop or delete one, use the board.

```console
$ sandbar create --name mysite \
    --clone-url https://github.com/acme/mysite \
    --clone-token-file token.txt \
    --with-claude
```

`token.txt` holds the clone token and must have mode `0600`. See [Give a VM tokens and secrets](secrets.md).

Some other examples:

```console
$ sandbar create --name big --cpus 8 --memory 16GiB --disk 200GiB
$ sandbar create --name tools --clone-url https://git.example.com/platform/tools.git --clone-forge gitlab --clone-token-file token.txt
$ sandbar create --name next --template golden
$ sandbar create --profile work
```

The agent flags (`--with-claude`, `--with-codex`, `--with-opencode`, `--with-pi`) default to your last choices, the same as the form. `sandbar create` waits until the VM is built.

For details on every flag, see [`sandbar create`](../reference/cli.md#sandbar-create).

## VM names

We recommend names made of letters and digits separated by single hyphens, starting and ending with a letter or digit, 63 characters or fewer. For example, `dev-box` or `acme-site-2`. A name like that will work wherever the VM runs.

sandbar checks the name before it builds anything and says what's wrong with it.

Other names work in some places and not others, because Lima and Proxmox VE have different rules:

| Name | Lima | Proxmox VE |
| --- | --- | --- |
| `dev-box` | Allowed | Allowed |
| `test_vm` | Allowed | Rejected: no underscores |
| `web--1` | Rejected: no double hyphens | Allowed |
| `-web`, `web-` | Rejected | Rejected |
| `my vm` | Rejected | Rejected |

## Start, stop and restart a VM

On the board, move to the VM's tile and press:

- `s` to start a stopped VM. `enter` does the same.
- `x` to stop a running VM. sandbar asks you to confirm first.
- `r` to restart it, after a confirmation.
- `X` to stop every running VM sandbar manages, after a confirmation that names them. VMs sandbar didn't create are never stopped.

Stopping a VM keeps its disk, files and secrets, and frees the CPU and memory it was using. Stop a VM whenever you aren't using it. Starting it copies the secrets you've saved for it into the VM again, so a restart picks up secrets you changed while it was running.

!!! note
    A VM keeps running when you quit the board.

## Change a VM's size

To change a VM's CPUs, memory or disk, reset it with the new values: press `R` on its tile, or run `sandbar reset NAME` with `--cpus`, `--memory` or `--disk`. A reset rebuilds the VM, so choose what to keep first.

A reset builds a new disk, so you can make it smaller as well as larger, down to 20 GiB. Make sure what you keep fits on the new disk: if it doesn't, the reset fails after the old VM is deleted. Finish it with a larger disk by adding `--disk` to the command the error gives you, for example `sandbar reset NAME --from-backup DIR --disk 50GiB`. See [A reset fails after the VM was deleted](reset.md#a-reset-fails-after-the-vm-was-deleted).

A VM's disk size is a limit, not space it takes up front: on your machine, the disk file grows only as the VM writes to it. You don't need to make a disk smaller to save space on your workstation.

!!! warning "A reset deletes anything outside your home folder"
    A reset can keep only folders inside your home folder in the VM. Everything else is deleted, including Docker's data, so a DDEV site's database is lost even if you keep the whole home folder. Work you haven't pushed is lost too, unless you keep its checkout or the whole home folder.

See [Reset or update a VM](reset.md) to learn more.

## Delete a VM

1. On the board, move to the VM's tile and press `d`.
2. Read the confirmation, then press `y` to delete the VM.

Deleting a VM removes its disk and the secrets you saved for it. It can't be undone.

If sandbar knows the VM has commits or changes that exist only in the VM, the confirmation says so, for example *2 unpushed commits (only in this VM — lost on delete)*. Push that work first if you want it. See [Push your work and open a pull request](landing.md). For a stopped VM, this information comes from the last time sandbar checked, and the confirmation says how long ago that was. sandbar never starts a stopped VM to check.

## Related

- [The board](../reference/board.md): every key on the board.
- [Command line](../reference/cli.md): every `sandbar` command and flag.
- [Run VMs on another machine](../advanced/connection-profiles.md): create VMs on another machine.
- [Save a VM as a template](../advanced/templates.md): create VMs from a saved setup.
