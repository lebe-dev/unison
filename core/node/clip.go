package node

import (
	"context"
	"errors"
	"fmt"

	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/model/protoconv"
	"github.com/lebe-dev/unison/core/policy"
	"github.com/lebe-dev/unison/core/session"
	wirev1 "github.com/lebe-dev/unison/proto/unison/wire/v1"
)

var (
	_ clip.Announcer = (*Node)(nil)
	_ clip.EventSink = (*Node)(nil)
)

// Announce delivers a clipboard item to the online Personal peers. It is
// called by the pipeline for every item this device records.
func (n *Node) Announce(ctx context.Context, item model.ClipItem, kind clip.AnnouncementKind) error {
	n.publish(Event{Kind: EventClipboard, Local: true, Item: item})

	var (
		delivered int
		failures  []error
	)
	for _, l := range n.linkList() {
		sess, peer, ok := l.clipTarget()
		if !ok {
			// An offline peer still decides the bearer from the item: a text
			// item starts a discovery burst. A live link that refuses the
			// item is left alone. A disabled or restricted automatic capture
			// is not queued for a live resend.
			if online, _ := l.status(); !online {
				if kind == clip.AnnouncementSubmit {
					n.noteTraffic(ctx, l, item, kind, false)
				} else if restricted, disabled, known := n.clipRecipient(ctx, l.id); !known || (!restricted && !disabled) {
					n.noteTraffic(ctx, l, item, kind, false)
				}
			}
			continue
		}
		send, historyOnly := n.clipDelivery(ctx, sess, peer.DeviceID(), kind)
		if !send {
			continue
		}
		// The kind of the item decides which bearer serves the peer.
		n.noteTraffic(ctx, l, item, kind, true)
		if err := sess.Send(ctx, clipMessage(item, historyOnly)); err != nil {
			failures = append(failures, fmt.Errorf("peer %s: %w", peer.DeviceID(), err))
			continue
		}
		delivered++
	}

	if delivered == 0 && len(failures) > 0 {
		return errors.Join(failures...)
	}
	for _, err := range failures {
		n.log.Warn("clipboard announcement failed", "error", err)
	}
	return nil
}

// clipDelivery selects whether to announce an item to one online peer and
// whether the announcement is history-only. Explicit submissions always use
// the normal announcement. Automatic captures of a restricted peer are
// withheld, including history-only announcements. Otherwise the live
// preference of the peer applies: a disabled preference uses history-only
// delivery when the peer accepts it and withholds the announcement otherwise.
func (n *Node) clipDelivery(ctx context.Context, sess *session.Session, peer model.DeviceID, kind clip.AnnouncementKind) (send, historyOnly bool) {
	if kind == clip.AnnouncementSubmit {
		return true, false
	}
	restricted, disabled, known := n.clipRecipient(ctx, peer)
	if !known || restricted {
		return false, false
	}
	if !disabled {
		return true, false
	}
	if !sess.HasCapability(clip.Capability) {
		return false, false
	}
	return true, true
}

// clipRecipient returns the live inactivity restriction and the automatic
// clipboard update preference of a peer. It reports known false when the
// record cannot be read.
func (n *Node) clipRecipient(ctx context.Context, peer model.DeviceID) (restricted, disabled, known bool) {
	record, err := n.trust.Get(ctx, peer)
	if err != nil {
		n.log.Warn("reading the automatic clipboard update preference failed", "peer", peer, "error", err)
		return false, false, false
	}
	return record.Restricted, record.ClipboardAutoApplyDisabled, true
}

// clipMessage returns the announcement of one clipboard item.
func clipMessage(item model.ClipItem, historyOnly bool) *wirev1.ControlMessage {
	return &wirev1.ControlMessage{
		Body: &wirev1.ControlMessage_ClipAnnounce{
			ClipAnnounce: &wirev1.ClipAnnounce{
				Item:        protoconv.ClipItemToProto(item),
				HistoryOnly: historyOnly,
			},
		},
	}
}

// Report delivers the outcome of an incoming item to the subscribers.
func (n *Node) Report(_ context.Context, event clip.Event) {
	kind := EventClipboard
	switch event.Kind {
	case clip.EventDownload:
		kind = EventClipDownload
	case clip.EventApply:
		kind = EventClipApply
	}
	n.publish(Event{Kind: kind, Peer: event.Peer, Item: event.Item})
}

// clipQueueSize bounds the announced items that wait for their turn. The rate
// limit of announcements is far below the size of the queue.
const clipQueueSize = 64

// clipJob is one announced clipboard item that waits to be handled.
type clipJob struct {
	from        model.DeviceID
	item        model.ClipItem
	historyOnly bool
}

// clipHandler queues the clipboard items a peer announces. Handling an item may
// download its payload, and the answer to the availability query comes over the
// control stream the handler runs on, so the handler returns at once.
func (n *Node) clipHandler(sess *session.Session) session.Handler {
	return func(ctx context.Context, msg *wirev1.ControlMessage) error {
		announce := msg.GetClipAnnounce()
		if announce == nil {
			return nil
		}
		item, err := protoconv.ClipItemFromProto(announce.GetItem())
		if err != nil {
			return fmt.Errorf("node: clip announcement: %w", err)
		}
		if announce.GetHistoryOnly() {
			restricted, err := n.peerRestricted(ctx, sess.DeviceID())
			if err != nil {
				n.log.Warn("reading the inactivity restriction failed", "peer", sess.DeviceID(), "error", err)
				return nil
			}
			if restricted {
				n.log.Debug("deferred a history-only clipboard announcement",
					"id", item.ID.String(), "peer", sess.DeviceID())
				return nil
			}
		}
		// The kind of the received item decides which bearer the link should
		// use next: an image on a Bluetooth session asks for the relay.
		if l := n.lookup(sess.DeviceID()); l != nil {
			n.noteTraffic(ctx, l, item, clip.AnnouncementCapture, true)
		}

		select {
		case n.incoming <- clipJob{from: sess.DeviceID(), item: item, historyOnly: announce.GetHistoryOnly()}:
		default:
			n.log.Warn("incoming clipboard queue is full", "id", item.ID.String(), "peer", sess.DeviceID())
		}
		return nil
	}
}

// clipIncoming handles the announced items in the order they arrived.
func (n *Node) clipIncoming(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-n.incoming:
			delivery := clip.DeliveryApply
			if job.historyOnly {
				delivery = clip.DeliveryHistoryOnly
			}
			if err := n.clip.ApplyDelivery(ctx, job.from, job.item, delivery); err != nil {
				if ctx.Err() != nil {
					return
				}
				n.log.Warn("handling an incoming clip item failed",
					"id", job.item.ID.String(), "peer", job.from, "error", err)
			}
		}
	}
}

// policyPlanner turns the clipboard policy into the outcome of the pipeline.
type policyPlanner struct {
	decider *policy.Decider
}

// Plan returns the outcome for an item announced by a peer. The confirmation
// flag of the peer is part of the decision of the policy.
func (p policyPlanner) Plan(ctx context.Context, from model.DeviceID, item model.ClipItem) (clip.Outcome, error) {
	result, err := p.decider.DecideItem(ctx, from, item, model.SourceClipboard)
	if err != nil {
		return clip.Outcome{}, err
	}
	return clip.Outcome{Action: actionOf(result.Action), Eager: result.Eager}, nil
}

// actionOf converts a policy action to the pipeline action.
func actionOf(action policy.Action) clip.Action {
	switch action {
	case policy.ActionAutoApply:
		return clip.ActionApply
	case policy.ActionConfirm:
		return clip.ActionConfirm
	case policy.ActionMetadataOnly:
		return clip.ActionMetadata
	default:
		return clip.ActionSkip
	}
}
