//go:build !windows

package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func helperStopSignals() []os.Signal { return []os.Signal{syscall.SIGTERM} }

func prepareStopTarget(*exec.Cmd) {}

// sendStop signals kinko only, as a process manager does with `kill <pid>`.
func sendStop(t *testing.T, p *os.Process) {
	t.Helper()
	if err := p.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
}

// On Unix kinko run becomes the child (same process ID), so nothing is left
// between the caller and the child.
func TestRunReplacesKinkoWithChild(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child-pid")
	cmd := kinkoRunCommand(t, dir, "write-pid", pidFile)
	startKinkoRun(t, cmd)
	if err := cmd.Wait(); err != nil {
		t.Fatalf("kinko run: %v", err)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if childPID != cmd.Process.Pid {
		t.Fatalf("child pid = %d, kinko pid = %d, want the child to replace kinko", childPID, cmd.Process.Pid)
	}
}

// The shipped CLI on Unix becomes the child, so a child killed by a signal is
// seen by the caller as a signal death (a shell shows 128+n in $?), not as an
// exit code that kinko chose. reference_cli.md's Exit code table states this.
func TestRunChildSignalDeathIsSeenAsSignal(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "child-ready")
	cmd := kinkoRunCommand(t, dir, "wait-default", marker)
	startKinkoRun(t, cmd)
	waitForMarker(t, marker)
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() || status.Signal() != syscall.SIGTERM {
		t.Fatalf("kinko run ended with %v, want a death by SIGTERM", cmd.ProcessState)
	}
}

// A stop signal sent to the whole process group (terminal close, `kill --
// -PGID`, a service manager stopping the group) must reach the child once,
// not once directly and once more through kinko.
func TestRunGroupStopSignalReachesChildOnce(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "child-ready")
	cmd := kinkoRunCommand(t, dir, "count-signal", marker)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	startKinkoRun(t, cmd)
	waitForMarker(t, marker)
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	err := cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 41 {
		t.Fatalf("kinko run exit = %d (%v), want 41 (the child received the signal exactly once)", code, err)
	}
}
