# Connection profile fields

This page lists every field in `profiles.yaml`, the file that holds sandbar's connection profiles, for each profile type. To add a profile, see [Run VMs on another machine](../advanced/connection-profiles.md) or [Set up a Proxmox VE host](../advanced/proxmox.md).

## The file

```
${XDG_CONFIG_HOME:-~/.config}/sandbar/profiles.yaml
```

The file is secret-free: it holds a host, user, port and key path, never a password or key material. It's safe to check into a dotfiles repository or copy between machines, and the same file on two machines gives both the same set of named locations. It's plain YAML you can edit by hand.

| Key | Description |
| --- | --- |
| `version` | The file's schema version, currently `1`. |
| `last_used` | The `id` of the last profile you used. |
| `profiles` | One entry per profile, with the fields below. |

The board's profile form covers every field of its type. The Proxmox form also refuses to save without `storage`, `bridge` or `identity_path`. A hand-edited `profiles.yaml` isn't checked for those three, and a profile missing one fails only later, when it tries to create a VM.

## Fields of every profile

| Field | Description |
| --- | --- |
| `id` | Assigned once, when the profile is created, and never changes, even when you rename the profile. sandbar uses it to track the last profile you used and which managed VMs belong to which profile. The Local profile's `id` is `local`. |
| `name` | The label you see on the board and use with `--profile`. You can rename it. Names don't need to be unique. |
| `type` | `local`, `remote-ssh` or `proxmox`. |
| `enabled` | Whether the profile is enabled. Enabling a profile builds its connection and starts showing its tiles. |

## `local`

The Local profile runs VMs on your own machine with Lima. It has only the fields above. There's always exactly one. sandbar creates it the first time it runs, and you can rename it but not delete it.

```yaml
  - id: local
    name: local
    type: local
    enabled: true
```

## `remote-ssh`

A machine reached over SSH, running Lima.

| Field | Description |
| --- | --- |
| `host` | The machine sandbar reaches over SSH. |
| `user` | The SSH user on that machine. |
| `port` | The SSH port. |
| `identity_path` | Optional. Path to a private key file, never key material. |
| `lima_home` | Optional. The remote machine's `LIMA_HOME` directory, where Lima stores instance state. If it's unset, it defaults to `.lima` (Lima's own default, relative to the remote user's home directory). Every `limactl` command and provenance marker lookup on the remote machine uses this directory, so it affects both discovery and file reads. Point different profiles at different paths to keep their instances apart on a shared machine. |

Two enabled `remote-ssh` profiles can't point at the same `user@host:port`. sandbar refuses to save that.

```yaml
  - id: a1b2c3d4e5f6a7b8
    name: work
    type: remote-ssh
    enabled: true
    host: 192.168.1.100
    user: debian
    port: 22
    identity_path: /home/me/.ssh/id_work
    lima_home: /home/debian/.lima
```

## `proxmox`

A Proxmox VE host reached over its REST API.

| Field | Description |
| --- | --- |
| `host` | Hostname or IP the API answers on. A bare host uses port `8006`. Append `:port` only if you've changed it. |
| `node` | The PVE node name (the identifier in `/nodes/<node>/…` paths). It's often the same string as the host, but not always. |
| `pool` | The dedicated pool. Every VM sandbar creates lands here, and the token is scoped to it. |
| `storage` | **Required.** The images-capable storage backing VM disks and the cloud-init drive. May be block (zfspool, lvm-thin) or file-based. |
| `image_storage` | Optional. The file-based storage (dir/NFS/CIFS) the cloud image is downloaded to with content `import`. Block storages reject it. Defaults to `local`. The disk is then imported onto `storage` from here. |
| `base_image` | Optional. URL of the cloud image the base template is built from. Defaults to the project golden image (Debian genericcloud with `qemu-guest-agent` preinstalled, checksum-verified). Override it only to use your own image, which must also ship the agent. See [The default base image](proxmox.md#the-default-base-image). The download filename is derived from the URL. |
| `bridge` | **Required.** The Linux bridge `net0` attaches to. Omitting it doesn't mean "no network". QEMU falls back to user-mode NAT, so the guest boots but can't be reached over SSH. |
| `token_file` | Path to a file holding `user@realm!tokenid=value`. |
| `identity_path` | **Required.** Path to an SSH private key. sandbar installs the matching `<identity_path>.pub` into the guest with cloud-init, then connects over SSH with the private key, so the `.pub` must exist beside it. Use a key you use only for sandbar: `ssh-keygen -t ed25519 -f ~/.ssh/sandbar_ed25519`. |
| `user` | Optional. The guest login user that sandbar's cloud-init creates (and SSHes in as). Defaults to your host username. |
| `insecure` | Optional. Skip TLS verification (PVE ships a self-signed certificate by default). |
| `ca_file` | Optional. Pin a CA certificate instead of disabling verification. |

```yaml
  - id: pve1
    name: proxmox
    type: proxmox
    enabled: true
    host: pve1.example.com
    node: pve1
    pool: sandbar
    storage: local-lvm
    bridge: vmbr0
    token_file: ~/.config/sandbar/pve1.token
    identity_path: ~/.ssh/sandbar_ed25519
```
