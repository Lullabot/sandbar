package portforward

import (
	"bytes"
	"context"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestFreePortReturnsABindableLoopbackPort(t *testing.T) {
	port, err := FreePort()
	if err != nil {
		t.Fatalf("FreePort: %v", err)
	}
	if port <= 0 || port > 65535 {
		t.Fatalf("FreePort = %d, want a usable TCP port", port)
	}
	// The port must have been RELEASED, not held: an ssh -L is about to bind
	// this same number as the near end of the forward.
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatalf("listening on the port FreePort just returned: %v", err)
	}
	_ = l.Close()
}

// TestStopKillsAndReapsTheChild is the anti-orphan guarantee at the level that
// actually spawns a process. stop() returning is only meaningful because it
// waits on cmd.Wait(), which the OS answers solely once the child is gone — so
// a stop() that returns in well under the child's own 60-second lifetime IS
// the proof that it was killed and reaped, with no pid probing needed.
func TestStopKillsAndReapsTheChild(t *testing.T) {
	sh := lookSh(t)
	out, w := io.Pipe()
	// `exec sleep` so the process the child context kills is the sleeping one
	// itself, not a shell holding it.
	stop, exited, err := Start(context.Background(), []string{sh, "-c", "echo forwarding; exec sleep 60"}, w)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Wait for the child to prove it is really running before killing it, so a
	// start that silently failed cannot pass this test.
	if _, err := io.ReadFull(out, make([]byte, len("forwarding\n"))); err != nil {
		t.Fatalf("reading the child's output: %v", err)
	}
	select {
	case <-exited:
		t.Fatal("exited closed while the child was still running")
	default:
	}

	start := time.Now()
	stop()
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("stop() took %s; it must kill the forwarder, not wait out its 60s lifetime", elapsed)
	}
}

// TestExitedReportsAChildThatDiesAlone: the output must be complete by the time
// exited closes, because it is the only explanation a caller has to show.
func TestExitedReportsAChildThatDiesAlone(t *testing.T) {
	var out bytes.Buffer
	stop, exited, err := Start(context.Background(), []string{lookSh(t), "-c", "echo refused >&2; exit 255"}, &out)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer stop()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Fatal("exited never closed")
	}
	if out.String() != "refused\n" {
		t.Errorf("output = %q, want the child's complete stderr", out.String())
	}
}

func TestStartReportsAStartFailure(t *testing.T) {
	if _, _, err := Start(context.Background(), []string{filepath.Join(t.TempDir(), "no-such-binary")}, io.Discard); err == nil {
		t.Error("Start with a nonexistent binary returned nil, want an error")
	}
	if _, _, err := Start(context.Background(), nil, io.Discard); err == nil {
		t.Error("Start with an empty argv returned nil, want an error")
	}
}

func lookSh(t *testing.T) string {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh binary; this test needs a real child")
	}
	return sh
}
