# Get your code and data in and out

A sandbar VM has no folder shared with your workstation, so you move things in and out on purpose. That way, an agent that does something you didn't intend can't change files on your workstation. See [why there's no shared folder](#why-theres-no-shared-folder). This page covers how your project gets into a VM and how the agent's work gets back out. In short:

- **Code** goes in by cloning from GitHub or GitLab, and comes out by pushing a branch and opening a pull request.
- **Data**, such as a database dump or a screenshot, goes in and out with the board's *upload* and *download* features.

!!! note "Treat a VM as disposable"
    Plan for any VM to be deleted or reset. Both remove work that exists only in the VM, and a reset keeps only what you choose. Push your code and download data you need, so that a VM holds nothing you can't recreate. Then you can delete a VM whenever something goes wrong with it, without losing anything.

## Why there's no shared folder

The coding agent in a VM runs without asking you before each command. A writable shared folder would let it change files on your workstation, including Git hooks and build scripts that run the next time you work there. Without one, nothing the agent writes reaches your machine unless you move it, and deleting the VM deletes everything the agent produced. See the [Security model](../background/security-model.md).

## Get your code into the VM

Clone your project from its Git host when you create the VM:

1. Create a token that can read the repository, and push to it if the agent should push. Limit it to the repositories the VM needs. See [Give a VM tokens and secrets](secrets.md#github-and-gitlab-tokens).
2. Create the VM with the repository's HTTPS URL in *Repository URL* and the token in *Clone token*. See [Create and manage VMs](manage-vms.md#create-a-vm-on-the-board).

sandbar clones the repository to `~/<host>/<owner>/<repository>` in the VM, for example `~/github.com/acme/mysite`, and saves the token so Git can use it later.

To work on another repository in the same VM, [open a shell](shells.md) and clone it with `git clone`. Clone it to the same kind of path, such as `~/github.com/acme/other`, so the tokens you've saved for `~/github.com/acme` apply to it. The token must be allowed to read that repository too.

## Get your work out of the VM

The standard workflow is to have the agent commit its work on a branch, then push the branch and open a pull request from the board:

1. Press `l` on the VM's tile to open the *Landing* pane.
2. Select the checkout and press `enter` to commit and push it.
3. Press `enter` again to open a draft pull request.

Pushing and opening the pull request are separate steps because they *should* use different credentials. The VM pushes with its own token, and your workstation's `gh` opens the pull request with yours. We recommend giving the VM a token that can push branches but can't open or merge pull requests, and protecting your main branch. The agent can then push its work, but only you decide what becomes a pull request.

Opening the pull request from the board works for GitHub only. For GitLab, push from the *Landing* pane, then open the merge request on GitLab.

The code goes from the VM to your Git host, never through your workstation. See [Push your work and open a pull request](landing.md).

Review the change before it leaves the VM, or in the pull request. To try the change on your workstation, check out the branch there after you've reviewed it. See [Review changes in a browser](review.md), and [Open a web server in your browser](web-servers.md).

## Move data in and out

Use *upload* and *download* for files that aren't code. From the [board](manage-vms.md#the-board):

- Press `u` on a tile to copy a file or folder from your workstation into the VM, for example a database dump or test fixtures.
- Press `g` to copy a file or folder out of the VM, for example a screenshot, a video or a build artifact.
- Press `v` to send the image on your clipboard to the VM, so you can paste it into a coding agent.

See [Copy files and paste images](files.md).

Don't use download to bring code to your workstation. Code you copy out skips the review a pull request gives it, and it can run as soon as you open it in an editor or build it.

## Other ways in and out

sandbar officially supports only the ways above, but a VM is an ordinary Linux machine you can reach over SSH, so other tools work too. For example:

- Add the VM as a Git remote of a repository on your workstation, and push or pull over SSH.
- Copy files with `limactl copy`, for a VM that runs with Lima.
- Copy files with `scp` or `rsync` over SSH.

Remember that code you bring to your workstation this way skips the review a pull request gives it. Copy out only files you've reviewed and trust.

To reach a web server running in the VM from your browser, see [Open a web server in your browser](web-servers.md).

## Related

- [Your first pull request](../getting-started/first-pull-request.md): the clone, review and pull request loop, start to finish.
- [Security model](../background/security-model.md): what a VM can and can't reach.
