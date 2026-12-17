//go:build windows

package localconn_test

import (
	"context"
	"io"
	"net/http"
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
