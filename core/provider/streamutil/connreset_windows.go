//go:build windows

package streamutil

import "syscall"

// connResetErrnos are the errors a socket read or write returns when the
// server has closed the connection. Winsock reports WSAECONNRESET; the
// syscall package's ECONNRESET is a value it invents on Windows, which
// no socket call returns, but code may still wrap it.
var connResetErrnos = []error{syscall.WSAECONNRESET, syscall.ECONNRESET}
