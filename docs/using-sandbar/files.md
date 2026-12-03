# Copy files and paste images

This page covers copying files between your workstation and a VM, and pasting a screenshot into a coding agent in the VM. Use it for data, such as a database dump, a screenshot or a build artifact. It covers:

- Uploading a file or folder from your workstation to a VM.
- Downloading a file or folder from a VM to your workstation.
- Pasting an image from your clipboard into a coding agent.

Code goes in and out through Git instead, so it gets reviewed in a pull request before it reaches your workstation. See [Get your code and data in and out](code-and-data.md).

## Before you start

The VM must be running. Uploading, downloading and pasting aren't offered while a VM is being built or reset, because a reset deletes the VM, and anything copied in would go with it.

## Upload a file or folder

1. On the board, move to the VM's tile and press `u`.
2. Choose what to upload. The browser starts in the folder you ran `sandbar` from. Press `enter` to open a folder or choose a file, or `ctrl+s` to choose the highlighted folder. Type `/` to filter the list.

    ![The upload browser, titled "Upload — pick a host file or directory", listing fixtures/, mysite.sql.gz and notes.txt, with mysite.sql.gz highlighted.](../images/using-sandbar/files-upload-browse.png)

3. Choose the folder in the VM to copy it into. sandbar suggests your project's folder, or your home folder if the VM has no project. Type a path to change it.

    ![The destination step, titled "Destination directory (guest)", with /home/alex/github.com/acme/mysite filled in.](../images/using-sandbar/files-upload-destination.png)

4. Press `ctrl+s` to copy.

sandbar shows the copy's progress. Press `L` on the tile later to see it again.

The file or folder is copied *into* the destination folder. Uploading a folder named `fixtures` to `~/github.com/acme/mysite` makes `~/github.com/acme/mysite/fixtures`.

## Download a file or folder

1. On the board, move to the VM's tile and press `g`.
2. Choose what to download. The browser starts in your project's folder in the VM, or your home folder if the VM has no project.
3. Choose the folder on your workstation to copy it into. sandbar suggests the folder you ran `sandbar` from.
4. Press `ctrl+s` to copy.

Download is `g`, not `d`: `d` deletes a VM, on every screen.

## Drag or paste a path

Instead of browsing, you can drag a file or folder into the terminal window, or paste its path. sandbar checks that it exists and moves on to the next step. Quoted paths, escaped spaces and `file://` URLs work. Choose one file or folder at a time.

A dragged file has a path on your workstation, so use it to choose what to upload, or where to put a download. For a path in the VM, type or paste it.

If dragging into your terminal types the path as ordinary keys instead, press `ctrl+l` first. In the browser, it opens a path field: drag or type the path, then press `enter`. In the destination step, `ctrl+l` clears the field. Press `esc` to leave the path field.

## Paste an image into a coding agent

To paste an image from your workstation's clipboard into a coding agent in the VM:

1. Copy an image on your workstation, for example a screenshot.
2. On the board, move to the VM's tile and press `v`. From the command line, run `sandbar paste-image NAME` instead.
3. sandbar shows *staged image on NAME*.
4. In Claude Code, Codex, OpenCode or Pi in the VM, press `ctrl+v` to attach the image.

The VM holds one image at a time. The next paste replaces it.

Alternatively, run your agent in remote control mode and interact with it via the Desktop app to make copying and pasting images easier.

### Images only, never text

Paste sends images only. sandbar checks that your clipboard holds an image before it reads anything, and never reads clipboard text, so a password you copied can't reach the VM. If the clipboard holds no image, sandbar says *no image on clipboard* and sends nothing. Inside the VM, the paste commands agents use can't serve text either.

sandbar reads the clipboard on the machine where you run `sandbar`, even when the VM runs somewhere else. Only the image is sent.

On a Linux workstation, sandbar reads the clipboard with `xclip`, or `wl-paste` if `xclip` isn't installed, so one of them must be installed. It accepts PNG images only: a clipboard holding only another image type, such as JPEG, counts as no image. On macOS, any image works.

To paste text into a VM, open a shell and paste it there. See [Open a shell](shells.md).

## Related

- [Get your code and data in and out](code-and-data.md): when to use Git and when to copy files.
- [`sandbar paste-image`](../reference/cli.md#sandbar-paste-image-name): the command and its flags.
- [Security model](../background/security-model.md): what crosses between a VM and your workstation.
