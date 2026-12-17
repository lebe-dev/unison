//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"testing"
	"time"
)

// TestLinkReassemblyExhaustionStaysBounded checks that a peer which starts more
// datagrams than the link may hold in flight is evicted oldest first: the
// memory stays inside the frozen reassembly limits and the link keeps carrying
// traffic instead of failing.
func TestLinkReassemblyExhaustionStaysBounded(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})

	const datagrams = 64
	for id := 1; id <= datagrams; id++ {
		fragments, err := Split(payload(200), ChannelMain, uint32(id), MinMTU)
		if err != nil {
			t.Fatalf("split datagram %d: %v", id, err)
		}
		link.bearer.push(fragments[0])
	}

	deadline := time.Now().Add(2 * time.Second)
	for link.link.Stats().FragmentsReceived < datagrams {
		if time.Now().After(deadline) {
			t.Fatalf("the link read %d of %d first fragments", link.link.Stats().FragmentsReceived, datagrams)
		}
		time.Sleep(time.Millisecond)
	}
	if err := link.link.Err(); err != nil {
		t.Fatalf("flooding incomplete datagrams stopped the link: %v", err)
	}

	stats := link.conn.Stats().Reassembly
	if stats.InFlight > DefaultMaxDatagrams {
		t.Fatalf("%d datagrams in flight, limit %d", stats.InFlight, DefaultMaxDatagrams)
	}
	if stats.Bytes > DefaultMaxBytes || stats.PeakBytes > DefaultMaxBytes {
		t.Fatalf("reassembly holds %d bytes, peak %d, limit %d", stats.Bytes, stats.PeakBytes, DefaultMaxBytes)
	}
	if evicted := link.link.Stats().DroppedDatagrams; evicted == 0 {
		t.Fatal("the link evicted no datagram under the flood")
	}

	data := payload(600)
	fragments, err := Split(data, ChannelMain, 1000, MinMTU)
	if err != nil {
		t.Fatalf("split the datagram after the flood: %v", err)
	}
	for _, fragment := range fragments {
		link.bearer.push(fragment)
	}
	if err := link.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	buf := make([]byte, MaxDatagramSize)
	n, _, err := link.conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read after the flood: %v", err)
	}
	if !bytes.Equal(buf[:n], data) {
		t.Fatal("the datagram after the flood did not survive the link")
	}
}
