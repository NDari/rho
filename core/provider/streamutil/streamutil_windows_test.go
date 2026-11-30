//go:build windows

package streamutil

import (
	"net"
	"os"
	"syscall"
	"testing"
)

// TestIsConnResetWinsock: Winsock reports a connection the server closed
// as WSAECONNRESET, not the ECONNRESET the syscall package defines.
func TestIsConnResetWinsock(t *testing.T) {
	err := &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("wsarecv", syscall.WSAECONNRESET)}
	if !IsConnReset(err) {
		t.Errorf("IsConnReset(%v) = false, want true", err)
	}
}
