//go:build linux || darwin

package vault

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A FIFO swapped in at a destination path between the Lstat and the open must
// not make the open wait for a writer (backup status and pruning would hang).
func TestOpenForReadNoWaitDoesNotBlockOnFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), verifiedFileName)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skipf("cannot create a FIFO here: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		f, err := openForReadNoWait(path)
		if err == nil {
			_ = f.Close()
		}
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("opening a FIFO waited for a writer")
	}
}
