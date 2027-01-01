# Edit files in VS Code in your browser

Press `c` on a running VM's tile to open VS Code in your workstation's browser, connected to that VM. You can edit the VM's files and use a terminal in it, with nothing to install on your workstation. From the command line, run `sandbar code NAME`.

## Before you start

- The VM is running, and sandbar isn't still building it.
- The VM can reach the internet the first time, to download VS Code from Microsoft.
- The VM has about 610 MB of free disk space for that download.
- Your default browser is Chromium or based on it, such as Chrome. We've tested only Chromium, not Safari or Firefox.

You don't need to reset an older VM. sandbar installs what's missing the first time you open VS Code.

## Open VS Code

On the board, move to the VM's tile and press `c`. The board keeps working while VS Code starts, and shows the progress and the URL in its *Messages* pane. Your browser opens when VS Code is ready.

From a terminal, run:

```console
$ sandbar code NAME
```

The command prints the URL, opens your browser, and keeps the terminal until you press `ctrl+c`.

VS Code opens without a folder, because sandbar doesn't choose one. Use VS Code's *Open Folder* to open your project, for example `~/github.com/acme/mysite`.

If you open the page yourself, use the whole URL, including `?tkn=…` at the end. That's the token the session requires. Don't share the URL while the session runs: it gives access to the VM's files and a terminal.

### The first time

sandbar asks you to accept Microsoft's [license terms](https://aka.ms/vscode-server-license) and [privacy statement](https://privacy.microsoft.com/en-US/privacystatement) for the VS Code server. It remembers a yes on your workstation, for every VM. If you answer no, nothing is downloaded, and sandbar asks again next time.

`sandbar code` can't ask without a terminal, for example in a script. Accept once from a terminal or the board first.

The first session in each VM then downloads VS Code, which can take several minutes on a slow connection. Later sessions skip the download. A reset removes VS Code from the VM, so the next session downloads it again.

## Open more than one VM

Each VM has its own address, such as `http://web-1a2b3c.localhost:41234`, so you can work in several VMs at once. Keep the address sandbar gives you. Browsers share cookies across every port on a host name, so if you replace the name with `127.0.0.1`, one VM's session can sign you out of another's.

For the same reason, use one session at a time for each VM: either `c` or `sandbar code`, not both. Pressing `c` again while the session runs opens the browser on the same session.

## End the session

Closing the browser tab doesn't end the session. Save your files first, because sandbar doesn't ask before it closes VS Code. Then:

- **For a session you opened with `c`:** quit sandbar. Stopping, restarting, resetting or deleting the VM, or saving it as a template, also ends its session. So does disabling or deleting its connection profile.
- **For `sandbar code`:** press `ctrl+c`.

sandbar stops VS Code in the VM and closes the connection to it. The session also ends if that connection drops. Open VS Code again to get a new session with a new URL.

Run your coding agent, and anything else that has to keep running, in [the VM's shell](shells.md) instead of VS Code's terminal. The shell keeps running when you disconnect.

## Keep your extensions and settings

Extensions you install are saved in the VM, in `~/.vscode-server`. A reset deletes them unless you [keep the whole home folder](reset.md#choose-what-to-keep).

Settings that VS Code saves in your browser may not carry over to the next session. Browsers store them for each address, and the port in the address changes every time.

## Update VS Code

sandbar never updates the VS Code command-line tool it installed, as long as that tool still runs. To get the current release, delete the tool's folder in the VM and open VS Code again. See [Files and state](../reference/files-and-state.md#guest-paths) for its path. Your extensions aren't in that folder.

## Who can reach the session

VS Code listens on `127.0.0.1` in the VM, and sandbar connects your browser to it the same way it does for a [browser review](review.md#who-can-see-a-review), on every kind of connection profile. It isn't open to the VM's network, and it refuses requests that don't have the session's token.

The page comes from the VM, so treat it as untrusted content. See the [security model](../background/security-model.md).

## If something goes wrong

See [Troubleshooting](../reference/troubleshooting.md#vs-code-shows-a-403-page) for a 403 page, a port conflict, a slow first download and an address your browser can't find.

## Related

- [`sandbar code`](../reference/cli.md#sandbar-code-name): the command and its flag.
- [Open a shell](shells.md): a terminal that keeps running when you leave it.
- [Review changes in a browser](review.md): comment on an agent's changes.
- [Open a web server in your browser](web-servers.md): see the site you're working on.
