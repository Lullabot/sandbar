# Give a VM tokens and secrets

Limiting which tokens an agent can use is one of the main reasons to run it in a sandbar VM. An agent on your workstation can use every credential you can, such as your SSH keys, your `gh` sign-in and your cloud accounts, and act as you with them. That's why you'd review each command an agent runs there. In a VM, the agent has only the tokens you give that VM, so you decide which accounts it can act as, and with what access.

sandbar keeps secrets for each VM on your workstation and copies them into the VM as environment variables. To read more about why, see the [Security model](../background/security-model.md). This page covers giving a VM (and an agent running inside it) the tokens and keys it needs in a secure way. It covers:

- Creating a GitHub or GitLab token that gives an agent only the access it needs.
- Giving the token to a VM.
- Adding other secrets.
- Rotating or removing a secret.

!!! warning "Coding agents can use every token in the VM"
    Coding agents in a VM can do anything its tokens allow. We recommend giving each VM the smallest token that does the job: only the repositories and permissions it needs.

## GitHub and GitLab tokens

A VM needs a token for your Git host to clone a private repository, pull new changes and push the agent's work on a branch. An agent also works better when it can read the repository's issues, pull requests and CI results, with the `gh` and `glab` commands installed in the VM. Without a token, a VM can only clone public repositories, and can't push to any.

Below is our recommended setup. Your exact needs may vary depending on your project's security requirements.

### Create a GitHub token

Create a [fine-grained personal access token](https://github.com/settings/personal-access-tokens/new). We recommend them because they can be limited to specific repositories, grant only the permissions you pick, and expire.

When you create it, choose:

- *Repository access*: only the repositories the VM needs.
- *Expiration*: as short as suits your work. We recommend one month, then [rotating it](#rotate-or-remove-a-secret).
- These permissions:

| Permission | Access | Why |
| --- | --- | --- |
| Contents | Read and write | Clone, pull and push |
| Pull requests | Read | Read pull requests, but not open or merge them |
| Issues | Read | Read issues, but not change or close them |
| Actions | Read and write | Check and start CI runs |
| Workflows | Read and write | Change workflow files |
| Metadata | Read-only | Required; GitHub adds it for you |

If your repositories are on GitHub Enterprise Cloud at `ghe.com`, or on GitHub Enterprise Server on your own domain, create the token on that site instead, for example at `https://acme.ghe.com/settings/personal-access-tokens/new`.

We recommend leaving *Pull requests* and *Issues* read-only, so an agent can't merge its own pull request or close an issue without you. You can open pull requests yourself with [Landing](landing.md), using your workstation's own `gh`.

!!! warning "Protect your main branch"
    A token with *Contents: Read and write* can push to any branch, including `main`. Read-only *Pull requests* stops an agent merging its own pull request, but not pushing straight to `main`. Add a branch protection rule or ruleset to `main`, and every other branch you protect, that requires a pull request before merging.

### Create a GitLab token

Create a fine-grained personal access token in GitLab, under your profile's *Access* > *Personal access tokens*. Grant *Code Download* to clone and pull, and *Code Push* to push. Choose the smallest project or group that holds the repositories the VM needs; a group also covers its projects. See GitLab's [fine-grained token permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_other/).

A legacy personal access token works too, with the `read_repository` and `write_repository` scopes.

### Give the token to a VM

**A new VM:** paste the token into *Clone token* on the *New VM* form, or pass it with `--clone-token-file` from the command line. See [Create and manage VMs](manage-vms.md#create-a-vm-on-the-board).

**An existing VM:** press `e` on the VM's tile, add the token under a scope for the folder its repositories are in, and press `ctrl+s` to save:

```ini
[github.com/acme]
GH_TOKEN=github_pat_...

[gitlab.example.com/platform]
GITLAB_TOKEN=glpat-...

[github.example.com/web]
GH_ENTERPRISE_TOKEN=github_pat_...
```

Either way, sandbar saves the token for the VM and sets up Git to use it, so a shell can clone, pull and push over HTTPS without signing in. The token survives a reset, because it's saved on your workstation.

- **GitHub:** a token you enter when you create the VM is saved as `GH_TOKEN` for the whole VM. Git signs in to GitHub through `gh`, which reads `GH_TOKEN`. A `GH_TOKEN` under a scope, such as `[github.com/acme]`, is used only for repositories in that folder, here `~/github.com/acme/`.
- **GitHub Enterprise Cloud (`ghe.com`):** works like GitHub, with `GH_TOKEN`. If the VM also uses a `github.com` token, put each one under its own scope, such as `[acme.ghe.com/web]`, because `gh` sends a `GH_TOKEN` saved for the whole VM to both sites. In a scope for a `ghe.com` site, sandbar also sets `GH_HOST`, so `gh` works in those repositories.
- **GitHub Enterprise Server (your own domain):** `GH_ENTERPRISE_TOKEN` needs a scope that starts with the server's host name, here `[github.example.com/web]`, and Git uses the token only for that server and folder. When you create the VM, choose GitHub as the *Git service*, or pass `--clone-forge github`; sandbar can't detect it from the URL. A token you enter then gets the repository's parent folder as its scope. sandbar sets `GH_HOST` here too.
- **GitLab:** `GITLAB_TOKEN` needs a scope. Its first part names the GitLab server, and Git uses the token only for that server and folder, here `~/gitlab.example.com/platform/`. A token you enter when you create the VM gets the repository's parent folder as its scope, such as `gitlab.com/acme/tools` for `https://gitlab.com/acme/tools/app`.

To give different repositories different tokens, put each one in a narrower scope, such as `[github.com/acme/mysite]`. For unrelated clients or organizations, we recommend a separate VM for each instead.

### Known limitation: linked worktrees

A linked worktree, made with `git worktree add`, uses the token of its main checkout's folder, not the folder the worktree is in. You can't give one worktree its own, narrower token.

## Add other secrets

The secrets editor holds any `KEY=VALUE` pair, such as an API key:

1. Press `e` on the VM's tile. The VM doesn't need to be running.
2. Add one `KEY=VALUE` per line. Lines before the first `[scope]` line apply to the whole VM. A `[scope]` line starts a section for one folder, relative to the home folder in the VM.
3. Press `ctrl+s` to save, or `esc` to leave without saving.

```ini
OPENAI_API_KEY=sk-...

[github.com/acme/mysite]
STRIPE_TEST_KEY=sk_test_...
```

![The secrets editor for the drupal VM, showing OPENAI_API_KEY for the whole VM and STRIPE_TEST_KEY under [github.com/acme/mysite], with a warning that values are stored unencrypted and the keys ctrl+s save and esc back.](../images/using-sandbar/secrets-editor.png)

Where each secret ends up in the VM:

| Scope | In the VM |
| --- | --- |
| None (the whole VM) | `~/.config/sandbar/secrets.env`, loaded by every shell |
| `github.com/acme/mysite` | `~/github.com/acme/mysite/.env` |

A scope's `.env` file is loaded by [direnv](https://direnv.net/) when your shell enters that folder. Claude Code sessions load it too, in whichever folder they work.

Keys use letters, digits and underscores, and don't start with a digit. A scope is a folder path of letters, digits, `.`, `_` and `-`.

## Rotate or remove a secret

1. Press `e` on the VM's tile.
2. Change or delete the line.
3. Press `ctrl+s`.

If the VM is running, sandbar updates it right away. Otherwise the change applies the next time it starts. When you replace a token, also revoke the old one in GitHub or GitLab.

## Where secrets are stored

sandbar stores secrets in `~/.local/share/sandbar/secrets.json` on your workstation, or under `$XDG_DATA_HOME` if you set it. Only your user can read the file, but it isn't encrypted: anything you put in it is on disk as you typed it.

sandbar copies secrets into the VM without putting them on a command line, so they don't show up in a process list. Deleting a VM deletes its secrets.

Publishing to drupal.org doesn't use this store, and no drupal.org credential goes into a VM. See [Publish to a drupal.org issue fork](../advanced/drupalorg-publishing.md#setup).

## Related

- [Security model](../background/security-model.md): why the VM's token is a security boundary.
- [Files and state](../reference/files-and-state.md#host-paths): the secrets file and its format.
- [Get your code and data in and out](code-and-data.md): how tokens fit with cloning and pushing.
