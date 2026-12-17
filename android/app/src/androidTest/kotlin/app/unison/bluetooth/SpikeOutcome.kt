package app.unison.bluetooth

/** Result of one bulk transfer over the fragment layer. */
class SpikeBulkOutcome(
    val length: Int,
    val packets: Int,
    val fragments: Int,
    val elapsedMs: Double,
    val sha256Hex: String,
    val peakQueuedBytes: Int,
    val flowTimeouts: Int,
    val aborted: String? = null,
) {
    val throughputKiBS: Double get() = SpikeSupport.throughputKiBS(length, elapsedMs)
}

/** One connect sample of a central mode run. */
class SpikeConnectSample(
    val attMtu: Int,
    val attPayload: Int,
    val scanMs: Double,
    val connectMs: Double,
    val readyMs: Double,
    val detail: String? = null,
)
