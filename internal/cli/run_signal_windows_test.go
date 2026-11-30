//go:build windows

package cli

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
)

func helperStopSignals() []os.Signal { return []os.Signal{os.Interrupt} }

// A new process group lets the test send Ctrl+Break to kinko and its child
// (as the console does with Ctrl+C) without stopping the test itself.
func prepareStopTarget(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func sendStop(t *testing.T, p *os.Process) {
	t.Helper()
	const ctrlBreakEvent = 1
	proc := syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")
	if r, _, err := proc.Call(ctrlBreakEvent, uintptr(p.Pid)); r == 0 {
		t.Skipf("this test process has no console to send Ctrl+Break: %v", err)
	}
}
