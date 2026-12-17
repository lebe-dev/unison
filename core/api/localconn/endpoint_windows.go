//go:build windows

package localconn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// pipePrefix is the namespace of named pipes.
const pipePrefix = `\\.\pipe\`

// pipeBuffers is the size of the input and output buffer of a pipe instance.
const pipeBuffers = 64 << 10

// platformPath returns the named pipe of the current user.
func platformPath() (string, error) {
	sid, err := currentUserSID()
	if err != nil {
		return "", err
	}
	return pipePrefix + "unison-" + sid, nil
}

// EndpointIn returns the endpoint of a server that keeps data in dir. Named
// pipes share one namespace, so the name is random instead of the directory.
func EndpointIn(_ string, _ string) (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("localconn: generate the endpoint name: %w", err)
	}
	return pipePrefix + "unison-" + hex.EncodeToString(buf[:]), nil
}

// Listen binds the named pipe of the endpoint. The pipe descriptor grants
// access to the current user only.
func Listen(path string) (net.Listener, error) {
	if !strings.HasPrefix(strings.ToLower(path), pipePrefix) {
		return nil, fmt.Errorf("localconn: endpoint %q is not a named pipe", path)
	}
	sid, err := currentUserSID()
	if err != nil {
		return nil, err
	}

	listener, err := winio.ListenPipe(path, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")",
		InputBufferSize:    pipeBuffers,
		OutputBufferSize:   pipeBuffers,
	})
	if err != nil {
		return nil, fmt.Errorf("localconn: bind the endpoint: %w", err)
	}
	return listener, nil
}

// Dial connects to the named pipe of the endpoint. The server process must
// belong to the current user, so another local user cannot answer on the pipe
// name with a server of their own.
func Dial(ctx context.Context, path string) (net.Conn, error) {
	if !strings.HasPrefix(strings.ToLower(path), pipePrefix) {
		return nil, fmt.Errorf("localconn: endpoint %q is not a named pipe", path)
	}
	conn, err := winio.DialPipeContext(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := verifyServer(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// verifyServer checks that the pipe server runs as the current user.
func verifyServer(conn net.Conn) error {
	raw, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("localconn: the named pipe exposes no handle")
	}
	var processID uint32
	if err := windows.GetNamedPipeServerProcessId(windows.Handle(raw.Fd()), &processID); err != nil {
		return fmt.Errorf("localconn: identify the endpoint server: %w", err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, processID)
	if err != nil {
		return fmt.Errorf("%w: open the endpoint server: %w", ErrInsecureEndpoint, err)
	}
	defer func() { _ = windows.CloseHandle(process) }()

	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return fmt.Errorf("%w: read the endpoint server user: %w", ErrInsecureEndpoint, err)
	}
	defer func() { _ = token.Close() }()
	serverUser, err := token.GetTokenUser()
	if err != nil {
		return fmt.Errorf("%w: read the endpoint server user: %w", ErrInsecureEndpoint, err)
	}
	currentUser, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("localconn: read the current user: %w", err)
	}
	if !serverUser.User.Sid.Equals(currentUser.User.Sid) {
		return fmt.Errorf("%w: the named pipe belongs to another user", ErrInsecureEndpoint)
	}
	return nil
}

// currentUserSID returns the SID of the user running the process.
func currentUserSID() (string, error) {
	token := windows.GetCurrentProcessToken()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("localconn: read the user of the process: %w", err)
	}
	return user.User.Sid.String(), nil
}
