package provider

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lullabot/sandbar/internal/lima"
	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

// limaSSHConfigFixture is the shape limactl writes to <instance>/ssh.config:
// indented directives, a quoted IdentityFile (Lima lists its own key first and
// may add the user's), and connection-sharing lines that belong to Lima's own
// master and must never be copied into the workstation's entry.
const limaSSHConfigFixture = `Host lima-dev
  IdentityFile "/home/u/.lima/_config/user"
  IdentityFile "/home/u/.ssh/id_ed25519"
  StrictHostKeyChecking no
  UserKnownHostsFile /dev/null
  NoHostAuthenticationForLocalhost yes
  PreferredAuthentications publickey
  Compression no
  BatchMode yes
  IdentitiesOnly yes
  GSSAPIAuthentication no
  Ciphers "^aes128-gcm@openssh.com,aes256-gcm@openssh.com"
  ControlMaster auto
  ControlPath "/home/u/.lima/dev/ssh.sock"
  ControlPersist yes
  User u
  Hostname 127.0.0.1
  Port 41234
`

func writeSSHConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ssh.config"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestLimaSSHEndpointFromInstanceConfig(t *testing.T) {
	dir := writeSSHConfig(t, limaSSHConfigFixture)
	p := &limaProvider{hostFiles: lima.LocalFiles()}

	got, ok, err := SSHEndpointOf(context.Background(), p, vm.VM{Name: "dev", Status: "Running", Dir: dir})
	if err != nil || !ok {
		t.Fatalf("SSHEndpointOf = ok %v, err %v; want an entry", ok, err)
	}
	want := sshconfig.Endpoint{
		VM:                    "dev",
		HostName:              "127.0.0.1",
		Port:                  41234,
		User:                  "u",
		IdentityFile:          "/home/u/.lima/_config/user",
		KnownHostsFile:        "/dev/null",
		StrictHostKeyChecking: false,
	}
	if got != want {
		t.Errorf("endpoint =\n  %+v\nwant\n  %+v", got, want)
	}

	// The writer validates every endpoint; one copied from Lima must pass.
	got.ProfileID, got.ProfileName = "local", "Local"
	res, err := sshconfig.File{Path: filepath.Join(t.TempDir(), "config")}.ReplaceProfile("local", []sshconfig.Endpoint{got})
	if err != nil || len(res.Rejected) != 0 || !res.Changed {
		t.Errorf("ReplaceProfile = %+v, %v; want the entry written", res, err)
	}
}

// Keys are case-insensitive in ssh_config, and a ProxyCommand Lima emitted
// is the only way to reach some guests, so it is carried across.
func TestLimaSSHEndpointCaseInsensitiveKeysAndProxyCommand(t *testing.T) {
	dir := writeSSHConfig(t, "Host lima-dev\n  HOSTNAME 127.0.0.1\n  user \"u\"\n  identityfile /k\n  PORT=22\n  proxycommand /usr/bin/nc %h %p\n")
	p := &limaProvider{hostFiles: lima.LocalFiles()}

	got, ok, err := p.SSHEndpoint(context.Background(), vm.VM{Name: "dev", Status: "Running", Dir: dir})
	if err != nil || !ok {
		t.Fatalf("SSHEndpoint = ok %v, err %v; want an entry", ok, err)
	}
	if got.HostName != "127.0.0.1" || got.User != "u" || got.IdentityFile != "/k" || got.Port != 22 || got.ProxyCommand != "/usr/bin/nc %h %p" {
		t.Errorf("endpoint = %+v", got)
	}
}

func TestLimaSSHEndpointAbsent(t *testing.T) {
	full := writeSSHConfig(t, limaSSHConfigFixture)
	noUser := writeSSHConfig(t, "Host lima-dev\n  Hostname 127.0.0.1\n  Port 22\n")
	noHost := writeSSHConfig(t, "Host lima-dev\n  User u\n  Port 22\n")
	badProxy := writeSSHConfig(t, "Host lima-dev\n  Hostname 127.0.0.1\n  User u\n  ProxyCommand nc\t%h\n")
	p := &limaProvider{hostFiles: lima.LocalFiles()}

	for name, v := range map[string]vm.VM{
		"stopped":       {Name: "dev", Status: "Stopped", Dir: full},
		"missing file":  {Name: "dev", Status: "Running", Dir: t.TempDir()},
		"no dir":        {Name: "dev", Status: "Running"},
		"no user":       {Name: "dev", Status: "Running", Dir: noUser},
		"no host":       {Name: "dev", Status: "Running", Dir: noHost},
		"control chars": {Name: "dev", Status: "Running", Dir: badProxy},
	} {
		if _, ok, err := p.SSHEndpoint(context.Background(), v); ok || err != nil {
			t.Errorf("%s: ok %v, err %v; want no entry and no error", name, ok, err)
		}
	}
}

// Remote Lima embeds the local provider, so without its override it would
// read the remote instance's ssh.config and publish a loopback port on the
// remote host, authenticated by a key that lives there too.
func TestRemoteLimaSSHEndpointNeverOffered(t *testing.T) {
	dir := writeSSHConfig(t, limaSSHConfigFixture)
	p := &remoteLimaProvider{limaProvider: &limaProvider{hostFiles: lima.LocalFiles()}}

	if _, ok, err := SSHEndpointOf(context.Background(), p, vm.VM{Name: "dev", Status: "Running", Dir: dir}); ok || err != nil {
		t.Errorf("remote Lima: ok %v, err %v; want no entry", ok, err)
	}
}
