//go:build !windows

package cli

import (
	"os"
	"syscall"
)

// runSignals are the signals that would otherwise end kinko run before its
// child. kinko keeps running and waits for the child instead.
var runSignals = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}

// forwardRunSignal reports whether kinko passes the signal on to the child.
// SIGINT is not forwarded: Ctrl+C in a terminal already reaches the child
// (same process group), and forwarding would deliver it twice. SIGTERM and
// SIGHUP sent to kinko alone (a process manager, `kill <pid>`) are forwarded so
// the child does not keep running without its parent.
func forwardRunSignal(sig os.Signal) bool {
	return sig == syscall.SIGTERM || sig == syscall.SIGHUP
}
