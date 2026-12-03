# Review changes in a browser

sandbar has built-in tools to make it easier to review an agent's changes while they're still in the VM, including work it hasn't committed or pushed. You can leave comments for the agent, which can read them and make the changes. This page covers checking an agent's work before it leaves the VM. It covers:

- Opening a review of a checkout.
- Reviewing only part of a branch.
- Finishing a review, and picking it up again later.
- Having the agent draft a review, or apply yours.

The sandbar review workflow runs [self-review](https://github.com/e0ipso/self-review) inside the VM. sandbar starts it, connects your browser to it, and stops it when you finish. Your code stays in the VM: only the diff and your comments travel between the VM and your browser. The page comes from the VM, so treat it as untrusted content. See the [security model](../background/security-model.md).

!!! note "sandbar and self-review"
    The review itself, including the diff, comments and `review.xml`, is self-review's. sandbar adds what it takes to run it in a VM: it starts the review tool in the VM and connects your browser to it, picks where the review starts, opens a review from the board or `sandbar land`, and installs self-review's skills for coding agents in your checkouts. This page covers sandbar's part. For how the review tool itself works, see the [self-review documentation](https://github.com/e0ipso/self-review#readme).

## Before you start

- The VM is running.
- The checkout appears in the *Landing* pane, or in the list `sandbar land NAME` prints. See [Push your work and open a pull request](landing.md).

A review doesn't need a pushed branch, a remote or `gh`. Every VM has the review tool; there's nothing to install.

!!! tip "Ask the agent to start a review"
    You can ask the agent in the VM to start a review for you, for example "open a browser review of your changes". sandbar tells agents how. The agent starts the review tool in the checkout and gives you its URL to open. When you click *Finish Review*, it can read your comments straight away.

    This works for a VM on your machine, where the review's port is forwarded to your workstation. For a VM on another machine or on Proxmox VE, the agent gives you the `sandbar land` command to run on your workstation instead.

## Open a review

On the board, press `l` on the VM's tile to open the *Landing* pane, select the checkout, and press `v`. The row shows *reviewing…*, then the review's URL once it's ready, and your browser opens on it.

You can also open a review from a terminal:

```console
$ sandbar land NAME PATH --review
```

`PATH` is a path from the list `sandbar land NAME` prints. The command keeps the terminal until you finish the review.

By default, the review covers everything the branch has that isn't pushed anywhere, plus uncommitted and untracked files. sandbar picks the starting commit, for example `everything since 6ac1f20b1e77 (2026-09-18, 5 commits, 12 files)`. If it can't find one, it uses where the branch left `main`, `master` or the repository's default branch, and failing that, the review tool's own default.

If you open the review yourself, use the whole URL, including the `#cap=…` at the end: that's the session key the review requires. The page removes it from the address bar after it loads, so to open the review again, use the URL sandbar printed.

The board runs one review at a time. The command line can run several.

## Review part of a branch

To choose what to review, give `git diff` arguments after `--`:

```console
$ sandbar land NAME PATH --review -- HEAD~2
```

| Arguments | What you review |
| --- | --- |
| `-- HEAD~2` | The last two commits and uncommitted work |
| `-- HEAD~2...HEAD` | Only the last two commits |
| `-- --staged` | Only staged changes |

On the board, select the checkout and press `R`. Type the same arguments, such as `HEAD~2...HEAD`, and press `enter`. Arguments are split on spaces, with no quoting. Leave the prompt blank to review the whole branch, as `v` does. Press `esc` to cancel.

Giving a range is also the way past sandbar's refusal to open a review that covers too many files: sandbar doesn't apply that limit to a range you choose.

## Finish a review

Leave your comments in the browser, then click *Finish Review*. The review tool saves them as `review.xml` in the checkout and stops. The command line prints where it saved them:

```text
review written to /home/you/github.com/acme/mysite/review.xml in mysite
```

Closing the browser tab doesn't finish the review or save your comments. You have to click *Finish Review* to save them. `ctrl+c` in the command line stops the review without saving them.

On the board, the review keeps running when you leave the *Landing* pane, so you can open a shell or move to another VM. To cancel it, select the checkout again and press `v` (*cancel review*). Quitting sandbar also stops it.

## Pick up where you left off

When you open a review of a checkout that already has a `review.xml`, sandbar loads its comments and the files you marked as viewed so you can pick up where you left off. Then click *Finish Review* to save the result.

To start over instead, delete the saved review first:

- On the board, select the checkout and press `V` (*clean review*), then confirm.
- From the command line, add `--clean`: `sandbar land NAME PATH --review --clean`.

Both delete `review.xml` and `review.guide.xml`.

If your project's `.self-review.yaml`, or your own `~/.config/self-review/config.yaml`, saves reviews somewhere other than `review.xml`, sandbar doesn't load the saved review or delete it for you.

<a id="the-assistant-skills"></a>

## Use the review skills

The repository sandbar clones when it creates a VM gets three self-review skills for coding agents:

| Skill | What it does |
| --- | --- |
| `self-review-critique` | Drafts review comments for you to check and change |
| `self-review-guide` | Writes `review.guide.xml`, a walkthrough that puts the files in reading order |
| `self-review-apply` | Reads a finished `review.xml` and makes the changes |

A typical loop:

1. In the agent, run `/self-review-critique` to draft a review.
2. Open the review with `v`, and check, change or add to the comments.
3. Click *Finish Review*.
4. In the agent, run `/self-review-apply review.xml`.

The skills live in `.agents/skills/` in the checkout, with links in `.claude/skills/` for Claude Code. A reset updates them in the checkouts it restores. If your repository tracks its own copy of the skills in Git, sandbar leaves it alone.

For a repository you clone yourself, install the skills from the VM's shell:

```console
$ self-review-install-skills ~/github.com/acme/other
```

<a id="none-of-it-shows-up-in-git-status"></a>

### Keeping review files out of commits

`self-review-install-skills` adds `review.xml`, `review.guide.xml` and the skills to your global Git ignore file in the VM, `~/.config/git/ignore` unless you set `core.excludesFile`. It doesn't change your project's `.gitignore`. Files Git already tracks aren't ignored.

<a id="reachability"></a>

## Who can see a review

The review tool listens on `127.0.0.1` in the VM, and sandbar connects your browser to it:

- **A VM on your machine:** Lima forwards the port to `127.0.0.1` on your workstation.
- **A VM on another machine over SSH:** Lima forwards the port to `127.0.0.1` on that machine, and sandbar runs an SSH tunnel from your workstation to it.
- **A VM on Proxmox VE:** sandbar runs an SSH tunnel straight to the VM.

The tunnel and the review tool stop when you finish or cancel the review.

The review tool requires the session key in the review's URL. Anyone else logged in to the machine the port is forwarded to can reach the port, but can't open the review without the key. A VM whose review tool is older than session keys has no key. On a shared machine, reset that VM to get the current review tool before you review.

## If something goes wrong

### The review never opens

On a VM on your machine, the review uses the same port number in the VM and on your workstation. If another program on your workstation already uses that port, the review times out and sandbar names the port. Open the review again: the review tool picks a new port each time.

### Settings the review tool refuses

A project's `.self-review.yaml` can't save reviews outside the checkout, and its `default-diff-args` can't use `--output`, `--ext-diff` or `--textconv`.

## Related

- [Your first pull request](../getting-started/first-pull-request.md): review, apply and push, step by step.
- [Push your work and open a pull request](landing.md): what to do once the review is done.
- [`sandbar land`](../reference/cli.md#sandbar-land-name): every flag.
