---
id: 3
group: "provider-endpoints"
dependencies: [1, 2]
status: "completed"
created: 2026-12-11
skills:
  - go
  - proxmox-ssh-pinning
complexity_score: 6
complexity_notes: "Two constraints must hold together: the polling-path rule (no per-VM API call per refresh) and the host-key pin rule (no entry without a recorded pin; never trigger pinOnFirstUse from here)."
---
# Implement `SSHEndpoint` for the Proxmox provider using the cached guest address and the recorded host-key pin

## Objective
Give each running, pinned Proxmox VM an endpoint whose `ssh` checks the same pinned host key sandbar checks, without adding a per-VM API call to the board's polling path.

## Skills Required
Go; the Proxmox provider's guest-address cache and host-key pinning (`internal/provider/proxmox.go`, `proxmoxhostkey.go`, `proxmoxcache.go`).

## Acceptance Criteria
- [x] `*proxmoxProvider` implements `SSHEndpoint`. When the VM is Running, it returns:
  - HostName: the address from `guestAddr`;
  - User: `p.ciUser`;
  - IdentityFile: `p.identityPath`, already ~-expanded;
  - KnownHostsFile: the path `p.knownHostsFile(name, pin.keys)` returns;
  - HostKeyAlias: `hostKeyAlias(name)`;
  - StrictHostKeyChecking: true;
  - Port: 0.
- [x] It returns `ok=false` with no error when the VM isn't Running, when the pin has no keys (a marker from before pinning), or when the address can't be resolved yet. A guest-agent failure or backoff is `ok=false`, not an error that fails the whole write. It never calls `pinOnFirstUse` or opens an ssh connection.
- [x] Address resolution goes through `guestAddr`, whose cache and `isPoll` backoff already exist. A caller passing a `provider.AsPoll` context gets the per-VM agent backoff. A VM whose address is already cached costs no API call.
- [x] A test shows that calling `SSHEndpoint` for every VM of an N-VM fleet with cached addresses makes no further API requests. Extend `TestProxmoxRefreshCostDoesNotGrowWithFleetSize`, or add a sibling with the same fake API counter.
- [x] Tests cover:
  - a pinned VM yields a strict endpoint whose known_hosts file exists and contains `sandbar-vm-<name>`;
  - an unpinned managed VM yields `ok=false`, and the fake records no ssh or pin attempt;
  - a stopped VM yields `ok=false`.
- [x] `go test ./internal/provider/ -run 'Proxmox.*SSHEndpoint|TestProxmoxRefreshCost'` passes, and `gofmt` and `go vet` are clean.

## Technical Requirements
- Never build an `sshx.Conn` here; this method only describes the connection.
- The guest-agent address authenticates nothing (AGENTS.md). That is acceptable only because the entry pins the host key. Never emit a Proxmox entry with StrictHostKeyChecking false.

## Input Dependencies
Task 1 (`sshconfig.Endpoint`); Task 2 (`provider.SSHEndpointer` interface).

## Output Artifacts
Proxmox `SSHEndpoint` implementation and tests.

## Implementation Notes
<details>
- Read `guestAddr` (proxmox.go ~1156): it returns `(ip, guestPin, error)`, and `guestPin` has `managed` and `keys`. Using `guestAddr` rather than `guestConn` is the important part, because `guestConn` would pin on first use.
- Whether the VM is running can come from `v.Status` (the `vm.VM` passed in), which avoids another lookup.
- `knownHostsFile` writes a content-hashed, write-once file; calling it again is cheap (one `os.Stat`).
- Look at the existing Proxmox test fakes in `proxmox_test.go` / `proxmoxload_test.go` for the API counter and pin fixtures.
- Test philosophy: write a few tests, mostly integration, covering only the critical behaviours listed.
</details>
