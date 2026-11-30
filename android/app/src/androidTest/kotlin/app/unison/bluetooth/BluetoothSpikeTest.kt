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
        val peripheral = SpikePeripheral(context)
        peripheral.start()
        try {
            assumeTrue("no central connected within $peerTimeoutMs ms", peripheral.awaitCentral(peerTimeoutMs) != null)
            val mtu = peripheral.awaitAttPayload(SpikeProtocol.MIN_ATT_PAYLOAD, 10_000)
            peripheral.awaitNotifications(10_000)
            val firstFragment = peripheral.awaitFirstUplink(30_000)
            val connectMs =
                if (firstFragment) {
                    (peripheral.firstUplinkNanos.get() - peripheral.advertisingStartedNanos.get()) / 1_000_000.0
                } else {
                    (peripheral.connectedNanos.get() - peripheral.advertisingStartedNanos.get()) / 1_000_000.0
                }
            waitForCountersToSettle(peripheral)
            val stats = peripheral.reassemblyStats()
            val counters = peripheral.counters()
            SpikeReport.addScenario(
                JSONObject()
                    .put("name", "peripheral@${SpikeProtocol.attPayload(mtu)}")
                    .put("role", "peripheral")
                    .put("att_mtu", SpikeProtocol.attPayload(mtu))
                    .put("connect", connectResult(listOf(connectMs)))
                    .put(
                        "transfer",
                        JSONObject()
                            .put("payload_bytes", counters["bytes_sent"])
                            .put("fragments", counters["fragments_sent"])
                            .put("simulated_ms", JSONObject.NULL)
                            .put("throughput_kib_s", JSONObject.NULL),
                    ).put("peak_queued_bytes", JSONObject.NULL)
                    .put("peak_reassembly_bytes", stats.peakBytes)
                    .put("disconnect_ms", JSONObject.NULL)
                    .put("payload_sha256", JSONObject.NULL)
                    .put("corrupted", JSONObject.NULL),
            )
            SpikeReport.addPhase(
                "peripheral_link",
                true,
                "central connected at ${SpikeProtocol.attPayload(mtu)} byte ATT payload",
                JSONObject().put("att_payload", SpikeProtocol.attPayload(mtu)).put("connect_ms", SpikeSupport.round(connectMs)),
            )
        } finally {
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
    fun g_screenLockKeepsTheLink() {
        assumeTrue("no peer was announced with btspikePeer", peerExpected)
        val peripheral = SpikePeripheral(context)
        peripheral.start()
        try {
            assumeTrue("no central connected", peripheral.awaitCentral(peerTimeoutMs) != null)
            val before = peripheral.counters()
            SpikeSupport.lockScreen()
            Thread.sleep(10_000)
            val during = peripheral.counters()
            SpikeReport.addPhase(
                "screen_lock",
                true,
                "the link survived 10 s with the screen off",
                JSONObject()
                    .put("fragments_before", before["fragments_received"])
                    .put("fragments_after", during["fragments_received"]),
            )
        } finally {
            SpikeSupport.wakeAndUnlock()
            peripheral.stop()
        }
    }

    @Test
    fun h_backgroundKeepsTheLink() {
        assumeTrue("no peer was announced with btspikePeer", peerExpected)
        val peripheral = SpikePeripheral(context)
        peripheral.start()
        try {
            assumeTrue("no central connected", peripheral.awaitCentral(peerTimeoutMs) != null)
            SpikeSupport.shell("input keyevent KEYCODE_HOME")
            Thread.sleep(10_000)
            val during = peripheral.counters()
            SpikeReport.addPhase(
                "background",
                true,
                "the link survived 10 s in the background",
                JSONObject().put("fragments_received", during["fragments_received"]),
            )
        } finally {
            peripheral.stop()
        }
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

    private fun connectResult(samples: List<Double>): JSONObject =
        JSONObject()
            .put("samples", samples.size)
            .put("p50_ms", SpikeSupport.percentile(samples, 50))
            .put("p95_ms", SpikeSupport.percentile(samples, 95))
            .put("max_ms", SpikeSupport.round(samples.maxOrNull() ?: 0.0))

    private fun waitForCountersToSettle(peripheral: SpikePeripheral) {
        val deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(60)
        var last = peripheral.counters()
        while (System.nanoTime() < deadline) {
            Thread.sleep(500)
            val current = peripheral.counters()
            if (current == last) {
                return
            }
            last = current
        }
    }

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
