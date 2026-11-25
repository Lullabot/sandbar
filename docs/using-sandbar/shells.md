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

## Related

- [`sandbar shell`](../reference/cli.md#sandbar-shell-name): the command and its flags.
- [Sign in to your coding agent](../getting-started/coding-agents.md): sign in and choose a permission mode.
- [Open a web server in your browser](web-servers.md): reach a server you started in the shell.
- <a id="uploading-and-downloading-files-data-not-code"></a><a id="pasting-images"></a>[Copy files and paste images](files.md): move files and screenshots between your workstation and a VM.
- <a id="landing"></a>[Push your work and open a pull request](landing.md): get the agent's work out of the VM.
