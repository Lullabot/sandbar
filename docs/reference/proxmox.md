# Proxmox VE details

This page describes how sandbar uses a Proxmox VE host. To set up a host, see [Set up a Proxmox VE host](../advanced/proxmox.md). This page covers:

- The token's privileges.
- The base template.
- VM disk settings.
- MAC addresses and VM names in DNS.
- SSH host keys.
- Memory readings.
- Starting VMs when the host boots.

## Token privileges

The `SandbarProv` role holds the privileges sandbar's workflow needs: create a base VM from a cloud image, clone it, resize, configure cloud-init, power on and off, snapshot, read node stats, and run a guest-agent command. Trimming them further causes confusing failures. The less obvious ones:

| Privilege | Why sandbar needs it |
| --- | --- |
| `VM.Config.HWType` | Setting `scsihw`, `vga`, and `machine` on the base VM. Cloud images need a virtio-scsi controller, not the PVE default of `lsi`. sandbar uses `virtio-scsi-single` (see [VM disk settings](#vm-disk-settings)). |
| `VM.Config.Options` | Setting `agent`, `name`, `ostype`, and `onboot`. |
| `VM.Config.Disk` | Covers disk devices and the `boot` order. |
| `VM.Config.Cloudinit` | Injecting the SSH key, user, and network config. |
| `Datastore.AllocateTemplate` | Downloading the cloud image into storage through the `download-url` endpoint (content type `import`). PVE gates that endpoint on this privilege specifically. `Datastore.AllocateSpace` alone isn't enough, and without it the very first base-build step fails with a 403. |
| `Pool.Audit` | So the pool name appears in listings. Without it, sandbar can't tell which VMs are its own. |
| `VM.GuestAgent.Unrestricted` | Only needed for guest-agent `exec`. It's the broadest privilege in the set. You can drop it if you never need sandbar to run a command through the agent (sandbar uses SSH for shells regardless). |

`VM.Monitor` was removed in PVE 9, and `VM.Console` is only for the VNC/SPICE console, which sandbar never uses. The role includes neither.

Three privileges can't be granted at the pool, because a pool can only contain VMs and storage. Each is granted at the narrowest path that works, and none grants any access to another VM:

| Privilege | Path | What it allows |
| --- | --- | --- |
| `SDN.Use` | `/sdn/zones/localnetwork/vmbr0` | Attaching a VM to that one bridge, nothing else on the network |
| `Sys.AccessNetwork` | `/nodes/pve1` | Downloading the cloud image to storage |
| `Sys.Audit` | `/nodes/pve1` | Reading node CPU/memory/disk stats for the board header |

## The base template

### The default base image

sandbar learns a VM's IP address only from the QEMU guest agent (it's the only IP a pure-API client can read from PVE), and it needs that IP to SSH in and provision the base. So the base image must boot with `qemu-guest-agent` already running. Stock cloud images, including Debian genericcloud, don't ship it, and PVE's API can neither install packages through its built-in cloud-init nor upload a cloud-init snippet. So `base_image` defaults to a project-built golden image: upstream Debian genericcloud with the agent baked in, published as a GitHub release asset and checksum-verified on download. It needs no action from you.

**A custom `base_image`** must likewise have `qemu-guest-agent` installed and enabled, or the base build hangs waiting for the agent. Bake it in offline on any Linux machine with libguestfs' `guestfs-tools`:

```bash
virt-sysprep -a your-image.qcow2 \
  --install qemu-guest-agent \
  --run-command 'systemctl enable qemu-guest-agent'
```

`virt-sysprep` edits the disk offline (it never boots the guest, so cloud-init's first-boot behaviour is untouched) and strips machine-specific state so clones stay independent.

<a id="the-base-template-is-shared"></a>

### A shared template

The base template belongs to the pool, not to one workstation. sandbar records the version it built the template from in the template's *Notes* field (`description` in the API), inside a block marked `sandbar:begin` and `sandbar:end`. Text you write in *Notes* stays as it is. sandbar doesn't add the `sandbar` tag, so the template never appears on the board.

Every workstation that uses the pool reads that version on `sandbar create` and `sandbar reset`. It rebuilds the template only when the recorded version differs from the one it would build now, or when you pass `--rebuild`. Deleting the local state directory, or creating a VM from a second workstation, doesn't rebuild a current template.

A template with no recorded version, such as one built by an older sandbar:

- If this workstation has a matching local stamp, sandbar copies the version into the template's *Notes*. The `SandbarProv` role already allows this through `VM.Config.Options`.
- If this workstation has a local stamp that differs from the current version, sandbar rebuilds the template.
- If nothing records the version, sandbar uses the template as it is and prints that its version is unknown. VMs cloned from it have no recorded base version either. `sandbar create --rebuild` refreshes the template and records its version.

## VM disk settings

<a id="how-sandbar-configures-a-vms-disk"></a>

sandbar configures the disk for development work that reads and writes many small files, including builds, tests and reset backups:

| Setting | Purpose |
|---|---|
| `scsihw=virtio-scsi-single` | Selects a controller that supports a separate I/O thread for the disk. |
| `iothread=1` | Gives disk I/O its own thread instead of sharing QEMU's main thread. |
| `cache=writeback` | Uses the Proxmox host's page cache for disk I/O. |
| `discard=on` | Passes discard requests to the storage backend so it can reclaim unused space. |
| `ssd=1` | Presents the disk to the guest as non-rotational storage. |

Writeback caching honours guest flush requests, but writes that haven't been flushed can be lost if the host loses power.

Inside the guest, `noatime` avoids updating file access times on reads. `fstrim.timer` periodically requests reclamation of unused disk space.

Existing VMs keep the disk settings they were created with. To apply these settings, rebuild the base template with `sandbar create --rebuild`, then reset or recreate the VM from it.

<a id="mac-addresses-survive-a-rebuild"></a>

## MAC addresses

A reset (`sandbar reset NAME`, `sandbar create --recreate`, or `R` on the board) tries to keep the VM's network interface MAC addresses. sandbar reads them before deleting the VM and restores them to the new clone before its first boot. This preserves the addresses used by DHCP reservations, firewall rules and other network settings.

Only the MAC addresses are restored. Each interface keeps the bridge, VLAN, firewall flag and MTU inherited from the template.

The guest's DHCP client identifier also follows its MAC address, through `DUIDType=link-layer` in `/etc/systemd/networkd.conf.d/10-sand-dhcp-identity.conf`. This gives each new clone a distinct identifier and keeps that identifier stable across a reset, so changing `/etc/machine-id` doesn't by itself change the DHCP lease.

No additional API privilege is needed, because the `SandbarProv` role already includes `VM.Config.Network`. If reading or restoring an address fails, the reset continues and prints a warning. The VM may then receive a different IP address.

To get a new MAC address, delete the VM and create another one.

## VM names in DNS

If your router creates DNS records from DHCP hostnames, a sandbar VM can appear as `<name>.<your domain>`.

The base template has no hostname, so a clone's first DHCP request doesn't announce the base image's name. `cloud-init` then sets the VM's Proxmox name, the playbook applies its configured hostname, and sandbar requests a DHCP renewal to send that name to the server.

Stale DNS entries can remain in your DHCP server's lease database until the lease expires. Clear them there if needed. Networks that don't create DNS records from DHCP hostnames need their own DNS configuration.

## SSH host keys

sandbar records each VM's SSH host key when it creates or resets the VM, and refuses to connect to a host that doesn't present it. This is what stops a VM from pointing sandbar at another machine. [Guest SSH host keys are pinned per VM](../background/security-model.md#guest-ssh-host-keys-are-pinned-per-vm) explains why.

A VM created before sandbar recorded host keys gets its key recorded on its next connection, and sandbar prints a note when that happens. Nothing else changes.

If sandbar reports that the host answering at a VM's address isn't that VM, it didn't log in there or send anything. Find out why the address changed before you go on. If you rebuilt the VM outside sandbar, or something gave it new host keys, run `sandbar reset NAME` to build a new VM and record its key.

## Memory readings

Each running VM tile uses Proxmox's host-side memory reading for its main memory number. A patterned portion of the gauge identifies Linux filesystem cache measured inside the guest. If that cache has grown large, focus the tile and press `m` (*Reclaim memory*). sandbar syncs pending writes, asks the guest kernel to release its filesystem caches over the existing SSH connection, and then refreshes both readings. This needs no additional Proxmox API permission and doesn't change the VM's configured memory or balloon settings.

## Start at host boot

The *Start at boot* row, below *Disk* in the creation or reset form, sets what happens to a Proxmox VM when the Proxmox host boots. Press `space` or `←`/`→` to change it. This setting applies to Proxmox VMs only.

| Mode | Form | CLI | When the host boots |
| --- | --- | --- | --- |
| If running (default) | *If running* | `--start-at-boot if-running` | The VM starts only if it was running before the host went down. |
| Always | *Always* | `--start-at-boot always` | The VM starts. |
| Never | *Never* | `--start-at-boot never` | The VM stays stopped. |

`--start-at-boot` works with `sandbar create` and `sandbar reset`. A reset keeps the VM's saved mode unless you pass the flag. The older `--no-start-at-boot` flag still works and means `--start-at-boot never`. On reset, `--no-start-at-boot=false` means `always`.

### How *If running* works

sandbar sets Proxmox's start-at-boot flag (`onboot`) on the VM. When sandbar starts the VM, it turns the flag on. When sandbar stops the VM, it turns the flag off.

Only sandbar's own start and stop actions change the flag. A VM that you stop from the Proxmox web interface, or that shuts down from inside the guest, keeps the flag sandbar last set. If updating the flag fails, sandbar prints a warning and still completes the start or stop. The next start or stop retries the update. The token needs `VM.Config.Options`, which sandbar already requires to set `onboot`.

### Existing VMs

A new VM uses *If running* unless you choose another mode. A VM created before these modes existed uses *Always*, or *Never* if you turned off start at boot when you created it. sandbar reads the mode from the VM's saved settings, which only a create or reset writes, so reset the VM to change its mode.
