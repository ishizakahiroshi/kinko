//go:build linux || darwin

package vault

import (
	"errors"
	"os"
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

// A file swapped for a FIFO right after the Lstat must not make the read wait.
// The Lstat is replaced so that it reports a regular file at the FIFO's path,
// which is what a reader sees when the swap happens between the two calls.
// This goes through DestinationStates, so it fails if any destination read
// goes back to a plain os.Open.
func TestDestinationReadsDoNotWaitOnASwappedInFIFO(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "verified")
	v.Push(time.Time{})
	col := v.destinationCollection(d)
	regular := filepath.Join(t.TempDir(), "regular")
	if err := os.WriteFile(regular, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	swapIn := func(t *testing.T, name string) {
		t.Helper()
		path := filepath.Join(col, name)
		_ = os.Remove(path)
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Skipf("cannot create a FIFO here: %v", err)
		}
		old := lstatPlainFile
		lstatPlainFile = func(p string) (os.FileInfo, error) {
			if p == path {
				return os.Lstat(regular)
			}
			return old(p)
		}
		t.Cleanup(func() { lstatPlainFile = old })
	}

	t.Run("verification record", func(t *testing.T) {
		swapIn(t, verifiedFileName)
		states := statesWithin(t, v, 2*time.Second)
		if len(states) != 1 || states[0].Err != nil || !states[0].VerifiedInvalid {
			t.Fatalf("states = %+v, want a reachable destination with an invalid record", states)
		}
	})
	t.Run("marker", func(t *testing.T) {
		swapIn(t, markerFileName)
		states := statesWithin(t, v, 2*time.Second)
		if len(states) != 1 || !errors.Is(states[0].Err, ErrDestinationMismatch) {
			t.Fatalf("states = %+v, want a mismatch", states)
		}
	})
}

// openForReadNoWait does not open what a link at the final name points to.
func TestOpenForReadNoWaitDoesNotFollowALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink is not available here: %v", err)
	}
	if f, err := openForReadNoWait(link); err == nil {
		_ = f.Close()
		t.Fatal("a link at the final name was followed")
	}
}

// A FIFO in place of the destination marker must end as a mismatch at once.
// The marker is read on every status, push and save, so a read that waits for
// a writer would stop all of them.
func TestDestinationStatesDoNotWaitOnAFIFOMarker(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	marker := filepath.Join(v.destinationCollection(d), markerFileName)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(marker, 0o600); err != nil {
		t.Skipf("cannot create a FIFO here: %v", err)
	}
	states := statesWithin(t, v, 2*time.Second)
	if len(states) != 1 || !errors.Is(states[0].Err, ErrDestinationMismatch) {
		t.Fatalf("states = %+v, want a mismatch", states)
	}
}
