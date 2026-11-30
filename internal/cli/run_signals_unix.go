//go:build !windows

package cli

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// runSignals is empty on Unix: kinko run replaces itself with the child (see
// replaceWithChild), so there is no kinko process left to receive a signal.
var runSignals []os.Signal

// replaceWithChild replaces the kinko process with the command through execve.
// The child keeps kinko's process ID, so a signal sent to kinko or to its
// process group reaches the child exactly once, and the child's exit status
// (including death by a signal) is what the caller sees. It returns only when
// the command cannot be started.
func replaceWithChild(argv, env []string) (bool, error) {
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return true, fmt.Errorf("kinko: コマンドを実行できません: %w", err)
	}
	err = syscall.Exec(path, argv, lastValueEnvironment(env))
	return true, fmt.Errorf("kinko: コマンドを実行できません: %w", err)
}
