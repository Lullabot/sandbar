# Set up a Proxmox VE host

sandbar can run VMs on a [Proxmox VE](https://www.proxmox.com/) host through its REST API. Once it's set up, a Proxmox host is another place VMs can run, with the same board, commands and keys as a VM on your own machine. See [Run VMs on another machine](connection-profiles.md). You set up the Proxmox side once, then add the host's profile to sandbar.

The setup gives sandbar a least-privilege API token with only the permissions its create, clone and delete workflow needs. The token is confined to a dedicated [resource pool](https://pve.proxmox.com/wiki/User_Management#pveum_pools), so it can't see or touch any VM outside that pool. Proxmox enforces that isolation, so it doesn't depend on sandbar behaving well.

This page covers:

- Checking the host's prerequisites.
- Running the setup script.
- Doing the same setup by hand, instead of running the script.
- Verifying that the token is confined to the pool.
- Adding the Proxmox profile to sandbar and creating your first VM.

!!! info "What you'll set up"
    1. A dedicated **pool** for sandbar's VMs.
    2. A custom **role** holding the minimum privileges.
    3. A dedicated **user** and an **API token** that inherits the user's rights.
    4. **ACLs** binding the role to the **user** at the pool, plus three privileges that Proxmox doesn't allow to be pool-scoped, granted at the narrowest path that works.
    5. Optionally, a **second isolated pool** for automated tests. See [A separate pool for automated tests](../contributing/development.md#a-separate-pool-for-automated-tests).

Run everything below as a full admin, usually `root@pam`, on the Proxmox host or any machine with `pveum` and cluster access.

<a id="prerequisites"></a>

## Before you start

- **Proxmox VE 9.0 or newer.** sandbar checks the version at preflight and refuses an older host. The minimum-privilege role below uses PVE 9's privilege names. It relies on the `VM.GuestAgent.*` privileges introduced in PVE 9, and PVE 9 removed the old `VM.Monitor` privilege, so you can't create the role on an 8.x host.
- **A storage that supports `images` content** for VM disks, such as `local-lvm`, a ZFS pool, or a directory storage with *Disk image* enabled. The built-in `local` storage doesn't hold disk images by default, so sandbar can't put a VM disk or a cloud-init drive there.
- **A file-based storage that supports `import` content** for the one-time cloud-image download: a directory, NFS or CIFS storage. sandbar downloads the base image with PVE's `download-url` (content type `import`), which block storages (`zfspool`, `lvm-thin`, RBD) reject with *"not a file based storage"*. This is a separate storage from the disk storage above, and defaults to `local`. Set the profile's `image_storage` to use a different one. If your disk storage is a directory that already enables `import`, point `image_storage` at it and the same storage serves both.

    !!! tip "Enabling `import` on `local`"
        The default `local` is a directory storage but often ships without the `import` content type. Enable it once with `pvesm set local --content iso,vztmpl,backup,import` (keep whatever it already lists), or point `image_storage` at another file-based storage.

- **A Linux bridge** for VM networking, usually `vmbr0`.
- **Network access from the machine running sandbar to the VM subnet.** Once a VM boots, sandbar finds its IP address from the guest agent and connects to it over SSH, so your workstation must be able to reach the addresses the VMs get on that bridge.
- **An SSH key pair used only for sandbar.** sandbar installs the public key into each VM through cloud-init and then connects with the private key, so the profile's `identity_path` must point to a private key whose `.pub` sits beside it. We recommend a key you use for nothing else (`ssh-keygen -t ed25519 -f ~/.ssh/sandbar_ed25519`), because every connection presents it to a VM an agent has root in. See [Guests are offered only the `identity_path` key](../background/security-model.md#guests-are-offered-only-the-identity_path-key). Unlike a `remote-ssh` profile, a Proxmox profile can't fall back to the SSH agent: it needs the `.pub` file to hand to cloud-init.
- **No image to prepare.** sandbar's provisioning installs `qemu-guest-agent` into the base image, so you don't need to prepare an image yourself. sandbar builds its base template from a cloud image the first time you create a VM.

<a id="all-of-it-in-one-script"></a>

## Run the setup script

[`proxmox-setup.sh`](proxmox-setup.sh) runs every command on this page, in order. Its settings are environment variables in one block at the top, and you usually override two or three of them. Copy it to the Proxmox host and run it there as a full admin (`root@pam`):

```bash
SAND_DISK_STORAGE=local-lvm SAND_IMAGE_STORAGE=local ./proxmox-setup.sh
```

It creates the pool, the three roles, the user and token, and every ACL, then prints the token's effective permissions so you can confirm the scope yourself. It finishes by printing the token line to save and a ready-to-paste `profiles.yaml` block. Then [add the profile](#add-the-profile-to-sandbar).

Each run builds one pool, named by `SAND_POOL`. For a second, fully isolated scope, for anything that must never be able to touch your everyday VMs, run it again under a different name:

```bash
SAND_POOL=sandbar-test ./proxmox-setup.sh
```

The user, the token and every ACL are derived from the pool name, so two runs produce two scopes that can't see each other. The roles are shared, which changes nothing. A role is a set of privileges, and it grants nothing until an ACL binds it to a user at a path. The token file each run tells you to write is named after the pool too, so the second never overwrites the first.

Running it again is safe: the pool, roles and ACLs are updated in place. The one exception is the API token. Proxmox reveals a token's secret exactly once, so the script leaves an existing token untouched, and prints no secret, unless you set `SAND_TOKEN_RECREATE=1`. That deletes and recreates the token, and invalidates the old secret everywhere it's configured.

??? example "The full script"

    ```bash title="proxmox-setup.sh"
    --8<-- "docs/advanced/proxmox-setup.sh"
    ```

## Set up by hand

The steps below are the same setup the script does. Follow them if your host differs enough that you'd rather run each command yourself.

<a id="step-1-create-a-dedicated-pool"></a>

### 1. Create a dedicated pool

Every VM sandbar creates is placed in this pool automatically, and the token is scoped to it. That membership is the whole isolation boundary.

```bash
pveum pool add sandbar --comment "sandbar-managed VMs"
```

<a id="step-2-create-the-minimum-privilege-role"></a>

### 2. Create the minimum-privilege role

This is the exact set of privileges sandbar's workflow needs: create a base VM from a cloud image, clone it, resize, configure cloud-init, power on and off, snapshot, read node stats, and run a guest-agent command. Nothing more.

```bash
pveum role add SandbarProv --privs "\
VM.Allocate VM.Clone VM.Audit VM.PowerMgmt VM.Snapshot \
VM.Config.Disk VM.Config.CPU VM.Config.Memory VM.Config.Network \
VM.Config.Options VM.Config.Cloudinit VM.Config.HWType VM.Config.CDROM \
VM.GuestAgent.Audit VM.GuestAgent.Unrestricted \
Datastore.AllocateSpace Datastore.AllocateTemplate Datastore.Audit Pool.Audit"
```

Some of these aren't obvious, and if you trim them further you'll get confusing failures. Why each of the less obvious ones is here:

| Privilege | Why sandbar needs it |
| --- | --- |
| `VM.Config.HWType` | Setting `scsihw`, `vga`, and `machine` on the base VM. Cloud images need a virtio-scsi controller, not the PVE default of `lsi`; sandbar uses `virtio-scsi-single` (see [How sandbar configures a VM's disk](#how-sandbar-configures-a-vms-disk)). |
| `VM.Config.Options` | Setting `agent`, `name`, `ostype`, and `onboot`. |
| `VM.Config.Disk` | Covers disk devices **and** the `boot` order. |
| `VM.Config.Cloudinit` | Injecting the SSH key, user, and network config. |
| `Datastore.AllocateTemplate` | Downloading the cloud image into storage through the `download-url` endpoint (content type `import`). PVE gates that endpoint on this privilege specifically: `Datastore.AllocateSpace` alone is not enough, and without it the very first base-build step fails with a 403. |
| `Pool.Audit` | So the pool name appears in listings. Without it sandbar can't tell which VMs are its own. |
| `VM.GuestAgent.Unrestricted` | Only needed for guest-agent `exec`. It's the broadest privilege in the set; drop it if you never need sandbar to run a command through the agent (it uses SSH for shells regardless). |

!!! warning "Do not add `VM.Monitor` or `VM.Console`"
    PVE 9 removed `VM.Monitor`, and including it makes `pveum role add` reject the whole command. `VM.Console` is only for the VNC/SPICE console, which sandbar never uses. Leaving both out is deliberate.

<a id="step-3-create-a-user-and-an-api-token"></a>

### 3. Create a user and an API token

```bash
pveum user add sandbar@pve --comment "sandbar automation"
pveum user token add sandbar@pve prov --privsep 0 --output-format json
```

The second command prints the token's value, exactly once:

```json
{
  "full-tokenid": "sandbar@pve!prov",
  "value": "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx",
  "info": { "privsep": "0" }
}
```

Save the value now. You can't retrieve it again.

`--privsep 0` turns privilege separation off, so the token inherits its user's permissions.

Proxmox computes a privilege-separated (`--privsep 1`) token's rights as the intersection of the user's permissions and the token's own. Here, `sandbar@pve` exists only to own this token. If you grant the ACLs only to the token, its user has none, so the token ends up with no permissions at all, and `pveum user permissions 'sandbar@pve!prov'` prints `{}`.

With separation off, you grant the least-privilege ACLs below to the user `sandbar@pve` instead, and the token carries exactly those. This user has no password and no other roles, so its permissions are the confined set. There's nothing broader for the token to inherit.

sandbar authenticates with the token's full identity: the two fields above joined by an `=`.

```
<full-tokenid>=<value>
sandbar@pve!prov=xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx
```

Write exactly that one line into a file sandbar will read (the profile's `token_file`):

```bash
mkdir -p ~/.config/sandbar
umask 077
printf 'sandbar@pve!prov=%s\n' 'xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx' \
  > ~/.config/sandbar/pve1.token
chmod 600 ~/.config/sandbar/pve1.token
```

The file holds one line and nothing else: the identity, an `=`, and the value. sandbar refuses to read it unless it's mode `600` (owner-only).

<a id="step-4-bind-the-role-to-the-user-at-the-pool"></a>

### 4. Bind the role to the user at the pool

```bash
# Scope the user (and so its token) to the pool: this confines it to sandbar's own VMs.
pveum acl modify /pool/sandbar --roles SandbarProv --users sandbar@pve

# Add the VM storage to the pool so the role's Datastore privileges apply to it.
# This grants them on the WHOLE storage object (see the note below), not a
# pool-private slice — Proxmox has no notion of "the pool's part" of a storage.
pveum pool modify sandbar --storage local-lvm
```

!!! note "A shared storage is trusted as a whole"
    A pool can only contain VMIDs and entire storages. There's no "pool's slice" of a datastore. So if `local-lvm` also backs VMs outside the pool, the token's `Datastore.AllocateSpace` and `Datastore.Audit` reach the whole of it. It can list every volume on that storage (volume names, sizes, and the owning VMID) and allocate space anywhere on it.

    It still can't read or modify another VM's disk, and it never sees those VMs' configuration or state. Reading, attaching or reassigning a volume owned by another guest requires access to that guest or the `Datastore.Allocate` privilege, and this token has neither.

    If you want the storage boundary as tight as the VM one, give sandbar a dedicated storage, such as its own LVM-thin pool or dataset, instead of one shared with other VMs.

<a id="step-5-grant-the-three-privileges-that-cant-be-pool-scoped"></a>

### 5. Grant the three privileges that can't be pool-scoped

Proxmox implements pool permissions by projecting a role onto the pool's members, and a pool can only contain VMs and storage. So three things sandbar needs can't be granted at the pool. You grant them at the narrowest path that works instead. None of them grants any access to another VM, which is why they're named individually here instead of using a broader role.

```bash
# 1. Attach a VM to the bridge. A plain Linux bridge lives under the synthetic
#    SDN zone "localnetwork"; with a VLAN tag the path gains the tag as a further
#    segment (…/vmbr0/<tag>).
pveum role add SandbarNet --privs "SDN.Use"
pveum acl modify /sdn/zones/localnetwork/vmbr0 --roles SandbarNet --users sandbar@pve

# 2. Download the cloud image to storage, and read node CPU/memory for the board
#    header. Both are node-scoped, not pool-scoped.
pveum role add SandbarNode --privs "Sys.AccessNetwork Sys.Audit"
pveum acl modify /nodes/pve1 --roles SandbarNode --users sandbar@pve

# 3. Storage privileges on BOTH storages sandbar uses:
#    - the DISK storage, so it can allocate VM disks (Datastore.AllocateSpace);
#    - the IMAGE storage, so it can download the cloud image with content=import
#      (Datastore.AllocateTemplate). These are the same command when a single
#      file-based storage serves both — run it once in that case.
pveum acl modify /storage/local-lvm --roles SandbarProv --users sandbar@pve
pveum acl modify /storage/local     --roles SandbarProv --users sandbar@pve
```

| Privilege | Path | What it allows |
| --- | --- | --- |
| `SDN.Use` | `/sdn/zones/localnetwork/vmbr0` | Attaching a VM to **that one bridge**, nothing else on the network |
| `Sys.AccessNetwork` | `/nodes/pve1` | Downloading the cloud image to storage |
| `Sys.Audit` | `/nodes/pve1` | Reading node CPU/memory/disk stats for the board header |

!!! note "You won't see `localnetwork` under SDN > Zones"
    `localnetwork` is a built-in synthetic zone that Proxmox uses only as the permission path for plain Linux bridges. It isn't a configured SDN zone, so it never appears under *Datacenter* > *SDN* > *Zones*. That's expected. To confirm the bridge grant landed, look under *Datacenter* > *Permissions* (or run the verification command below), not the SDN panel.

### Verify the scope

Confirm the token ended up with only the paths you intended. This check proves the isolation guarantee holds:

```bash
pveum user permissions 'sandbar@pve!prov' --output-format json
```

The result should list only `/pool/sandbar`, your disk and image storages, the bridge, and the node `/nodes/pve1`. **If any permission appears at `/`, the isolation guarantee doesn't hold.** Go back and remove the over-broad grant.

!!! warning "If this prints `{}`"
    An empty result means the token has no effective permissions. That's almost always because it was created with `--privsep 1`, and the ACLs were granted to the token instead of the user. A privilege-separated token's rights are the intersection of the user's and the token's, so a token whose user holds no ACLs gets nothing. Recreate it with `--privsep 0` ([step 3](#3-create-a-user-and-an-api-token)) and grant the ACLs to `--users sandbar@pve` ([steps 4](#4-bind-the-role-to-the-user-at-the-pool) and [5](#5-grant-the-three-privileges-that-cant-be-pool-scoped)).

<a id="step-6-point-sandbar-at-the-host"></a>

## Add the profile to sandbar

!!! danger "The token file must be `chmod 600`"
    Like `identity_path` for a remote profile, `token_file` is a **path**, never the credential itself, so `profiles.yaml` stays secret-free and safe to check into dotfiles. sandbar **refuses to read** a token file that is readable by group or other; a leaked API token is not a recoverable mistake. Create it with `umask 077` (as in [step 3](#3-create-a-user-and-an-api-token)) or run `chmod 600` on it.

### On the board

1. Press `p` to open the profile screen, then `n`.
2. Choose *Proxmox* from the type picker.
3. Fill in the form. It covers every field below, including the optional `user`, `image_storage` and `base_image`. The focused field's description appears under the form, naming the default an optional field uses when you leave it blank. Toggle the *Insecure* checkbox, for self-signed certificates, with `space`, not `enter`. `enter` moves to the next field, as it does on every other row.
4. Save the profile. The form refuses to save without `storage`, `bridge` or `identity_path`.

### In `profiles.yaml`

Alternatively, add a `proxmox` profile by editing [`profiles.yaml`](connection-profiles.md#profilesyaml). The YAML form is the reference and the path for automation. A hand-edited `profiles.yaml` is *not* checked for `storage`, `bridge` or `identity_path`, and a profile missing one fails only later, when it tries to create a VM.

```yaml
profiles:
  - id: pve1
    name: proxmox
    type: proxmox
    enabled: true
    host: pve1.example.com        # the API host; add :8006 only if non-default
    node: pve1                    # the PVE node name
    pool: sandbar                 # the dedicated pool from Step 1
    storage: local-lvm            # images-capable storage for VM disks
    # image_storage: local        # file-based (dir/NFS/CIFS) storage for the
    #                             # cloud-image download; defaults to "local"
    # base_image: https://…/my-base.qcow2   # cloud image URL; defaults to the
    #                             # project golden image (see note below)
    bridge: vmbr0                 # the Linux bridge
    token_file: ~/.config/sandbar/pve1.token
    identity_path: ~/.ssh/sandbar_ed25519   # REQUIRED: a key used only for sandbar
    # user: dev                   # the guest login user; defaults to your host username
    # insecure: true              # only if the PVE cert is self-signed
    # ca_file: /etc/pve/pve-root-ca.pem   # or pin the CA instead
```

The profile fields:

| Field | Meaning |
| --- | --- |
| `host` | Hostname or IP the API answers on. A bare host uses port `8006`; append `:port` only if you've changed it. |
| `node` | The PVE **node name** (the identifier in `/nodes/<node>/…` paths) — often the same string as the host, but not always. |
| `pool` | The dedicated pool. Every VM `sandbar` creates lands here, and the token is scoped to it. |
| `storage` | **Required.** The images-capable storage backing VM disks and the cloud-init drive. May be block (zfspool, lvm-thin) or file-based. |
| `image_storage` | Optional. The **file-based** storage (dir/NFS/CIFS) the cloud image is downloaded to with content `import` — block storages reject it. Defaults to `local`. The disk is then imported onto `storage` from here. |
| `base_image` | Optional. URL of the cloud image the base template is built from. Defaults to the **project golden image** (Debian genericcloud with `qemu-guest-agent` preinstalled, checksum-verified). Override only to use your own image — which must also ship the agent (see below). The download filename is derived from the URL. |
| `bridge` | **Required.** The Linux bridge `net0` attaches to. Omitting it does not mean "no network": QEMU falls back to user-mode NAT, so the guest boots and is simply unreachable over SSH. |
| `token_file` | Path to a file holding `user@realm!tokenid=value`. |
| `identity_path` | **Required.** Path to an SSH **private** key. `sandbar` installs the matching `<identity_path>.pub` into the guest via cloud-init and then connects over SSH with the private key — so the `.pub` must exist beside it. Use a key you use only for `sandbar`: `ssh-keygen -t ed25519 -f ~/.ssh/sandbar_ed25519`. |
| `user` | Optional. The guest login user `sandbar`'s cloud-init creates (and SSHes in as). Defaults to your host username. |
| `insecure` | Optional. Skip TLS verification (PVE ships a self-signed cert by default). |
| `ca_file` | Optional. Pin a CA certificate instead of disabling verification. |


## Create your first VM

Create a VM on the new profile as usual. See [Create and manage VMs](../using-sandbar/manage-vms.md). sandbar builds its base template from a cloud image the first time you create a VM. This takes a few minutes: it downloads the image, runs the same Ansible provisioning the other backends use, and converts the result to a PVE template. After that, it clones each new VM from the template. The board header shows the node's real CPU, memory and storage usage, sampled from the API.

!!! warning "Unflushed writes can be lost if the host loses power"
    sandbar configures a VM's disk with writeback caching. Keep important work committed and pushed to a remote repository. See [How sandbar configures a VM's disk](#how-sandbar-configures-a-vms-disk).

## Memory readings

Each running VM tile also uses Proxmox's host-side memory reading for its main
memory number. A patterned portion of the gauge identifies Linux filesystem
cache measured inside the guest. If that cache has grown large, focus the tile
and press `m` (**Reclaim memory**). Sandbar syncs pending writes, asks the guest
kernel to release its filesystem caches over the existing SSH connection, and
then refreshes both readings. This needs no additional Proxmox API permission
and does not change the VM's configured memory or balloon settings.

## The default base image

!!! note "Why the default image is a project-built one, not stock Debian"
    `sandbar` learns a VM's IP address only from the QEMU guest agent (it is the
    only IP a pure-API client can read from PVE), and it needs that IP to SSH in
    and provision the base. So the base image must boot with `qemu-guest-agent`
    **already running** — but stock cloud images (including Debian genericcloud)
    don't ship it, and PVE's API can neither install packages through its
    built-in cloud-init nor upload a cloud-init snippet. So `base_image` defaults
    to a **project-built golden image** — upstream Debian genericcloud with the
    agent baked in, published as a GitHub release asset and checksum-verified on
    download. You don't need to do anything for this to work.

    **If you override `base_image` with your own URL**, that image must likewise
    have `qemu-guest-agent` installed and enabled, or the base build will hang
    waiting for the agent. Bake it in offline on any Linux box with libguestfs'
    `guestfs-tools`:

    ```bash
    virt-sysprep -a your-image.qcow2 \
      --install qemu-guest-agent \
      --run-command 'systemctl enable qemu-guest-agent'
    ```

    `virt-sysprep` edits the disk offline (never boots the guest, so cloud-init's
    first-boot behaviour is untouched) and strips machine-specific state so clones
    stay independent.

## SSH host keys

`sandbar` records each VM's SSH host key when it creates or resets the VM, and refuses to connect to a host that does not present it. This is what stops a VM from pointing `sandbar` at another machine; [Guest SSH host keys are pinned per VM](../background/security-model.md#guest-ssh-host-keys-are-pinned-per-vm) explains why.

A VM created before `sandbar` recorded host keys gets its key recorded on its next connection, and `sandbar` prints a note when that happens. Nothing else changes.

If `sandbar` reports that the host answering at a VM's address is not that VM, it did not log in there or send anything. Find out why the address changed before you go on. If you rebuilt the VM outside `sandbar`, or something gave it new host keys, run `sandbar reset NAME` to build a new VM and record its key.

## MAC addresses survive a rebuild

A reset (`sandbar reset NAME`, `sandbar create --recreate`, or `R` in the TUI)
tries to keep the VM's network interface MAC addresses. `sandbar` reads them
before deleting the VM and restores them to the new clone before its first
boot. This preserves the addresses used by DHCP reservations, firewall
rules, and other network settings.

Only the MAC addresses are restored. Each interface keeps the bridge, VLAN,
firewall flag, and MTU inherited from the template.

The guest's DHCP client identifier also follows its MAC address, through
`DUIDType=link-layer` in
`/etc/systemd/networkd.conf.d/10-sand-dhcp-identity.conf`. This gives each new
clone a distinct identifier and keeps that identifier stable across a reset,
so changing `/etc/machine-id` does not by itself change the DHCP lease.

No additional API privilege is needed: the role above already includes
`VM.Config.Network`. If reading or restoring an address fails, the reset
continues and prints a warning. The VM may then receive a different IP
address.

To get a new MAC address, delete the VM and create another one.

## VM names in DNS

If your router creates DNS records from DHCP hostnames, a `sandbar` VM can
appear as `<name>.<your domain>`.

The base template has no hostname, so a clone's first DHCP request does not
announce the base image's name. `cloud-init` then sets the VM's Proxmox name,
the playbook applies its configured hostname, and `sandbar` requests a DHCP
renewal to send that name to the server.

Stale DNS entries can remain in your DHCP server's lease database until the
lease expires. Clear them there if needed. Networks that do not create DNS
records from DHCP hostnames need their own DNS configuration.

## How `sandbar` configures a VM's disk

`sandbar` configures the disk for development work that reads and writes many
small files, including builds, tests, and reset backups:

| Setting | Purpose |
|---|---|
| `scsihw=virtio-scsi-single` | Selects a controller that supports a separate I/O thread for the disk. |
| `iothread=1` | Gives disk I/O its own thread instead of sharing QEMU's main thread. |
| `cache=writeback` | Uses the Proxmox host's page cache for disk I/O. |
| `discard=on` | Passes discard requests to the storage backend so it can reclaim unused space. |
| `ssd=1` | Presents the disk to the guest as non-rotational storage. |

Writeback caching honours guest flush requests, but writes that have not
been flushed can be lost if the host loses power. Keep important work
committed and pushed to a remote repository.

Inside the guest, `noatime` avoids updating file access times on reads.
`fstrim.timer` periodically requests reclamation of unused disk space.

Existing VMs keep the disk settings they were created with. To apply these
settings, rebuild the base template with `sandbar create --rebuild`, then reset
or recreate the VM from it.

## The base template is shared

The base template belongs to the pool, not to one workstation. `sandbar` records the version it built the template from in the template's *Notes* field (`description` in the API), inside a block marked `sandbar:begin` and `sandbar:end`. Text you write in *Notes* stays as it is. `sandbar` does not add the `sandbar` tag, so the template never appears on the board.

Every workstation that uses the pool reads that version on `sandbar create` and `sandbar reset`. It rebuilds the template only when the recorded version differs from the one it would build now, or when you pass `--rebuild`. Deleting the local state directory, or creating a VM from a second workstation, does not rebuild a current template.

A template with no recorded version, such as one built by an older `sandbar`, is handled like this:

- If this workstation has a matching local stamp, `sandbar` copies the version into the template's *Notes*. The `SandbarProv` role from [step 2](#2-create-the-minimum-privilege-role) already allows this through `VM.Config.Options`.
- If this workstation has a local stamp that differs from the current version, `sandbar` rebuilds the template.
- If nothing records the version, `sandbar` uses the template as it is and prints that its version is unknown. VMs cloned from it have no recorded base version either. Run `sandbar create --rebuild` to refresh the template and record its version.

## Start at host boot

Choose what happens to a Proxmox VM when the Proxmox host boots with the *Start at boot* row, below *Disk* in the creation or reset form. Press space or the left and right arrow keys to change it. This setting applies to Proxmox VMs only.

| Mode | Form | CLI | When the host boots |
| --- | --- | --- | --- |
| If running (default) | *If running* | `--start-at-boot if-running` | The VM starts only if it was running before the host went down. |
| Always | *Always* | `--start-at-boot always` | The VM starts. |
| Never | *Never* | `--start-at-boot never` | The VM stays stopped. |

Pass `--start-at-boot` to `sandbar create` or `sandbar reset`. A reset keeps the VM's saved mode unless you pass the flag. The older `--no-start-at-boot` flag still works and means `--start-at-boot never`; on reset, `--no-start-at-boot=false` means `always`.

### How *If running* works

sandbar sets Proxmox's start-at-boot flag (`onboot`) on the VM. When sandbar starts the VM, it turns the flag on. When sandbar stops the VM, it turns the flag off.

Only sandbar's own start and stop actions change the flag. A VM that you stop from the Proxmox web UI, or that shuts down from inside the guest, keeps the flag sandbar last set. If updating the flag fails, sandbar prints a warning and still completes the start or stop. The next start or stop retries the update. The token needs `VM.Config.Options`, which sandbar already requires to set `onboot`.

### Existing VMs

A new VM uses *If running* unless you choose another mode. A VM created before these modes existed uses *Always*, or *Never* if you turned off start at boot when you created it. sandbar reads the mode from the VM's saved settings, which only a create or reset writes, so reset the VM to change its mode.

## Related

- [Run VMs on another machine](connection-profiles.md): connection profiles and what changes when a VM isn't on your machine.
- [Security model](../background/security-model.md#proxmox-a-pool-scoped-api-token): why the token is pool-scoped.
- [Create and manage VMs](../using-sandbar/manage-vms.md): create a VM on the new profile.
- [Troubleshooting](../reference/troubleshooting.md): when a step fails.
