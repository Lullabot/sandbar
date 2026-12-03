# Prepare a Drupal project for sandbar

This page is for whoever looks after a Drupal site's repository. When you set up a project for sandbar, keep two goals in mind: anyone can go from a new VM to a working site, and the VM holds nothing an agent shouldn't have.

The examples assume a Composer-based Drupal site that uses DDEV, like the [quickstart](../getting-started/quickstart.md). If your project isn't Drupal, the checklist still applies, but the details differ.

## Checklist

A sandbar VM starts with only what's in the repository, the tokens you give it and the files you upload. The checklist covers what most Drupal projects need. Add anything specific to yours.

A coding agent running inside sandbar can run commands without asking you first, for example Claude Code in bypass permissions mode. See [Choose a permission mode](../getting-started/coding-agents.md#choose-a-permission-mode). The VM is what limits the agent. It can read and change anything in the VM, and use every token and secret you give it, but it can't change files on your workstation. So a project is ready when the VM holds nothing you'd mind the agent reading or using, nothing in it holds credentials for production, and the agent's changes can't reach `main` unless a human merges a pull request.

**In the repository:**

- [ ] No credentials in the code, exported configuration or Git history, and any credential ever committed has been rotated. See [Find and remove secrets](#find-and-remove-secrets).
- [ ] `.gitignore` covers `.env` files, `settings.local.php`, `auth.json`, keys and certificates, database dumps and backups. A small sanitized development snapshot you've checked can be the one committed exception.
- [ ] `main`, and every other branch you protect, requires a pull request before merging. Set this up in GitHub or GitLab. See [Protect your main branch](secrets.md#create-a-github-token).
- [ ] CI secrets that can deploy or reach production are environment secrets that need a reviewer's approval. Anyone who can push to a GitHub repository can read its repository secrets, by pushing a workflow.
- [ ] Drush aliases and DDEV provider settings in the repository can't reach production from a VM.
- [ ] A sanitized database dump is available, with no live credentials in its configuration or state, and the repository says how to get it and import it. See [Provide a sanitized database and files](#provide-a-sanitized-database-and-files).
- [ ] In DDEV, the site can't send real email or call live third-party services. See [Stop the site reaching live services](#stop-the-site-reaching-live-services).
- [ ] The site starts in a fresh VM by following the repository's setup steps. See [Make the site start in a fresh VM](#make-the-site-start-in-a-fresh-vm).
- [ ] Private Composer packages install with a token the developer adds as a secret. See [Let private packages install](#let-private-packages-install).
- [ ] `AGENTS.md`, and a `CLAUDE.md` that imports it, say how to install, run and test the site. See [Tell agents how to work on the site](#tell-agents-how-to-work-on-the-site).

**For each VM:**

- [ ] The Git token is limited to the repositories the VM needs, with read-only *Pull requests* and *Issues*, and it expires. See [Create a GitHub token](secrets.md#create-a-github-token).
- [ ] Every secret is a test or sandbox key, not a production one.
- [ ] No hosting provider CLI is signed in, and no token for one is set: Pantheon's `terminus`, Acquia's `acli`, Platform.sh's `platform` or Upsun's `upsun`. That includes tokens in DDEV's global configuration for `ddev pull`. Upload a sanitized dump instead.
- [ ] Nothing else in the VM holds credentials for production: no SSH key to a server, and no production database access.

To check the list, create a VM from the repository and set the site up by following only what the repository says.

## Find and remove secrets

Scan the whole history with [gitleaks](https://github.com/gitleaks/gitleaks) or [TruffleHog](https://github.com/trufflesecurity/trufflehog), on your workstation, and search the places below.

```console
$ gitleaks git -v
$ grep -rniE 'pass(word)?|secret|api_?key|token|private_key' config/ web/sites/
```

| Where | How to fix it |
| --- | --- |
| `settings.php` and other `settings.*.php` files | Move the value to `settings.local.php`, and add that file to `.gitignore`, or read it with `getenv()`. Drupal's default `settings.php` includes `settings.local.php` in lines you uncomment. |
| `config/sync` and config split folders | Blank the value and export again. Set the real value in `settings.local.php` with a `$config` override, or store it with the [Key](https://www.drupal.org/project/key) module's file or environment provider. |
| The database's active configuration and state | Blank the value on the copy you dump, for example with `drush config:set`. A `$config` override hides a value but doesn't remove it. |
| Key module keys that use the configuration provider | Switch them to the file or environment provider. |
| `drush/sites/*.site.yml`, `.ddev/providers/`, `.ddev/.env*` | Remove production aliases, provider settings and tokens. |
| CI repository and organization secrets | Move deploy keys and hosting tokens to environment secrets with required reviewers. |

A credential that was ever committed or pushed is exposed. Rotate it first. Removing it from history with `git filter-repo` doesn't reach other clones or forks.

!!! warning "Scoped secrets replace the folder's `.env` file"
    sandbar writes a scope's secrets to a `.env` file in that scope's folder, replacing the file each time. A scope that names the checkout itself, such as `[github.com/acme/mysite]`, replaces the project's own `.env`, which Git will offer to commit if the project tracks it.

    In a checkout with its own `.env` file, put the VM's secrets in the section for the whole VM, before the first `[scope]` line. direnv loads only the nearest `.env` file, so secrets scoped to a parent folder don't load inside that checkout.

### Check the database copy

Drupal stores configuration in the database as serialized PHP, which gitleaks doesn't recognize. Export it as YAML and scan that instead. This won't catch everything, but it's a good first pass:

```console
$ drush config:export --destination=/tmp/config-check
$ gitleaks dir /tmp/config-check -v
$ grep -rniE 'pass(word)?|secret|api_?key|token|private_key' /tmp/config-check
```

## Provide a sanitized database and files

Document where and how to get a sanitized database and files, so everyone on the team can find them. This might be a small sanitized snapshot committed to the repository, checked with the steps below before every commit, or a script that runs on a workstation to download and sanitize the data.

Make the dump outside the VM, from a copy of the production database, never from production itself. Don't use `ddev pull` or a hosting provider's CLI in the VM to get the database.

1. Run `drush sql:sanitize`. Extend it for your project to remove other personal data it doesn't handle, such as order details or custom tables. See [Drush's `sql:sanitize` documentation](https://www.drush.org/latest/commands/sql_sanitize/).
2. Find and blank any credentials in configuration and state. See [Check the database copy](#check-the-database-copy).
3. Dump it:

    ```console
    $ drush sql:dump --structure-tables-list='cache,cache_*,history,search_*,sessions,watchdog' | gzip > mysite.sql.gz
    ```

For uploaded files in `sites/default/files`, provide an archive of them or a smaller sample. Or use the [Stage File Proxy](https://www.drupal.org/project/stage_file_proxy) module, which downloads public files from the live site as pages ask for them, with no credentials. It doesn't handle private files. We recommend it over copying the files directory. See our [decision record on Stage File Proxy](https://architecture.lullabot.com/adr/20210729-stage-file-proxy/).

Developers upload the dump and files with `u` on the board, into the project's folder by default, so add `*.sql`, `*.sql.gz` and your files archive's name to `.gitignore`. If you commit a snapshot, add an exception for its path, such as `!db/dev-snapshot.sql.gz`. Document how to import them, for example `ddev import-db --file=mysite.sql.gz` and `ddev import-files --source=files.tar.gz`. See [Copy files and paste images](files.md#upload-a-file-or-folder).

## Stop the site reaching live services

List the external services the site uses, and make sure that in the VM each one is turned off or points at a sandbox or test environment.

[DDEV's Mailpit](https://docs.ddev.com/en/stable/users/usage/developer-tools/#email-capture-and-review-mailpit) catches mail PHP sends, but not mail the site sends through SMTP or a mail service like SendGrid. Commit a settings file, such as `settings.development.php`, that `settings.php` includes only in DDEV:

```php
if (getenv('IS_DDEV_PROJECT') == 'true') {
  include __DIR__ . '/settings.development.php';
}
```

We recommend settings files rather than config splits for environment overrides, and `IS_DDEV_PROJECT` to detect DDEV. See our decision records on [environment settings files](https://architecture.lullabot.com/adr/20211026-use-settings-not-splits/) and [Environment Indicator](https://architecture.lullabot.com/adr/20210609-environment-indicator/).

In it:

- Send mail to Mailpit, change the mail system with a `$config['system.mail']` override, or reroute mail with the [Reroute Email](https://www.drupal.org/project/reroute_email) module.
- Put payment gateways in test mode.
- Point search, CRM, analytics and webhook integrations at sandbox endpoints, or turn them off.

Check what cron and queue workers do, since they run without anyone visiting a page.

## Make the site start in a fresh VM

Clear steps for getting a local copy of the site running help any project, not just sandbar. Make sure your project documents them, and that they work in a VM. Composer and Drush aren't installed in the VM, so run them in DDEV's containers: `ddev composer`, `ddev drush`. See [Available tools](../reference/vm-tools.md).

Keep in mind:

- Commit `.ddev/config.yaml`, `composer.json` and `composer.lock`.
- Keep absolute paths, your user name and other workstation-specific settings out of committed files.
- Write down the setup steps in order, or even better commit a script that runs them. For example:

```console
$ ddev start
$ ddev composer install
$ ddev import-db --file=mysite.sql.gz
$ ddev import-files --source=files.tar.gz
$ ddev drush deploy
$ ddev drush uli
```

We recommend blocking user 1 in production. See our [decision record on user 1](https://architecture.lullabot.com/adr/20211026-one-time-login-first-drupal-user-account/). If you do, unblock it in the setup steps with `ddev drush user:unblock`, or `drush uli` can't log you in.

!!! tip "Drainpipe"
    This might be a good time to check out [Drainpipe](https://github.com/Lullabot/drainpipe), if your project doesn't use it already. It's a Composer package that gives a Drupal project a working set of build, test and deployment tools in one install.

## Let private packages install

If your project uses private Composer packages, give the VM access to them. Add the package repositories to the VM token's repository access. See [Create a GitHub token](secrets.md#create-a-github-token). Composer runs in DDEV's web container, which doesn't see the VM's tokens, so pass it `COMPOSER_AUTH`:

1. In `.ddev/config.yaml`, list the variable by name only, so its value never goes in the file:

    ```yaml
    web_environment:
      - COMPOSER_AUTH
    ```

2. In the repository, tell developers to add it in the secrets editor's section for the whole VM, for example:

    ```ini
    COMPOSER_AUTH={"github-oauth": {"github.com": "github_pat_..."}}
    ```

3. Run `ddev restart`.

For GitLab and other hosts, see [Composer's authentication documentation](https://getcomposer.org/doc/articles/authentication-for-private-packages.md).

## Tell agents how to work on the site

Write the instructions in `AGENTS.md`, which Codex, OpenCode and Pi read, and add a `CLAUDE.md` that contains only `@AGENTS.md`, so Claude Code reads the same file. Include:

- The setup steps, and how to log in.
- How to run the tests and other checks, for example `ddev exec vendor/bin/phpunit` and `ddev exec vendor/bin/phpcs`.
- Commands as they run in the VM, such as `ddev drush cr`, not `drush cr`.
- How to export and commit configuration changes.
- Where custom code goes, and that core and contributed modules change only through Composer and patches.
- The project's conventions, such as branch names and commit message format.

sandbar already tells each agent how the VM works. See [What every agent gets](../getting-started/coding-agents.md#what-every-agent-gets).

## Related

- [Quickstart](../getting-started/quickstart.md): a Drupal site with DDEV in a VM, from start to finish.
- [Give a VM tokens and secrets](secrets.md): create a token and add secrets.
- [Copy files and paste images](files.md): upload a database dump.
- [Open a web server in your browser](web-servers.md): reach the site from your workstation.
- [Security model](../background/security-model.md): what the VM does and doesn't isolate.
