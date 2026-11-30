//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestMTUBucket checks the bounded ATT payload buckets.
func TestMTUBucket(t *testing.T) {
	cases := []struct {
		mtu  int
		want string
	}{
		{20, "20"},
		{21, "21_64"},
		{64, "21_64"},
		{65, "65_128"},
		{182, "129_182"},
		{183, "183_244"},
		{244, "183_244"},
		{245, "245_512"},
		{512, "245_512"},
		{513, "unknown"},
		{0, "20"},
	}
	for _, tc := range cases {
		if got := MTUBucket(tc.mtu); got != tc.want {
			t.Errorf("MTUBucket(%d) = %q, want %q", tc.mtu, got, tc.want)
		}
	}
}

// TestThroughputBucket checks the bounded text throughput buckets.
func TestThroughputBucket(t *testing.T) {
	cases := []struct {
		bps  float64
		want string
	}{
		{0, "lt_1k"},
		{1023, "lt_1k"},
		{1024, "1k_4k"},
		{4095, "1k_4k"},
		{4096, "4k_16k"},
		{16 * 1024, "16k_32k"},
		{26 * 1024, "16k_32k"},
		{32 * 1024, "32k_64k"},
		{64 * 1024, "gte_64k"},
	}
	for _, tc := range cases {
		if got := ThroughputBucket(tc.bps); got != tc.want {
			t.Errorf("ThroughputBucket(%v) = %q, want %q", tc.bps, got, tc.want)
		}
	}
}

// TestCloseReasonOf checks the shared close reason vocabulary.
func TestCloseReasonOf(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want CloseReason
	}{
		{"nil", nil, CloseNone},
		{"local", net.ErrClosed, CloseLocal},
		{"context", context.Canceled, CloseContext},
		{"deadline", context.DeadlineExceeded, CloseTimeout},
		{"write deadline", os.ErrDeadlineExceeded, CloseTimeout},
		{"link lost", ErrLinkLost, CloseLinkLost},
		{"queue full", ErrQueueFull, CloseQueueFull},
		{"frame", ErrInconsistent, CloseFrameError},
		{"short fragment", ErrShortFragment, CloseFrameError},
		{"unknown", errors.New("boom"), CloseUnknown},
	}
	for _, tc := range cases {
		if got := CloseReasonOf(tc.err); got != tc.want {
			t.Errorf("CloseReasonOf(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
	if got := ClosePeer.String(); got != "peer" {
		t.Errorf("ClosePeer = %q, want peer", got)
	}
	if got := CloseNone.String(); got != "none" {
		t.Errorf("CloseNone = %q, want none", got)
	}
}

// TestCounterKeysAreBounded checks that the log keys of a snapshot are a fixed
// set and never name a peer, a device or a queue.
func TestCounterKeysAreBounded(t *testing.T) {
	attrs := Counters{}.LogAttrs()
	if len(attrs)%2 != 0 {
		t.Fatalf("the counter attributes are not key and value pairs: %d", len(attrs))
	}

	allowed := map[string]bool{
		"scan_bursts_started": true, "scan_bursts_finished": true,
		"scan_bursts_failed": true, "scan_candidates": true,
		"metadata_probes_started": true, "metadata_probes_succeeded": true,
		"metadata_probes_rate_limited": true, "sessions_started": true,
		"sessions_stopped": true, "links_opened": true,
		"links_closed_local": true, "links_closed_peer": true,
		"links_closed_superseded": true, "links_closed_timeout": true,
		"links_closed_link_lost": true, "links_closed_session_ended": true,
		"links_closed_context": true, "links_closed_queue_full": true,
		"links_closed_frame_error": true, "links_closed_failed": true,
		"links_closed_unknown": true, "dials_started": true, "dials_failed": true,
		"fragments_sent": true, "fragments_received": true, "fragments_dropped": true,
		"datagrams_sent": true, "datagrams_received": true, "datagrams_dropped": true,
		"datagrams_timed_out": true, "reconnects": true,
		"migrations_text": true, "migrations_image": true, "migrations_files": true,
		"text_bytes": true,
	}
	for _, bucket := range mtuBuckets {
		allowed["mtu_"+bucket.name] = true
	}
	for _, bucket := range throughputBuckets {
		allowed["text_throughput_"+bucket.name] = true
	}
	allowed["text_throughput_gte_64k"] = true

	seen := make(map[string]bool, len(attrs)/2)
	for index := 0; index < len(attrs); index += 2 {
		key, ok := attrs[index].(string)
		if !ok {
			t.Fatalf("attribute %d has a non-string key: %T", index, attrs[index])
		}
		if !allowed[key] {
			t.Errorf("unexpected counter key %q", key)
		}
		if seen[key] {
			t.Errorf("duplicate counter key %q", key)
		}
		seen[key] = true
	}
	if len(seen) != len(allowed) {
		t.Errorf("emitted %d counter keys, want %d", len(seen), len(allowed))
	}
}

// TestCountersUseOnlyAggregates checks that a snapshot has no map or peer field.
func TestCountersUseOnlyAggregates(t *testing.T) {
	typ := reflect.TypeOf(Counters{})
	for index := 0; index < typ.NumField(); index++ {
		field := typ.Field(index)
		switch field.Type.Kind() {
		case reflect.Uint64:
		case reflect.Array:
			if field.Type.Elem().Kind() != reflect.Uint64 {
				t.Errorf("field %s is an array of %s", field.Name, field.Type.Elem().Kind())
			}
		default:
			t.Errorf("field %s has cardinality-bound type %s", field.Name, field.Type.Kind())
		}
	}
}

// TestMetricsCount checks that the collector keeps every documented counter.
func TestMetricsCount(t *testing.T) {
	m := NewMetrics()
	m.ScanBurstStarted()
	m.ScanBurstFinished()
	m.ScanBurstFailed()
	m.ScanCandidate()
	m.MetadataProbeStarted()
	m.MetadataProbeSucceeded()
	m.MetadataProbeRateLimited()
	m.SessionStarted()
	m.SessionStopped()
	m.LinkOpened()
	m.LinkClosed(CloseLocal)
	m.LinkClosed(ClosePeer)
	m.LinkClosed(CloseSuperseded)
	m.LinkClosed(CloseTimeout)
	m.LinkClosed(CloseLinkLost)
	m.LinkClosed(CloseSessionEnded)
	m.LinkClosed(CloseContext)
	m.LinkClosed(CloseQueueFull)
	m.LinkClosed(CloseFrameError)
	m.LinkClosed(CloseFailed)
	m.LinkClosed(CloseUnknown)
	m.DialStarted()
	m.DialFailed()
	m.NegotiatedMTU(244)
	m.NegotiatedMTU(600)
	m.FragmentsSent(3)
	m.FragmentsReceived(4)
	m.FragmentsDropped(5)
	m.DatagramsSent(6)
	m.DatagramsReceived(7)
	m.DatagramsDropped(8)
	m.DatagramsTimedOut(9)
	m.Reconnect()
	m.Migration(KindText)
	m.Migration(KindImage)
	m.Migration(KindFiles)
	m.TextTraffic(32*1024, time.Second)

	c := m.Snapshot()
	if c.ScanBurstsStarted != 1 || c.ScanBurstsFinished != 1 || c.ScanBurstsFailed != 1 {
		t.Errorf("scan burst counters are %+v", c)
	}
	if c.ScanCandidates != 1 || c.MetadataProbesStarted != 1 ||
		c.MetadataProbesSucceeded != 1 || c.MetadataProbesRateLimited != 1 {
		t.Errorf("probe counters are %+v", c)
	}
	if c.SessionsStarted != 1 || c.SessionsStopped != 1 {
		t.Errorf("session counters are %+v", c)
	}
	if c.LinksOpened != 1 || c.LinksClosedLocal != 1 || c.LinksClosedPeer != 1 ||
		c.LinksClosedSuperseded != 1 || c.LinksClosedTimeout != 1 ||
		c.LinksClosedLinkLost != 1 || c.LinksClosedSessionEnded != 1 ||
		c.LinksClosedContext != 1 || c.LinksClosedQueueFull != 1 ||
		c.LinksClosedFrameError != 1 || c.LinksClosedFailed != 1 ||
		c.LinksClosedUnknown != 1 {
		t.Errorf("link counters are %+v", c)
	}
	if c.DialsStarted != 1 || c.DialsFailed != 1 {
		t.Errorf("dial counters are %+v", c)
	}
	if got := c.MTUBuckets[4]; got != 1 {
		t.Errorf("the 183..244 MTU bucket is %d, want 1", got)
	}
	for index, value := range c.MTUBuckets {
		if index != 4 && value != 0 {
			t.Errorf("MTU bucket %d is %d, want 0", index, value)
		}
	}
	if c.FragmentsSent != 3 || c.FragmentsReceived != 4 || c.FragmentsDropped != 5 {
		t.Errorf("fragment counters are %+v", c)
	}
	if c.DatagramsSent != 6 || c.DatagramsReceived != 7 ||
		c.DatagramsDropped != 8 || c.DatagramsTimedOut != 9 {
		t.Errorf("datagram counters are %+v", c)
	}
	if c.Reconnects != 1 || c.MigrationsText != 1 || c.MigrationsImage != 1 || c.MigrationsFiles != 1 {
		t.Errorf("path counters are %+v", c)
	}
	if c.TextBytes != 32*1024 || c.TextThroughputBuckets[4] != 1 {
		t.Errorf("text counters are %+v", c)
	}

	sum := c.Add(Counters{Reconnects: 2, MTUBuckets: [len(mtuBuckets)]uint64{1, 0, 0, 0, 0, 0}})
	if sum.Reconnects != 3 || sum.MTUBuckets[0] != 1 {
		t.Errorf("Add returned %+v", sum)
	}
}

// TestLinkStatsReportReasonAndMTU checks the counters and the close reason of a
// link whose bearer failed.
func TestLinkStatsReportReasonAndMTU(t *testing.T) {
	link, err := NewLink(context.Background(), failingBearer{mtu: 100}, LinkConfig{
		Local: NewAddr("local"),
		Peer:  NewAddr("peer"),
	})
	if err != nil {
		t.Fatalf("new link: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && link.Err() == nil {
		time.Sleep(time.Millisecond)
	}

	stats := link.Stats()
	if stats.MTUBucket != "65_128" {
		t.Errorf("MTU bucket is %q, want 65_128", stats.MTUBucket)
	}
	if stats.CloseReason != CloseLinkLost {
		t.Errorf("close reason is %q, want link_lost", stats.CloseReason)
	}
	if got := link.CloseReason(); got != CloseLinkLost {
		t.Errorf("CloseReason() = %q, want link_lost", got)
	}
}

// failingBearer reports a lost link on its first read.
type failingBearer struct {
	mtu int
}

func (b failingBearer) MTU() int { return b.mtu }

func (b failingBearer) ReadFragment(context.Context) ([]byte, error) { return nil, ErrLinkLost }

func (b failingBearer) WriteFragment(context.Context, []byte) error { return nil }

func (b failingBearer) Close() error { return nil }

// TestCountersNeverCarryIdentifiers checks that the counter line has no
// hardware or peer value.
func TestCountersNeverCarryIdentifiers(t *testing.T) {
	line := strings.Builder{}
	attrs := Counters{}.LogAttrs()
	for index := 0; index < len(attrs); index += 2 {
		line.WriteString(attrs[index].(string))
		line.WriteByte(' ')
	}
	for _, forbidden := range []string{"mac", "uuid", "peer=", "handle", "fingerprint"} {
		if strings.Contains(line.String(), forbidden) {
			t.Errorf("the counter keys carry %q", forbidden)
		}
	}
}
