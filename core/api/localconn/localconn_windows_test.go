//go:build windows

package localconn_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/api/localconn"
)

// TestServeOverNamedPipe checks that a client verifies the server of the pipe
// and can make a request through it.
func TestServeOverNamedPipe(t *testing.T) {
	path, err := localconn.EndpointIn(t.TempDir(), "")
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	listener, err := localconn.Listen(path)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- localconn.Serve(ctx, listener, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, "ok")
		}))
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("serve did not return")
		}
	})

	client := localconn.NewHTTPClient(path)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, localconn.BaseURL+"/ping", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatalf("do: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != "ok" {
		t.Fatalf("body is %q, want %q", body, "ok")
	}
}

func TestEndpointInReturnsUniqueNamedPipes(t *testing.T) {
	first, err := localconn.EndpointIn(t.TempDir(), "")
	if err != nil {
		t.Fatalf("endpoint: %v", err)
	}
	second, err := localconn.EndpointIn(t.TempDir(), "")
	if err != nil {
		t.Fatalf("second endpoint: %v", err)
	}
	const prefix = `\\.\pipe\unison-`
	if !strings.HasPrefix(first, prefix) || len(first) != len(prefix)+16 {
		t.Fatalf("endpoint %q is not a named pipe with a 16 digit suffix", first)
	}
	if first == second {
		t.Fatalf("two endpoints share the name %q", first)
	}
}

func TestListenRejectsNonPipePath(t *testing.T) {
	for _, path := range []string{`C:\Temp\unison.sock`, "unison", ""} {
		listener, err := localconn.Listen(path)
		if listener != nil {
			_ = listener.Close()
			t.Fatalf("Listen(%q) returned a listener", path)
		}
		if err == nil || !strings.Contains(err.Error(), "not a named pipe") {
			t.Fatalf("Listen(%q) = %v, want a named pipe error", path, err)
		}
	}
}

func TestDialRejectsNonPipePath(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for _, path := range []string{`C:\Temp\unison.sock`, "unison", ""} {
		conn, err := localconn.Dial(ctx, path)
		if conn != nil {
			_ = conn.Close()
			t.Fatalf("Dial(%q) returned a connection", path)
		}
		if err == nil || !strings.Contains(err.Error(), "not a named pipe") {
			t.Fatalf("Dial(%q) = %v, want a named pipe error", path, err)
		}
	}
}

func TestDefaultPathOverride(t *testing.T) {
	const override = `\\.\pipe\unison-test`
	t.Setenv(localconn.EnvPath, override)

	got, err := localconn.DefaultPath()
	if err != nil {
		t.Fatalf("default path: %v", err)
	}
	if got != override {
		t.Fatalf("default path is %q, want %q", got, override)
	}
}

func TestDefaultPathIsTheUserPipe(t *testing.T) {
	t.Setenv(localconn.EnvPath, "")
	got, err := localconn.DefaultPath()
	if err != nil {
		t.Fatalf("default path: %v", err)
	}
	const prefix = `\\.\pipe\unison-`
	if !strings.HasPrefix(got, prefix) || len(got) == len(prefix) {
		t.Fatalf("default path %q is not a per user named pipe", got)
	}
	again, err := localconn.DefaultPath()
	if err != nil {
		t.Fatalf("second default path: %v", err)
	}
	if again != got {
		t.Fatalf("default path changed from %q to %q", got, again)
	}
}
