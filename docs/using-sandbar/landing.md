# Push your work and open a pull request

The *Landing* pane is how you get an agent's work out of a VM: it pushes a branch from the VM and opens a draft pull request from your workstation. This page covers turning work in a VM into a pull request. It covers:

- Seeing which checkouts in a VM hold work that isn't pushed yet.
- Committing and pushing a checkout from the VM.
- Opening a draft pull request.

Landing never copies code to your workstation. The VM pushes to GitHub or GitLab with its own token. Then you open the pull request from your own workstation, using the branch name and other details passed on from the VM.

## Before you start

- **The VM needs push access.** Its token needs write access to the repository, such as *Contents: Read and write* on GitHub. See [Give a VM tokens and secrets](secrets.md#github-and-gitlab-tokens).
- **The VM is running.**
- **To open pull requests directly from the board, the repository must be on GitHub,** and the [GitHub CLI](https://cli.github.com/), `gh`, is installed and signed in on your workstation (`gh auth login`). For GitHub Enterprise, see [GitHub Enterprise](#github-enterprise). Its token (the one on your workstation) needs *Pull requests: Read and write* on a fine-grained token, or the `repo` or `public_repo` scope on a classic one. Without `gh`, sandbar opens GitHub's compare page instead, where you can open the pull request yourself.

## The recommended workflow

We recommend that agents work on branches and that every change reaches your project through a pull request you open and review:

1. Create the VM with a token limited to the repositories it needs.
2. Ask the agent for a change on a new branch.
3. Review the change in your browser while it's still in the VM. See [Review changes in a browser](review.md).
4. Push the branch from the VM, and open the pull request yourself, as described below.
5. Review the pull request, ask the agent for changes, and merge when it's ready.
6. To try the change on your workstation, check out the branch there after you've reviewed it.

```mermaid
graph TD
    subgraph vm [Inside the disposable VM]
        A[Create a VM and clone the project<br>with a token limited to its repositories]
        B[Ask the agent for a change on a branch]
        R[Review the change in your browser]
        C[Push the branch from the Landing pane]
    end
    subgraph gh [On GitHub]
        P[Open the pull request yourself]
        D[Review the pull request]
        F[Merge when ready]
    end
    subgraph ws [On your workstation]
        E[Check out the reviewed branch<br>to test it]
    end
    A --> B
    B --> R
    R -- needs changes --> B
    R -- looks good --> C
    C --> P
    P --> D
    D -- needs changes --> B
    D -- approved --> F
    D -. only if you need<br>to test locally .-> E
    E -.-> F
```

With the [recommended permissions](secrets.md#create-a-github-token), the VM's token can push branches but can't open or merge a pull request. sandbar uses your workstation's `gh`, with your own credentials, to open a pull request. This ensures an agent in the VM can push its work but only you decide what becomes a pull request.

!!! warning "Protect your main branch"
    Protect your main branch so the agent can't push to it directly. See [Protect your main branch](secrets.md#create-a-github-token).

## Open the Landing pane

To start the process of creating a pull request, open the *Landing* pane.

On the board, move to the VM's tile and press `l`. The pane lists the Git checkouts sandbar found in the VM, so if you have several repositories in the same VM, you'll see them all. Each folder gets one row, with each one's branch and what Landing can do with it. The footer names the action `enter` runs for the selected row, for example *commit + push*, *push*, *open draft PR* or *open in browser*.

![The Landing pane for the drupal VM, scanned 2m ago, with four checkouts: mysite on fix-search, never pushed with 2 uncommitted changes; api on add-rate-limit, pushed with no PR; theme on new-header, with PR #12 open as a draft; and docs on main, with nothing to land. The footer shows enter commit + push for the selected mysite row.](../images/using-sandbar/landing-several-checkouts.png)

sandbar scans the VM regularly while you use the board, and the pane's header shows how old the list is, for example *scanned 2m ago*. If you committed or pushed in the VM's shell since then, or the list doesn't match what you expect, press `r` to scan again.

!!! note "Which checkouts Landing finds"
    Landing finds checkouts up to six folders below the home folder in the VM, and their linked worktrees wherever they are. It skips `node_modules`, `.cache`, `.cargo` and `.npm` folders.

## Push a checkout

Select a row that offers *commit + push* or *push*, and press `enter`.

- **commit + push:** the checkout has uncommitted changes. sandbar opens your editor in the VM for `git commit -a`. Save the message, and sandbar commits and pushes the branch. Close the editor without saving and nothing is committed or pushed.
- **push:** the branch has commits that aren't pushed. sandbar pushes it.

Either way, sandbar runs `git push` in the VM with the VM's token, and sets the branch's upstream if it has none. When the push finishes, you're back on the pane.

`git commit -a` commits changes to files Git already tracks. Add new files with `git add` in the VM's shell first.

## Open a draft pull request

After a push, the row reads *pushed · no PR*. Press `enter` to open a draft pull request. sandbar uses your workstation's `gh` to create it against the repository's default branch, with the branch's latest commit message as its title, and shows its number and link.

When the branch already has a pull request, the row shows its number and state, for example *PR #12 (open, draft)*. Press `enter` to open it in your browser.

## What each row means

| Row | What it means | `enter` does |
| --- | --- | --- |
| *never pushed*, *↑3 unpushed*, *2 uncommitted* | Work that exists only in this VM | Commits and pushes it |
| *pushed · no PR* | The branch is pushed and has no pull request | Opens a draft pull request |
| *pushed · PR state unknown* | sandbar couldn't check for a pull request, because `gh` isn't usable or the check failed | Opens a draft pull request, or the compare page |
| *PR #12 (open)* | The branch has a pull request | Opens it in your browser |
| *nothing to land* | The checkout is on its default branch with nothing new | Nothing |
| *local only* | The checkout has no remote to push to | Nothing |
| *pushed on gitlab.com (no landing action)* | The branch is pushed to a Git host other than GitHub, or to a GitHub Enterprise host this VM wasn't [created for](#github-enterprise) | Nothing |
| *publish to drupal.org* | The checkout comes from drupal.org | Publishes its commits to an issue fork |

A *local only* row still names uncommitted or unpushed work, for example *local only · 2 uncommitted*. That work is lost if you delete the VM.

*diverged from its pushed copy* means the branch no longer matches what you pushed, usually after a rebase, but every commit on it is pushed somewhere. Landing never force pushes, so its push fails. If you want to replace the pushed branch, run `git push --force-with-lease` in the VM's shell.

## Use the command line

You can also use Landing from a terminal with `sandbar land`. It lists checkouts and opens a pull request or the branch's page, but it can't commit or push; use the board for that.

```console
$ sandbar land NAME
$ sandbar land NAME PATH --pr
$ sandbar land NAME PATH --web
```

- With no `PATH`, it lists every checkout with its branch, push state and pull request.
- `--pr` opens a draft pull request for a pushed branch, with your workstation's `gh`. Without `gh`, it prints the compare page's URL and, in a terminal, offers to open it. In a script, it exits with an error and prints the URL.
- `--web` opens the branch's page on GitHub, which shows its pull request if it has one. It doesn't use `gh`.

`PATH` is a path from the list. For details on every flag, see [`sandbar land`](../reference/cli.md#sandbar-land-name).

## GitHub Enterprise

Landing opens and shows pull requests on GitHub Enterprise, at `ghe.com` or on your own domain. Sign in to the host on your workstation first:

```console
$ gh auth login --hostname acme.ghe.com
```

If `GH_TOKEN` is set in the terminal you start `sandbar` from, `gh` uses it for `ghe.com` too, instead of that sign-in. `GH_ENTERPRISE_TOKEN` does the same for a server on your own domain.

This works only for the host in the *Repository URL* you created the VM with. Checkouts from any other GitHub Enterprise host read *no landing action*, including when you created the VM without a repository and cloned one later. An agent in the VM can change a checkout's remote, and `gh` would send your workstation's token to the host it names. The repository URL is saved on your side, where the agent can't change it.

## GitLab and drupal.org

Opening and showing pull requests works for GitHub only. For GitLab, *commit + push* and *push* work, using the VM's scoped `GITLAB_TOKEN`; open the merge request on GitLab yourself.

A checkout cloned from drupal.org can't push, because no drupal.org credential goes into a VM. Its row offers *publish to drupal.org* instead, when your workstation has a drupal.org token. See [Publish to a drupal.org issue fork](../advanced/drupalorg-publishing.md).

## If something goes wrong

### Landing says `gh` isn't usable

The pane's header says what's wrong:

- *gh: not installed*: install the [GitHub CLI](https://cli.github.com/) on your workstation.
- *gh: not signed in to acme.ghe.com*: run the `gh auth login --hostname` command it shows.
- *gh: not authenticated*: run `gh auth login`, or set `GH_TOKEN` in the terminal you start `sandbar` from.
- *gh: 1Password did not authorize*: unlock 1Password and open the pane again.

sandbar runs `gh` directly, never through a shell, because branch names come from the VM and must never reach a shell. So it can't see a token that only a shell alias or function provides. If `gh` works at your prompt but sandbar says *not authenticated*, that's the likely cause: sign in with `gh auth login` or set `GH_TOKEN`.

### The 1Password shell plugin

sandbar supports the [1Password `gh` shell plugin](https://developer.1password.com/docs/cli/shell-plugins/github/) with no setup. If `~/.config/op/plugins.sh` exists and `op` is installed, sandbar runs `gh` through `op plugin run`, so the token comes from your vault.

- If `GH_TOKEN` or `GITHUB_TOKEN` is set, sandbar uses plain `gh` and ignores the plugin.
- The first Landing action in a while may need 1Password to authorize. sandbar can't show a prompt in the terminal for it, so unlock 1Password first.

### The push fails

If the commit or push fails, the board's messages say *commit/push on PATH did not complete*. To see Git's error, run `git push` in the VM's shell. Check that the VM's token can push to the repository and hasn't expired; see [Rotate or remove a secret](secrets.md#rotate-or-remove-a-secret). If a branch protection rule blocks the push, push to another branch.

## Related

- [Your first pull request](../getting-started/first-pull-request.md): the whole loop, step by step.
- [Review changes in a browser](review.md): review a checkout before you push it.
- [Security model](../background/security-model.md#landing-the-audited-counterpart-to-the-no-host-mount-boundary): why the VM pushes and your workstation opens the pull request.
