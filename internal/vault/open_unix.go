//go:build unix

package vault

import "syscall"

// openNoWaitFlag keeps an open of a FIFO from waiting for a writer and refuses
// a link at the final name instead of opening what it points to (a device, for
// example). It does not change reads from a regular file.
const openNoWaitFlag = syscall.O_NONBLOCK | syscall.O_NOFOLLOW
