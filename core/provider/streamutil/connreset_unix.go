//go:build !windows

package streamutil

import "syscall"

// connResetErrnos are the errors a socket read or write returns when the
// server has closed the connection.
var connResetErrnos = []error{syscall.ECONNRESET}
