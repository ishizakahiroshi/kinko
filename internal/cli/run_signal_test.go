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
	marker := filepath.Join(dir, "child-ready")
	cmd := kinkoRunCommand(t, dir, "wait-signal", marker)
	prepareStopTarget(cmd)
	startKinkoRun(t, cmd)
	waitForMarker(t, marker)
	sendStop(t, cmd.Process)

	err := cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 42 {
		t.Fatalf("kinko run exit = %d (%v), want the child's 42", code, err)
	}
}

// When kinko replaces itself with the child, the template value must still win
// over a parent variable of the same name.
func TestLastValueEnvironmentKeepsTemplateValue(t *testing.T) {
	got := lastValueEnvironment([]string{
		"APP_MODE=parent", "PATH=/usr/bin", "EMPTY=", "APP_MODE=template",
	})
	want := []string{"PATH=/usr/bin", "EMPTY=", "APP_MODE=template"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("environment = %q, want %q", got, want)
	}
}

// kinkoRunCommand prepares `kinko run` (through the practical helper) with a
// template that needs no vault, starting the helper again as the child.
func kinkoRunCommand(t *testing.T, dir string, childArgs ...string) *exec.Cmd {
	t.Helper()
	template := filepath.Join(dir, "plain.env")
	if err := os.WriteFile(template, []byte("APP_MODE=synthetic\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"-test.run=^TestPracticalCLIHelper$", "--",
		"run", "--env-file", template, "--",
		executable, "-test.run=^TestPracticalCLIHelper$", "--"}
	cmd := exec.Command(executable, append(args, childArgs...)...)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(name, EnvPassword) && !strings.EqualFold(name, EnvVaultPath) {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, EnvVaultPath+"="+filepath.Join(dir, "unused.age"))
	cmd.Stderr = &bytes.Buffer{}
	return cmd
}

// startKinkoRun starts cmd and kills it at cleanup if the test did not wait.
func startKinkoRun(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
}

func waitForMarker(t *testing.T, marker string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the synthetic child did not become ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
