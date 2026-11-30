//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"net"
	"os"
	"sync/atomic"
	"time"
)

// DataKind is the content kind a counter belongs to.
type DataKind uint8

// Content kinds of a path migration and a text transfer.
const (
	KindUnspecified DataKind = iota
	KindText
	KindImage
	KindFiles
)

// String returns the lower case name of the kind.
func (k DataKind) String() string {
	switch k {
	case KindText:
		return "text"
	case KindImage:
		return "image"
	case KindFiles:
		return "files"
	default:
		return "unspecified"
	}
}

// CloseReason names why a Bluetooth link or radio session ended. The tokens are
// the same in every backend, so a diagnostic export reads the same reason on
// Android and on the desktop.
type CloseReason string

// Close reasons of a link or a session.
const (
	// CloseNone reports a link that still runs.
	CloseNone CloseReason = ""
	// CloseLocal reports a close this side asked for.
	CloseLocal CloseReason = "local"
	// ClosePeer reports a close the remote peer asked for.
	ClosePeer CloseReason = "peer"
	// CloseSuperseded reports a connection that a newer one replaced.
	CloseSuperseded CloseReason = "superseded"
	// CloseTimeout reports a deadline that expired.
	CloseTimeout CloseReason = "timeout"
	// CloseLinkLost reports a radio or GATT link that went away.
	CloseLinkLost CloseReason = "link_lost"
	// CloseSessionEnded reports the end of the radio session.
	CloseSessionEnded CloseReason = "session_ended"
	// CloseContext reports an ended lifecycle context.
	CloseContext CloseReason = "context"
	// CloseQueueFull reports a bounded queue that refused a fragment.
	CloseQueueFull CloseReason = "queue_full"
	// CloseFrameError reports a malformed fragment or datagram.
	CloseFrameError CloseReason = "frame_error"
	// CloseFailed reports a backend that could not keep the link or session.
	CloseFailed CloseReason = "failed"
	// CloseUnknown reports an error without a known reason.
	CloseUnknown CloseReason = "unknown"
)

// String returns the token of the reason.
func (r CloseReason) String() string {
	if r == CloseNone {
		return "none"
	}
	return string(r)
}

// CloseReasonOf maps an error to the close reason vocabulary.
func CloseReasonOf(err error) CloseReason {
	switch {
	case err == nil:
		return CloseNone
	case errors.Is(err, context.Canceled):
		return CloseContext
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, os.ErrDeadlineExceeded):
		return CloseTimeout
	case errors.Is(err, ErrLinkLost):
		return CloseLinkLost
	case errors.Is(err, ErrQueueFull):
		return CloseQueueFull
	case errors.Is(err, net.ErrClosed):
		return CloseLocal
	case errors.Is(err, ErrInconsistent), errors.Is(err, ErrChannel),
		errors.Is(err, ErrDatagramTooLarge), errors.Is(err, ErrShortFragment),
		errors.Is(err, ErrVersion), errors.Is(err, ErrFlags), errors.Is(err, ErrFragmentTooLarge):
		return CloseFrameError
	default:
		return CloseUnknown
	}
}

// mtuBuckets are the bounded ATT payload ranges of the metrics.
var mtuBuckets = [...]struct {
	max  int
	name string
}{
	{20, "20"},
	{64, "21_64"},
	{128, "65_128"},
	{182, "129_182"},
	{244, "183_244"},
	{512, "245_512"},
}

// MTUBucket returns the bounded name of a negotiated ATT payload. A value above
// the frozen maximum is reported as "unknown".
func MTUBucket(mtu int) string {
	for _, bucket := range mtuBuckets {
		if mtu <= bucket.max {
			return bucket.name
		}
	}
	return "unknown"
}

// mtuBucketIndex returns the slot of a negotiated ATT payload.
func mtuBucketIndex(mtu int) (int, bool) {
	for index, bucket := range mtuBuckets {
		if mtu <= bucket.max {
			return index, true
		}
	}
	return 0, false
}

// throughputBuckets are the bounded text throughput ranges in bytes per second.
var throughputBuckets = [...]struct {
	max  float64
	name string
}{
	{1 << 10, "lt_1k"},
	{4 << 10, "1k_4k"},
	{16 << 10, "4k_16k"},
	{32 << 10, "16k_32k"},
	{64 << 10, "32k_64k"},
}

// ThroughputBucket returns the bounded name of a text throughput in bytes per
// second. Throughput at or above 64 KiB/s has its own bucket.
func ThroughputBucket(bytesPerSecond float64) string {
	for _, bucket := range throughputBuckets {
		if bytesPerSecond < bucket.max {
			return bucket.name
		}
	}
	return "gte_64k"
}

// throughputBucketIndex returns the slot of a text throughput.
func throughputBucketIndex(bytesPerSecond float64) int {
	for index, bucket := range throughputBuckets {
		if bytesPerSecond < bucket.max {
			return index
		}
	}
	return len(throughputBuckets)
}

// throughputSlots is the number of throughput buckets, including the top one.
const throughputSlots = len(throughputBuckets) + 1

// Counters is one snapshot of the Bluetooth counters. Every value is an
// aggregate, so the set of fields never depends on the number of peers or
// devices.
type Counters struct {
	ScanBurstsStarted         uint64
	ScanBurstsFinished        uint64
	ScanBurstsFailed          uint64
	ScanCandidates            uint64
	MetadataProbesStarted     uint64
	MetadataProbesSucceeded   uint64
	MetadataProbesRateLimited uint64
	SessionsStarted           uint64
	SessionsStopped           uint64
	LinksOpened               uint64
	LinksClosedLocal          uint64
	LinksClosedPeer           uint64
	LinksClosedSuperseded     uint64
	LinksClosedTimeout        uint64
	LinksClosedLinkLost       uint64
	LinksClosedSessionEnded   uint64
	LinksClosedContext        uint64
	LinksClosedQueueFull      uint64
	LinksClosedFrameError     uint64
	LinksClosedFailed         uint64
	LinksClosedUnknown        uint64
	DialsStarted              uint64
	DialsFailed               uint64
	MTUBuckets                [len(mtuBuckets)]uint64
	FragmentsSent             uint64
	FragmentsReceived         uint64
	FragmentsDropped          uint64
	DatagramsSent             uint64
	DatagramsReceived         uint64
	DatagramsDropped          uint64
	DatagramsTimedOut         uint64
	Reconnects                uint64
	MigrationsText            uint64
	MigrationsImage           uint64
	MigrationsFiles           uint64
	TextBytes                 uint64
	TextThroughputBuckets     [throughputSlots]uint64
}

// Add returns the sum of two snapshots.
func (c Counters) Add(other Counters) Counters {
	c.ScanBurstsStarted += other.ScanBurstsStarted
	c.ScanBurstsFinished += other.ScanBurstsFinished
	c.ScanBurstsFailed += other.ScanBurstsFailed
	c.ScanCandidates += other.ScanCandidates
	c.MetadataProbesStarted += other.MetadataProbesStarted
	c.MetadataProbesSucceeded += other.MetadataProbesSucceeded
	c.MetadataProbesRateLimited += other.MetadataProbesRateLimited
	c.SessionsStarted += other.SessionsStarted
	c.SessionsStopped += other.SessionsStopped
	c.LinksOpened += other.LinksOpened
	c.LinksClosedLocal += other.LinksClosedLocal
	c.LinksClosedPeer += other.LinksClosedPeer
	c.LinksClosedSuperseded += other.LinksClosedSuperseded
	c.LinksClosedTimeout += other.LinksClosedTimeout
	c.LinksClosedLinkLost += other.LinksClosedLinkLost
	c.LinksClosedSessionEnded += other.LinksClosedSessionEnded
	c.LinksClosedContext += other.LinksClosedContext
	c.LinksClosedQueueFull += other.LinksClosedQueueFull
	c.LinksClosedFrameError += other.LinksClosedFrameError
	c.LinksClosedFailed += other.LinksClosedFailed
	c.LinksClosedUnknown += other.LinksClosedUnknown
	c.DialsStarted += other.DialsStarted
	c.DialsFailed += other.DialsFailed
	for index := range c.MTUBuckets {
		c.MTUBuckets[index] += other.MTUBuckets[index]
	}
	c.FragmentsSent += other.FragmentsSent
	c.FragmentsReceived += other.FragmentsReceived
	c.FragmentsDropped += other.FragmentsDropped
	c.DatagramsSent += other.DatagramsSent
	c.DatagramsReceived += other.DatagramsReceived
	c.DatagramsDropped += other.DatagramsDropped
	c.DatagramsTimedOut += other.DatagramsTimedOut
	c.Reconnects += other.Reconnects
	c.MigrationsText += other.MigrationsText
	c.MigrationsImage += other.MigrationsImage
	c.MigrationsFiles += other.MigrationsFiles
	c.TextBytes += other.TextBytes
	for index := range c.TextThroughputBuckets {
		c.TextThroughputBuckets[index] += other.TextThroughputBuckets[index]
	}
	return c
}

// Metrics collects the bounded Bluetooth counters of one component.
type Metrics struct {
	scanBurstsStarted         atomic.Uint64
	scanBurstsFinished        atomic.Uint64
	scanBurstsFailed          atomic.Uint64
	scanCandidates            atomic.Uint64
	metadataProbesStarted     atomic.Uint64
	metadataProbesSucceeded   atomic.Uint64
	metadataProbesRateLimited atomic.Uint64
	sessionsStarted           atomic.Uint64
	sessionsStopped           atomic.Uint64
	linksOpened               atomic.Uint64
	linksClosedLocal          atomic.Uint64
	linksClosedPeer           atomic.Uint64
	linksClosedSuperseded     atomic.Uint64
	linksClosedTimeout        atomic.Uint64
	linksClosedLinkLost       atomic.Uint64
	linksClosedSessionEnded   atomic.Uint64
	linksClosedContext        atomic.Uint64
	linksClosedQueueFull      atomic.Uint64
	linksClosedFrameError     atomic.Uint64
	linksClosedFailed         atomic.Uint64
	linksClosedUnknown        atomic.Uint64
	dialsStarted              atomic.Uint64
	dialsFailed               atomic.Uint64
	mtuBuckets                [len(mtuBuckets)]atomic.Uint64
	fragmentsSent             atomic.Uint64
	fragmentsReceived         atomic.Uint64
	fragmentsDropped          atomic.Uint64
	datagramsSent             atomic.Uint64
	datagramsReceived         atomic.Uint64
	datagramsDropped          atomic.Uint64
	datagramsTimedOut         atomic.Uint64
	reconnects                atomic.Uint64
	migrationsText            atomic.Uint64
	migrationsImage           atomic.Uint64
	migrationsFiles           atomic.Uint64
	textBytes                 atomic.Uint64
	textThroughput            [throughputSlots]atomic.Uint64
}

// NewMetrics returns an empty counter set.
func NewMetrics() *Metrics { return &Metrics{} }

// ScanBurstStarted counts one discovery burst that started.
func (m *Metrics) ScanBurstStarted() {
	if m != nil {
		m.scanBurstsStarted.Add(1)
	}
}

// ScanBurstFinished counts one discovery burst that ended.
func (m *Metrics) ScanBurstFinished() {
	if m != nil {
		m.scanBurstsFinished.Add(1)
	}
}

// ScanBurstFailed counts one discovery burst that ended with an error.
func (m *Metrics) ScanBurstFailed() {
	if m != nil {
		m.scanBurstsFailed.Add(1)
	}
}

// ScanCandidate counts one candidate of a burst.
func (m *Metrics) ScanCandidate() {
	if m != nil {
		m.scanCandidates.Add(1)
	}
}

// MetadataProbeStarted counts one metadata probe.
func (m *Metrics) MetadataProbeStarted() {
	if m != nil {
		m.metadataProbesStarted.Add(1)
	}
}

// MetadataProbeSucceeded counts one metadata probe that returned metadata.
func (m *Metrics) MetadataProbeSucceeded() {
	if m != nil {
		m.metadataProbesSucceeded.Add(1)
	}
}

// MetadataProbeRateLimited counts one metadata probe that a rate limit refused.
func (m *Metrics) MetadataProbeRateLimited() {
	if m != nil {
		m.metadataProbesRateLimited.Add(1)
	}
}

// SessionStarted counts one started radio session.
func (m *Metrics) SessionStarted() {
	if m != nil {
		m.sessionsStarted.Add(1)
	}
}

// SessionStopped counts one ended radio session.
func (m *Metrics) SessionStopped() {
	if m != nil {
		m.sessionsStopped.Add(1)
	}
}

// LinkOpened counts one opened physical link.
func (m *Metrics) LinkOpened() {
	if m != nil {
		m.linksOpened.Add(1)
	}
}

// DialStarted counts one outgoing connection attempt.
func (m *Metrics) DialStarted() {
	if m != nil {
		m.dialsStarted.Add(1)
	}
}

// DialFailed counts one outgoing connection attempt that failed.
func (m *Metrics) DialFailed() {
	if m != nil {
		m.dialsFailed.Add(1)
	}
}

// LinkClosed counts one closed physical link with its reason.
func (m *Metrics) LinkClosed(reason CloseReason) {
	if m == nil {
		return
	}
	switch reason {
	case CloseLocal:
		m.linksClosedLocal.Add(1)
	case ClosePeer:
		m.linksClosedPeer.Add(1)
	case CloseSuperseded:
		m.linksClosedSuperseded.Add(1)
	case CloseTimeout:
		m.linksClosedTimeout.Add(1)
	case CloseLinkLost:
		m.linksClosedLinkLost.Add(1)
	case CloseSessionEnded:
		m.linksClosedSessionEnded.Add(1)
	case CloseContext:
		m.linksClosedContext.Add(1)
	case CloseQueueFull:
		m.linksClosedQueueFull.Add(1)
	case CloseFrameError:
		m.linksClosedFrameError.Add(1)
	case CloseFailed:
		m.linksClosedFailed.Add(1)
	default:
		m.linksClosedUnknown.Add(1)
	}
}

// NegotiatedMTU counts one link with its negotiated ATT payload bucket.
func (m *Metrics) NegotiatedMTU(mtu int) {
	if m == nil {
		return
	}
	if index, ok := mtuBucketIndex(mtu); ok {
		m.mtuBuckets[index].Add(1)
	}
}

// FragmentsSent counts the fragments handed to a bearer.
func (m *Metrics) FragmentsSent(n uint64) {
	if m != nil {
		m.fragmentsSent.Add(n)
	}
}

// FragmentsReceived counts the fragments read from a bearer.
func (m *Metrics) FragmentsReceived(n uint64) {
	if m != nil {
		m.fragmentsReceived.Add(n)
	}
}

// FragmentsDropped counts the fragments a bounded queue refused.
func (m *Metrics) FragmentsDropped(n uint64) {
	if m != nil {
		m.fragmentsDropped.Add(n)
	}
}

// DatagramsSent counts the complete datagrams written by the transport.
func (m *Metrics) DatagramsSent(n uint64) {
	if m != nil {
		m.datagramsSent.Add(n)
	}
}

// DatagramsReceived counts the complete datagrams delivered to the transport.
func (m *Metrics) DatagramsReceived(n uint64) {
	if m != nil {
		m.datagramsReceived.Add(n)
	}
}

// DatagramsDropped counts the datagrams dropped by a reassembly limit.
func (m *Metrics) DatagramsDropped(n uint64) {
	if m != nil {
		m.datagramsDropped.Add(n)
	}
}

// DatagramsTimedOut counts the datagrams dropped by the reassembly timeout.
func (m *Metrics) DatagramsTimedOut(n uint64) {
	if m != nil {
		m.datagramsTimedOut.Add(n)
	}
}

// Reconnect counts one Bluetooth session opened again for a peer.
func (m *Metrics) Reconnect() {
	if m != nil {
		m.reconnects.Add(1)
	}
}

// Migration counts one path migration for a data kind.
func (m *Metrics) Migration(kind DataKind) {
	if m == nil {
		return
	}
	switch kind {
	case KindText:
		m.migrationsText.Add(1)
	case KindImage:
		m.migrationsImage.Add(1)
	case KindFiles:
		m.migrationsFiles.Add(1)
	}
}

// TextTraffic counts the text bytes and the throughput of one finished
// Bluetooth session.
func (m *Metrics) TextTraffic(bytes uint64, elapsed time.Duration) {
	if m == nil {
		return
	}
	m.textBytes.Add(bytes)
	if bytes == 0 || elapsed <= 0 {
		return
	}
	perSecond := float64(bytes) / elapsed.Seconds()
	m.textThroughput[throughputBucketIndex(perSecond)].Add(1)
}

// Snapshot returns the counters of the set.
func (m *Metrics) Snapshot() Counters {
	if m == nil {
		return Counters{}
	}
	c := Counters{
		ScanBurstsStarted:         m.scanBurstsStarted.Load(),
		ScanBurstsFinished:        m.scanBurstsFinished.Load(),
		ScanBurstsFailed:          m.scanBurstsFailed.Load(),
		ScanCandidates:            m.scanCandidates.Load(),
		MetadataProbesStarted:     m.metadataProbesStarted.Load(),
		MetadataProbesSucceeded:   m.metadataProbesSucceeded.Load(),
		MetadataProbesRateLimited: m.metadataProbesRateLimited.Load(),
		SessionsStarted:           m.sessionsStarted.Load(),
		SessionsStopped:           m.sessionsStopped.Load(),
		LinksOpened:               m.linksOpened.Load(),
		LinksClosedLocal:          m.linksClosedLocal.Load(),
		LinksClosedPeer:           m.linksClosedPeer.Load(),
		LinksClosedSuperseded:     m.linksClosedSuperseded.Load(),
		LinksClosedTimeout:        m.linksClosedTimeout.Load(),
		LinksClosedLinkLost:       m.linksClosedLinkLost.Load(),
		LinksClosedSessionEnded:   m.linksClosedSessionEnded.Load(),
		LinksClosedContext:        m.linksClosedContext.Load(),
		LinksClosedQueueFull:      m.linksClosedQueueFull.Load(),
		LinksClosedFrameError:     m.linksClosedFrameError.Load(),
		LinksClosedFailed:         m.linksClosedFailed.Load(),
		LinksClosedUnknown:        m.linksClosedUnknown.Load(),
		DialsStarted:              m.dialsStarted.Load(),
		DialsFailed:               m.dialsFailed.Load(),
		FragmentsSent:             m.fragmentsSent.Load(),
		FragmentsReceived:         m.fragmentsReceived.Load(),
		FragmentsDropped:          m.fragmentsDropped.Load(),
		DatagramsSent:             m.datagramsSent.Load(),
		DatagramsReceived:         m.datagramsReceived.Load(),
		DatagramsDropped:          m.datagramsDropped.Load(),
		DatagramsTimedOut:         m.datagramsTimedOut.Load(),
		Reconnects:                m.reconnects.Load(),
		MigrationsText:            m.migrationsText.Load(),
		MigrationsImage:           m.migrationsImage.Load(),
		MigrationsFiles:           m.migrationsFiles.Load(),
		TextBytes:                 m.textBytes.Load(),
	}
	for index := range c.MTUBuckets {
		c.MTUBuckets[index] = m.mtuBuckets[index].Load()
	}
	for index := range c.TextThroughputBuckets {
		c.TextThroughputBuckets[index] = m.textThroughput[index].Load()
	}
	return c
}

// LogAttrs returns the counters as fixed log attributes. The keys never depend
// on a peer, a device or a queue, so their number stays bounded.
func (c Counters) LogAttrs() []any {
	attrs := []any{
		"scan_bursts_started", c.ScanBurstsStarted,
		"scan_bursts_finished", c.ScanBurstsFinished,
		"scan_bursts_failed", c.ScanBurstsFailed,
		"scan_candidates", c.ScanCandidates,
		"metadata_probes_started", c.MetadataProbesStarted,
		"metadata_probes_succeeded", c.MetadataProbesSucceeded,
		"metadata_probes_rate_limited", c.MetadataProbesRateLimited,
		"sessions_started", c.SessionsStarted,
		"sessions_stopped", c.SessionsStopped,
		"links_opened", c.LinksOpened,
		"links_closed_local", c.LinksClosedLocal,
		"links_closed_peer", c.LinksClosedPeer,
		"links_closed_superseded", c.LinksClosedSuperseded,
		"links_closed_timeout", c.LinksClosedTimeout,
		"links_closed_link_lost", c.LinksClosedLinkLost,
		"links_closed_session_ended", c.LinksClosedSessionEnded,
		"links_closed_context", c.LinksClosedContext,
		"links_closed_queue_full", c.LinksClosedQueueFull,
		"links_closed_frame_error", c.LinksClosedFrameError,
		"links_closed_failed", c.LinksClosedFailed,
		"links_closed_unknown", c.LinksClosedUnknown,
		"dials_started", c.DialsStarted,
		"dials_failed", c.DialsFailed,
		"fragments_sent", c.FragmentsSent,
		"fragments_received", c.FragmentsReceived,
		"fragments_dropped", c.FragmentsDropped,
		"datagrams_sent", c.DatagramsSent,
		"datagrams_received", c.DatagramsReceived,
		"datagrams_dropped", c.DatagramsDropped,
		"datagrams_timed_out", c.DatagramsTimedOut,
		"reconnects", c.Reconnects,
		"migrations_text", c.MigrationsText,
		"migrations_image", c.MigrationsImage,
		"migrations_files", c.MigrationsFiles,
		"text_bytes", c.TextBytes,
	}
	for index, bucket := range mtuBuckets {
		attrs = append(attrs, "mtu_"+bucket.name, c.MTUBuckets[index])
	}
	for index, bucket := range throughputBuckets {
		attrs = append(attrs, "text_throughput_"+bucket.name, c.TextThroughputBuckets[index])
	}
	attrs = append(attrs, "text_throughput_gte_64k", c.TextThroughputBuckets[len(throughputBuckets)])
	return attrs
}

// Reporter is a radio that reports its own bounded counters.
type Reporter interface {
	// Counters returns the counters the backend collected.
	Counters() Counters
}

// LogAttrs returns the stats of a link as fixed log attributes. The keys never
// depend on a peer, a device or a queue.
func (s LinkStats) LogAttrs() []any {
	return []any{
		"mtu", s.MTUBucket,
		"reason", s.CloseReason.String(),
		"fragments_sent", s.FragmentsSent,
		"fragments_received", s.FragmentsReceived,
		"fragments_dropped", s.DroppedFragments,
		"datagrams_sent", s.DatagramsSent,
		"datagrams_received", s.DatagramsReceived,
		"datagrams_dropped", s.DroppedDatagrams,
		"datagrams_timed_out", s.TimedOutDatagrams,
		"peak_queued_datagrams", s.PeakQueuedDatagrams,
	}
}
