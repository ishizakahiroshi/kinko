//go:build windows

package cli

import (
	"os"
	"syscall"
)

// runSignals are the console events that would otherwise end kinko run before
// its child: Ctrl+C / Ctrl+Break (os.Interrupt) and console close, logoff, and
// shutdown (syscall.SIGTERM). kinko keeps running and waits for the child.
var runSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// forwardRunSignal never forwards on Windows. The child shares the console and
// receives the same console event itself, and os.Process.Signal cannot send
// SIGTERM on Windows.
func forwardRunSignal(os.Signal) bool { return false }
