//go:build !unix

package vault

// openNoWaitFlag is not needed where opening a file cannot wait for a writer.
const openNoWaitFlag = 0
