package app.unison.bluetooth

import java.util.concurrent.atomic.AtomicLong

private const val MTU_20 = 20
private const val MTU_64 = 64
private const val MTU_128 = 128
private const val MTU_182 = 182
private const val MTU_244 = 244
private const val MTU_512 = 512
private const val MTU_BUCKET_20 = 0
private const val MTU_BUCKET_64 = 1
private const val MTU_BUCKET_128 = 2
private const val MTU_BUCKET_182 = 3
private const val MTU_BUCKET_244 = 4
private const val MTU_BUCKET_512 = 5
private const val MTU_BUCKET_UNKNOWN = 6

/** Why a Bluetooth link or radio session ended, in the vocabulary of the core. */
enum class BluetoothCloseReason(
    val token: String,
) {
    LOCAL("local"),
    PEER("peer"),
    TIMEOUT("timeout"),
    LINK_LOST("link_lost"),
    SESSION_ENDED("session_ended"),
    CONTEXT("context"),
    QUEUE_FULL("queue_full"),
    FRAME_ERROR("frame_error"),
    FAILED("failed"),
    UNKNOWN("unknown"),
}

/**
 * Bounded counters of the Android Bluetooth backend.
 *
 * Every value is an aggregate: no field depends on a peer, a hardware address
 * or a platform handle. The keys are the same on every platform, so a
 * diagnostic export can be read the same way.
 */
object BluetoothMetrics {
    /** Bounded ATT payload buckets, matching the core. */
    val MTU_BUCKETS = listOf("20", "21_64", "65_128", "129_182", "183_244", "245_512", "unknown")

    private val scanBurstsStarted = AtomicLong()
    private val scanBurstsFinished = AtomicLong()
    private val scanBurstsFailed = AtomicLong()
    private val scanCandidates = AtomicLong()
    private val metadataProbesStarted = AtomicLong()
    private val metadataProbesSucceeded = AtomicLong()
    private val metadataProbesRateLimited = AtomicLong()
    private val sessionsStarted = AtomicLong()
    private val sessionsStopped = AtomicLong()
    private val linksOpened = AtomicLong()
    private val linksClosedLocal = AtomicLong()
    private val linksClosedPeer = AtomicLong()
    private val linksClosedTimeout = AtomicLong()
    private val linksClosedLinkLost = AtomicLong()
    private val linksClosedSessionEnded = AtomicLong()
    private val linksClosedContext = AtomicLong()
    private val linksClosedQueueFull = AtomicLong()
    private val linksClosedFrameError = AtomicLong()
    private val linksClosedFailed = AtomicLong()
    private val linksClosedUnknown = AtomicLong()
    private val fragmentsSent = AtomicLong()
    private val fragmentsDropped = AtomicLong()
    private val mtuBuckets = Array(MTU_BUCKETS.size) { AtomicLong() }

    /** Counts one started discovery burst. */
    fun scanBurstStarted() {
        scanBurstsStarted.incrementAndGet()
    }

    /** Counts one ended discovery burst. */
    fun scanBurstFinished() {
        scanBurstsFinished.incrementAndGet()
    }

    /** Counts one discovery burst that failed. */
    fun scanBurstFailed() {
        scanBurstsFailed.incrementAndGet()
    }

    /** Counts one candidate of a burst. */
    fun candidate() {
        scanCandidates.incrementAndGet()
    }

    /** Counts one metadata probe. */
    fun probeStarted() {
        metadataProbesStarted.incrementAndGet()
    }

    /** Counts one metadata probe that returned metadata. */
    fun probeSucceeded() {
        metadataProbesSucceeded.incrementAndGet()
    }

    /** Counts one metadata probe a rate limit refused. */
    fun probeRateLimited() {
        metadataProbesRateLimited.incrementAndGet()
    }

    /** Counts one started radio session. */
    fun sessionStarted() {
        sessionsStarted.incrementAndGet()
    }

    /** Counts one ended radio session. */
    fun sessionStopped() {
        sessionsStopped.incrementAndGet()
    }

    /** Counts one opened physical link. */
    fun linkOpened() {
        linksOpened.incrementAndGet()
    }

    /** Counts one closed physical link with its reason. */
    fun linkClosed(reason: BluetoothCloseReason) {
        when (reason) {
            BluetoothCloseReason.LOCAL -> linksClosedLocal.incrementAndGet()
            BluetoothCloseReason.PEER -> linksClosedPeer.incrementAndGet()
            BluetoothCloseReason.TIMEOUT -> linksClosedTimeout.incrementAndGet()
            BluetoothCloseReason.LINK_LOST -> linksClosedLinkLost.incrementAndGet()
            BluetoothCloseReason.SESSION_ENDED -> linksClosedSessionEnded.incrementAndGet()
            BluetoothCloseReason.CONTEXT -> linksClosedContext.incrementAndGet()
            BluetoothCloseReason.QUEUE_FULL -> linksClosedQueueFull.incrementAndGet()
            BluetoothCloseReason.FRAME_ERROR -> linksClosedFrameError.incrementAndGet()
            BluetoothCloseReason.FAILED -> linksClosedFailed.incrementAndGet()
            BluetoothCloseReason.UNKNOWN -> linksClosedUnknown.incrementAndGet()
        }
    }

    /** Counts one link with its negotiated ATT payload. */
    fun mtu(mtu: Int) {
        mtuBuckets[mtuBucket(mtu)].incrementAndGet()
    }

    /** Counts one fragment a link accepted. */
    fun fragmentSent() {
        fragmentsSent.incrementAndGet()
    }

    /** Counts one fragment a bounded queue refused. */
    fun fragmentDropped() {
        fragmentsDropped.incrementAndGet()
    }

    /** Returns the bucket of a negotiated ATT payload. */
    fun mtuBucket(mtu: Int): Int =
        when {
            mtu <= MTU_20 -> MTU_BUCKET_20
            mtu <= MTU_64 -> MTU_BUCKET_64
            mtu <= MTU_128 -> MTU_BUCKET_128
            mtu <= MTU_182 -> MTU_BUCKET_182
            mtu <= MTU_244 -> MTU_BUCKET_244
            mtu <= MTU_512 -> MTU_BUCKET_512
            else -> MTU_BUCKET_UNKNOWN
        }

    /** The bounded counters as one line of fixed keys, in the order of the core. */
    fun summary(): String = fields().entries.joinToString(" ") { "${it.key}=${it.value}" }

    /** The bounded counters as a fixed map, in the field order of the core. */
    fun fields(): Map<String, Long> {
        val fields =
            linkedMapOf(
                "scan_bursts_started" to scanBurstsStarted.get(),
                "scan_bursts_finished" to scanBurstsFinished.get(),
                "scan_bursts_failed" to scanBurstsFailed.get(),
                "scan_candidates" to scanCandidates.get(),
                "metadata_probes_started" to metadataProbesStarted.get(),
                "metadata_probes_succeeded" to metadataProbesSucceeded.get(),
                "metadata_probes_rate_limited" to metadataProbesRateLimited.get(),
                "sessions_started" to sessionsStarted.get(),
                "sessions_stopped" to sessionsStopped.get(),
                "links_opened" to linksOpened.get(),
                "links_closed_local" to linksClosedLocal.get(),
                "links_closed_peer" to linksClosedPeer.get(),
                "links_closed_timeout" to linksClosedTimeout.get(),
                "links_closed_link_lost" to linksClosedLinkLost.get(),
                "links_closed_session_ended" to linksClosedSessionEnded.get(),
                "links_closed_context" to linksClosedContext.get(),
                "links_closed_queue_full" to linksClosedQueueFull.get(),
                "links_closed_frame_error" to linksClosedFrameError.get(),
                "links_closed_failed" to linksClosedFailed.get(),
                "links_closed_unknown" to linksClosedUnknown.get(),
                "fragments_sent" to fragmentsSent.get(),
                "fragments_dropped" to fragmentsDropped.get(),
            )
        for ((index, bucket) in MTU_BUCKETS.withIndex()) {
            fields["mtu_$bucket"] = mtuBuckets[index].get()
        }
        return fields
    }
}
