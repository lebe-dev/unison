//go:build windows

package localconn

import (
	"net"
	"testing"
)

// noHandleConn is a connection that exposes no Win32 handle.
type noHandleConn struct {
	net.Conn
}

// TestVerifyServerRejectsAConnectionWithoutAHandle checks that server
// verification fails closed for a connection it cannot identify.
func TestVerifyServerRejectsAConnectionWithoutAHandle(t *testing.T) {
	if err := verifyServer(&noHandleConn{}); err == nil {
		t.Fatal("verifyServer accepted a connection without a handle")
	}
}
