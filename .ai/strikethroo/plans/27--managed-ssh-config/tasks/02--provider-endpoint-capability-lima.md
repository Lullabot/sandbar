---
id: 2
group: "provider-endpoints"
dependencies: [1]
status: "pending"
created: 2026-12-11
skills:
  - go
  - lima
complexity_score: 4
---
# Add the optional `provider.SSHEndpointer` capability and implement it for local Lima

## Objective
Define an optional provider capability that reports how a workstation `ssh` reaches one VM, implement it for local Lima from the instance's own `ssh.config`, and make sure remote Lima does NOT provide it.

## Skills Required
Go; Lima's instance layout and generated `ssh.config`.

## Acceptance Criteria
- [ ] `internal/provider` declares `type SSHEndpointer interface { SSHEndpoint(ctx context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) }`. `ok=false` means "no entry for this VM right now" and is not an error. Its doc comment says that callers detect support with a type assertion, like `VMHostMemoryProvider`.
- [ ] Add a helper, `provider.SSHEndpointOf(p Provider, ctx, v)`, that performs the type assertion and returns `ok=false` for a provider without the capability.
- [ ] `*limaProvider` implements it by reading `<v.Dir>/ssh.config` through `p.hostFiles`.
  - It copies `Hostname`, `Port`, `User` and the first `IdentityFile`. Keys are matched case-insensitively, and surrounding quotes are stripped from values.
  - It also copies a `ProxyCommand` if Lima emitted one.
  - It sets KnownHostsFile `/dev/null` and StrictHostKeyChecking false, matching Lima's own posture.
  - It returns `ok=false` when the VM isn't Running, the file is missing, or HostName or User is empty.
  - Profile ID and name are left blank; the caller fills them in.
- [ ] `*remoteLimaProvider` overrides `SSHEndpoint` and always returns `ok=false`. It embeds `*limaProvider`, so without the override it would inherit an entry pointing at a remote-host loopback port the workstation can't reach. Its comment explains why: the guest accepts only Lima's key, which lives on the remote host.
- [ ] Tests in `internal/provider`:
  - parse a fixture `ssh.config` in Lima's real format (indented directives, quoted IdentityFile, `ControlMaster`/`ControlPath` lines that must NOT be copied) and assert on the resulting Endpoint;
  - a stopped VM gives `ok=false`;
  - remote Lima gives `ok=false`.
  - `go test ./internal/provider/ -run SSHEndpoint` passes.
- [ ] `gofmt` is clean and `go vet ./internal/provider/` passes.

## Technical Requirements
- Use the existing `lima.HostFiles` seam (`ReadFile`), as `lima.GuestUserVia` does in `internal/lima/guest.go`.
- No subprocess, no `limactl` invocation.
- Check the `limaRunning` status constant used elsewhere in the provider package or `vm`.

## Input Dependencies
Task 1: `sshconfig.Endpoint`.

## Output Artifacts
`provider.SSHEndpointer`, `provider.SSHEndpointOf`, and the local Lima implementation. Task 3 implements the same interface, and task 4 calls `SSHEndpointOf`.

## Implementation Notes
<details>
Lima's ssh.config looks roughly like this:

```
Host lima-dev
  IdentityFile "/home/u/.lima/_config/user"
  StrictHostKeyChecking no
  UserKnownHostsFile /dev/null
  NoHostAuthenticationForLocalhost yes
  ...
  ControlMaster auto
  ControlPath "/home/u/.lima/dev/ssh.sock"
  ControlPersist yes
  User u
  Hostname 127.0.0.1
  Port 41234
```

Copy only the connection directives listed above. If a real instance exists on this machine (`ls ~/.lima/*/ssh.config`), compare your fixture with it. Test philosophy: write a few tests, mostly integration, and only for custom logic such as this parser.
</details>
