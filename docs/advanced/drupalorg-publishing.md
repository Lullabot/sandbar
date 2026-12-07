# Publish to a drupal.org issue fork

If you work on a drupal.org issue in a sandbar VM, the VM can't push your commits the way it does when you [land a branch on GitHub or GitLab](../using-sandbar/landing.md). A drupal.org personal access token (PAT) is account-wide, and a working Drupal contributor's account may have push access to modules that run on tens of thousands of sites, so for security reasons no drupal.org credential goes in a VM an agent controls. Instead, you publish from your workstation: sandbar reads the commits in the VM and sends them to the issue fork, with a PAT that never leaves your machine. See the [Security model](../background/security-model.md#publishing-to-drupalorg-agent-decides-what-host-decides-where) for the full reasoning.

This page has two parts. The first takes you from setup to a merge request. The second, [How publishing works](#how-publishing-works), explains the details.

## The workflow at a glance

If you know the usual drupal.org workflow, most of this will look familiar. The difference is that the VM never pushes. sandbar passes your commits through your workstation and publishes them from there instead:

1. Save a drupal.org token on your workstation. See [Set up a drupal.org token](#set-up-a-drupalorg-token).
2. On drupal.org, create the issue fork, as you normally would.
3. Create a VM that clones the issue fork. See [Get the issue fork into a VM](#get-the-issue-fork-into-a-vm).
4. Work with your agent in the VM, and commit as usual.
5. Rebase onto the project's branch and tidy your commits. See [Prepare your branch](#prepare-your-branch).
6. Publish from the *Landing* pane or with `sandbar publish`. sandbar shows you every commit and file it's about to send, and you accept. See [Publish](#publish).
7. sandbar writes your commits to the issue fork from your workstation, and opens a merge request (or reuses the open one).
8. Review the merge request on drupal.org, as you normally would. For more changes, commit in the VM and publish again.

What moves where:

```mermaid
graph TD
    subgraph dorg [On drupal.org]
        F["Issue fork<br>issue/mymodule-3456789"]
        M["Merge request from the fork<br>to project/mymodule"]
    end
    subgraph vm [Inside the VM, with no drupal.org credential]
        C["Checkout of the issue fork"]
        W["Your agent's commits"]
    end
    subgraph ws [On your workstation]
        T["Your drupal.org token"]
        P["Publish: you read every<br>commit and accept"]
    end
    F -->|"anonymous git clone"| C
    C --> W
    W -->|"sandbar reads the commits"| P
    T --> P
    P -->|"writes each commit,<br>with your token"| F
    F -->|"sandbar opens or<br>reuses it"| M
    F -.->|"fetched back into<br>the VM afterwards"| C
```

The only thing that crosses from the VM to your workstation is the commits themselves, as an inert list of messages and file changes. Your token never goes the other way. That matters because an agent can go wrong, or be tricked by something it reads. Without your token, it can't push to any of the modules your account can reach. The worst it can do is hand you commits, and you can see and review every one, before anything is published.

<a id="setup"></a>

## Set up a drupal.org token

Publishing needs a drupal.org account PAT on your workstation, at:

```
${XDG_CONFIG_HOME:-~/.config}/sandbar/drupalorg.token
```

Create the file yourself, with the token as its only content, and make sure it's mode `0600`. sandbar never writes it.

```console
$ mkdir -p ~/.config/sandbar
$ vi ~/.config/sandbar/drupalorg.token   # paste your token, save
$ chmod 600 ~/.config/sandbar/drupalorg.token
```

sandbar refuses to read the token file if it's readable by group or other. If the file doesn't exist, it refuses to publish at all, before touching the VM, the checkout or drupal.org. See [Files and state](../reference/files-and-state.md#host-paths) for why this path is fixed, not something you configure.

The token must be a real drupal.org account PAT, created the same way you'd create one for pushing from your own machine. sandbar doesn't issue you a narrower one, and can't easily, for the reasons in [Why publication is host-side](../background/security-model.md#why-publication-is-host-side).

## Get the issue fork into a VM

Publishing writes to the issue's fork on drupal.org, so the fork has to exist before you publish, and the VM works best with a clone of it. The examples below use a module named `mymodule` and issue 3456789.

### Create the issue fork on drupal.org

On the issue's page, click *Create issue fork*. This needs a drupal.org account (cloning the fork doesn't). If someone else already created the fork, click *Get push access* instead, so the account your token belongs to can write to it.

Without a fork, publishing stops before writing anything.

### Create a VM that clones the fork

Create a VM with the fork's HTTPS URL in *Repository URL*. See [Create a VM on the board](../using-sandbar/manage-vms.md#create-a-vm-on-the-board) for the other fields.

| You're working on | Repository URL | sandbar clones it to |
| --- | --- | --- |
| An issue | `https://git.drupalcode.org/issue/mymodule-3456789.git` | `~/git.drupalcode.org/issue/mymodule-3456789` |
| The module (create the issue fork before you publish) | `https://git.drupalcode.org/project/mymodule.git` | `~/git.drupalcode.org/project/mymodule` |

Leave *Git service* on *Auto* and *Clone token* empty. drupal.org repositories are public, so the VM clones them anonymously.

From the command line:

```console
$ sandbar create --name mymodule \
    --clone-url https://git.drupalcode.org/issue/mymodule-3456789.git \
    --with-claude
```

We recommend cloning the issue fork rather than the project, because publishing reads the issue number from the checkout's remote. With a clone of the project, you give the issue number every time you publish. See [Where the issue number comes from](#where-the-issue-number-comes-from).

Clone it when you create the VM, not later in a shell. sandbar records the URL, and warns you if a publish is headed for a different module.

### Choose the branch to work on

sandbar checks out the repository's default branch, such as `2.x`. Whichever branch you work on in the VM, publishing writes to the fork's `mymodule-3456789` branch.

- If that branch doesn't have any commits yet, work on the branch sandbar checked out.
- If it already has commits, for example from another contributor, switch to it before you start, so your work builds on theirs:

    ```console
    $ cd ~/git.drupalcode.org/issue/mymodule-3456789
    $ git switch mymodule-3456789
    ```

Publishing needs a branch that tracks a branch on drupal.org, so it knows which commits are yours. Both of these do. A new branch you make with `git switch -c`, though, has nothing on drupal.org to compare against, so publishing refuses it.

<a id="rebase-onto-the-base-branch-dont-merge-it-in"></a>
<a id="replay-not-squash-your-local-history-is-what-lands"></a>

## Prepare your branch

**Rebase onto the base branch. Don't merge it in.** Before your first publish, update an issue branch by rebasing onto the canonical project's base branch. Replace `<module>` and `2.x` below with your project and its base branch:

```console
$ git fetch https://git.drupalcode.org/project/<module>.git 2.x
$ git rebase FETCH_HEAD
```

Tidy your commits before you publish too, for example with `git rebase -i`. Each commit is published as it is, so your local history is what shows up on drupal.org. Once you've published, keep that history and only add new commits. See [Which commits get published](#which-commits-get-published) for why.

## Publish

**From the board:** move to a running VM and press `l` to open the *Landing* pane. Any checkout on a drupal.org remote, `git.drupalcode.org` over HTTPS or `git.drupal.org` over SSH, offers *publish to drupal.org* (`enter` or `o`) once a workstation PAT is on file. Without one, the row says *on drupal.org · no PAT on file, publish disabled*. See [Set up a drupal.org token](#set-up-a-drupalorg-token).

**From the command line:** run `sandbar publish NAME PATH [ISSUE]`. Use it for scripting, or when you want to read a longer confirmation than the *Landing* pane can show at once. See [`sandbar publish`](../reference/cli.md#sandbar-publish-name-path-issue).

Either way, sandbar shows you a confirmation before it writes anything: the destination fork and branch, the merge request's title, then every commit, with every file it touches. Check that the destination is the issue you mean (see [Where the issue number comes from](#where-the-issue-number-comes-from)), then accept. Declining publishes nothing.

When it's done, sandbar reports one line per commit, followed by the merge request's URL.

<a id="update-your-checkout-after-a-publish"></a>

## After you publish

Publishing gives your commits new SHAs on the fork, so afterwards sandbar fetches the fork branch in the VM and offers to reset your checkout onto the published commits. Say yes. The content is identical, and it keeps a later `git pull` from piling up duplicate commits. sandbar only offers when you have no uncommitted changes to tracked files and the content matches. See [Why your checkout needs updating](#why-your-checkout-needs-updating).

For more changes, commit in the VM and publish again. Don't rewrite commits you've already published. See [Repair published history](#repair-published-history).

## How publishing works

You don't need this section to publish. It explains what sandbar does at each step, and why.

<a id="what-actually-gets-published-and-how"></a>

### What a publish does

For a checkout `PATH`, publication:

1. Reads the checkout's origin remote and upstream branch to identify the module and issue. See [Where the issue number comes from](#where-the-issue-number-comes-from).
2. Looks up the issue fork (`issue/<module>-<nid>`) anonymously on drupal.org. The fork's `forked_from_project` identifies the canonical parent project, such as `project/<module>`. By default, sandbar refuses to write outside the `issue/` namespace. The command-line flag `--allow-outside-issue-namespace` overrides that restriction.
3. Collects local commits, oldest first, leaving out commits already in the checkout's upstream branch or the canonical project's base branch. The collected data contains commit messages, authors and file changes, including their content. If the range contains a merge commit, sandbar names it and stops without publishing anything. See [Which commits get published](#which-commits-get-published).
4. Shows you a confirmation: the destination and branch, the merge request's target and title, then every commit in order, with its message, its author, and every file it touches, with the resulting content in full. Large files are cut short with a marked count, never silently summarized. See [How the merge request is titled](#how-the-merge-request-is-titled). When the module differs from the drupal.org project the VM was created for, the confirmation also shows a warning. See [Where the issue number comes from](#where-the-issue-number-comes-from). Nothing before this point writes anything, in the VM or on drupal.org.
5. Waits for an explicit yes. On the command line, that's a `y`/`N` prompt, or `--yes` after you've reviewed the printed confirmation yourself, never an environment variable. Without a terminal on `stdin` and without `--yes`, it refuses instead of guessing. `--yes` requires an explicit `ISSUE`. In the *Landing* pane it's the `[y] yes [n] cancel` prompt, which can't be skipped. Declining publishes nothing.
6. Replays each commit as its own API call onto the fork, then opens a merge request against the canonical parent, or reuses one that's already open for that branch.
7. Brings your checkout in line with what just landed. See [Why your checkout needs updating](#why-your-checkout-needs-updating).
8. Reports what happened: one line per commit, in order, naming its status (`landed`, `already-present`, `failed` or `not-attempted`) and its SHA on the fork where it has one, followed by the merge request's URL and any warnings.

!!! note "Commits published this way are not GPG-signed"
    `git push` can carry a GPG-signed commit end to end. Publishing through the content API can't. A commit created this way isn't signed, whether or not your usual Git setup signs commits. The commit's author is whatever the VM recorded. Its committer on drupal.org is always the owner of the PAT that published it, not you or the agent that wrote the code. If your contribution workflow depends on signed commits landing on a fork, this doesn't provide that. Pushing over Git yourself is the only way to get a signed commit onto drupal.org.

!!! note "This is a human-initiated action"
    drupal.org's PAT policy permits automation "of an individual action a user could already perform". A single person, confirming a single publish, using their own credential, is that. It isn't a standing, unattended integration. Nothing in sandbar runs a publish without the confirmation step above, and the token is never used for anything but the one authenticated call a confirmed publish makes. That's sandbar's own reading of the policy, so you can judge it against your own drupal.org account's standing. **The Drupal Association hasn't been formally consulted** about this tool, and this isn't a claim that they've endorsed it.

### Where the issue number comes from

The usual way to work on a drupal.org issue is to clone its issue fork, so the checkout's `origin` is already `issue/<module>-<nid>`, which names both the module and the issue. Publication reads the number from that remote, and neither the board nor the command line asks you for it:

- **The *Landing* pane** resolves the remote first and goes straight to the confirmation. The issue prompt appears only if the remote can't answer.
- **`sandbar publish NAME PATH`** takes no `ISSUE` argument in this case, and prints the number it derived (`issue 3619578, read from this checkout's remote`) above the confirmation.

You're asked only when the checkout was cloned from the canonical `project/<module>` repository instead. That remote names no issue, so there's nothing to derive:

- **The *Landing* pane** shows its issue prompt. A bare number, a `#`-prefixed one and a pasted drupal.org issue URL are all accepted.
- **`sandbar publish`** needs the `ISSUE` argument, and says so rather than guessing.

!!! warning "Read the destination before you accept"
    The remote is read inside the VM, and anything running there can change it. So the module, and the issue when you don't give one, come from a source the agent controls. The confirmation is your control over where the commits go. If the destination isn't the one you want, decline. On the command line, run it again with an explicit `ISSUE`. In the *Landing* pane, the prompt is filled in with the derived number whenever the flow returns to it, so you can edit it there.

The confirmation adds a warning line when the destination's module differs from the drupal.org project the VM was created for:

```
Warning: this VM was created for project/mymodule, but this destination's module, other_module, comes from the checkout's remote. Decline unless you meant to publish to other_module.
```

A VM can hold checkouts of other modules that you cloned later, so a warning isn't always a problem, and no warning isn't proof of the right destination. A VM created without a drupal.org project URL never shows it.

`sandbar publish --yes` requires an explicit `ISSUE`. With `--yes`, nobody reads the confirmation, so the issue must come from you and not from the remote. The fork is then `issue/<module>-<ISSUE>`, and a changed remote can only name a fork for the issue you typed.

### How the merge request is titled

A merge request is titled after its issue, following drupal.org's own convention:

```
Issue #3619578: Fix very slow Overview page loads
```

The title is read from the issue on drupal.org, with an anonymous lookup of a public page on the same host you filed the issue on. It's never taken from the commits. That way an agent's text in the VM can't become the headline of a permanent, public proposal, and the title doesn't change between a first publish and a resumed one.

If drupal.org can't confirm a title, the merge request falls back to the branch name (`dubbot-3619578`). That happens when:

- The lookup fails or times out, because drupal.org is down or slow, or its edge refuses the request.
- The node isn't an issue.
- The issue belongs to a different project than the one you're publishing to. A wrong title is worse than a short one.

None of these fails the publish. Whichever title you get is printed in the confirmation before you accept it.

### Which commits get published

sandbar publishes through an API that creates commits from file changes and can't represent a merge commit's second parent. If the commits to publish include a merge, sandbar names it and stops before writing anything.

To select your work, sandbar leaves out commits already in the checkout's upstream branch and the canonical project's base branch. This keeps upstream commits introduced by a rebase out of your publication. It reads the base branch from `project/<module>`, because the issue fork's copy may be out of date.

The guest must have the canonical base branch's latest commit locally. The fetch in [Prepare your branch](#prepare-your-branch) supplies it. If it's missing, publication stops and explains why. sandbar doesn't fetch it while it collects your commits.

A publish doesn't squash your work into one commit, and doesn't push a ref the way `git push` would. It replays each local commit as its own write to drupal.org's content API, in the order you made them. Whatever your local history looks like, one commit per fix or a handful of work-in-progress commits, is exactly what shows up on the fork and in the merge request. Nothing tidies it for you. If you want a tidier history on drupal.org, tidy it in the VM before you publish, for example with `git rebase -i`, as you would before any other push.

Once you've published, keep that history and add new commits. Rebasing published commits can stop publication from resuming correctly. See [Repair published history](#repair-published-history).

<a id="your-checkout-after-a-publish"></a>

### Why your checkout needs updating

Because publication replays commits instead of pushing them, every commit that lands is a new commit object, with a new SHA, a new committer (the owner of the PAT) and a new timestamp. Your checkout still holds the originals. So after a successful publish, your local branch and the fork hold the same content under different commits, with no commits in common.

That's expected, and resuming a publish copes with it, because it matches commits by message and author, never by SHA. But your checkout doesn't know. Left alone, `git log origin/<branch>` shows a stale picture, and a later `git pull` merges the two histories into a pile of duplicated commits.

So after every successful publish, sandbar fetches the fork branch in the VM and tells you where you stand:

```
this checkout and the fork hold the same content under different commits
(3 local, 3 published) — publication replays commits rather than pushing
them, so the SHAs differ
  published: 891e13e…
  local:     9c2d5f2…
```

The fetch only reads. It moves no branch and touches no file, so it happens without asking. Afterwards, `git diff HEAD FETCH_HEAD` and `git log origin/<branch>` show what is public.

#### Adopt the published commits

sandbar offers to reset your branch onto the published commits when all three of these are true:

- Your history and the fork's differ.
- Their content is identical.
- Your working tree is clean.

The offer looks like this:

```
Reset this checkout onto the published commits? [y/N]
```

On the board this is the usual `[y] yes  [n] cancel` confirmation, on whichever screen the finished publish left you: the run's progress screen, the board or the *Landing* pane. Saying yes runs `git reset --hard` onto the fetched commits, so your checkout matches what is public. Nothing is lost: the content is identical, and the only things discarded are local commit objects whose changes are already public under other SHAs.

Say no and nothing happens. This is a separate decision from the publish: `--yes` confirms the publish, never the reset. Without a terminal, `sandbar publish` prints the reset command instead of running it.

The offer is withheld, with the reason printed, when:

- **You have uncommitted changes to tracked files.** Publication carries committed work only, so the uncommitted rest was left behind on purpose, and a reset would destroy it. Commit or stash it, then publish again.
- **The content differs.** You have real local changes the fork doesn't, and a reset would discard them.

Untracked files don't withhold the offer. In a VM that runs agents, untracked scratch files are normal. They also can't be harmed: the offer is only made when the fork's tree is identical to yours, and an untracked file is in neither tree, so the reset has nothing to collide with. They're counted in the summary and left where they are.

The reset checks both conditions again inside the VM, immediately before it acts, because agent code in the VM can write files at any moment. If anything changed while you were deciding, the reset refuses.

This only ever moves your checkout onto the fork. The fork branch can only grow (see [Repair published history](#repair-published-history)), so nothing here rewrites drupal.org to match you.

<a id="five-things-youll-otherwise-learn-the-hard-way"></a>
<a id="publication-limits-and-recovery"></a>

## If something goes wrong

<a id="a-failure-partway-leaves-earlier-commits-public-and-there-is-no-rollback"></a>

### A publish fails partway

Because each commit is its own API call, a replay of five commits where the third fails leaves the first two already public on the fork, and you can't revoke them. There's no rollback. The report always names exactly what landed, what failed and why, and what was never attempted.

To recover, run the publish again. Don't fix up the fork by hand. `sandbar publish`, or the *Landing* row, resumes automatically: it reads what's already on the branch, recognizes the commits that already landed, and sends only the rest. That works whether the failure was temporary, such as a dropped connection or a rate limit, or you fixed something in the VM first.

<a id="there-is-no-force-push-the-fork-branch-only-ever-grows"></a>

### Repair published history

`sandbar publish` never pushes a ref. Every commit goes through drupal.org's content API, which can only add a commit to the end of a branch. There's no non-fast-forward update, no rewind and no branch deletion. Nothing sandbar does can rewrite or remove something already published. That's deliberate. One `y` authorizes the writes in front of it, and a force push would let a single approval destroy public history an earlier approval created.

So rewriting local history after you've published isn't supported. It goes wrong in two ways, depending on what you rewrote:

- **You change a commit's content but keep its message and author.** Resuming recognizes it as already landed, so your change isn't published. It's reported as a skipped commit, so you can see it in the output, but the fork's copy now differs from yours, and nothing will reconcile them.
- **You change a commit message, or reorder, drop or insert a commit.** The match against the branch breaks, and the replay sends commits the fork already has again. It can't rewrite them, so you get some mix of duplicate commits on top and failures partway: a create for a path that now exists is rejected, and an update whose recorded parent has moved comes back as *"the fork moved underneath this publish; re-derive the change set and retry"*.

Once commits are public on the fork, treat that history as fixed and add to it.

If published history must change, for example to remove an unrelated commit before resuming a publish, repair it outside sandbar. Two options:

- **Force-push from your workstation**, with your own Git and credentials. After checking which commit should be the branch's new tip, move the branch back to it:

    ```console
    $ git push --force <fork-remote> <good-sha>:refs/heads/<module>-<nid>
    ```

    This rewrites the branch and keeps the existing merge request and its discussion.

- **Delete the fork branch in drupal.org's web interface and publish again.** sandbar recreates `<module>-<nid>` from the canonical project's base branch and replays your local change set. Deleting the source branch closes the old merge request. The next publish opens a new one, and the review discussion stays on the old one.

<a id="sand-publish-refuses-a-branch-it-cannot-line-up-with"></a>

### Publication can't resume

To resume, sandbar matches the first commits in your change set against the most recent commits on the fork branch. If it finds commits you published before but can't match that sequence at the branch tip, it stops before writing. For example, an unrelated commit added after your last publish can produce:

> the fork branch's newest commit ("…") is not part of this change set, but 3 of its commits are already on the branch.

Repair the fork with one of the options in [Repair published history](#repair-published-history). This refusal writes nothing, so the failed attempt needs no cleanup.

## Related

- [Push your work and open a pull request](../using-sandbar/landing.md): the *Landing* pane.
- [`sandbar publish`](../reference/cli.md#sandbar-publish-name-path-issue): every flag.
- [Security model](../background/security-model.md#publishing-to-drupalorg-agent-decides-what-host-decides-where): why no drupal.org credential enters a VM.
