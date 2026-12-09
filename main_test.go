package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func runCaptured(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	oldArgs := os.Args
	os.Args = append([]string{"kinko"}, args...)
	t.Cleanup(func() { os.Args = oldArgs })

	oldStdout := os.Stdout
	oldStderr := os.Stderr
	stdoutRead, stdoutWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stderrRead, stderrWrite, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = stdoutWrite
	os.Stderr = stderrWrite
	runErr := run()
	_ = stdoutWrite.Close()
	_ = stderrWrite.Close()
	os.Stdout = oldStdout
	os.Stderr = oldStderr
	stdout, err := io.ReadAll(stdoutRead)
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := io.ReadAll(stderrRead)
	if err != nil {
		t.Fatal(err)
	}
	_ = stdoutRead.Close()
	_ = stderrRead.Close()
	return string(stdout), string(stderr), runErr
}

func TestHelpUsesStdoutAndSupportsCommandHelp(t *testing.T) {
	stdout, stderr, err := runCaptured(t, "--help")
	if err != nil {
		t.Fatal(err)
	}
	if stderr != "" {
		t.Fatalf("help wrote stderr: %q", stderr)
	}
	if !strings.Contains(stdout, "kinko init") {
		t.Fatalf("global help is incomplete: %q", stdout)
	}

	for _, args := range [][]string{{"help", "add"}, {"add", "--help"}} {
		stdout, stderr, err := runCaptured(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if stderr != "" {
			t.Fatalf("%v wrote stderr: %q", args, stderr)
		}
		if !strings.Contains(stdout, "使い方: kinko add") || !strings.Contains(stdout, "制御文字") {
			t.Fatalf("%v produced incomplete command help: %q", args, stdout)
		}
	}
}

func TestInvalidInvocationDoesNotPrintFullHelp(t *testing.T) {
	for _, args := range [][]string{{}, {"unknown-command"}} {
		stdout, stderr, err := runCaptured(t, args...)
		if err == nil {
			t.Fatalf("%v succeeded", args)
		}
		if stdout != "" || stderr != "" {
			t.Fatalf("%v printed output from run: stdout %q stderr %q", args, stdout, stderr)
		}
		if !strings.Contains(err.Error(), "kinko help") {
			t.Fatalf("%v error does not point at help: %v", args, err)
		}
	}
}
