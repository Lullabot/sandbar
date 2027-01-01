package provider

import (
	"bufio"
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lullabot/sandbar/internal/sshconfig"
	"github.com/lullabot/sandbar/internal/vm"
)

var _ SSHEndpointer = (*limaProvider)(nil)

// SSHEndpoint derives the workstation's ssh entry from the ssh.config limactl
// writes into the instance directory, so the entry follows whatever port and
// key Lima chose this boot rather than a guess at them. It reads one file
// through hostFiles and runs nothing.
//
// Only the connection directives are copied. Lima's ControlMaster/ControlPath
// lines name Lima's own master socket; an interactive ssh riding it would
// share (and could tear down) the connection sandbar's playbook mount and
// heartbeat use. The host-key posture is Lima's own: no known_hosts and no
// checking, because a loopback forward port is reused by whichever instance
// boots next, and a pinned key there would refuse every new VM.
func (p *limaProvider) SSHEndpoint(_ context.Context, v vm.VM) (sshconfig.Endpoint, bool, error) {
	if v.Status != "Running" || v.Dir == "" {
		return sshconfig.Endpoint{}, false, nil
	}
	data, err := p.hostFiles.ReadFile(filepath.Join(v.Dir, "ssh.config"))
	if err != nil {
		// A missing or unreadable file means Lima has not (yet) published
		// how to reach the guest: no entry, not a failure to report on
		// every refresh.
		return sshconfig.Endpoint{}, false, nil
	}
	ep, ok := parseLimaSSHConfig(data)
	if !ok {
		return sshconfig.Endpoint{}, false, nil
	}
	ep.VM = v.Name
	ep.KnownHostsFile = "/dev/null"
	ep.StrictHostKeyChecking = false
	return ep, true, nil
}

// parseLimaSSHConfig reads the directives sandbar copies from a Lima
// instance's ssh.config. ssh_config keywords are case-insensitive and the
// first value for a keyword wins, so both rules apply here: Lima lists its own
// key as the first IdentityFile, ahead of any of the user's.
//
// ok is false when HostName or User is missing, and when a ProxyCommand holds
// a control character. A ProxyCommand is executed by the workstation's shell,
// and the managed file would reject that value anyway; refusing it here keeps
// a VM with no usable entry from reaching the writer as one that has one.
func parseLimaSSHConfig(data []byte) (sshconfig.Endpoint, bool) {
	var ep sshconfig.Endpoint
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// ssh_config separates a keyword from its value with whitespace
		// or a single '='.
		name, value := line, ""
		if i := strings.IndexAny(line, " \t="); i >= 0 {
			name, value = line[:i], strings.TrimSpace(line[i:])
			value = strings.TrimSpace(strings.TrimPrefix(value, "="))
		}
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		value = unquoteSSHValue(value)
		switch key {
		case "hostname":
			ep.HostName = value
		case "port":
			port, err := strconv.Atoi(value)
			if err != nil {
				return sshconfig.Endpoint{}, false
			}
			ep.Port = port
		case "user":
			ep.User = value
		case "identityfile":
			ep.IdentityFile = value
		case "proxycommand":
			if hasControlChar(value) {
				return sshconfig.Endpoint{}, false
			}
			ep.ProxyCommand = value
		default:
			continue
		}
		seen[key] = true
	}
	if ep.HostName == "" || ep.User == "" {
		return sshconfig.Endpoint{}, false
	}
	return ep, true
}

func unquoteSSHValue(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return true
		}
	}
	return false
}
