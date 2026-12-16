package node

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/session"
	"github.com/lebe-dev/unison/core/trust"
)

const (
	// ContactCheckpointInterval bounds how far the stored contact can fall
	// behind a live Personal session.
	ContactCheckpointInterval = time.Minute
	// contactWriteTimeout bounds one contact update to the trust store.
	contactWriteTimeout = 5 * time.Second
)

// lockPeer serializes admission, restoration and contact updates of one peer.
func (n *Node) lockPeer(id model.DeviceID) func() {
	n.peerMu.Lock()
	lock := n.peerLocks[id]
	if lock == nil {
		lock = &sync.Mutex{}
		n.peerLocks[id] = lock
	}
	n.peerMu.Unlock()

	lock.Lock()
	return lock.Unlock
}

// peerRestricted reports whether automatic exchange with the peer is
// restricted. An error means the stored record cannot be read.
func (n *Node) peerRestricted(ctx context.Context, id model.DeviceID) (bool, error) {
	peer, err := n.trust.Get(ctx, id)
	if err != nil {
		return false, fmt.Errorf("node: read peer %s: %w", id, err)
	}
	return peer.Restricted, nil
}

// RestoreDeviceTrust clears the inactivity restriction of a Personal peer and
// records contact at the current time. The change is committed before the link
// observes it; the device update is published first and the history exchange
// then resumes on the connected session.
func (n *Node) RestoreDeviceTrust(ctx context.Context, id model.DeviceID) (trust.Peer, error) {
	if err := n.usable(); err != nil {
		return trust.Peer{}, err
	}
	if id.IsZero() {
		return trust.Peer{}, fmt.Errorf("%w: empty device id", trust.ErrInvalidPeer)
	}
	if id == n.DeviceID() {
		return trust.Peer{}, fmt.Errorf("%w: this device is not a paired device", trust.ErrInvalidPeer)
	}

	unlock := n.lockPeer(id)
	defer unlock()

	restored, err := n.trust.RestoreTrust(ctx, id, n.clock.Now())
	if err != nil {
		return trust.Peer{}, fmt.Errorf("node: restore peer trust: %w", err)
	}
	n.log.Info("inactivity restriction cleared", "peer", id)

	l := n.lookup(id)
	if l != nil {
		l.setPeer(restored)
	}
	n.publishDeviceUpdated(restored)
	if l != nil {
		if sess, _, ok := l.onlineSession(); ok {
			n.startHistorySync(sess)
		}
	}
	return restored, nil
}

// admitSession evaluates and persists the admission state of an
// authenticated session. The admission runs after the handshake and before the
// session dispatches application messages.
func (n *Node) admitSession(ctx context.Context, sess *session.Session, gen uint64) (bool, error) {
	id := sess.DeviceID()
	unlock := n.lockPeer(id)
	defer unlock()

	l := n.lookup(id)
	if l == nil {
		return false, fmt.Errorf("node: no link for peer %s", id)
	}
	current, continuous := l.admissionState(gen)
	if !current {
		return false, errSuperseded
	}
	if sess.Role() != model.RolePersonal {
		return false, nil
	}

	peer, err := n.trust.Admit(ctx, id, n.clock.Now(), continuous)
	if err != nil {
		return false, fmt.Errorf("node: admit peer: %w", err)
	}
	l.setPeer(peer)
	return peer.Restricted, nil
}

// admissionState reports whether gen is the current connection of the link
// and whether a live authenticated session bridged a transport handover.
func (l *link) admissionState(gen uint64) (current, continuous bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped || l.gen != gen {
		return false, false
	}
	return true, l.online
}

// trackContact checkpoints contact for a live authenticated Personal session
// until the session ends or the node stops.
func (n *Node) trackContact(ctx context.Context, l *link, sess *session.Session, gen uint64) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-sess.Done():
			return
		case <-n.clock.After(ContactCheckpointInterval):
			if !n.checkpointContact(l, sess, gen) {
				return
			}
		}
	}
}

// checkpointContact records contact for the current session of a peer. A
// callback of a superseded session does nothing.
func (n *Node) checkpointContact(l *link, sess *session.Session, gen uint64) bool {
	unlock := n.lockPeer(l.id)
	defer unlock()
	if !n.sessionCurrent(l, sess, gen) {
		return false
	}

	writeCtx, cancel := context.WithTimeout(context.Background(), contactWriteTimeout)
	defer cancel()
	if err := n.trust.CheckpointContact(writeCtx, l.id, n.clock.Now()); err != nil {
		n.log.Debug("checkpointing the peer contact failed", "peer", l.id, "error", err)
	}
	return true
}

// sessionCurrent reports whether sess is still the live session of gen.
func (n *Node) sessionCurrent(l *link, sess *session.Session, gen uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return !l.stopped && l.online && l.gen == gen && l.sess == sess
}
