# Open a shell

Once a VM is running, you'll do most of your work in its shell: run your coding agent, your dev server and any other commands, as you would in a terminal on your workstation. In sandbar the shell keeps running when you leave it, so you can come back and pick up where you left off. This page covers:

- Opening a shell in a VM.
- Running Claude Code in the shell.
- Copying text from the VM to your workstation's clipboard.
- Working in tmux.

## Open a shell in a VM

The VM must be running. On the board, move to its tile and press `S`, or `enter`. From the command line, run:

```console
$ sandbar shell NAME
```

The shell runs in [tmux](https://tmux.app/doc/), a program that keeps a terminal session running inside the VM after you disconnect from it. Without it, closing your terminal would end the shell and stop everything running in it, including a coding agent partway through a task. With tmux, the agent keeps working while you're away and you can reconnect at any time.

To leave (detach), press `ctrl+a`, then `d`. Closing your terminal works too. Open the shell again and you're back where you were, with Claude Code or your dev server still running. That's all the tmux you need to get started; [Work in tmux](#work-in-tmux) has the rest.

A VM on another machine or on Proxmox VE works the same way: sandbar connects over SSH for you.

If you run the board inside tmux on your workstation, `S` opens the shell in a new tmux window and the board stays open beside it. Otherwise the board steps aside until you leave the shell.

## Run Claude Code in the shell

Go to your project's folder and run `claude`:

```console
$ cd ~/github.com/acme/mysite
$ claude
```

The first time, sandbar asks a few questions, then starts Claude Code's sign-in. See [Sign in to your coding agent](../getting-started/coding-agents.md). Claude Code keeps working when you leave the shell. With [Remote Control](../getting-started/coding-agents.md#remote-control) on, you can also follow it from the Claude Desktop app on your workstation, or another device.

!!! tip "Run Claude Code with Remote Control, and work from the Claude app"
    We recommend starting Claude Code in the VM with Remote Control on, then working with it from the Claude Desktop app. Open a shell with `sandbar shell NAME`, go to your project's folder and run `claude --remote-control`, or type `/rc` in a session you've already started. If you answered yes to sandbar's Remote Control question on first run, every session has it on already. You then get the Desktop app's interface while Claude Code and its tools stay in the VM, and the session keeps running when you close your terminal. See [Remote Control](../getting-started/coding-agents.md#remote-control).

!!! note "If `shift+enter` submits your prompt"
    If `shift+enter` doesn't add a new line in Claude Code, your terminal, or tmux on your workstation, isn't passing `shift+enter` through as its own key. Press `ctrl+j` instead, which works everywhere. To make `shift+enter` work, run Claude Code's `/terminal-setup` on your workstation, outside tmux, and if you use tmux there, see [Run sandbar inside tmux on your workstation](#run-sandbar-inside-tmux-on-your-workstation).

### Get Claude Code notifications

When you create or reset a VM with Claude Code, sandbar checks which terminal you're using and sets Claude Code to send notifications to it. It recognizes iTerm2, Kitty and Ghostty, including when you run sandbar inside tmux. For any other terminal, sandbar leaves Claude Code's notification setting as it is.

For notifications to reach you:

- In iTerm2, turn on *Notification Center Alerts* and *Send escape sequence-generated alerts* in your profile's *Terminal* settings.
- Allow notifications from your terminal in your operating system's settings.
- If you run sandbar inside tmux on your workstation, set `allow-passthrough on` there. See [Run sandbar inside tmux on your workstation](#run-sandbar-inside-tmux-on-your-workstation).

The setting matches the terminal you used when you created or last reset the VM. If you switch terminals, change `preferredNotifChannel` in `~/.claude/settings.json` in the VM. See Claude Code's [terminal notification guide](https://code.claude.com/docs/en/terminal-config#get-a-terminal-bell-or-notification).

## Copy text out of the VM

sandbar turns on tmux's mouse support in the VM, so dragging doesn't make your terminal's own selection. Instead, select text with the mouse, and tmux copies it to your workstation's clipboard.

To copy with the keyboard:

1. Press `ctrl+a`, then `[`, to start copy mode.
2. Move to the start of the text, and press `space`.
3. Move to the end, and press `enter`.


tmux sends the copied text to your terminal with an [OSC 52](https://invisible-island.net/xterm/ctlseqs/ctlseqs.html#h3-Operating-System-Commands) escape sequence, and your terminal puts it on the clipboard. If a copy does nothing:

- Check that your terminal allows OSC 52. Most do, but some need a setting, such as iTerm2's *Applications in terminal may access clipboard*, or xterm's `allowWindowOps`.
- If you run sandbar inside tmux on your workstation, set that tmux up as described in [Run sandbar inside tmux on your workstation](#run-sandbar-inside-tmux-on-your-workstation).

## Work in tmux

This section covers how tmux is set up in a sandbar VM. To learn tmux itself, such as windows, panes and copy mode, see the [tmux documentation](https://tmux.app/doc/).

The VM's tmux uses `ctrl+a` as its prefix, written `C-a` below, instead of tmux's usual `C-b`. Press the prefix (`ctrl+a`), release it, then press the next key, for example `d`. sandbar adds these keys:

| Keys | Action |
| --- | --- |
| `C-a d` | Leave the shell. Everything in it keeps running. |
| `C-a c` | Open a new window, in the current folder |
| `C-a \|` | Split into side-by-side panes |
| `C-a S` | Split into stacked panes |
| `C-a r` | Reload the tmux configuration |

Because `C-a` is the prefix, it no longer moves the cursor to the start of the line. Press `C-a C-a` to send `ctrl+a` to the program in the shell.

The board and `sandbar shell` open the same tmux session. You can open the same VM in a second terminal: both see the same windows, and each can show a different one.

### Customize tmux

sandbar's tmux configuration is `/etc/tmux.conf` in the VM. Put your own settings in `~/.tmux.conf`: tmux reads it after sandbar's, so your settings win. Press `C-a r` to reload both.

Every create and reset installs the current `/etc/tmux.conf`, so you get sandbar's updates without losing your own settings.

### Run sandbar inside tmux on your workstation

The VM's tmux is set up for Claude Code: `shift+enter`, notifications, progress updates and clipboard copies all work in a terminal that supports them. If you also run sandbar inside tmux on your workstation, that tmux sits between the VM and your terminal, and needs the same settings.

Add these lines to `~/.tmux.conf` on your workstation (tmux 3.3 or later):

```tmux
set -g allow-passthrough on
set -s extended-keys on
set -as terminal-features ',xterm*:extkeys'
set -s focus-events on
set -s set-clipboard on
```

Then reload it, and detach and reattach your workstation's tmux:

```console
$ tmux source-file ~/.tmux.conf
```

If a copy still does nothing, run `tmux info` in your workstation's tmux and look for `Ms`. If it's missing, add the clipboard feature for your terminal's `$TERM` outside tmux. For example, for `xterm-256color`:

```tmux
set -as terminal-features ',xterm-256color:clipboard'
```

See tmux's [clipboard guide](https://github.com/tmux/tmux/wiki/Clipboard#terminal-support---tmux-inside-tmux) for details. `set-clipboard on` lets programs in your workstation's tmux write your clipboard; it doesn't let them read it.

If your workstation's tmux also uses `C-a` as its prefix, add `bind C-a send-prefix` to it. Then `C-a d` detaches your workstation's tmux, and `C-a C-a d` leaves the VM's shell. With tmux's usual `C-b` prefix on your workstation, the VM's `C-a` keys work directly.


### Show tmux windows as terminal tabs

Some terminals can show tmux windows as their own tabs, using tmux's control mode (`tmux -CC`). iTerm2 supports it fully. WezTerm supports part of it: its own keys take over, so use WezTerm's new-tab key instead of `C-a c`. Ghostty, Alacritty, Windows Terminal and Terminal.app don't support it yet. A terminal that doesn't support control mode prints raw text instead of tabs; if you see that, attach without it.

There are two ways to use control mode, and you can only use one at a time.

**A tab for each VM, with the board in its own tab.** We recommend this if you keep the board open all day. Start sandbar inside a control-mode tmux on your workstation:

```console
$ tmux -CC new-session -s sandbar sandbar
```

Each `S` on a tile then opens that VM's shell in a new tab.

**A tab for each window inside one VM.** Run this in a terminal window that isn't inside tmux:

```console
$ sandbar shell --cc NAME
```

Each `C-a c` then opens a new tab. `sandbar shell --cc` refuses to run inside tmux, because tmux on your workstation hides the VM's control mode from your terminal. `allow-passthrough` doesn't change that.

## Uploading and downloading files: data, not code

`u` (upload) and `g` (download) on a focused tile open a file-transfer pane.
Download is bound to `g`, not `d` — `d` is always delete; see the
[Board](../reference/board.md#keybindings) page for the full keybinding table.

These move data, not code. To choose between Git and a file copy, see [Get your code and data in and out](code-and-data.md).

- **Upload (`u`)** copies a file or directory from this machine into the
  guest — for example, seeding a database dump or a fixtures file the guest
  needs but shouldn't fetch itself. You browse the host for a source
  starting at your current working directory, then pick a destination
  directory in the guest.
- **Download (`g`)** copies a file or directory out of the guest onto this
  machine — for example, pulling a screenshot, a recorded video, or a build
  artifact Claude Code produced, to look at on the host. You browse the
  guest for a source, then pick a destination on the host.

In the source picker, paste a path or drag a file or folder into the terminal
window to select it directly. Sandbar checks that it exists, then opens the
destination prompt. A pasted or dropped destination replaces the prefilled
path. Quoted paths, escaped spaces, and local `file://` URLs are accepted;
choose one file or folder at a time. Press **ctrl+s** to start the copy.

A drop from your desktop supplies a **local** path: use it for an upload source
or a download destination. For a download source or upload destination, paste
a path inside the guest instead. Sandbar does not translate local paths to guest
paths.

If your terminal sends drops as ordinary keystrokes rather than a bracketed
paste, press **ctrl+l** first: it opens a source path field or clears the
destination field. Type or drop the path, then press **enter** to select a
source, or **ctrl+s** to confirm the destination. **esc** cancels source path
entry and returns to browsing.

Both directions require the VM to be running, and neither is offered while
a build or a reset is in progress on that VM — starting a transfer against
a VM mid-reset would stream files into an instance that's about to be
destroyed.

For the flags behind the equivalent CLI subcommands, see the
[CLI Reference](../reference/cli.md).

Files are one of two things that cross the VM boundary — for the other,
reaching a web server listening inside the guest, see
[Open a web server in your browser](web-servers.md).

## Pasting Images

`v` (paste image) on a running VM's tile, and `sandbar paste-image NAME` from
the command line, both stage the host clipboard's image on the guest so you
can press Ctrl-V inside Claude Code, Codex, OpenCode, or Pi to attach it to
your message.

### The workflow

1. Copy an image on your host (screenshot, photo, graphic, etc.).
2. In the `sandbar` TUI, press `v` on the VM's tile; or from a terminal, run
   `sandbar paste-image NAME` (where `NAME` is the VM's name).
3. You'll see a status message: **"staged image on NAME — press Ctrl-V in the
   guest"**.
4. In your coding agent inside the guest, press Ctrl-V to attach the image to
   your message.

The image is held in a single-slot clipboard on the guest, persisting until
you run `sandbar paste-image` again (overwriting it with a new image).

### How it's secure

The feature is designed to prevent clipboard **text** from leaking into the
guest. sandbar reads the clipboard **image-only** on your workstation, verifying
an image type is advertised before fetching any bytes. If you have text on
your clipboard instead, the command reports "no image on clipboard" and
nothing is staged. Inside the guest, read-only command shims serve the image
to agents that probe `xclip`/`wl-paste`; a private headless X display serves
agents such as Codex that use the X11 API directly. Neither path exposes
clipboard text.

The image is read on the machine running `sandbar` (your workstation), never on
the machine the VM runs on. Only the image bytes themselves are sent across
the network.

### Known limitation

A Linux *host* clipboard holding only a non-PNG image (e.g., JPEG without a
PNG variant) is treated as "no image" in v1. macOS always coerces images to
PNG, so this edge case applies to Linux hosts only. If it causes real-world
friction, it will be revisited.

The verb is only offered on running VMs. Stop or reset a VM and the verb
disappears from its tile until the VM runs again.

## Landing

`l` on a focused tile (or `sandbar land NAME [<path>]` from the command line)
opens the **Landing pane**: a listing of that VM's git checkouts, swept live
from the guest, with each one's branch, push state, and PR state. This is
how code — as opposed to the data `u`/`g` move above — leaves the VM: not by
copying files, but by pushing a branch and opening a PR against it, exactly
as you would from your own machine.

The draft PR and browser actions use GitHub's `gh` CLI and are GitHub-only.
GitLab checkout push and fetch work through the guest's scoped
`GITLAB_TOKEN`; Landing does not create GitLab merge requests. The
drupal.org publishing action is a separate workflow described below.

The sweep finds repositories up to six directories below the guest's home
(skipping `node_modules`, `.cache`, `.cargo` and `.npm`), and then asks git
itself for each repository's linked worktrees — so a worktree is listed
however deep it sits, including outside the home directory entirely. A
repository cloned deeper than six levels below the home directory is not
found at all, and so has no row — `sandbar land NAME PATH` cannot reach one
either, since it selects from the same sweep.

Each checkout lands in one of a few states, and the pane offers the action
that state calls for:

- **Pushed, no PR** — open a one-shot **draft PR** for that checkout's
  pushed branch.
- **PR already open** — open it in a browser.
- **PR state unknown** — the branch is pushed, but sandbar could not confirm
  whether a PR exists, because host `gh` is unusable or the lookup failed.
  Opening a draft PR still works (it falls back to the compare URL).
- **Never pushed, unpushed, or dirty** — work that exists only in this VM:
  a branch you have never pushed, commits absent from all remote-tracking
  branches in the guest, uncommitted changes, or a combination. Acting on this row
  **commits and pushes it**: sandbar drops you into the guest with your editor
  open on `git commit -a`, and pushes the branch when you save (setting its
  upstream if it has none). Quit the editor without saving and nothing is
  committed or pushed.
- **Nothing to land** — the checkout is on its repo's default branch with
  nothing of its own on top. Every fresh clone starts here.
- **Local-only** — the checkout has no remote configured, so there is
  nowhere for Landing to push. This is the only state with nothing to offer.
  If such a checkout holds uncommitted or unpushed work, the row still says
  so (`local only · 2 uncommitted`) — there is nothing sandbar can do about it,
  but you should know it is there before deleting the VM.
- **On drupal.org** — the checkout's remote is a drupal.org project rather
  than GitHub. Either of drupal.org's two git hosts counts:
  `git.drupalcode.org` (HTTPS) or `git.drupal.org` (SSH, the host the
  "Show commands" panel on an issue fork hands you). Instead of a PR flow,
  the row reads
  `publish to drupal.org` when a workstation drupal.org PAT is on file:
  acting on it prompts for the drupal.org issue number this work belongs
  to, then resolves the destination and asks you to confirm before
  publishing anything. Without a PAT on file the row instead reads
  `on drupal.org · no PAT on file, publish disabled`
  and offers no action. See
  [Publishing to drupal.org](../advanced/drupalorg-publishing.md), and
  [Setup](../advanced/drupalorg-publishing.md#setup) for the token file.

The commit-and-push action is the only Landing action that runs inside the
VM, and it stays there: the commit and the push both happen in the guest,
using the guest's own least-privilege push token. No diff, patch, or working
tree ever reaches your machine — see
[Security Model](../background/security-model.md).

Opening a draft PR uses the **workstation's own `gh`** — never the guest's
own push token — so the PR is created by you, not by whatever ran inside
the VM. See [Security Model](../background/security-model.md) for why that
split matters. Without a usable `gh` on the workstation, Landing falls back to
printing the branch's compare URL instead.

### When Landing says `gh` isn't usable

The pane's header names which mode it's in, and distinguishes two different
problems:

- **`gh: not installed`** — no `gh` on your `PATH`.
- **`gh: not authenticated`** — `gh` is there, but `gh auth status` failed.
  Run `gh auth login`, or export `GH_TOKEN` in the environment you start
  `sandbar` from.
- **`gh: 1Password did not authorize`** — you use the 1Password `gh` shell
  plugin (below) and the vault did not hand over the token. Unlock 1Password
  and reopen the pane.

### 1Password shell plugin

The [1Password `gh` shell plugin](https://developer.1password.com/docs/cli/shell-plugins/github/)
is supported directly — no configuration needed. If you have it set up, sandbar
runs `op plugin run -- gh …` instead of bare `gh`, so your token comes from
the vault exactly as it does at your own prompt.

sandbar detects it by reading `~/.config/op/plugins.sh` (the file `op plugin init`
generates) and checking for `op` on your `PATH`. Detection is **file-only** —
sandbar never runs `op` to find out, precisely because that could pop an
authorization prompt underneath the full-screen UI.

Two things worth knowing:

- **`GH_TOKEN` wins.** If `GH_TOKEN` or `GITHUB_TOKEN` is set in sandbar's
  environment, sandbar uses plain `gh` and ignores the plugin entirely. That is
  the escape hatch if you would rather sandbar not touch `op`.
- **1Password may need to authorize.** The first Landing action in a while can
  require unlocking 1Password. sandbar gives the `op` process no terminal, so a
  prompt can never corrupt the display — but it does mean an authorization
  that can only be answered in the terminal will time out. Unlock 1Password
  first and reopen the pane.

Why any of this is needed: sandbar runs `gh` **directly, never through a shell**,
because the branch names and repo slugs it passes come from inside the VM and
must not be able to reach a shell interpreter. The plugin's usual `gh` alias
is therefore invisible to sandbar — but `op plugin run -- gh …` is a plain
command, not a shell trick, so supporting it costs nothing in safety.

The token needs **`Pull requests: write`** (fine-grained), or `repo` /
`public_repo` (classic) — sandbar resolves the base branch and the head commit's
message, then POSTs the draft PR. Note this is the **workstation's** token,
which is a different thing from the token you provisioned into the VM: the
guest's token only ever pushes branches and never needs pull-request
permission at all.

The footer names the action for the checkout you have selected — `commit +
push`, `push`, `open draft PR`, `open in browser` — rather than a generic
"act", so you can see what `enter` will do before pressing it. A row with
nothing to do offers no key at all.

The header shows how old the listing is (`scanned 2m ago`). The rows come from
a background sweep that runs about every 60 seconds while you are using
sandbar, and every 10 minutes after five minutes without input, so after
committing or pushing inside the VM's own shell the pane can be out of date.
Press **`r`** to rescan immediately.

The pane's own ledger of what it did (which PR it opened, when) is
reopenable later with `L` (Log), the same key that reopens a build's or
transfer's log.

For `sandbar land`'s full CLI flags (`--pr`, `--web`), see the
[CLI Reference](../reference/cli.md#sandbar-land-name).

## Related

- [`sandbar shell`](../reference/cli.md#sandbar-shell-name): the command and its flags.
- [Sign in to your coding agent](../getting-started/coding-agents.md): sign in and choose a permission mode.
- [Open a web server in your browser](web-servers.md): reach a server you started in the shell.
