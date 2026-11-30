//go:build windows

package cli

import (
	"os"
	"syscall"
)

// runSignals are the console events that would otherwise end kinko run before
// its child: Ctrl+C / Ctrl+Break (os.Interrupt) and console close, logoff, and
// shutdown (syscall.SIGTERM). kinko keeps running and waits for the child. It
// forwards nothing: the child shares the console and receives the same event
// itself, and os.Process.Signal cannot send SIGTERM on Windows.
var runSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

// replaceWithChild reports false: Windows has no exec, so kinko starts the
// child and waits for it.
func replaceWithChild([]string, []string) (bool, error) { return false, nil }
