//go:build unix

package vault

import "syscall"

// openNoWaitFlag keeps an open of a FIFO from waiting for a writer. It does not
// change reads from a regular file.
const openNoWaitFlag = syscall.O_NONBLOCK
