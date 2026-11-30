package app.unison.bluetooth

import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothManager
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanFilter
import android.bluetooth.le.ScanResult
import android.bluetooth.le.ScanSettings
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.os.Bundle
import android.os.ParcelUuid
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import app.unison.BuildConfig
import org.json.JSONArray
import org.json.JSONObject
import org.junit.AfterClass
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Before
import org.junit.FixMethodOrder
import org.junit.Test
import org.junit.runner.RunWith
import org.junit.runners.MethodSorters
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicInteger

/**
 * Bluetooth spike of the Android platform.
 *
 * The tests run only in the spike build type. Capability checks, the fragment
 * layer and the adapter recovery run on one device; the connect matrix,
 * throughput, screen lock, background and two peer phases need a second
 * Bluetooth peer and stay unmeasured when none is reachable.
 */
@RunWith(AndroidJUnit4::class)
@FixMethodOrder(MethodSorters.NAME_ASCENDING)
class BluetoothSpikeTest {
    private val context: Context = ApplicationProvider.getApplicationContext()
    private val arguments = InstrumentationRegistry.getArguments()
    private val peerExpected = arguments.getString("btspikePeer") == "true"
    private val peerTimeoutMs = arguments.getString("btspikePeerTimeout")?.toLongOrNull() ?: 20_000L
    private val payloadBytes = arguments.getString("btspikePayload")?.toIntOrNull() ?: SpikeProtocol.BENCHMARK_BYTES
    private val connectRuns = arguments.getString("btspikeRuns")?.toIntOrNull() ?: 5
    private val adapter: BluetoothAdapter?
        get() = context.getSystemService(BluetoothManager::class.java)?.adapter

    @Before
    fun requireSpikeBuild() {
        assumeTrue("the spike build type is off", BuildConfig.BTSPIKE)
        if (firstTest.compareAndSet(true, false)) {
            SpikeReport.clear()
        }
        val adapter = adapter ?: return
        if (!adapter.isEnabled) {
            SpikeReport.note("bluetooth is off, enabling it for the run")
            SpikeSupport.shell("svc bluetooth enable")
            waitForAdapter(true, 15_000)
        }
        SpikeSupport.wakeAndUnlock()
        val missing = SpikeSupport.grantPermissions(context)
        assumeTrue("missing permissions: $missing", missing.isEmpty())
    }

    @Test
    fun a_capabilitiesAreRecorded() {
        val adapter = requireNotNull(adapter) { "no bluetooth adapter" }
        val capabilities =
            JSONObject()
                .put("adapter_enabled", adapter.isEnabled)
                .put("le_supported", context.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE))
                .put("advertiser_available", adapter.bluetoothLeAdvertiser != null)
                .put("scanner_available", adapter.bluetoothLeScanner != null)
                .put("multiple_advertisement", adapter.isMultipleAdvertisementSupported)
                .put("extended_advertising", Build.VERSION.SDK_INT >= 26 && adapter.isLeExtendedAdvertisingSupported)
                .put("two_m_phy", Build.VERSION.SDK_INT >= 26 && adapter.isLe2MPhySupported)
                .put("coded_phy", Build.VERSION.SDK_INT >= 26 && adapter.isLeCodedPhySupported)
                .put("permissions", JSONArray(SpikeSupport.requiredPermissions()))
                .put("android_release", Build.VERSION.RELEASE)
                .put("android_api", Build.VERSION.SDK_INT)
                .put("model", Build.MODEL)
                .put("device", Build.DEVICE)
        SpikeReport.setCapabilities(capabilities)
        SpikeReport.addPhase("capabilities", true, "adapter and permissions available", capabilities)
        assertTrue("the adapter has no advertiser or scanner", adapter.bluetoothLeAdvertiser != null && adapter.bluetoothLeScanner != null)
        if (!peerExpected) {
            SpikeReport.note("no peer requested; cross-device phases stay unmeasured")
        }
    }

    @Test
    fun b_fragmentLayoutMatchesTheSharedFormat() {
        val payload = ByteArray(40) { it.toByte() }
        val fragments = SpikeProtocol.split(payload, SpikeChannel.MAIN, 0x01020304, 20)
        assertEquals(5, fragments.size)
        assertEquals(20, fragments[0].size)
        assertEquals(SpikeProtocol.VERSION, fragments[0][0].toInt())
        assertEquals(SpikeChannel.MAIN.wire, fragments[0][1].toInt())
        assertEquals(0x01020304, readInt(fragments[0], 2))
        assertEquals(40, readShort(fragments[0], 6))
        assertEquals(SpikeFlags.FIRST, fragments[0][10].toInt())
        assertEquals(0, readShort(fragments[1], 6))
        assertEquals(SpikeFlags.LAST, fragments[4][10].toInt())
        assertEquals(4, readShort(fragments[4], 8))
        assertEquals(95, fragments.sumOf { it.size })

        val last = SpikeProtocol.parse(fragments[4], 20)
        assertTrue(last.last)
        assertEquals(4, last.number)
        assertEquals(40 - 4 * 9, last.payload.size)

        val unknownVersion =
            runCatching {
                SpikeProtocol.parse(byteArrayOf(2, 1, 0, 0, 0, 1, 0, 0, 0, 0, 1), 20)
            }
        assertTrue("an unknown version must be rejected", unknownVersion.isFailure)

        val fullDatagram = ByteArray(SpikeProtocol.MAX_DATAGRAM_BYTES) { it.toByte() }
        val smallest = SpikeProtocol.split(fullDatagram, SpikeChannel.MAIN, 1, SpikeProtocol.MIN_ATT_PAYLOAD)
        assertEquals(SpikeProtocol.MAX_FRAGMENT_BATCH_BYTES, smallest.sumOf { it.size })

        val expected = SpikeSupport.sha256Hex(SpikeSupport.fixedPayload(1 shl 20))
        assertEquals("d6d9c1f1e278284df6c3c7fb50dc4f584ec240f06bde16f9393f539ba7f0b37b", expected)

        val helloAck =
            SpikeControl.helloAck(
                attPayloadBytes = 512,
                maxDatagramBytes = SpikeProtocol.MAX_DATAGRAM_BYTES,
                maxInFlight = SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS,
            )
        assertEquals(SpikeControl.HELLO_ACK_BYTES, helloAck.size)
        assertEquals(SpikeControlOp.HELLO_ACK, helloAck[0].toInt() and 0xFF)
        assertEquals(SpikeProtocol.VERSION, helloAck[1].toInt() and 0xFF)
        assertEquals(512, readShort(helloAck, 2))
        assertEquals(SpikeProtocol.MAX_DATAGRAM_BYTES, readShort(helloAck, 4))
        assertEquals(SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS, helloAck[6].toInt() and 0xFF)

        val mtuReport = SpikeControl.mtuReport(512)
        assertEquals(3, mtuReport.size)
        assertEquals(SpikeControlOp.MTU_REPORT, mtuReport[0].toInt() and 0xFF)
        assertEquals(512, readShort(mtuReport, 1))

        SpikeReport.addPhase("fragment_layout", true, "the 11-byte header and the fixed payload match the shared format")
    }

    @Test
    fun c_reassemblerHoldsTheSharedLimits() {
        val mtu = SpikeProtocol.MIN_ATT_PAYLOAD
        val reassembler = SpikeReassembler(mtu)
        val datagram = ByteArray(100) { it.toByte() }
        var completed: ByteArray? = null
        for (fragment in SpikeProtocol.split(datagram, SpikeChannel.PAIRING, 7, mtu)) {
            completed = reassembler.push(SpikeProtocol.parse(fragment, mtu)) ?: completed
        }
        assertNotNull("the datagram did not complete", completed)
        assertTrue(completed!!.contentEquals(datagram))
        assertEquals(0, reassembler.snapshot().inFlight)

        val overflow = SpikeReassembler(mtu)
        for (id in 0 until SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS + 2) {
            val packet = ByteArray(SpikeProtocol.MAX_DATAGRAM_BYTES) { (id + it).toByte() }
            for (part in SpikeProtocol.split(packet, SpikeChannel.MAIN, id, mtu).dropLast(1)) {
                overflow.push(SpikeProtocol.parse(part, mtu))
            }
        }
        val stats = overflow.snapshot()
        assertTrue("the reassembler grew above its limit", stats.inFlight <= SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS)
        assertTrue("the reassembler grew above its memory limit", stats.bytes <= SpikeProtocol.REASSEMBLY_BYTES)
        SpikeReport.addPhase(
            "reassembler_limits",
            true,
            "in flight ${stats.inFlight}, bytes ${stats.bytes}, peak ${stats.peakBytes}, evicted ${stats.evicted}",
            JSONObject().put("in_flight", stats.inFlight).put("peak_bytes", stats.peakBytes).put("evicted", stats.evicted),
        )
    }

    @Test
    fun d_advertisesAndScansAtTheSameTime() {
        val peripheral = SpikePeripheral(context)
        val started = System.nanoTime()
        peripheral.start()
        try {
            val startMs = SpikeSupport.elapsedMs(started)
            val seen = countAdvertisements(3_000)
            SpikeReport.addPhase(
                "advertise_and_scan",
                true,
                "advertising and scanning run together, own advertisement seen $seen times",
                JSONObject().put("advertise_start_ms", SpikeSupport.round(startMs)).put("own_advertisements", seen),
            )
        } finally {
            peripheral.stop()
        }
    }

    @Test
    fun e_peripheralServesThePeer() {
        assumeTrue("no peer was announced with btspikePeer", peerExpected)
        val budgetMs = arguments.getString("btspikePeerTimeout")?.toLongOrNull() ?: 900_000L
        val serveMs = arguments.getString("btspikeServeMs")?.toLongOrNull() ?: 420_000L
        val window = arguments.getString("btspikeWindow")?.toIntOrNull() ?: 8
        var peripheral = SpikePeripheral(context, window)
        peripheral.start()
        try {
            val central = peripheral.awaitCentral(budgetMs)
            if (central == null) {
                SpikeReport.addPhase("peer_serve", false, "no central connected within $budgetMs ms")
                assumeTrue("no central connected within $budgetMs ms", false)
            }
            val firstConnectMs = (peripheral.connectedNanos.get() - peripheral.advertisingStartedNanos.get()) / 1_000_000.0
            peripheral.awaitNotifications(30_000)
            SpikeReport.addPhase(
                "peer_serve",
                true,
                "central connected ${SpikeSupport.round(firstConnectMs)} ms after advertising started",
                JSONObject().put("first_connect_ms", SpikeSupport.round(firstConnectMs)),
            )
            val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(serveMs)
            var bulkSeen = false
            val bulkDeadline = deadline
            while (System.nanoTime() < bulkDeadline && System.nanoTime() < deadline) {
                if (peripheral.downlinkOutcomes.isNotEmpty() || peripheral.uplinkReports.isNotEmpty()) {
                    bulkSeen = true
                    break
                }
                Thread.sleep(250)
            }
            if (bulkSeen) {
                val upDeadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(30)
                while (!peripheral.linkUp && System.nanoTime() < upDeadline) {
                    Thread.sleep(100)
                }
            }

            val phasesEnabled = arguments.getString("btspikePhases") != "false"
            if (!phasesEnabled) {
                while (System.nanoTime() < deadline) {
                    Thread.sleep(30_000)
                }
                SpikeReport.addPhase(
                    "notification_timing",
                    true,
                    "notification callbacks during the bulk window",
                    peripheral.notificationTiming(),
                )
                val snapshot = PeerSnapshot(peripheral)
                recordPeripheralScenario(
                    snapshot = snapshot,
                    finalPeripheral = peripheral,
                    bulkSeen = bulkSeen,
                    lock = JSONObject(),
                    background = JSONObject(),
                    firstConnectMs = firstConnectMs,
                )
                return
            }
            SpikeReport.addPhase(
                "notification_timing",
                true,
                "notification callbacks during the bulk window",
                peripheral.notificationTiming(),
            )
            val lock = runProbePhase(peripheral, "screen_lock", 25_000, lock = true)
            val background = runProbePhase(peripheral, "background", 25_000, lock = false)

            val old = peripheral
            val snapshot = PeerSnapshot(old)
            val offAt = System.nanoTime()
            old.stop()
            SpikeSupport.shell("svc bluetooth disable")
            val wentOff = waitForAdapter(false, 20_000)
            val offMs = SpikeSupport.elapsedMs(offAt)
            val onAt = System.nanoTime()
            SpikeSupport.shell("svc bluetooth enable")
            val cameBack = waitForAdapter(true, 40_000)
            val onMs = SpikeSupport.elapsedMs(onAt)
            var advRestartMs: Double? = null
            var reconnectMs: Double? = null
            var reconnectFromOnMs: Double? = null
            if (cameBack) {
                peripheral = SpikePeripheral(context, window)
                var started = false
                repeat(5) {
                    if (!started) {
                        val attempt = System.nanoTime()
                        started =
                            runCatching { peripheral.start() }.isSuccess
                        if (started) {
                            advRestartMs = SpikeSupport.elapsedMs(attempt)
                        } else {
                            Thread.sleep(1_000)
                        }
                    }
                }
                if (started) {
                    val reconnectAt = System.nanoTime()
                    reconnectMs = null
                    if (peripheral.awaitCentral(30_000) != null) {
                        reconnectMs = SpikeSupport.elapsedMs(reconnectAt)
                        reconnectFromOnMs = SpikeSupport.elapsedMs(onAt)
                    }
                }
            }
            SpikeReport.addPhase(
                "adapter_recovery",
                wentOff && cameBack,
                "adapter off in ${SpikeSupport.round(offMs)} ms, on in ${SpikeSupport.round(onMs)} ms",
                JSONObject()
                    .put("adapter_off_ms", SpikeSupport.round(offMs))
                    .put("adapter_on_ms", SpikeSupport.round(onMs))
                    .put("advertising_restart_ms", advRestartMs?.let { SpikeSupport.round(it) } ?: JSONObject.NULL)
                    .put("peer_reconnect_ms", reconnectMs?.let { SpikeSupport.round(it) } ?: JSONObject.NULL)
                    .put(
                        "peer_reconnect_from_adapter_on_ms",
                        reconnectFromOnMs?.let { SpikeSupport.round(it) } ?: JSONObject.NULL,
                    ),
            )

            val remaining = deadline - System.nanoTime()
            if (remaining > 0) {
                Thread.sleep(minOf(remaining / 1_000_000, 60_000))
            }
            recordPeripheralScenario(snapshot, peripheral, bulkSeen, lock, background, firstConnectMs)
        } finally {
            SpikeSupport.wakeAndUnlock()
            peripheral.stop()
        }
    }

    @Test
    fun f_centralConnectsAndTransfers() {
        assumeTrue("no peer was announced with btspikePeer", peerExpected)
        val rows = JSONArray()
        var reachedAnyPeer = false
        for (payload in SpikeProtocol.ATT_PAYLOAD_MATRIX) {
            val samples = mutableListOf<SpikeConnectSample>()
            repeat(connectRuns) {
                connectSample(payload)?.let { samples.add(it) }
            }
            if (samples.isEmpty()) {
                continue
            }
            reachedAnyPeer = true
            val transfer = centralTransfer(payload)
            val row =
                JSONObject()
                    .put("requested_att_payload", payload)
                    .put("effective_att_payload", samples.map { it.attPayload }.average().toInt())
                    .put("samples", samples.size)
                    .put("scan_p50_ms", SpikeSupport.percentile(samples.map { it.scanMs }, 50))
                    .put("connect_p50_ms", SpikeSupport.percentile(samples.map { it.connectMs }, 50))
                    .put("ready_p50_ms", SpikeSupport.percentile(samples.map { it.readyMs }, 50))
                    .put("ready_p95_ms", SpikeSupport.percentile(samples.map { it.readyMs }, 95))
                    .put("ready_max_ms", SpikeSupport.round(samples.maxOf { it.readyMs }))
            if (transfer != null) {
                row
                    .put("downlink_kib_s", transfer[0] ?: JSONObject.NULL)
                    .put("uplink_kib_s", transfer[1] ?: JSONObject.NULL)
                    .put("peak_reassembly_bytes", transfer[2])
                    .put("corrupted", transfer[3])
            }
            rows.put(row)
            SpikeReport.addScenario(
                JSONObject()
                    .put("name", "central@$payload")
                    .put("role", "central")
                    .put("att_mtu", samples.map { it.attPayload }.average().toInt())
                    .put("requested_att_payload", payload)
                    .put("connect", connectResult(samples.map { it.readyMs }))
                    .put(
                        "transfer",
                        JSONObject()
                            .put("payload_bytes", if (transfer != null) payloadBytes else JSONObject.NULL)
                            .put("fragments", JSONObject.NULL)
                            .put("simulated_ms", JSONObject.NULL)
                            .put("throughput_kib_s", transfer?.get(1) ?: JSONObject.NULL),
                    ).put("peak_queued_bytes", JSONObject.NULL)
                    .put("peak_reassembly_bytes", transfer?.get(2) ?: JSONObject.NULL)
                    .put("disconnect_ms", JSONObject.NULL)
                    .put("payload_sha256", transfer?.get(4) ?: JSONObject.NULL)
                    .put("corrupted", transfer?.get(3) ?: JSONObject.NULL),
            )
        }
        SpikeReport.addPhase(
            "central_matrix",
            reachedAnyPeer,
            if (reachedAnyPeer) "measured ${SpikeProtocol.ATT_PAYLOAD_MATRIX.size} rows" else "no peripheral was reachable",
            JSONObject().put("rows", rows),
        )
        assumeTrue("no peripheral was reachable", reachedAnyPeer)
    }

    @Test
    fun i_adapterRecoveryRestartsAdvertising() {
        val peripheral = SpikePeripheral(context)
        peripheral.start()
        val disabledAt = System.nanoTime()
        try {
            SpikeSupport.shell("svc bluetooth disable")
            val wentOff = waitForAdapter(false, 15_000)
            val offMs = SpikeSupport.elapsedMs(disabledAt)
            val enableAt = System.nanoTime()
            SpikeSupport.shell("svc bluetooth enable")
            val cameBack = waitForAdapter(true, 30_000)
            val backMs = SpikeSupport.elapsedMs(enableAt)
            peripheral.stop()
            Thread.sleep(1_000)
            val restarted = SpikePeripheral(context)
            val restartAt = System.nanoTime()
            var restartMs: Double? = null
            try {
                if (cameBack) {
                    restarted.start()
                    restartMs = SpikeSupport.elapsedMs(restartAt)
                }
            } finally {
                restarted.stop()
            }
            SpikeReport.addPhase(
                "adapter_recovery",
                wentOff && cameBack,
                "adapter off in ${SpikeSupport.round(offMs)} ms, on in ${SpikeSupport.round(backMs)} ms",
                JSONObject()
                    .put("adapter_off_ms", SpikeSupport.round(offMs))
                    .put("adapter_on_ms", SpikeSupport.round(backMs))
                    .put("advertising_restart_ms", restartMs?.let { SpikeSupport.round(it) } ?: JSONObject.NULL)
                    .put("peer_reconnect_ms", JSONObject.NULL),
            )
            assertTrue("the adapter did not turn off", wentOff)
            assertTrue("the adapter did not come back", cameBack)
        } finally {
            peripheral.stop()
            if (requireNotNull(adapter).isEnabled.not()) {
                SpikeSupport.shell("svc bluetooth enable")
                waitForAdapter(true, 30_000)
            }
        }
    }

    @Test
    fun j_twoPeersStayUnmeasured() {
        SpikeReport.addPhase(
            "two_peers",
            false,
            "the two peer scenario needs a second peer; the platform has one central at a time",
        )
    }

    private fun connectSample(payload: Int): SpikeConnectSample? {
        val central = SpikeCentral(context)
        val scanStart = System.nanoTime()
        val device =
            central.scanForPeer(10_000) ?: run {
                central.close()
                return null
            }
        val scanMs = SpikeSupport.elapsedMs(scanStart)
        val connectAt = System.nanoTime()
        val connected = central.connect(device, payload)
        val readyMs = SpikeSupport.elapsedMs(scanStart)
        val connectMs = SpikeSupport.elapsedMs(connectAt)
        val effective = central.attPayloadBytes()
        val mtu = central.attMtu()
        central.close()
        if (!connected) {
            return null
        }
        return SpikeConnectSample(
            attMtu = mtu,
            attPayload = effective,
            scanMs = scanMs,
            connectMs = connectMs,
            readyMs = readyMs,
        )
    }

    /**
     * Runs both bulk directions over one link.
     *
     * Returns downlink KiB/s, uplink KiB/s, peak reassembly bytes, corruption
     * flag and the payload hash, or null when the peer did not answer.
     */
    private fun centralTransfer(payload: Int): List<Any?>? {
        val central = SpikeCentral(context)
        val device =
            central.scanForPeer(10_000) ?: run {
                central.close()
                return null
            }
        if (!central.connect(device, payload)) {
            central.close()
            return null
        }
        try {
            central.writeControl(SpikeControl.mtuReport(central.attPayloadBytes()))
            central.writeControl(SpikeControl.hello())
            central.awaitIndication(5_000)
            central.resetDownlinkDigest()
            central.writeControl(SpikeControl.startBulk(payloadBytes))
            val finished = central.awaitIndication(180_000)
            val report = central.takeBulkReport() ?: return null
            val downlinkHash = central.downlinkDigestHex()
            val stats = central.reassemblyStats()
            val uplink = central.sendBulk(payloadBytes)
            val expected = SpikeSupport.sha256Hex(SpikeSupport.fixedPayload(payloadBytes))
            val downlinkIntact = finished && report.length == payloadBytes && downlinkHash == expected
            val corrupted = !downlinkIntact || uplink.aborted != null || uplink.sha256Hex != expected
            if (!downlinkIntact) {
                SpikeReport.note("central: the downlink transfer did not match the fixed payload")
            }
            if (uplink.aborted != null) {
                SpikeReport.note("central: the uplink transfer stopped: ${uplink.aborted}")
            }
            return listOf(
                SpikeSupport.throughputKiBS(report.length, report.elapsedMs.toDouble()),
                uplink.throughputKiBS,
                stats.peakBytes,
                corrupted,
                expected,
            )
        } finally {
            central.close()
        }
    }

    private fun runProbePhase(
        peripheral: SpikePeripheral,
        name: String,
        durationMs: Long,
        lock: Boolean,
    ): JSONObject {
        val before = peripheral.counters()
        val probes = AtomicInteger()
        val confirmed = AtomicInteger()
        if (lock) {
            SpikeSupport.lockScreen()
        } else {
            SpikeSupport.shell("input keyevent KEYCODE_HOME")
        }
        val until = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(durationMs)
        while (System.nanoTime() < until) {
            probes.incrementAndGet()
            if (peripheral.probeLink(2_000)) {
                confirmed.incrementAndGet()
            }
            Thread.sleep(1_000)
        }
        val after = peripheral.counters()
        if (lock) {
            SpikeSupport.wakeAndUnlock()
        }
        val metrics =
            JSONObject()
                .put("duration_ms", durationMs)
                .put("probes", probes.get())
                .put("confirmed", confirmed.get())
                .put("link_up_after", peripheral.linkUp)
                .put("fragments_before", before["fragments_received"] ?: 0)
                .put("fragments_after", after["fragments_received"] ?: 0)
                .put("bytes_before", before["bytes_received"] ?: 0)
                .put("bytes_after", after["bytes_received"] ?: 0)
        SpikeReport.addPhase(
            name,
            true,
            "$name: ${confirmed.get()}/${probes.get()} probes confirmed",
            metrics,
        )
        return metrics
    }

    private class PeerSnapshot(
        peripheral: SpikePeripheral,
    ) {
        val connectAt = peripheral.connectEvents.toList()
        val disconnectAt = peripheral.disconnectEvents.toList()
        val advertisingStart = peripheral.advertisingStartedNanos.get()
        val mtuPayload = peripheral.attPayloadBytes()
        val mtuRaw = peripheral.attMtu()
        val downlink = peripheral.downlinkOutcomes.toList()
        val uplink = peripheral.uplinkReports.toList()
        val uplinkBytes = peripheral.uplinkBytesReceived()
        val uplinkSha = peripheral.uplinkReceivedSha256()
        val uplinkVerified = peripheral.uplinkVerification()
        val peakReassembly = peripheral.reassemblyStats().peakBytes
    }

    private fun recordPeripheralScenario(
        snapshot: PeerSnapshot,
        finalPeripheral: SpikePeripheral,
        bulkSeen: Boolean,
        lock: JSONObject,
        background: JSONObject,
        firstConnectMs: Double,
    ) {
        val expected = SpikeSupport.sha256Hex(SpikeSupport.fixedPayload(payloadBytes))
        val downlink = snapshot.downlink.lastOrNull { it.aborted == null }
        val uplink = snapshot.uplink.lastOrNull { it.length == payloadBytes }
        val peakReassembly = maxOf(snapshot.peakReassembly, finalPeripheral.reassemblyStats().peakBytes)
        val connectSamples = mutableListOf<Double>()
        snapshot.connectAt.forEachIndexed { index, at ->
            if (index == 0) {
                connectSamples.add((at - snapshot.advertisingStart) / 1_000_000.0)
            } else {
                val previous = snapshot.disconnectAt.getOrNull(index - 1) ?: return@forEachIndexed
                connectSamples.add((at - previous) / 1_000_000.0)
            }
        }
        val downlinkHex = downlink?.sha256Hex
        val downlinkIntact = downlinkHex == expected
        val uplinkIntact = snapshot.uplinkVerified == true
        val row =
            JSONObject()
                .put("name", "peripheral@${snapshot.mtuPayload}")
                .put("role", "peripheral")
                .put("att_mtu", snapshot.mtuPayload)
                .put("att_mtu_raw", snapshot.mtuRaw)
                .put(
                    "connect",
                    JSONObject()
                        .put("samples", connectSamples.size)
                        .put("p50_ms", SpikeSupport.percentile(connectSamples, 50))
                        .put("p95_ms", SpikeSupport.percentile(connectSamples, 95))
                        .put("max_ms", SpikeSupport.round(connectSamples.maxOrNull() ?: 0.0))
                        .put("source", "advertising start to connection"),
                ).put(
                    "transfer",
                    JSONObject()
                        .put("payload_bytes", downlink?.length ?: JSONObject.NULL)
                        .put("fragments", downlink?.fragments ?: JSONObject.NULL)
                        .put("simulated_ms", JSONObject.NULL)
                        .put("measured_ms", downlink?.elapsedMs ?: JSONObject.NULL)
                        .put("throughput_kib_s", downlink?.throughputKiBS ?: JSONObject.NULL),
                ).put("peak_queued_bytes", downlink?.peakQueuedBytes ?: JSONObject.NULL)
                .put("peak_reassembly_bytes", peakReassembly)
                .put("disconnect_ms", JSONObject.NULL)
                .put("payload_sha256", downlinkHex ?: JSONObject.NULL)
                .put("corrupted", if (downlink == null) JSONObject.NULL else !downlinkIntact)
                .put("uplink_bytes", if (snapshot.uplinkBytes > 0) snapshot.uplinkBytes else JSONObject.NULL)
                .put("uplink_fragments", JSONObject.NULL)
                .put("uplink_packets", uplink?.packets ?: JSONObject.NULL)
                .put("uplink_measured_ms", uplink?.elapsedMs ?: JSONObject.NULL)
                .put(
                    "uplink_throughput_kib_s",
                    uplink?.let { SpikeSupport.throughputKiBS(it.length, it.elapsedMs.toDouble()) } ?: JSONObject.NULL,
                ).put("uplink_sha256", if (snapshot.uplinkBytes > 0) snapshot.uplinkSha else JSONObject.NULL)
                .put("uplink_corrupted", snapshot.uplinkVerified?.let { !it } ?: JSONObject.NULL)
                .put("connect_count", snapshot.connectAt.size)
                .put("disconnect_count", snapshot.disconnectAt.size)
                .put("expected_sha256", expected)
        SpikeReport.addScenario(row)
        SpikeReport.addPhase(
            "bulk_transfer",
            bulkSeen,
            if (bulkSeen) {
                "downlink ${downlink?.throughputKiBS ?: "n/a"} KiB/s, uplink ${uplink?.length ?: 0} bytes"
            } else {
                "the peer sent no bulk request within the window"
            },
            JSONObject()
                .put("downlink_ok", downlinkIntact)
                .put("uplink_ok", uplinkIntact)
                .put("mtu", snapshot.mtuRaw)
                .put("screen_lock_confirmed", lock.optInt("confirmed", 0))
                .put("background_confirmed", background.optInt("confirmed", 0)),
        )
    }

    private fun connectResult(samples: List<Double>): JSONObject =
        JSONObject()
            .put("samples", samples.size)
            .put("p50_ms", SpikeSupport.percentile(samples, 50))
            .put("p95_ms", SpikeSupport.percentile(samples, 95))
            .put("max_ms", SpikeSupport.round(samples.maxOrNull() ?: 0.0))

    private fun countAdvertisements(windowMs: Long): Int {
        val adapter = requireNotNull(adapter) { "no bluetooth adapter" }
        val scanner = requireNotNull(adapter.bluetoothLeScanner) { "no scanner" }
        val filter =
            ScanFilter
                .Builder()
                .setServiceUuid(ParcelUuid(SpikeProtocol.SERVICE))
                .build()
        val settings =
            ScanSettings
                .Builder()
                .setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY)
                .build()
        val seen = AtomicInteger()
        val callback =
            object : ScanCallback() {
                override fun onScanResult(
                    callbackType: Int,
                    result: ScanResult,
                ) {
                    seen.incrementAndGet()
                }
            }
        scanner.startScan(listOf(filter), settings, callback)
        try {
            Thread.sleep(windowMs)
        } finally {
            scanner.stopScan(callback)
        }
        return seen.get()
    }

    private fun waitForAdapter(
        enabled: Boolean,
        timeoutMs: Long,
    ): Boolean {
        val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        while (System.nanoTime() < deadline) {
            if (requireNotNull(adapter).isEnabled == enabled) {
                return true
            }
            Thread.sleep(100)
        }
        return requireNotNull(adapter).isEnabled == enabled
    }

    private fun readInt(
        source: ByteArray,
        offset: Int,
    ): Int =
        ((source[offset].toInt() and 0xFF) shl 24) or
            ((source[offset + 1].toInt() and 0xFF) shl 16) or
            ((source[offset + 2].toInt() and 0xFF) shl 8) or
            (source[offset + 3].toInt() and 0xFF)

    private fun readShort(
        source: ByteArray,
        offset: Int,
    ): Int = ((source[offset].toInt() and 0xFF) shl 8) or (source[offset + 1].toInt() and 0xFF)

    companion object {
        private val firstTest = AtomicBoolean(true)
        private val reportWritten = AtomicBoolean(false)

        /** Writes the result document of the run into the app external files directory. */
        @JvmStatic
        @AfterClass
        fun writeReport() {
            if (!BuildConfig.BTSPIKE || !reportWritten.compareAndSet(false, true)) {
                return
            }
            val context = ApplicationProvider.getApplicationContext<Context>()
            val file = SpikeReport.write(context)
            InstrumentationRegistry.getInstrumentation().sendStatus(
                0,
                Bundle().apply { putString("btspike_results", file.absolutePath) },
            )
        }
    }
}
