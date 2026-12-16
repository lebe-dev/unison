package session

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/trust"
	wirev1 "github.com/lebe-dev/unison/proto/unison/wire/v1"
)

// waitSignal waits for a test signal or fails after the timeout.
func waitSignal(t *testing.T, name string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", name)
	}
}

// waitOpen waits for an Open result and returns its error.
func waitOpen(t *testing.T, name string, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", name)
		return nil
	}
}

// TestAdmissionExposesStateAndTransport checks that handlers see the admitted
// restriction state and the authenticated transport path.
func TestAdmissionExposesStateAndTransport(t *testing.T) {
	h := newHarness(t, model.RolePersonal, model.RolePersonal)
	h.serverCfg.Path = model.PathBluetooth
	admitted := false
	h.serverCfg.Admit = func(_ context.Context, sess *Session) (bool, error) {
		admitted = true
		if got := sess.PeerHello().Version; got != ProtocolVersion {
			t.Fatalf("admission ran before the handshake: version %d", got)
		}
		if sess.Role() != model.RolePersonal {
			t.Fatalf("admission role = %s, want personal", sess.Role())
		}
		return true, nil
	}

	type seen struct {
		admitted   bool
		restricted bool
		path       model.Path
		role       model.Role
		peer       string
	}
	got := make(chan seen, 1)
	client, server := h.open(func(_, server *Session) {
		if err := server.Handle(KindClipAnnounce, func(_ context.Context, _ *wirev1.ControlMessage) error {
			got <- seen{
				admitted:   server.Admitted(),
				restricted: server.Restricted(),
				path:       server.Path(),
				role:       server.Role(),
				peer:       server.Peer().DeviceID().String(),
			}
			return nil
		}); err != nil {
			t.Fatalf("handle clip: %v", err)
		}
	})

	if !admitted {
		t.Fatal("admission did not run")
	}
	if !server.Admitted() || !server.Restricted() {
		t.Fatalf("server admitted %t restricted %t, want admitted and restricted", server.Admitted(), server.Restricted())
	}
	if server.Path() != model.PathBluetooth {
		t.Fatalf("server path = %s, want bluetooth", server.Path())
	}
	if !client.Admitted() || client.Restricted() {
		t.Fatalf("client admitted %t restricted %t, want admitted and unrestricted", client.Admitted(), client.Restricted())
	}
	if client.Path() != model.PathUnknown {
		t.Fatalf("client path = %s, want unknown", client.Path())
	}

	if err := client.Send(context.Background(), clipAnnounce(1)); err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case state := <-got:
		if !state.admitted || !state.restricted {
			t.Fatalf("handler saw admitted %t restricted %t", state.admitted, state.restricted)
		}
		if state.path != model.PathBluetooth {
			t.Fatalf("handler path = %s, want bluetooth", state.path)
		}
		if state.role != model.RolePersonal {
			t.Fatalf("handler role = %s, want personal", state.role)
		}
		if state.peer != server.DeviceID().String() {
			t.Fatalf("handler peer = %s, want %s", state.peer, server.DeviceID())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the handler did not receive the announcement")
	}
}

// TestAdmissionGatesFirstRequests checks that control messages, request streams
// and transfer streams are not dispatched until admission completes.
func TestAdmissionGatesFirstRequests(t *testing.T) {
	h := newHarness(t, model.RolePersonal, model.RolePersonal)
	h.serverCfg.Path = model.PathRelay
	admissionStarted := make(chan struct{})
	releaseAdmission := make(chan struct{})
	h.serverCfg.Admit = func(_ context.Context, _ *Session) (bool, error) {
		close(admissionStarted)
		<-releaseAdmission
		return true, nil
	}

	control := make(chan string, 1)
	request := make(chan string, 1)
	transfer := make(chan string, 1)
	client, err := New(h.clientConn, h.clientCfg)
	if err != nil {
		t.Fatalf("client session: %v", err)
	}
	server, err := New(h.serverConn, h.serverCfg)
	if err != nil {
		t.Fatalf("server session: %v", err)
	}
	if err := server.Handle(KindClipAnnounce, func(_ context.Context, msg *wirev1.ControlMessage) error {
		control <- strconv.FormatUint(msg.GetClipAnnounce().GetItem().GetSeq(), 10)
		if !server.Admitted() || !server.Restricted() || server.Path() != model.PathRelay {
			t.Errorf("control handler saw admitted %t restricted %t path %s",
				server.Admitted(), server.Restricted(), server.Path())
		}
		return nil
	}); err != nil {
		t.Fatalf("handle control: %v", err)
	}
	if err := server.HandleRequest("test.request", trust.ActionFetchBlob, func(context.Context, *Request) error {
		request <- "request"
		if !server.Admitted() || !server.Restricted() || server.Path() != model.PathRelay {
			t.Errorf("request handler saw admitted %t restricted %t path %s",
				server.Admitted(), server.Restricted(), server.Path())
		}
		return nil
	}); err != nil {
		t.Fatalf("handle request: %v", err)
	}
	if err := server.HandleTransfer("test.transfer", trust.ActionSyncHistory, func(context.Context, *Transfer) error {
		transfer <- "transfer"
		if !server.Admitted() || !server.Restricted() || server.Path() != model.PathRelay {
			t.Errorf("transfer handler saw admitted %t restricted %t path %s",
				server.Admitted(), server.Restricted(), server.Path())
		}
		return nil
	}); err != nil {
		t.Fatalf("handle transfer: %v", err)
	}

	t.Cleanup(func() {
		client.Close()
		server.Close()
	})

	clientErr := make(chan error, 1)
	go func() { clientErr <- client.Open(context.Background()) }()
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.Open(context.Background()) }()

	if err := waitOpen(t, "client open", clientErr); err != nil {
		t.Fatalf("client open: %v", err)
	}
	waitSignal(t, "admission start", admissionStarted)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Send(ctx, clipAnnounce(9)); err != nil {
		t.Fatalf("send control: %v", err)
	}
	req, err := client.OpenRequest(ctx, &wirev1.StreamHeader{PayloadType: "test.request"})
	if err != nil {
		t.Fatalf("open request: %v", err)
	}
	defer func() { _ = req.Close() }()
	writer, err := client.OpenTransfer(ctx, &wirev1.StreamHeader{PayloadType: "test.transfer"})
	if err != nil {
		t.Fatalf("open transfer: %v", err)
	}
	if err := writer.Write(ctx, &wirev1.BlobChunk{Index: 0, Data: []byte("x")}); err != nil {
		t.Fatalf("write transfer: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close transfer: %v", err)
	}

	select {
	case got := <-control:
		t.Fatalf("control message was dispatched before admission: %s", got)
	case got := <-request:
		t.Fatalf("request stream was dispatched before admission: %s", got)
	case got := <-transfer:
		t.Fatalf("transfer stream was dispatched before admission: %s", got)
	case <-time.After(150 * time.Millisecond):
	}

	close(releaseAdmission)
	select {
	case err := <-serverErr:
		if err != nil {
			t.Fatalf("server open: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server open did not finish")
	}
	if !server.Admitted() || !server.Restricted() {
		t.Fatalf("server admitted %t restricted %t after admission", server.Admitted(), server.Restricted())
	}

	select {
	case got := <-control:
		if got != "9" {
			t.Fatalf("control sequence = %q, want 9", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the control message did not reach its handler")
	}
	select {
	case <-request:
	case <-time.After(5 * time.Second):
		t.Fatal("the request stream did not reach its handler")
	}
	select {
	case <-transfer:
	case <-time.After(5 * time.Second):
		t.Fatal("the transfer stream did not reach its handler")
	}
}

// TestAdmissionFailureClosesBeforeDispatch checks that a failed admission ends
// the session without an opened event or any handler call.
func TestAdmissionFailureClosesBeforeDispatch(t *testing.T) {
	h := newHarness(t, model.RolePersonal, model.RolePersonal)
	admissionStarted := make(chan struct{})
	releaseAdmission := make(chan struct{})
	admitErr := errors.New("admission state unavailable")
	h.serverCfg.Admit = func(_ context.Context, _ *Session) (bool, error) {
		close(admissionStarted)
		<-releaseAdmission
		return true, admitErr
	}

	handled := make(chan struct{}, 8)
	client, err := New(h.clientConn, h.clientCfg)
	if err != nil {
		t.Fatalf("client session: %v", err)
	}
	server, err := New(h.serverConn, h.serverCfg)
	if err != nil {
		t.Fatalf("server session: %v", err)
	}
	if err := server.Handle(KindClipAnnounce, func(context.Context, *wirev1.ControlMessage) error {
		handled <- struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("handle control: %v", err)
	}
	if err := server.HandleRequest("test.request", trust.ActionFetchBlob, func(context.Context, *Request) error {
		handled <- struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("handle request: %v", err)
	}
	if err := server.HandleTransfer("test.transfer", trust.ActionSyncHistory, func(context.Context, *Transfer) error {
		handled <- struct{}{}
		return nil
	}); err != nil {
		t.Fatalf("handle transfer: %v", err)
	}
	t.Cleanup(func() {
		client.Close()
		server.Close()
	})

	clientErr := make(chan error, 1)
	go func() { clientErr <- client.Open(context.Background()) }()
	serverErr := make(chan error, 1)
	go func() { serverErr <- server.Open(context.Background()) }()
	if err := waitOpen(t, "client open", clientErr); err != nil {
		t.Fatalf("client open: %v", err)
	}
	waitSignal(t, "admission start", admissionStarted)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := client.Send(ctx, clipAnnounce(1)); err != nil {
		t.Fatalf("send control: %v", err)
	}
	req, err := client.OpenRequest(ctx, &wirev1.StreamHeader{PayloadType: "test.request"})
	if err != nil {
		t.Fatalf("open request: %v", err)
	}
	defer func() { _ = req.Close() }()
	writer, err := client.OpenTransfer(ctx, &wirev1.StreamHeader{PayloadType: "test.transfer"})
	if err != nil {
		t.Fatalf("open transfer: %v", err)
	}
	if err := writer.Write(ctx, &wirev1.BlobChunk{Index: 0, Data: make([]byte, 16)}); err != nil {
		t.Fatalf("write transfer: %v", err)
	}
	_ = writer.Close()

	close(releaseAdmission)
	select {
	case err := <-serverErr:
		if !errors.Is(err, admitErr) {
			t.Fatalf("server open error = %v, want %v", err, admitErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server open did not fail")
	}
	select {
	case <-server.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the session did not close after failed admission")
	}
	if !errors.Is(server.Err(), admitErr) {
		t.Fatalf("session error = %v, want %v", server.Err(), admitErr)
	}

	select {
	case <-handled:
		t.Fatal("a handler ran after failed admission")
	case <-time.After(150 * time.Millisecond):
	}

	for event := range server.Events() {
		if event.Kind == EventOpened {
			t.Fatal("the session emitted opened after failed admission")
		}
	}
}

// TestAdmissionSkipsFailedHandshake checks that admission does not run when
// the Hello exchange fails.
func TestAdmissionSkipsFailedHandshake(t *testing.T) {
	h := newHarness(t, model.RolePersonal, model.RolePersonal)
	called := false
	h.serverCfg.Admit = func(context.Context, *Session) (bool, error) {
		called = true
		return false, nil
	}
	server, closed := h.rawOpen(&wirev1.Hello{ProtocolVersion: ProtocolVersion + 1, Name: "old"})
	if err := <-closed; !errors.Is(err, ErrIncompatibleVersion) {
		t.Fatalf("open error = %v, want ErrIncompatibleVersion", err)
	}
	if called {
		t.Fatal("admission ran for a failed handshake")
	}
	if server.Admitted() {
		t.Fatal("the failed session is marked admitted")
	}
}
