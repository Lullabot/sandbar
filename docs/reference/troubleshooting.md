# Troubleshooting

Common problems with `sandbar` and how to resolve them.

## Sandbar or Claude Code behaves oddly in Warp

Sandbar detects Warp through `TERM_PROGRAM=WarpTerminal` and displays a warning
on its onboarding screen: Sandbar and Claude Code can have terminal compatibility
issues in Warp. If keys or rendering misbehave, try another terminal and
compare. Reopen onboarding from the TUI's `?` help screen with `o`.

## A help or release-notes link does not open

The onboarding screen and update notice include clickable OSC 8 links when
the terminal supports them. Onboarding also provides `n` for the installed
version's release notes and `r` for feature and bug requests; the `?` help
screen provides `n` for the latest available release notes. These keyboard
actions ask the operating system to open your default browser. If that fails,
open the [Sandbar issue tracker](https://github.com/Lullabot/sandbar/issues/new) or
[Sandbar releases](https://github.com/Lullabot/sandbar/releases) directly in a
browser.

## A stale base image

`sandbar` builds shared dependencies (packages, Docker, Node,
and other development tools) into a stopped base image (`sandbar-base` by default),
then clones every VM from it. Each base is stamped with the playbook version
it was built from, and `sandbar` rebuilds it automatically the next time you
create a VM if the current playbook has moved on — so most staleness is
self-healing.

What isn't automatic is a base you want to refresh for another reason —
newer OS packages, a rebuilt dependency, or you just want a clean floor. In
that case, delete the base yourself and let the next create rebuild it, or
pass `--rebuild` to force the rebuild-then-create in one step:

```bash
sandbar create --rebuild
```

`--rebuild` deletes and recreates the base image first, then makes the VM.
It always rebuilds, regardless of the staleness check.

## Proxmox: provisioning hangs at "Install Claude Code"

**Symptom:** on the Proxmox backend, provisioning a VM runs the playbook
fine until the `agent-install : Install Claude Code using the official installer`
task, where it waits with no output until the installer's timeout
(`agent_install_timeout`, 15 minutes by default) fails it. On the guest, the
`claude … install` process sits pegged at ~100% CPU (state `R`) with no network
sockets and making almost no syscalls.

Current sandbar installs Claude Code during per-VM finalize; older versions
ran this task while building the base.

**Why:** it is not `sandbar`, apt, or the network — it is a Claude Code bug
([anthropics/claude-code#77208](https://github.com/anthropics/claude-code/issues/77208)).
Proxmox's default CPU model, `kvm64`, masks modern x86-64 instruction
extensions (no SSE4.2/POPCNT/AVX2) from the guest, and Claude Code ≥ 2.1.205 —
built on a newer Bun runtime that assumes those instructions — livelocks in
userspace at 100% CPU during startup instead of failing with an error. `curl`
and the installer's own download succeed first (that host is reached over IPv4
with a full instruction set on the *host* side), so provisioning gets all the
way to the `claude install` step before wedging. It bites Proxmox specifically
because Lima runs guests with host-CPU passthrough, so the Lima backends never
see a feature-masked CPU.

**Fix:** `sandbar` now creates its Proxmox VMs with the CPU type set to `host`
(full host-CPU passthrough), which exposes the real instruction set and is the
fix the upstream issue confirms. You get this automatically once the base is
rebuilt on a current `sandbar` — delete the base and recreate, or `sandbar create
--rebuild`. If you provision VMs outside `sandbar`, set their CPU type to `host`
(or any model exposing SSE4.2/POPCNT/AVX2, e.g. `x86-64-v2-AES`) rather than
leaving the `kvm64` default. A quick check on a guest: `lscpu | grep -i sse4_2`
— if it prints nothing, that VM has the feature-masked CPU that triggers the
hang.

## Proxmox: a create fails with `exit status 255`

**Symptom:** a create dies part-way through provisioning with an error ending in
`exit status 255`, and the streamed output simply stops — the last thing shown is
an Ansible `TASK [...]` banner, with no `fatal:` line, no `PLAY RECAP`, and no
error from the task itself. `sandbar` then removes the partial VM.

**Why:** 255 is `ssh`'s own status, not Ansible's. `sandbar` runs each provisioning
phase as a single ssh session to the guest, and a playbook that genuinely fails a
task exits 2 (or 4 for unreachable, 250 for an internal error) — statuses you
would see reported verbatim. 255 means the layer underneath failed instead: the
connection to the guest dropped, or the remote command was killed by a signal.
The task banner on screen is simply the last one printed before the channel went
away; it is not the task that failed.

Whether `ssh` printed anything of its own is a useful first split. `sandbar` merges
ssh's stderr into the same stream as the guest's output, and ssh reports a
connection it *noticed* failing (`connect to host … failed`, `client_loop: send
disconnect: Broken pipe`, `Connection reset by peer`) even at the quiet log level
`sandbar` uses. A 255 with one of those lines is a connection that broke. A 255 with
no ssh message at all points instead at the remote command being killed by a
signal, which OpenSSH reports as 255 and says nothing about.

Since `sandbar` deletes a partially-built VM, the guest's own logs — the best
evidence for which of those happened — go with it. Two opt-ins change that:

```bash
# Keep the failed VM instead of purging it, so you can inspect the guest.
SAND_KEEP_FAILED=1 sandbar create …

# Write ssh's own protocol log to a file (one per target, appended across every
# connection to it) instead of to the output stream.
SAND_SSH_DEBUG=1 sandbar create …                 # ~/.cache/sandbar/ssh-debug/
SAND_SSH_DEBUG=/path/to/dir sandbar create …      # or a directory you choose
```

With both set, the failure names the log file it wrote, and the guest is still
running. On it, `journalctl -u ssh`, `dmesg`, and `ps` for the `ansible-playbook`
process answer the question the exit status cannot: whether the guest-side run
was still alive when the client gave up (the connection died) or was already gone
(the process died).

A kept VM is **not** usable, holds its VMID, and blocks its own name until you
remove it with `qm destroy <vmid> --purge`. If the create got as far as cloning
your project, it also holds the clone token in the guest's per-org `.env` — so
destroy it once you're done rather than leaving it around.

`SAND_KEEP_FAILED` applies to a create's finalize — everything from the moment
the clone exists. A failure earlier than that (the base template build, or the
clone itself) has no VM to keep. `sandbar reset` already leaves its VM in place when
the finalize fails, so it needs no opt-in.

`SAND_SSH_DEBUG` is not Proxmox-specific: it logs every ssh `sandbar` runs, on any
backend. It does not change scp transfers, which have nowhere to put a log but
the payload stream.

## Two Proxmox VMs flap with "lost the guest connection; retrying"

**Symptom:** with two or more Proxmox VMs running, the board's log fills with
alternating `lost the guest connection to <vm>; retrying in 5s` lines, every
few seconds, forever. One VM alone is fine. You may also see the explicit
refusal: `<a> and <b> both report the guest address <ip>`.

**Why:** the VMs were cloned from a base template built before `sandbar` reset
the template's machine identity. Clones inherited its `/etc/machine-id`,
systemd-networkd derives the DHCP client identifier from that id (the MAC
plays no part), and a DHCP server keyed on client identity hands every clone
the **same lease**. The guests then fight over one address at the ARP layer:
each connection reaches whichever guest most recently won, and every VM's
guest probe keeps killing its rival's. Current builds detect the collision and
refuse the ambiguous address, naming both VMs, instead of silently connecting
to a coin flip.

**Fix:** the template build now strips the machine identity before
templatizing, and the old template is recognized as stale automatically — the
next `sandbar create` rebuilds it. Existing VMs keep the old identity. Reset them from the updated base with
`sandbar reset NAME` or `R` on the tile. A reset deletes guest files unless you
[choose what to preserve](../using-sandbar/reset.md#choose-what-to-keep).
Alternatively, fix each VM in place:

```bash
sudo truncate -s 0 /etc/machine-id && sudo reboot
```

On its next boot the guest generates a fresh identity and gets its own lease.

## `limactl list` fails while a VM is being cloned or deleted

**Symptom:** the fleet briefly disappears from the board, or a headless
`sandbar` command reports it can't list instances — even though nothing is
actually broken.

**Why:** this is an upstream Lima behavior
([lima-vm/lima#5236](https://github.com/lima-vm/lima/issues/5236)).
`limactl clone` creates an instance's directory before it writes that
directory's `lima.yaml`, and `limactl delete` removes the `lima.yaml` before
it removes the directory. In either window, `limactl list` doesn't skip the
half-written instance — it aborts on the first one it can't load and prints
nothing, so *every* instance vanishes from the listing, not just the one
mid-clone or mid-delete. The window is roughly 40–60 seconds for a clone of a
large base image (i.e. most of a create or reset) and sub-second for a
delete.

**Fix:** none needed. `sandbar` recognizes this specific failure and keeps
showing the fleet it already has, with a one-time notice, instead of
flashing empty or reporting every VM as failed. If you see a message about a
VM being cloned or deleted, it's transient — wait for the clone or delete to
finish and the listing recovers on its own. `limactl shell`, `start`, and
`stop` are unaffected; only enumeration (`limactl list`) is subject to this.

## `limactl start` fails with "as events.Event: unexpected end of JSON input"

**Symptom:** with Lima 2.3.0, a create, reset, or start occasionally stops
with a fatal line like:

```text
level=fatal msg="failed to unmarshal `{\"time\":\"…\",\"status\":{\"sshLocalPort\":36889,` as events.Event: unexpected end of JSON input"
```

`sandbar` warns about this when it detects Lima 2.3.0: on stderr for
`sandbar create`, `reset`, and `template snapshot`, and once in the TUI's
Messages log.

**Why:** `limactl start` follows the boot by reading Lima's own event log, and
can read half of an event that is still being written. It then exits with an
error, although the VM keeps booting. Lima 2.3.0 writes many more events
during boot, so this happens much more often than before. The upstream fix is
[lima-vm/lima#5742](https://github.com/lima-vm/lima/pull/5742).

**Fix:** upgrade to Lima 2.3.1 or later, which includes the fix. Until you
do, `sandbar` recognizes this exact failure, shows
`==> Lima 2.3.0 bug: waiting for boot`, and waits up to 10 minutes for the VM
to report `Running` and finish booting. Any other `limactl start` failure is
reported unchanged. If the VM still hasn't booted by then, the error names
this bug so you can tell it apart from an ordinary boot failure.

## A build failed and the tile is red

A red tile means the last provision on that VM failed. Its Ansible log is
still available — press `l` on the tile to reopen it, whether the build is
still running or already finished. You don't need to stay on the progress
view to keep a build going: leaving it (or starting another VM) doesn't
cancel anything, builds keep running in the background, and the tile itself
carries the progress bar and pass/fail state so you can check back later.

## A build looks stuck on one task

Ansible prints a task's banner and then nothing at all until that task returns,
so a slow task and a wedged one look identical on the tile: the same name, the
same bar. To tell them apart, a building tile shows the **current task's elapsed
time**, right-aligned on the `ansible: …` row, once that task has been running
more than ten seconds:

```
ansible: project · 72/72           8m14s
```

A number appearing there means the task is genuinely slow, not that anything is
wrong — under ten seconds nothing is shown, so the row stays quiet through the
hundreds of sub-second tasks a normal run steps through. A timer that keeps
climbing well past what the task should need is the signal worth acting on;
press `l` on the tile to read the log.

Also note the bar reaching 100% does **not** mean the build is done — it tracks
which task the run is on, and the last task still has to finish. A full bar with
a climbing timer is a run working on its final task.

The most common cause of a genuinely slow clone is submodules: `sandbar` clones
recursively, so a small project can pull in a very large one. `rtl_433` is 5 MB
and its test-data submodule is 1.2 GB — a multi-minute clone, all of it under a
single silent task banner.

## VS Code shows a 403 page

**Symptom:** the browser shows a 403 error instead of VS Code, when you open the page or reload it.

**Why:** the browser didn't send this session's token. Either the URL was opened without its `?tkn=…` ending, or the token cookie was replaced. The cookie belongs to the host name, not the port, so another session under the same name replaces it. That happens when you change the address to `127.0.0.1`, or run `c` and `sandbar code` for the same VM at the same time.

**Fix:** open the whole URL sandbar printed, or press `c` on the tile again. Keep the `….localhost` name, and use one session at a time for each VM.

If sandbar itself reports `the server rejected this session's token (403 Forbidden)`, open VS Code again to start a new session on a new port.

## VS Code: the editor never answered

**Symptom:** VS Code doesn't open, and after about 30 seconds sandbar reports `the editor never answered at 127.0.0.1:PORT`.

**Why:** nothing usable answered on the port. For a VM on your machine, the message also names the port, because Lima forwards it to the same number on your workstation. If another program there already uses that number, Lima can't forward it.

**Fix:** open VS Code again. The server picks a new port each time.

## VS Code: the first download takes too long

**Symptom:** sandbar keeps showing `downloading the VS Code server in NAME; this can take several minutes…`, or gives up with `the editor was not ready within 10m0s`.

**Why:** the connection is slow, or the VM's `/tmp` is full. The server is downloaded through `/tmp`, and when that fills up, the server keeps reporting that it is still downloading. sandbar can't tell the two apart, so it waits the full 10 minutes. `/tmp` can fill up while the disk still has space: in a sandbar VM it is held in memory, and limited to half of the VM's memory.

**Fix:** open a shell in the VM and check both:

```console
$ df -h /tmp /var/lib
```

If `/tmp` is nearly full, delete files you don't need from it. If `/var/lib` is, free disk space in the VM. Then open VS Code again. If both have space, the connection is the likely cause, so try again on a faster one.

## VS Code: pages stall in a VM with little memory

**Symptom:** VS Code opens, but loading or reloading a page hangs for 20 seconds or more. Requests that hang aren't refused, so there's no 403.

**Why:** the VM is out of memory. VS Code keeps a process of about 100 MB for each page you've opened, and it stays for a while after you close or reload the page. We saw these stalls in VMs with 1.5 GB of memory after several reloads. They stopped when the VMs had 2.3 GB.

**Fix:** end the session and open VS Code again, which stops those processes. If it keeps happening, give the VM more memory. sandbar's default is 8 GB.

## VS Code: the browser can't find the address

**Symptom:** sandbar reports that VS Code is ready, but the browser says it can't find the server at a name ending in `.localhost`.

**Why:** the browser has to resolve `*.localhost` names to your own machine. Chromium does. sandbar hasn't been tested with Safari or Firefox.

**Fix:** open the URL in Chromium or a browser based on it, such as Chrome.

## Out of disk on the Lima volume

Each VM clone is grown to its configured `--disk` size, and that space has
to actually exist on the volume backing Lima's instance store — cloning
several large VMs can exhaust it even though each individual VM's `--disk`
looked reasonable at create time.

Check free space before it becomes a problem: the TUI header shows free disk
on that volume live, alongside CPU and memory usage, so you can see it
shrinking before a clone fails outright. If you're low, the usual fix is to
delete VMs (or a stale base image) you no longer need with `limactl delete`,
or lower the `--disk` size on future creates.

## Lima is too old to support `clone`

`sandbar` depends on `limactl clone` to make cloning a base image fast. If your
installed Lima predates that command, `sandbar` detects it up front and refuses
with an explicit "your Lima is too old" error rather than failing partway
through a build. Upgrade Lima and try again:

```bash
brew upgrade lima
```

If you didn't install Lima via Homebrew, use whatever method you used
originally — see the [Lima installation docs](https://lima-vm.io/docs/installation/).
