package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// kinko run must not end before its child when it receives a stop signal
// (Ctrl+C / Ctrl+Break on Windows, SIGTERM from a process manager on Unix).
// The child keeps the terminal and its own exit code becomes kinko's.
func TestRunWaitsForChildAfterStopSignal(t *testing.T) {
	dir := t.TempDir()
	template := filepath.Join(dir, "plain.env")
	if err := os.WriteFile(template, []byte("APP_MODE=synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "child-ready")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(executable, "-test.run=^TestPracticalCLIHelper$", "--",
		"run", "--env-file", template, "--",
		executable, "-test.run=^TestPracticalCLIHelper$", "--", "wait-signal", marker)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(name, EnvPassword) && !strings.EqualFold(name, EnvVaultPath) {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, EnvVaultPath+"="+filepath.Join(dir, "unused.age"))
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	prepareStopTarget(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	t.Cleanup(func() {
		if !waited {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the synthetic child did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	sendStop(t, cmd.Process)

	err = cmd.Wait()
	waited = true
	if code := cmd.ProcessState.ExitCode(); code != 42 {
		t.Fatalf("kinko run exit = %d (%v), want the child's 42", code, err)
	}
}
