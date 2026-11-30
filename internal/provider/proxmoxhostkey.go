package provider

// proxmoxhostkey.go pins each Proxmox guest's SSH host key and makes every
// guest connection check it.
//
// The pin is needed because of where this provider gets a guest's address: the
// QEMU guest agent, which answers from inside the guest. Matching net0's MAC
// picks the right interface but authenticates nothing, since a guest with root
// can report its own MAC beside any address it likes. Without a pin, sandbar
// would log in with the profile's identity key, and stream secrets, a
// provisioning run or the user's terminal, to whatever machine the guest
// named: another VM, the workstation, any host that trusts that key.
//
// With a pin, ssh completes a connection only to a peer that proves it holds
// the guest's host private key, and public-key authentication is bound to that
// session, so it cannot be relayed elsewhere. A redirect to any other machine
// fails before authentication, with nothing sent. A guest can still copy its
// own host key to another sshd, but that only lets it receive what sandbar
// would have sent it anyway.
//
// The pin lives in the VM's provenance marker (Provenance.HostKeys), in the
// PVE description: the guest cannot write it, and every controller reads it.
// The known_hosts file ssh is pointed at is only a materialization of it.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/lullabot/sandbar/internal/sshx"
	"github.com/lullabot/sandbar/internal/vm"
)

// guestPin is what this process knows about one guest's host-key pin, cached
// beside its address and dropped with it.
type guestPin struct {
	// managed is true when the VM carries a sandbar marker. Only a managed VM is
	// pinned on first use: the base VM while its template is being built has
	// no marker, and has nowhere to record one.
	managed bool
	// keys is the pinned key text (Provenance.HostKeys), or "" when none is
	// recorded yet.
	keys string
}

// hostKeyAlias is the name a guest's pinned key is filed under. ssh matches
// the key by this name instead of by address, so a DHCP lease that moves, or
// an address another VM used before, does not matter. It names the VM because
// ssh prints it when it refuses a key ("Host key for sandbar-vm-web has
// changed"), which is the only explanation an interactive attach gets.
func hostKeyAlias(name string) string { return "sandbar-vm-" + name }

// hostKeyLine matches one key as known_hosts key text: a key type and its
// base64 blob, nothing else. Anything more (a marker such as @cert-authority or
// @revoked, a second host pattern, an option) would change what the
// materialized file trusts, so it is refused rather than written.
var hostKeyLine = regexp.MustCompile(`^[a-z0-9][a-z0-9@.-]*\s+[A-Za-z0-9+/]+={0,2}$`)

// normalizeHostKeys validates key text from a marker, or read back from ssh, and
// returns it one key per line in a stable form. Empty input is an error: a pin
// of nothing would refuse every host, including the guest.
func normalizeHostKeys(text string) (string, error) {
	var keys []string
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) < 2 {
			return "", fmt.Errorf("malformed host key %q", line)
		}
		key := fields[0] + " " + fields[1]
		if !hostKeyLine.MatchString(key) {
			return "", fmt.Errorf("malformed host key %q", line)
		}
		keys = append(keys, key)
	}
	if len(keys) == 0 {
		return "", errors.New("no host key")
	}
	return strings.Join(keys, "\n"), nil
}

// keysFromKnownHosts extracts the key text from a known_hosts file ssh wrote
// while recording a pin. The host field is skipped rather than compared: ssh
// wrote only what this connection accepted, and a user's HashKnownHosts
// setting cannot then hide the key from us.
func keysFromKnownHosts(data []byte) (string, error) {
	var keys []string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 || strings.HasPrefix(fields[0], "#") || strings.HasPrefix(fields[0], "@") {
			continue
		}
		keys = append(keys, fields[1]+" "+fields[2])
	}
	return normalizeHostKeys(strings.Join(keys, "\n"))
}

// knownHostsDir holds the materialized known_hosts files, under this
// endpoint's state directory.
func (p *proxmoxProvider) knownHostsDir() string {
	return filepath.Join(p.files.LimaHome(), "known_hosts")
}

// knownHostsFile writes the known_hosts file for name's pin and returns its
// path. The file is named by a hash of its content, so it is written once and
// never changed: two processes, or two connections in one, that materialize
// the same pin share it, and a new pin is a new file rather than a rewrite
// under a running ssh. The name also keys the ControlMaster socket (see
// sshx.Conn.controlPath), so a master verified against an old pin is never
// reused for a new one.
func (p *proxmoxProvider) knownHostsFile(name, keys string) (string, error) {
	keys, err := normalizeHostKeys(keys)
	if err != nil {
		return "", fmt.Errorf("proxmox: %s's recorded SSH host key: %w", name, err)
	}
	alias := hostKeyAlias(name)
	var content strings.Builder
	for _, k := range strings.Split(keys, "\n") {
		content.WriteString(alias + " " + k + "\n")
	}
	sum := sha256.Sum256([]byte(content.String()))
	dir := p.knownHostsDir()
	path := filepath.Join(dir, hex.EncodeToString(sum[:12]))
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("proxmox: creating %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return "", fmt.Errorf("proxmox: writing %s's known_hosts: %w", name, err)
	}
	_, werr := tmp.WriteString(content.String())
	cerr := tmp.Close()
	if werr == nil && cerr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil || cerr != nil {
		_ = os.Remove(tmp.Name())
		return "", fmt.Errorf("proxmox: writing %s's known_hosts: %w", name, errors.Join(werr, cerr))
	}
	return path, nil
}

// cachedPin returns what this process knows about name's pin.
func (p *proxmoxProvider) cachedPin(name string) guestPin {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.pins[name]
}

func (p *proxmoxProvider) setPin(name string, pin guestPin) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pins[name] = pin
}

// setPinKeys records keys as name's pin after this provider wrote them into the
// marker. An empty value leaves the cache alone: the write carried the stored
// pin across (markManagedUnlocked), or there was none.
func (p *proxmoxProvider) setPinKeys(name, keys string) {
	if keys == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pins[name] = guestPin{managed: true, keys: keys}
}

// guestConn resolves name's address and returns the ssh connection to it,
// pinned to the guest's recorded host key. It is the one way to reach a guest:
// every command, copy, attach, port forward and master stop goes through it.
//
// A managed VM with no recorded key (one created before keys were pinned) is
// pinned here, on its first connection; see pinOnFirstUse.
func (p *proxmoxProvider) guestConn(ctx context.Context, name string) (*sshx.Conn, string, error) {
	ip, pin, err := p.guestAddr(ctx, name)
	if err != nil {
		return nil, "", err
	}
	if pin.managed && pin.keys == "" {
		keys, err := p.pinOnFirstUse(ctx, name, ip)
		if err != nil {
			return nil, "", err
		}
		pin.keys = keys
	}
	h, err := p.sshHost(name, ip, pin.keys)
	if err != nil {
		return nil, "", err
	}
	return h, ip, nil
}

// captureHostKey connects to ip once, accepting whatever host key it presents,
// and returns that key. The connection authenticates and runs `true`, so the
// key is only returned from a host that let the guest's login user in, and it
// is the key the host proved it holds during the handshake; nothing the far
// side merely says about itself is pinned.
func (p *proxmoxProvider) captureHostKey(ctx context.Context, name, ip string) (string, error) {
	dir := p.knownHostsDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("proxmox: creating %s: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".capture-")
	if err != nil {
		return "", fmt.Errorf("proxmox: recording %s's SSH host key: %w", name, err)
	}
	path := f.Name()
	_ = f.Close()
	defer os.Remove(path)

	// Built here rather than by sshHost because it records a pin instead of
	// checking one; everything else about it must match sshHost, the forwarding
	// denial above all, since this connection authenticates to whatever answers.
	h := sshx.New(sshx.Config{
		Host:           ip,
		User:           p.ciUser,
		IdentityPath:   p.identityPath,
		IdentitiesOnly: true,
		DenyForwarding: true,
		KnownHostsFile: path,
		HostKeyAlias:   hostKeyAlias(name),
		RecordHostKey:  true,
	})
	var stderr bytes.Buffer
	if err := p.runSSH(ctx, h.SSHArgv(false, "true"), nil, io.Discard, &stderr); err != nil {
		return "", fmt.Errorf("proxmox: recording %s's SSH host key: %w", name, foldStderr(transportError(err, h), stderr.Bytes()))
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("proxmox: recording %s's SSH host key: %w", name, err)
	}
	keys, err := keysFromKnownHosts(data)
	if err != nil {
		return "", fmt.Errorf("proxmox: recording %s's SSH host key: ssh recorded none (%w)", name, err)
	}
	return keys, nil
}

// pinFreshClone records the host key of a clone that create or reset has just
// booted, replacing any key its marker already carries, and writes an
// in-flight marker first when the clone has none yet. It runs after the boot
// and BEFORE anything else reaches the guest: before finalize, and before a
// reset restores a preserved home, whose contents the old (possibly
// compromised) guest wrote. At this point the guest is a fresh clone of a
// template, so the address its agent reports is the clone's own.
func (p *proxmoxProvider) pinFreshClone(ctx context.Context, cfg vm.CreateConfig, sourceRevision string, out io.Writer) error {
	p.pinMu.Lock()
	defer p.pinMu.Unlock()
	ip, err := p.guestIP(ctx, cfg.Name)
	if err != nil {
		return err
	}
	keys, err := p.captureHostKey(ctx, cfg.Name, ip)
	if err != nil {
		return err
	}
	p.provenanceMu.Lock()
	defer p.provenanceMu.Unlock()
	pv, ok, err := p.ProvenanceOf(ctx, cfg.Name)
	if err != nil {
		return err
	}
	// A clone's description starts as a copy of its template's, and a template
	// can carry a block of its own (a golden template's source revision, a base
	// template's version). That block describes the template, not this VM;
	// writing the key into it would also add the sandbar tag, and other
	// controllers would show the half-built clone as a ready VM named after the
	// template. Only a block naming this VM, such as the in-flight marker a
	// reset writes when it clones, is this VM's own.
	if !ok || pv.Config.Name != cfg.Name {
		pv = NewProvenance(cfg, true)
		pv.BaseRevision = sourceRevision
	}
	pv.HostKeys = keys
	if err := p.markManagedUnlocked(ctx, cfg.Name, pv); err != nil {
		return fmt.Errorf("proxmox: recording %s's SSH host key: %w", cfg.Name, err)
	}
	progress(out, "Recorded %s's SSH host key; sandbar will refuse any other host that answers at its address\n", cfg.Name)
	return nil
}

// pinOnFirstUse pins a managed VM whose marker has no host key yet: a VM
// created before sandbar pinned keys. This connection is made exactly as every
// connection was before pinning existed, trusting whatever answers at the
// address the guest agent reports; recording what it finds closes that
// exposure from the next connection on. The alternative, refusing to connect
// until the user resets the VM, would leave every existing VM open in the same
// way until then, or unusable.
//
// If the marker cannot be written, the key is still pinned for the rest of
// this process, and the next process tries again.
func (p *proxmoxProvider) pinOnFirstUse(ctx context.Context, name, ip string) (string, error) {
	p.pinMu.Lock()
	defer p.pinMu.Unlock()
	// Another connection may have pinned it while this one waited.
	if pin := p.cachedPin(name); pin.keys != "" {
		return pin.keys, nil
	}
	keys, err := p.captureHostKey(ctx, name, ip)
	if err != nil {
		return "", err
	}
	p.setPin(name, guestPin{managed: true, keys: keys})

	p.provenanceMu.Lock()
	defer p.provenanceMu.Unlock()
	pv, ok, err := p.ProvenanceOf(ctx, name)
	if err == nil && ok && pv.HostKeys != "" {
		// Another controller pinned it first. Theirs is the record every
		// controller will use, so this process follows it too.
		p.setPin(name, guestPin{managed: true, keys: pv.HostKeys})
		return pv.HostKeys, nil
	}
	if err == nil && ok {
		pv.HostKeys = keys
		err = p.markManagedUnlocked(ctx, name, pv)
	}
	if err == nil && !ok {
		err = errors.New("its sandbar marker is gone")
	}
	if err != nil {
		p.notice(fmt.Sprintf("%s: pinned its SSH host key for this session only; recording it failed (%v), so the next session will pin it again", name, err))
		return keys, nil
	}
	p.notice(fmt.Sprintf("%s: recorded its SSH host key on this first connection since upgrading; sandbar now refuses any other host that answers at its address", name))
	return keys, nil
}

// hostKeyMismatch is the error for a connection ssh refused because the host
// did not present name's pinned key. It deliberately does not wrap ssh's exit
// status: that is 255, which reads as a dropped connection, and a reset retries
// those. A refused key is not worth waiting out.
func (p *proxmoxProvider) hostKeyMismatch(name, ip string) error {
	// Forget the address and the pin, so the next attempt re-reads both. If
	// another controller rebuilt the VM, its marker holds the new pin.
	p.invalidateGuest(name)
	return fmt.Errorf("proxmox: the host answering at %s, the address %s's guest agent reported, is not %s: it did not present the SSH host key sandbar recorded for %s, so sandbar refused to log in or send it anything. "+
		"The guest agent runs inside the VM, so this is either a misconfigured network or the guest pointing sandbar at another machine. "+
		"If %s was rebuilt or given new host keys outside sandbar, `sandbar reset %s` re-establishes trust", ip, name, name, name, name, name)
}

// stderrWatch passes ssh's stderr through to w while keeping a copy, so a
// caller that merges stderr into its output can still tell afterwards whether
// ssh refused the host key. Only ssh's own messages arrive before a refusal,
// so the copy is bounded.
type stderrWatch struct {
	w   io.Writer
	buf bytes.Buffer
}

const stderrWatchMax = 64 << 10

func (s *stderrWatch) Write(b []byte) (int, error) {
	if room := stderrWatchMax - s.buf.Len(); room > 0 {
		s.buf.Write(b[:min(len(b), room)])
	}
	if s.w == nil {
		return len(b), nil
	}
	return s.w.Write(b)
}

// guestError turns a failed guest command into the error the caller returns:
// a refused host key becomes hostKeyMismatch, anything else gets the usual
// transport annotation.
func (p *proxmoxProvider) guestError(err error, h *sshx.Conn, name, ip string, stderr []byte) error {
	if sshx.IsTransportFailure(err) && sshx.HostKeyRejected(stderr) {
		return p.hostKeyMismatch(name, ip)
	}
	return transportError(err, h)
}

// notice reports a one-time event the user should hear about. A CLI command
// sets a writer (SetNoticeWriter); the TUI collects them on each refresh
// (Notices) for its message log.
func (p *proxmoxProvider) notice(msg string) {
	p.mu.Lock()
	w := p.noticeOut
	if w == nil {
		p.notices = append(p.notices, msg)
	}
	p.mu.Unlock()
	if w != nil {
		fmt.Fprintln(w, "note:", msg)
	}
}

// Notices returns and clears the notices collected since the last call.
func (p *proxmoxProvider) Notices() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := p.notices
	p.notices = nil
	return n
}

// SetNoticeWriter sends notices straight to w instead of collecting them.
func (p *proxmoxProvider) SetNoticeWriter(w io.Writer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noticeOut = w
}

var _ Noticer = (*proxmoxProvider)(nil)
