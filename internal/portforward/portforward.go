// Package portforward holds the workstation half of reaching a guest port:
// picking a free local port and supervising the forwarder child that
// provider.Provider.ForwardArgv describes. The browser review and the browser
// editor share it, so "no forwarder outlives its session" is implemented once.
package portforward

import (
	"context"
	"errors"
	"io"
	"net"
	"os/exec"
	"time"
)

// waitDelay bounds how long a killed forwarder may hold its pipes before they
// are closed out from under it — the same hazard, and the same remedy, as
// internal/sshx.WaitDelay (an ssh child can outlive the process that spawned
// it and keep the pipes open forever).
const waitDelay = 2 * time.Second

// FreePort asks the kernel for an unused loopback port and immediately gives
// it back, for use as the near end of an ssh -L. The gap between letting go
// and ssh binding it is a real (if tiny) race, and a loss surfaces as the
// forwarder failing to start rather than as silent misbehaviour.
//
// This is only ever the WORKSTATION's end. The guest's port is the guest
// server's to choose, and nothing here can influence it.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Start runs argv as a long-lived child and returns a stop function that kills
// it AND waits for it to be reaped, so a caller's `defer stop()` genuinely
// means "no forwarder outlives this call". A plain kill would leave a zombie
// and, worse, would return before the workstation port was released.
//
// exited is closed once the child is gone and all its output has reached out,
// for a caller whose session must end when its forward does.
func Start(ctx context.Context, argv []string, out io.Writer) (stop func(), exited <-chan struct{}, err error) {
	if len(argv) == 0 {
		return nil, nil, errors.New("no forwarder command to run")
	}
	// A child context, not ctx itself: the forward must also be killable on
	// the success path, where ctx is still very much alive.
	cctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.WaitDelay = waitDelay
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, nil, err
	}
	reaped := make(chan struct{})
	go func() {
		defer close(reaped)
		_ = cmd.Wait()
	}()
	return func() {
		cancel()
		<-reaped
	}, reaped, nil
}
