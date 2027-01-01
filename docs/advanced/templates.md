# Save a VM as a template

If you do the same setup in every new VM, save time and use a template. Set up one VM the way you like, save it as a template, then create new VMs from it instead of from the shared base image. Each new VM starts with everything already in place.

A template holds project or team setup on top of the base. This might include extra toolchains, development dependencies, cloned repositories, anything you'd otherwise script or type into every new VM. sandbar still runs its setup pass on each new VM, so it gets its own name, identity and settings.

We recommend a template over changing the shared base image (`sandbar-base`). Every VM shares the base, so changing it is expensive and rare. Your templates can change and branch while the base stays stable.

For small or personal setup, or anything that should be current in every VM, use a script instead. See [Choose a script or a template](lifecycle-scripts.md#choose-a-script-or-a-template).

This page covers:

- Saving a VM as a template.
- Creating a VM from a template.
- Listing and deleting templates.
- Keeping secrets out of a template.
- Keeping a template up to date.

!!! note "What a template saves"
    - **The VM's disk:** everything installed or changed inside the VM, such as toolchains, configuration, cloned repositories, and any credentials written to disk. The setup pass on a new VM overwrites settings such as the hostname and Git identity. Otherwise, assume the disk is copied as it is. See [Keep secrets out of a template](#keep-secrets-out-of-a-template).
    - **Size and settings:** CPUs, memory, disk size, locale, domain suffix, Docker proxy host, and the clone URL (but not the token).
    - **Setup records:** the base revision recorded on the source VM, and its selected tools.

    Templates belong to one [connection profile](connection-profiles.md). A template saved under one profile never appears under another. Lima stores templates as reserved, stopped instances under its own `${LIMA_HOME}`. Proxmox stores native PVE templates in the configured pool.

## Before you start

- Set up a sandbar VM the way you want new VMs to start.
- Remove any tokens or other secrets from its disk first. See [Keep secrets out of a template](#keep-secrets-out-of-a-template).

## Save a VM as a template

**On the board:**

1. Move to the VM's tile and press `t`.
2. Type the template name and press `ctrl+s` to confirm.

The snapshot runs in the background, like a create or reset. You can follow it in the progress pane, and leave and reopen its log.

**From the command line:**

```console
$ sandbar template snapshot dev golden                 # save the VM "dev" as the template "golden"
$ sandbar template snapshot dev golden --profile work  # on a specific connection profile
```

The VM can be running or stopped. If it's running, sandbar stops it, copies it, then starts it again, so it ends up as it started. The template itself is always stopped, because it's a source to copy from, not a working VM.

The name must be a slug: lowercase letters, digits and hyphens, such as `golden`, `next-gen` or `ai-tools`. It can't be the same as an existing template or managed VM in the same profile.

## Create a VM from a template

**On the board:**

1. Press `n`, or `enter` on the empty tile, to open the *New VM* form.
2. Move up to the *Source* row. It defaults to the shared base image. Press `←` or `→` to cycle through the base and the templates in that profile.

    ![The New VM form with its Source row showing the template golden, 4 GiB, saved 3d ago and marked stale, with the help for the Source row below the form.](../images/advanced/templates-source-row.png)

3. Leave the base selected or choose a template.
4. Fill in the rest of the form and press `ctrl+s`.

**From the command line:**

```console
$ sandbar create --template golden                                   # defaults for everything else
$ sandbar create --template golden --name myvm --cpus 8 --memory 16GiB
$ sandbar create --template golden --profile work                    # on a specific connection profile
```

Every other `sandbar create` flag works as usual, except three you can't combine with `--template`:

- `--rebuild`, because a template is copied, not rebuilt from the base.
- `--base-name`, because the template is the source.
- `--recreate`, because a recreate always uses the VM's recorded source.

## List templates

```console
$ sandbar template list
NAME             SIZE     CREATED     SOURCE  STATUS
golden           5.2 GiB  2025-07-15  dev     current
next-gen         6.1 GiB  2025-07-14  dev     stale
```

Add `--profile <name>` to list another profile's templates.

- **NAME:** the template's name.
- **SIZE:** the template's disk size.
- **CREATED:** when the template was saved.
- **SOURCE:** the managed VM it was saved from.
- **STATUS:** `current`, `stale` or `unknown`. See [Keep a template up to date](#keep-a-template-up-to-date).

## Delete a template

**On the board:**

1. Open the *New VM* form and move to its *Source* row.
2. Select the template and press `d`.
3. If any VMs were created from it, a warning lists them. Confirm the delete.

**From the command line:**

```console
$ sandbar template delete golden
$ sandbar template delete golden --profile work
```

If any managed VMs were created from the template, a warning lists them. They keep working, but you can no longer recreate them from this template. A `--recreate` copies from the source the VM recorded when it was created, and that source is now gone. The delete goes ahead anyway. There's no `--force` option.

## Keep secrets out of a template

!!! warning "Don't put secrets into a template"
    If a template's disk holds a GitHub token, API key or other credential, every VM created from it copies that credential. A leaked template then leaks every VM created from it.

Instead of adding secrets to the template:

1. Save the template before you store secrets in the VM, or remove them first.
2. Keep each VM's credentials in sandbar's secrets store (`e` on a tile), or put them in a cloned project's `.env` when you create the VM (the `--clone-token-file` flag).

See [Give a VM tokens and secrets](../using-sandbar/secrets.md) for how the secrets store works, and how to manage secrets per VM and per folder.

Everything installed or configured on the VM's disk carries into every VM created from the template. The setup pass on each new VM applies its own hostname and Git identity, and sandbar sets up access for the new VM. Those are changes made after the copy, not things left out of it. A template that captured `git config user.name "Alice"` doesn't make every new VM commit as Alice: that's up to the person creating the VM.

## Keep a template up to date

A template's status in `sandbar template list` compares the base revision it recorded with the revision its profile would use now:

- **`current`:** the recorded base revision matches.
- **`stale`:** the recorded base revision differs. The template still works. Save a new one from a VM on the current base.
- **`unknown`:** the source or current revision isn't recorded. You can still use the template, but sandbar can't say it's current.

Resetting a VM created from a template uses that template again. Updating the shared base alone doesn't update an existing template. See [Reset or update a VM](../using-sandbar/reset.md).

Which one to change:

- **Rebuild the base** (`sandbar create --rebuild`) when the playbook itself needs to change and every future VM should pick it up, such as a new Go version, a new Ansible role or a critical security update.
- **Save a template** when you want to keep one VM's state, such as extra setup, team conventions or a cloned project, without affecting the base or other templates.

The two are independent. You can have a current base and a stale template, whose playbook is older but whose extra setup is still useful, or the other way round.

## Related

- [Create and manage VMs](../using-sandbar/manage-vms.md): the *New VM* form and `sandbar create`.
- [Run your own scripts in a VM](lifecycle-scripts.md): setup that runs after each create, reset or start.
- [Reset or update a VM](../using-sandbar/reset.md): resets and update notices.
- [Give a VM tokens and secrets](../using-sandbar/secrets.md): keep credentials out of the disk.
- [`sandbar template`](../reference/cli.md#sandbar-template): every flag.
