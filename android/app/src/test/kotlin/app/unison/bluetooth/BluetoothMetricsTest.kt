package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BluetoothMetricsTest {
    @Test
    fun fieldsHaveAFixedBoundedSetOfKeys() {
        val expected =
            setOf(
                "scan_bursts_started",
                "scan_bursts_finished",
                "scan_bursts_failed",
                "scan_candidates",
                "metadata_probes_started",
                "metadata_probes_succeeded",
                "metadata_probes_rate_limited",
                "sessions_started",
                "sessions_stopped",
                "links_opened",
                "links_closed_local",
                "links_closed_peer",
                "links_closed_timeout",
                "links_closed_link_lost",
                "links_closed_session_ended",
                "links_closed_context",
                "links_closed_queue_full",
                "links_closed_frame_error",
                "links_closed_failed",
                "links_closed_unknown",
                "fragments_sent",
                "fragments_dropped",
            ) + BluetoothMetrics.MTU_BUCKETS.map { "mtu_$it" }.toSet()

        val fields = BluetoothMetrics.fields()

        assertEquals(expected, fields.keys)
    }

    @Test
    fun keysNeverCarryAPeerOrAHardwareLabel() {
        val keys = BluetoothMetrics.fields().keys.joinToString(" ")
        for (forbidden in listOf("mac", "uuid", "peer=", "address", "fingerprint", "locator", "tag=")) {
            assertFalse("the counter keys carry $forbidden", keys.contains(forbidden))
        }
    }

    @Test
    fun countersCountEveryEvent() {
        val before = BluetoothMetrics.fields()
        BluetoothMetrics.scanBurstStarted()
        BluetoothMetrics.scanBurstFinished()
        BluetoothMetrics.scanBurstFailed()
        BluetoothMetrics.candidate()
        BluetoothMetrics.probeStarted()
        BluetoothMetrics.probeSucceeded()
        BluetoothMetrics.probeRateLimited()
        BluetoothMetrics.sessionStarted()
        BluetoothMetrics.sessionStopped()
        BluetoothMetrics.linkOpened()
        BluetoothMetrics.linkClosed(BluetoothCloseReason.LINK_LOST)
        BluetoothMetrics.linkClosed(BluetoothCloseReason.LOCAL)
        BluetoothMetrics.mtu(244)
        BluetoothMetrics.fragmentSent()
        BluetoothMetrics.fragmentDropped()

        val after = BluetoothMetrics.fields()
        assertEquals(before.getValue("scan_bursts_started") + 1, after.getValue("scan_bursts_started"))
        assertEquals(before.getValue("scan_bursts_finished") + 1, after.getValue("scan_bursts_finished"))
        assertEquals(before.getValue("scan_bursts_failed") + 1, after.getValue("scan_bursts_failed"))
        assertEquals(before.getValue("scan_candidates") + 1, after.getValue("scan_candidates"))
        assertEquals(before.getValue("metadata_probes_started") + 1, after.getValue("metadata_probes_started"))
        assertEquals(before.getValue("metadata_probes_succeeded") + 1, after.getValue("metadata_probes_succeeded"))
        assertEquals(before.getValue("metadata_probes_rate_limited") + 1, after.getValue("metadata_probes_rate_limited"))
        assertEquals(before.getValue("sessions_started") + 1, after.getValue("sessions_started"))
        assertEquals(before.getValue("sessions_stopped") + 1, after.getValue("sessions_stopped"))
        assertEquals(before.getValue("links_opened") + 1, after.getValue("links_opened"))
        assertEquals(before.getValue("links_closed_link_lost") + 1, after.getValue("links_closed_link_lost"))
        assertEquals(before.getValue("links_closed_local") + 1, after.getValue("links_closed_local"))
        assertEquals(before.getValue("fragments_sent") + 1, after.getValue("fragments_sent"))
        assertEquals(before.getValue("fragments_dropped") + 1, after.getValue("fragments_dropped"))
        assertEquals(before.getValue("mtu_183_244") + 1, after.getValue("mtu_183_244"))
    }

    @Test
    fun mtuBucketsAreTheBoundedCoreRanges() {
        assertTrue(BluetoothMetrics.MTU_BUCKETS.size <= 7)
        assertEquals(0, BluetoothMetrics.mtuBucket(20))
        assertEquals(1, BluetoothMetrics.mtuBucket(64))
        assertEquals(2, BluetoothMetrics.mtuBucket(128))
        assertEquals(3, BluetoothMetrics.mtuBucket(182))
        assertEquals(4, BluetoothMetrics.mtuBucket(244))
        assertEquals(5, BluetoothMetrics.mtuBucket(512))
        assertEquals(6, BluetoothMetrics.mtuBucket(513))
    }

    @Test
    fun closeReasonTokensMatchTheCore() {
        val tokens = BluetoothCloseReason.entries.map { it.token }.toSet()
        assertEquals(
            setOf(
                "local",
                "peer",
                "timeout",
                "link_lost",
                "session_ended",
                "context",
                "queue_full",
                "frame_error",
                "failed",
                "unknown",
            ),
            tokens,
        )
    }
}
