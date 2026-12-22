// Package webeditor runs ONE browser VS Code session against ONE guest VM: it
// installs the VS Code CLI in the guest if it is missing, starts `code
// serve-web` there, makes its port reachable from the workstation, waits for
// it to answer, opens a browser, and stops everything when the session ends.
//
// It lives in internal/ because both entry points use it: the TUI's `c` verb,
// which cannot import a main package, and `sandbar code`. It follows the
// structure of internal/landreview, the other browser session, and differs in
// its end: nothing in the guest finishes an editor session, so it lasts until
// the caller cancels it.
//
// These are security properties, not style:
//
//   - The server binds the guest's loopback only. It serves a terminal, so on
//     a VM's network address it would hand out a shell.
//   - The server requires a random token. Loopback alone is not enough: a
//     tokenless server accepts any Host header, so a web page could reach it
//     through DNS rebinding.
//   - The token reaches the guest over stdin, never as an argument, and is
//     removed from every error and every line of output except the one URL the
//     user needs.
package webeditor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lullabot/sandbar/internal/portforward"
	"github.com/lullabot/sandbar/internal/registry"
	"github.com/lullabot/sandbar/internal/sshx"
	"github.com/lullabot/sandbar/internal/vm"
)

const (
	// installTimeout bounds the CLI install, just past the guest's own limit
	// on the download so that the guest's explanation wins.
	installTimeout = 10 * time.Minute
	// startTimeout bounds the wait for the server to announce its port.
	startTimeout = 30 * time.Second
	// readyTimeout bounds the wait for the editor page. The first request
	// makes the CLI download the server, which a slow connection can stretch
	// to minutes.
	readyTimeout = 10 * time.Minute
	// reachTimeout bounds how long nothing recognisable may answer. A port
	// that is not getting through will not improve over readyTimeout.
	reachTimeout = 30 * time.Second
	// pollInterval is the gap between readiness attempts.
	pollInterval = 250 * time.Millisecond
	// probeTimeout bounds ONE readiness attempt.
	probeTimeout = 15 * time.Second
	// stopTimeout bounds the wait for the guest to stop its processes. It is
	// longer than runScript's own TERM and KILL waits together.
	stopTimeout = 10 * time.Second
	// cancelGrace is how long an unexpected end waits for a cancellation that
	// explains it. A ctrl-C reaches the ssh and limactl children at the same
	// moment as sandbar, so their deaths can be noticed first.
	cancelGrace = 250 * time.Millisecond
)

// Provider is the narrow provider.Provider surface an editor session needs.
type Provider interface {
	Shell(ctx context.Context, name string, stdin io.Reader, out io.Writer, argv ...string) error
	ShellOut(ctx context.Context, name string, argv ...string) ([]byte, error)
	ForwardArgv(v vm.VM, hostPort, guestPort int) []string
}

// Session is one editor session. Provider, VM and Scope are the job; Open and
// OnReady are optional; the rest are seams with production defaults.
type Session struct {
	// Provider is the backend the guest commands run through.
	Provider Provider
	// VM is the running guest to edit in.
	VM vm.VM
	// Scope is the connection VM belongs to. With the VM's name it decides
	// the session's hostname, so equal names in two profiles stay apart.
	Scope registry.Scope
	// Open opens a URL in the workstation's browser. A nil Open skips it, and
	// an error from it is reported but does not end the session.
	Open func(ctx context.Context, url string) error
	// OnReady receives the full URL, token included, once the editor answers
	// and before Open is called. It runs on Run's goroutine.
	OnReady func(url string)

	// PickPort returns a free WORKSTATION port, the near end of a forward.
	PickPort func() (int, error)
	// ReadyTimeout, ReachTimeout and PollInterval replace the constants of
	// the same names.
	ReadyTimeout time.Duration
	ReachTimeout time.Duration
	PollInterval time.Duration

	// root replaces guestRoot.
	root string
}

var (
	errServerGone  = errors.New("the VS Code server stopped")
	errForwardGone = errors.New("the port forward stopped")
	errRejected    = errors.New("the server rejected this session's token (403 Forbidden)")
)

// serveReadyRe matches the line the CLI prints once it listens, the only way
// to learn the port it chose. It waits for the WHOLE line: a transport can
// split a write inside the port number, and half a number is still a number.
var serveReadyRe = regexp.MustCompile(`(?m)^Web UI available at http://127\.0\.0\.1:([0-9]{1,5})(?:[/?][^\r\n]*)?\r?\n`)

func parsePort(out string) int {
	m := serveReadyRe.FindStringSubmatch(out)
	if m == nil {
		return 0
	}
	port, err := strconv.Atoi(m[1])
	if err != nil || port > 65535 {
		return 0
	}
	return port
}

// Run performs the whole session. It blocks until ctx is cancelled or the
// session dies, and returns only after stopping what it started.
//
// Cancelling ctx once the editor is ready is the normal end and returns nil;
// cancelling earlier returns an error matching ctx.Err(). Short progress lines
// go to w, including the URL. Like landreview's Run it installs no signal
// handler and never writes to os.Stdout, because the TUI calls it too.
func (s *Session) Run(ctx context.Context, w io.Writer) error {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return fmt.Errorf("creating a session token: %w", err)
	}
	token := hex.EncodeToString(secret)
	return cleanErr(s.run(ctx, w, token), token)
}

func (s *Session) run(ctx context.Context, w io.Writer, token string) error {
	fmt.Fprintf(w, "preparing VS Code in %s (first use installs its CLI)…\n", s.VM.Name)
	if err := s.install(ctx); err != nil {
		return err
	}

	// Detached from ctx on purpose: cancelling the command kills the transport
	// and leaves the guest to notice, while closing stdin lets the guest stop
	// the server and say so. Unmultiplexed because it runs for hours, and must
	// neither become nor ride the master that every other command shares.
	srvCtx, killTransport := context.WithCancel(sshx.WithoutMux(context.WithoutCancel(ctx)))
	//
	// Stdin is an *os.File because exec hands that to the child directly. For
	// any other reader it starts a copier, which Wait waits for even after
	// WaitDelay, so a server that died by itself would go unnoticed for as long
	// as stdin stayed open. The write end closes with this process however it
	// ends, which is what stops the guest after a kill -9.
	stdin, release, err := os.Pipe()
	if err != nil {
		killTransport()
		return fmt.Errorf("opening a pipe to %s: %w", s.VM.Name, err)
	}
	// Far below a pipe's capacity, so this cannot block on a reader.
	if _, err := io.WriteString(release, token+"\n"); err != nil {
		killTransport()
		stdin.Close()
		release.Close()
		return fmt.Errorf("opening a pipe to %s: %w", s.VM.Name, err)
	}
	var srvOut, fwdOut tail
	var srvErr error
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		defer stdin.Close()
		srvErr = s.Provider.Shell(srvCtx, s.VM.Name, stdin, &srvOut, "sh", "-c", runScript, "sh", s.guestRoot())
	}()
	defer func() {
		release.Close()
		select {
		case <-exited:
		case <-time.After(stopTimeout):
			fmt.Fprintf(w, "%s did not confirm that VS Code stopped; closing the connection\n", s.VM.Name)
		}
		killTransport()
		<-exited
	}()

	// ended explains why a wait was cut short. The guest's and forwarder's
	// output is complete by the time their channels close.
	ended := func(err error) error {
		if cancelled(ctx) {
			return fmt.Errorf("VS Code in %s was cancelled: %w", s.VM.Name, ctx.Err())
		}
		if errors.Is(err, errServerGone) && srvErr != nil {
			err = fmt.Errorf("%w: %w", err, srvErr)
		}
		return fmt.Errorf("VS Code in %s: %w%s%s", s.VM.Name, err, srvOut.detail(), fwdOut.detail())
	}

	guestPort, err := s.awaitPort(ctx, &srvOut, exited)
	if err != nil {
		return ended(err)
	}

	// A nil ForwardArgv means the backend already puts the guest's port on
	// the workstation's loopback under the same number (local Lima). Asking
	// before picking a port keeps a failing picker from ending a session that
	// was never going to use one.
	hostPort := guestPort
	var forwardGone <-chan struct{} // nil, so it never fires, without a forward
	if s.Provider.ForwardArgv(s.VM, guestPort, guestPort) != nil {
		if hostPort, err = s.pickPort(); err != nil {
			return fmt.Errorf("picking a free workstation port for VS Code: %w", err)
		}
		stop, gone, err := portforward.Start(ctx, s.Provider.ForwardArgv(s.VM, hostPort, guestPort), &fwdOut)
		if err != nil {
			return fmt.Errorf("starting the port forward to %s: %w", s.VM.Name, err)
		}
		defer stop()
		forwardGone = gone
	}

	if err := s.awaitReady(ctx, w, hostPort, token, exited, forwardGone); err != nil {
		if forwardGone == nil && !errors.Is(err, errServerGone) {
			err = fmt.Errorf("%w%s", err, portConflictHint(hostPort))
		}
		return ended(err)
	}

	url := fmt.Sprintf("http://%s.localhost:%d/?tkn=%s", hostLabel(s.Scope, s.VM.Name), hostPort, token)
	fmt.Fprintf(w, "VS Code for %s is ready at %s\n", s.VM.Name, url)
	if s.OnReady != nil {
		s.OnReady(url)
	}
	if s.Open != nil {
		if err := s.Open(ctx, url); err != nil && ctx.Err() == nil {
			// Not fatal: the server is up and the URL is on screen.
			fmt.Fprintf(w, "could not open a browser (%s); open the URL above yourself\n", clean(err.Error(), token))
		}
	}

	select {
	case <-ctx.Done():
		return nil
	case <-exited:
		err = errServerGone
	case <-forwardGone:
		err = errForwardGone
	}
	if cancelled(ctx) {
		return nil
	}
	return ended(err)
}

// install makes sure the guest has a working CLI.
func (s *Session) install(ctx context.Context) error {
	ictx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	var out tail
	err := s.Provider.Shell(ictx, s.VM.Name, nil, &out, "sh", "-c", installScript, "sh", s.guestRoot())
	if err == nil {
		return nil
	}
	if cancelled(ctx) {
		err = ctx.Err()
	}
	return fmt.Errorf("installing the VS Code CLI in %s: %w%s", s.VM.Name, err, out.detail())
}

// awaitPort waits for the server to announce the port it chose.
func (s *Session) awaitPort(ctx context.Context, out *tail, exited <-chan struct{}) (int, error) {
	deadline := time.After(startTimeout)
	for {
		if port := parsePort(out.String()); port != 0 {
			return port, nil
		}
		select {
		case <-exited:
			return 0, errServerGone
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-deadline:
			return 0, fmt.Errorf("the server did not report its port within %s", startTimeout)
		case <-time.After(s.pollInterval()):
		}
	}
}

// awaitReady polls until the editor page is served.
//
// It keeps two budgets. While the server is downloading, or has accepted a
// request and not answered yet, only the long one runs. While nothing usable
// answers at all, the short one does, so a port that will never work is
// reported in seconds and not after the full download allowance.
func (s *Session) awaitReady(ctx context.Context, w io.Writer, port int, token string, exited, forwardGone <-chan struct{}) error {
	addr := "127.0.0.1:" + strconv.Itoa(port)
	readyWithin, reachWithin := s.ReadyTimeout, s.ReachTimeout
	if readyWithin <= 0 {
		readyWithin = readyTimeout
	}
	if reachWithin <= 0 {
		reachWithin = reachTimeout
	}
	deadline := time.Now().Add(readyWithin)
	lastContact := time.Now()
	announced := false
	for {
		state, err := probe(ctx, addr, token)
		switch {
		case state == probeReady:
			return nil
		case errors.Is(err, errRejected):
			return err
		case state == probeDownloading && !announced:
			announced = true
			fmt.Fprintf(w, "downloading the VS Code server in %s; this can take several minutes…\n", s.VM.Name)
		}
		if state != probeUnusable {
			lastContact = time.Now()
		}
		select {
		case <-exited:
			return errServerGone
		case <-forwardGone:
			return errForwardGone
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.pollInterval()):
		}
		if time.Since(lastContact) > reachWithin {
			return fmt.Errorf("the editor never answered at %s: %w", addr, err)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("the editor was not ready within %s", readyWithin)
		}
	}
}

type probeState int

const (
	probeUnusable probeState = iota
	probeDownloading
	probeWaiting
	probeReady
)

// workbenchMark is in the editor page's own markup, and distinguishes it from
// whatever else might be answering on this port.
const workbenchMark = `id="vscode-workbench-web-configuration"`

// probeClient follows no redirect, which could carry the token to another
// service, and pools no connection on a port a browser is about to use. Its
// transport has no Proxy, so an HTTP_PROXY setting cannot route it elsewhere.
var probeClient = &http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// probe asks for the editor page once. A completed request is needed because
// `ssh -L` accepts connections before anything listens in the guest. The token
// goes in the cookie, since `?tkn=` answers with a redirect.
func probe(ctx context.Context, addr, token string) (probeState, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/", nil)
	if err != nil {
		return probeUnusable, err
	}
	req.AddCookie(&http.Cookie{Name: "vscode-tkn", Value: token})
	resp, err := probeClient.Do(req)
	if errors.Is(err, context.DeadlineExceeded) {
		// Something took the request and is still working on it: the CLI does
		// this while it asks Microsoft for the current release.
		return probeWaiting, err
	}
	if err != nil {
		return probeUnusable, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusAccepted:
		return probeDownloading, nil
	case http.StatusForbidden:
		return probeUnusable, errRejected
	case http.StatusOK:
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return probeUnusable, err
		}
		if strings.Contains(string(body), workbenchMark) {
			return probeReady, nil
		}
		return probeUnusable, errors.New("something answered, but not with VS Code's page; another program probably holds this port")
	default:
		// The server explains a failed download in the body.
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return probeUnusable, fmt.Errorf("the answer was %s: %s", resp.Status, body)
	}
}

// portConflictHint covers local Lima, which forwards a guest port to the same
// number here and reports a number already in use only in its own log.
func portConflictHint(port int) string {
	return fmt.Sprintf("\n(the guest chose port %d, and Lima forwards it to the same port on this machine; "+
		"if another program here uses %d, try again to get a different port)", port, port)
}

// cancelled reports whether ctx is cancelled, or is about to be: see
// cancelGrace.
func cancelled(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(cancelGrace):
		return false
	}
}

func (s *Session) guestRoot() string {
	if s.root != "" {
		return s.root
	}
	return guestRoot
}

func (s *Session) pickPort() (int, error) {
	if s.PickPort != nil {
		return s.PickPort()
	}
	return portforward.FreePort()
}

func (s *Session) pollInterval() time.Duration {
	if s.PollInterval > 0 {
		return s.PollInterval
	}
	return pollInterval
}
