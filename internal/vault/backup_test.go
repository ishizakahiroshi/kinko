package vault

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newVaultWithDestination(t *testing.T) (*Vault, string, Destination) {
	t.Helper()
	privateGenerations(t)
	path := filepath.Join(t.TempDir(), "vault.age")
	v, err := Create(path, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "usb-drive")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := v.AddDestination(root)
	if err != nil {
		t.Fatal(err)
	}
	mustSave(t, v)
	return v, path, d
}

func destinationFiles(t *testing.T, v *Vault, d Destination) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(v.destinationCollection(d))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), generationExt) {
			out[strings.TrimSuffix(e.Name(), generationExt)] = true
		}
	}
	return out
}

func TestPushCopiesCommittedGenerationsAppendOnly(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "one")
	saveValue(t, v, "two")

	results := v.Push(time.Time{})
	if len(results) != 1 || results[0].Err != nil || results[0].Pending != 0 || results[0].Copied == 0 {
		t.Fatalf("push result = %+v", results)
	}
	local, err := v.LocalGenerations()
	if err != nil {
		t.Fatal(err)
	}
	remote := destinationFiles(t, v, d)
	for _, g := range local {
		if g.Committed && !remote[g.Hash] {
			t.Fatalf("committed generation %s was not copied", g.Hash[:12])
		}
	}
	if again := v.Push(time.Time{}); again[0].Copied != 0 || again[0].Err != nil {
		t.Fatalf("second push copied again: %+v", again)
	}

	// Local pruning must not delete anything at the destination.
	withRetention(t, 1, 0, 512<<20)
	dir, _ := v.GenerationsDir()
	ageGenerations(t, dir, time.Hour)
	saveValue(t, v, "three")
	v.Push(time.Time{})
	after := destinationFiles(t, v, d)
	for hash := range remote {
		if !after[hash] {
			t.Fatalf("destination lost generation %s after local pruning", hash[:12])
		}
	}
}

func TestOfflineDestinationIsNotRecreatedAndProtectsGenerations(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	v.Push(time.Time{})

	// Unplug: the root disappears. Then an empty folder appears at the same path.
	unplugged := d.Path + "-unplugged"
	if err := os.Rename(d.Path, unplugged); err != nil {
		t.Fatal(err)
	}
	if r := v.Push(time.Time{}); !errors.Is(r[0].Err, ErrDestinationOffline) {
		t.Fatalf("push to missing root = %v, want offline", r[0].Err)
	}
	if err := os.Mkdir(d.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	if r := v.Push(time.Time{}); !errors.Is(r[0].Err, ErrDestinationMismatch) {
		t.Fatalf("push to look-alike folder = %v, want mismatch", r[0].Err)
	}
	if _, err := os.Stat(filepath.Join(d.Path, destinationSubdir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("push created a backup folder in the look-alike location")
	}

	// While the destination is away, local generations are not pruned.
	withRetention(t, 1, 0, 512<<20)
	dir, _ := v.GenerationsDir()
	before, _ := (&generationStore{dir: dir}).list()
	for i := 0; i < 3; i++ {
		ageGenerations(t, dir, time.Hour)
		saveValue(t, v, "while-away-"+string(rune('a'+i)))
	}
	committed, _ := countGenerations(t, dir)
	if committed < len(before)+3 {
		t.Fatalf("committed local generations = %d, want at least %d while the destination is away", committed, len(before)+3)
	}
}

func TestVerifyDestinationOpensTheLiveCopyAndDetectsDamage(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "verified")
	v.Push(time.Time{})

	result, err := v.VerifyDestination(d, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !result.MatchesLive || result.Names != v.Count() || result.Damaged != 0 {
		t.Fatalf("verify = %+v", result)
	}
	states := v.DestinationStates()
	if len(states) != 1 || states[0].VerifiedPrefix != v.SnapshotHash()[:12] || states[0].Pending != 0 {
		t.Fatalf("state after verify = %+v", states)
	}

	if _, err := v.VerifyDestination(d, "wrong-password-value"); err == nil {
		t.Fatal("verify succeeded with a wrong password")
	}
	col := v.destinationCollection(d)
	victim := filepath.Join(col, v.SnapshotHash()+generationExt)
	if err := os.WriteFile(victim, []byte("damaged"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := v.VerifyDestination(d, testPassword); err == nil {
		t.Fatal("verify did not report a damaged copy")
	}
}

func TestDestinationStatesRejectsMalformedVerifiedRecord(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "verified")
	v.Push(time.Time{})
	record := filepath.Join(v.destinationCollection(d), verifiedFileName)

	stateFor := func(t *testing.T) DestinationState {
		t.Helper()
		states := v.DestinationStates()
		if len(states) != 1 || states[0].Err != nil {
			t.Fatalf("states = %+v", states)
		}
		return states[0]
	}
	requireInvalid := func(t *testing.T) {
		t.Helper()
		st := stateFor(t)
		if st.VerifiedAt != "" || st.VerifiedPrefix != "" || !st.VerifiedInvalid {
			t.Fatalf("malformed record was accepted: at=%q prefix=%q invalid=%v",
				st.VerifiedAt, st.VerifiedPrefix, st.VerifiedInvalid)
		}
	}
	writeRecord := func(t *testing.T, content string) {
		t.Helper()
		if err := os.RemoveAll(record); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(record, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("well-formed", func(t *testing.T) {
		writeRecord(t, "0123456789ab 2026-01-02T03:04:05Z\n")
		st := stateFor(t)
		if st.VerifiedPrefix != "0123456789ab" || st.VerifiedAt != "2026-01-02T03:04:05Z" || st.VerifiedInvalid {
			t.Fatalf("well-formed record = %+v", st)
		}
	})
	for name, content := range map[string]string{
		"control sequence": "\x1b]0;synthetic\x07 2026-01-02T03:04:05Z\n",
		"escape in time":   "0123456789ab \x1b[2J\n",
		"not hex":          "zzzzzzzzzzzz 2026-01-02T03:04:05Z\n",
		"short prefix":     "0123456789 2026-01-02T03:04:05Z\n",
		"upper hex":        "0123456789AB 2026-01-02T03:04:05Z\n",
		"not a time":       "0123456789ab yesterday\n",
		"oversized":        "0123456789ab 2026-01-02T03:04:05Z" + strings.Repeat(" ", 200) + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			writeRecord(t, content)
			requireInvalid(t)
		})
	}
	t.Run("directory", func(t *testing.T) {
		if err := os.RemoveAll(record); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(record, 0o700); err != nil {
			t.Fatal(err)
		}
		requireInvalid(t)
		if err := os.Remove(record); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("planted link", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside-record")
		if err := os.WriteFile(outside, []byte("0123456789ab 2026-01-02T03:04:05Z\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = os.RemoveAll(record)
		symlinkOrSkip(t, outside, record)
		requireInvalid(t)
	})
	t.Run("absent", func(t *testing.T) {
		_ = os.RemoveAll(record)
		st := stateFor(t)
		if st.VerifiedAt != "" || st.VerifiedInvalid {
			t.Fatalf("absent record = %+v, want never verified", st)
		}
	})
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink is not available here: %v", err)
	}
}

func TestVerifyDoesNotWriteThroughAPlantedLink(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "verified")
	v.Push(time.Time{})

	outside := filepath.Join(t.TempDir(), "unrelated.txt")
	original := []byte("unrelated content that must survive")
	if err := os.WriteFile(outside, original, 0o600); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(v.destinationCollection(d), verifiedFileName)
	_ = os.Remove(record)
	symlinkOrSkip(t, outside, record)

	if _, err := v.VerifyDestination(d, testPassword); err == nil {
		t.Fatal("verify wrote its record through a planted link")
	}
	got, err := os.ReadFile(outside)
	if err != nil || !bytes.Equal(got, original) {
		t.Fatalf("file behind the planted link changed: %q, %v", got, err)
	}
}

func TestLinkedBackupFolderIsNotUsed(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	sub := filepath.Join(d.Path, destinationSubdir)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Rename(sub, elsewhere); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, elsewhere, sub)

	before := destinationFilesAt(t, filepath.Join(elsewhere, collectionName(v.doc.VaultID)))
	saveValue(t, v, "after-link")
	if r := v.Push(time.Time{}); !errors.Is(r[0].Err, ErrDestinationMismatch) {
		t.Fatalf("push through a linked kinko-backup folder = %v, want mismatch", r[0].Err)
	}
	if _, err := v.VerifyDestination(d, testPassword); !errors.Is(err, ErrDestinationMismatch) {
		t.Fatalf("verify through a linked kinko-backup folder = %v, want mismatch", err)
	}
	after := destinationFilesAt(t, filepath.Join(elsewhere, collectionName(v.doc.VaultID)))
	if len(after) != len(before) {
		t.Fatalf("files behind the link changed: %d -> %d", len(before), len(after))
	}

	root2 := filepath.Join(t.TempDir(), "second-drive")
	if err := os.Mkdir(root2, 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, elsewhere, filepath.Join(root2, destinationSubdir))
	if _, err := v.AddDestination(root2); err == nil {
		t.Fatal("add accepted a destination whose kinko-backup folder is a link")
	}
}

func destinationFilesAt(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestRestoreWritesANewFileAndLeavesTheVault(t *testing.T) {
	v, path, _ := newVaultWithDestination(t)
	saveValue(t, v, "old-value")
	oldHash := v.SnapshotHash()
	saveValue(t, v, "new-value")
	vaultBefore, _ := os.ReadFile(path)

	src, err := v.FindGeneration(oldHash[:10])
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "restored.age")
	if err := RestoreGeneration(src, dest, testPassword); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dest, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if value, _ := restored.Get("example-service/token"); value != "old-value" {
		t.Fatalf("restored value = %q, want old-value", value)
	}
	if err := RestoreGeneration(src, dest, testPassword); err == nil {
		t.Fatal("restore overwrote an existing file")
	}
	if err := RestoreGeneration(src, filepath.Join(t.TempDir(), "x.age"), "wrong-password-value"); err == nil {
		t.Fatal("restore succeeded with a wrong password")
	}
	vaultAfter, _ := os.ReadFile(path)
	if !bytes.Equal(vaultBefore, vaultAfter) {
		t.Fatal("restore changed the current vault")
	}
	if _, err := v.FindGeneration("abc"); err == nil {
		t.Fatal("a too-short prefix was accepted")
	}
}

// A destination on a filesystem without hard links (FAT / exFAT) could be
// registered but never receive a copy. AddDestination must refuse it before
// anything is registered, and leave no marker behind.
func TestAddDestinationRejectsFilesystemWithoutHardLinks(t *testing.T) {
	privateGenerations(t)
	v, err := Create(filepath.Join(t.TempDir(), "vault.age"), testPassword)
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "fat-drive")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	old := linkFile
	linkFile = func(string, string) error { return errors.New("synthetic: hard links are not supported") }
	t.Cleanup(func() { linkFile = old })

	if _, err := v.AddDestination(root); err == nil {
		t.Fatal("a destination without hard link support was registered")
	}
	if len(v.BackupDestinations()) != 0 {
		t.Fatal("the rejected destination remained in the vault")
	}
	col := filepath.Join(root, destinationSubdir, collectionName(v.doc.VaultID))
	if _, err := os.Stat(filepath.Join(col, markerFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a marker was written at the rejected destination: %v", err)
	}
	entries, err := os.ReadDir(col)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("probe files were left at the destination: %d", len(entries))
	}
}

// A file with the right name at the destination is not proof of a copy. When
// the copy is damaged, the local generation must not be pruned.
func TestPruneKeepsGenerationWhoseDestinationCopyIsDamaged(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "one")
	saveValue(t, v, "two")
	if r := v.Push(time.Time{}); r[0].Err != nil || r[0].Pending != 0 {
		t.Fatalf("push = %+v", r)
	}
	dir, _ := v.GenerationsDir()
	local, err := (&generationStore{dir: dir}).list()
	if err != nil {
		t.Fatal(err)
	}
	live := v.SnapshotHash()
	var damaged, intact string
	for _, f := range local {
		if !f.committed || f.hash == live {
			continue
		}
		if damaged == "" {
			damaged = f.hash
		} else if intact == "" {
			intact = f.hash
		}
	}
	if damaged == "" || intact == "" {
		t.Fatalf("not enough old generations: %d", len(local))
	}
	// The damaged copy keeps the original size and differs in one byte, so only
	// the hash comparison can tell it from an intact copy.
	col := v.destinationCollection(d)
	copyPath := filepath.Join(col, damaged+generationExt)
	data, err := os.ReadFile(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0xff
	if err := os.WriteFile(copyPath, data, 0o600); err != nil {
		t.Fatal(err)
	}

	withRetention(t, 1, 0, 512<<20)
	ageGenerations(t, dir, time.Hour)
	saveValue(t, v, "three")

	if _, err := os.Stat(filepath.Join(dir, damaged+generationExt)); err != nil {
		t.Fatalf("a generation whose destination copy is damaged was pruned: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, intact+generationExt)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a generation with an intact copy was not pruned: %v", err)
	}
}

// statesWithin returns DestinationStates, failing the test when the call does
// not return in time (a read that waits on a FIFO or reads without end).
func statesWithin(t *testing.T, v *Vault, limit time.Duration) []DestinationState {
	t.Helper()
	done := make(chan []DestinationState, 1)
	go func() { done <- v.DestinationStates() }()
	select {
	case states := <-done:
		return states
	case <-time.After(limit):
		t.Fatal("reading the destination did not return in time")
		return nil
	}
}

// The marker is read on every status, push and save (prune runs on save). The
// destination may be writable by others, so the marker counts only when it is
// a regular file within a small limit; anything else is a mismatch.
func TestDestinationMarkerIsReadOnlyAsASmallPlainFile(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	marker := filepath.Join(v.destinationCollection(d), markerFileName)
	if states := statesWithin(t, v, 2*time.Second); len(states) != 1 || states[0].Err != nil {
		t.Fatalf("states before planting = %+v", states)
	}
	requireMismatch := func(t *testing.T) {
		t.Helper()
		states := statesWithin(t, v, 2*time.Second)
		if len(states) != 1 || !errors.Is(states[0].Err, ErrDestinationMismatch) {
			t.Fatalf("states = %+v, want a mismatch", states)
		}
	}

	t.Run("padded past the limit", func(t *testing.T) {
		padded := d.Marker + strings.Repeat(" ", 1<<20) + "\n"
		if err := os.WriteFile(marker, []byte(padded), 0o600); err != nil {
			t.Fatal(err)
		}
		requireMismatch(t)
	})
	t.Run("planted link", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside-marker")
		if err := os.WriteFile(outside, []byte(d.Marker+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(marker); err != nil {
			t.Fatal(err)
		}
		symlinkOrSkip(t, outside, marker)
		requireMismatch(t)
	})
}

// verify reads every copy at the destination. A copy that is a link is not a
// copy kinko made, even when the file behind it has the right content.
func TestVerifyDestinationTreatsALinkedCopyAsDamaged(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	saveValue(t, v, "one")
	saveValue(t, v, "two")
	if r := v.Push(time.Time{}); r[0].Err != nil || r[0].Pending != 0 {
		t.Fatalf("push = %+v", r)
	}
	live := filepath.Join(v.destinationCollection(d), v.SnapshotHash()+generationExt)
	data, err := os.ReadFile(live)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.age")
	if err := os.WriteFile(outside, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, outside, live)

	result, err := v.VerifyDestination(d, testPassword)
	if err == nil || result.Damaged == 0 {
		t.Fatalf("verify = %+v, %v; want the linked copy reported as damaged", result, err)
	}
}

// restore reads a generation that may sit at a destination. A link there is
// refused instead of followed.
func TestRestoreRefusesALinkedGeneration(t *testing.T) {
	v, _, _ := newVaultWithDestination(t)
	saveValue(t, v, "linked")
	dir, _ := v.GenerationsDir()
	data, err := os.ReadFile(filepath.Join(dir, v.SnapshotHash()+generationExt))
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.age")
	if err := os.WriteFile(outside, data, 0o600); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), v.SnapshotHash()+generationExt)
	symlinkOrSkip(t, outside, src)

	dest := filepath.Join(t.TempDir(), "restored.age")
	if err := RestoreGeneration(src, dest, testPassword); err == nil {
		t.Fatal("restore followed a linked generation")
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore wrote a file from a linked generation: %v", err)
	}
}

func TestDestinationRulesAndExport(t *testing.T) {
	v, _, d := newVaultWithDestination(t)
	if _, err := v.AddDestination(d.Path); err == nil {
		t.Fatal("the same destination was registered twice")
	}
	if _, err := v.AddDestination(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, ErrDestinationOffline) {
		t.Fatalf("missing root = %v, want offline", err)
	}
	if d.Volume != "" && !d.SameDisk {
		t.Fatal("a destination on the vault's own disk was not flagged as the same disk")
	}

	exportPath := filepath.Join(t.TempDir(), "copy.age")
	if err := v.Export(exportPath, testPassword); err != nil {
		t.Fatal(err)
	}
	exported, err := Open(exportPath, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if len(exported.BackupDestinations()) != 0 {
		t.Fatal("export carried backup destinations")
	}

	if r := v.Push(time.Now().Add(-time.Second)); r[0].Copied != 0 || r[0].Pending == 0 {
		t.Fatalf("push past its deadline = %+v, want nothing copied and pending kept", r)
	}

	if err := v.RemoveDestination(d.Path); err != nil {
		t.Fatal(err)
	}
	mustSave(t, v)
	if _, err := os.Stat(v.destinationCollection(d)); err != nil {
		t.Fatal("removing a destination deleted the copies there")
	}
}
