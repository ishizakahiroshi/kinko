//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func helperStopSignals() []os.Signal { return []os.Signal{syscall.SIGTERM} }

func prepareStopTarget(*exec.Cmd) {}

// sendStop signals kinko only, as a process manager does with `kill <pid>`.
// The child can see the signal only if kinko forwards it.
func sendStop(t *testing.T, p *os.Process) {
	t.Helper()
	if err := p.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
}
