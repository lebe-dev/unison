package app.unison.bluetooth

import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattDescriptor
import android.bluetooth.BluetoothGattServer
import android.bluetooth.BluetoothGattServerCallback
import android.bluetooth.BluetoothGattService
import android.bluetooth.BluetoothManager
import android.bluetooth.le.AdvertiseCallback
import android.bluetooth.le.AdvertiseData
import android.bluetooth.le.AdvertiseSettings
import android.bluetooth.le.BluetoothLeAdvertiser
import android.content.Context
import android.os.Handler
import android.os.Looper
import android.os.ParcelUuid
import android.util.Log
import org.json.JSONObject
import java.security.MessageDigest
import java.util.ArrayDeque
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong
import kotlin.concurrent.thread

/**
 * GATT peripheral of the Bluetooth spike.
 *
 * The peripheral advertises the spike service, serves the four characteristics
 * and moves fragments in both directions. It measures the connect latency from
 * the start of advertising to the first fragment of the central, and the
 * peripheral to central bulk transfer.
 */
class SpikePeripheral(
    private val context: Context,
    private val window: Int = 8,
) {
    private companion object {
        const val FLOW_TIMEOUT_MS = 500L
        const val PACE_MS = 8L
        const val CONNECT_TIMEOUT_MS = 20_000L
        const val RECEIVE_QUEUE_DATAGRAMS = 64
    }

    private val manager = context.getSystemService(BluetoothManager::class.java)
    private val adapter = requireNotNull(manager.adapter) { "no bluetooth adapter" }

    private val metadata =
        BluetoothGattCharacteristic(
            SpikeProtocol.METADATA,
            BluetoothGattCharacteristic.PROPERTY_READ or BluetoothGattCharacteristic.PROPERTY_INDICATE,
            BluetoothGattCharacteristic.PERMISSION_READ,
        )
    private val uplink =
        BluetoothGattCharacteristic(
            SpikeProtocol.UPLINK,
            BluetoothGattCharacteristic.PROPERTY_WRITE or
                BluetoothGattCharacteristic.PROPERTY_WRITE_NO_RESPONSE,
            BluetoothGattCharacteristic.PERMISSION_WRITE,
        )
    private val downlink =
        BluetoothGattCharacteristic(
            SpikeProtocol.DOWNLINK,
            BluetoothGattCharacteristic.PROPERTY_NOTIFY,
            0,
        )
    private val control =
        BluetoothGattCharacteristic(
            SpikeProtocol.CONTROL,
            BluetoothGattCharacteristic.PROPERTY_WRITE or BluetoothGattCharacteristic.PROPERTY_INDICATE,
            BluetoothGattCharacteristic.PERMISSION_WRITE,
        )

    private var server: BluetoothGattServer? = null
    private var advertiser: BluetoothLeAdvertiser? = null
    private var advertiseCallback: AdvertiseCallback? = null

    private val serviceAdded = CountDownLatch(1)
    private val advertising = CountDownLatch(1)
    private val connected = CountDownLatch(1)
    private val firstUplink = CountDownLatch(1)
    private val mainHandler = Handler(Looper.getMainLooper())

    @Volatile private var downlinkEnabled = CountDownLatch(1)

    @Volatile private var controlEnabled = CountDownLatch(1)

    @Volatile private var central: BluetoothDevice? = null

    @Volatile private var mtuBytes: Int = 23

    @Volatile private var advertiseFailure: Int = 0

    @Volatile private var reassembler = SpikeReassembler(SpikeProtocol.MIN_ATT_PAYLOAD)

    @Volatile private var callbacksReliable = true

    @Volatile private var nextFragmentAt = 0L

    private val notifyPermits = Semaphore(window.coerceIn(1, 32))
    private val outstandingNotifications = AtomicInteger()
    private val flowTimeouts = AtomicInteger()
    private var consecutiveTimeouts = 0

    private val notificationLock = Any()
    private var indicationLatch: CountDownLatch? = null
    private var probeLatch: CountDownLatch? = null
    private val probeSequence = AtomicInteger()

    /** Monotonic time of every central connection. */
    val connectEvents = java.util.concurrent.CopyOnWriteArrayList<Long>()

    /** Monotonic time of every central disconnection. */
    val disconnectEvents = java.util.concurrent.CopyOnWriteArrayList<Long>()

    /** ATT MTU reported by every negotiation. */
    val mtuEvents = java.util.concurrent.CopyOnWriteArrayList<Int>()

    /** Downlink transfers this peripheral completed. */
    val downlinkOutcomes = java.util.concurrent.CopyOnWriteArrayList<SpikeBulkOutcome>()

    /** Uplink reports the central sent. */
    val uplinkReports = java.util.concurrent.CopyOnWriteArrayList<SpikeBulkReport>()

    /** Whether a central is connected now. */
    @Volatile var linkUp: Boolean = false
        private set

    private val receiveLock = Any()
    private val receivedDatagrams = ArrayDeque<ByteArray>()
    private var droppedDatagrams = 0

    private val notificationsIssued = AtomicLong()
    private val notificationCallbacks = AtomicLong()
    private val maxOutstanding = AtomicInteger()
    private val callbackSpacings = java.util.concurrent.ConcurrentLinkedQueue<Long>()
    private val lastCallbackNanos = AtomicLong(0)

    private val uplinkDigest = MessageDigest.getInstance("SHA-256")
    private val uplinkDigestLock = Any()
    private val uplinkPayloadBytes = AtomicLong()
    private val uplinkDatagrams = AtomicLong()

    @Volatile private var uplinkVerified: Boolean? = null

    private val fragmentsReceived = AtomicLong()
    private val bytesReceived = AtomicLong()
    private val fragmentsSent = AtomicLong()
    private val bytesSent = AtomicLong()
    private val peakQueuedBytes = AtomicInteger()

    /** Monotonic start of advertising. */
    val advertisingStartedNanos = AtomicLong()

    /** Monotonic time of the central connection, or -1. */
    val connectedNanos = AtomicLong(-1)

    /** Monotonic time of the first fragment from the central, or -1. */
    val firstUplinkNanos = AtomicLong(-1)

    /** Payload of one fragment at the current ATT MTU. */
    fun attPayloadBytes(): Int = SpikeProtocol.attPayload(mtuBytes).coerceIn(SpikeProtocol.MIN_ATT_PAYLOAD, SpikeProtocol.MAX_ATT_PAYLOAD)

    /** Current ATT MTU of the link. */
    fun attMtu(): Int = mtuBytes

    /** Number of fragments the link dropped for backpressure or errors. */
    fun flowTimeoutCount(): Int = flowTimeouts.get()

    /** Number of received datagrams the queue could not hold. */
    fun droppedDatagramCount(): Int = synchronized(receiveLock) { droppedDatagrams }

    /** Opens the GATT server and starts advertising the spike service. */
    fun start() {
        require(adapter.isEnabled) { "bluetooth is off" }
        val gattServer =
            requireNotNull(manager.openGattServer(context, callback)) { "cannot open the GATT server" }
        server = gattServer
        gattServer.addService(buildService())
        check(serviceAdded.await(5, TimeUnit.SECONDS)) { "service was not added" }

        advertiser = requireNotNull(adapter.bluetoothLeAdvertiser) { "advertising is not supported" }
        val callback =
            object : AdvertiseCallback() {
                override fun onStartSuccess(settingsInEffect: AdvertiseSettings) {
                    advertising.countDown()
                }

                override fun onStartFailure(errorCode: Int) {
                    advertiseFailure = errorCode
                    advertising.countDown()
                }
            }
        advertiseCallback = callback
        advertisingStartedNanos.set(System.nanoTime())
        advertiser?.startAdvertising(advertiseSettings(), advertiseData(), callback)
        check(advertising.await(10, TimeUnit.SECONDS)) { "advertising did not start" }
        check(advertiseFailure == 0) { "advertising failed with $advertiseFailure" }
    }

    /** Stops advertising and closes the GATT server. */
    fun stop() {
        try {
            advertiseCallback?.let { advertiser?.stopAdvertising(it) }
        } catch (_: RuntimeException) {
            // The adapter may already be off.
        }
        advertiseCallback = null
        try {
            server?.clearServices()
            server?.close()
        } catch (_: RuntimeException) {
            // The adapter may already be off.
        }
        server = null
        central = null
    }

    /** Waits for a central to connect and returns it, or null on timeout. */
    fun awaitCentral(timeoutMs: Long = CONNECT_TIMEOUT_MS): BluetoothDevice? {
        if (connected.await(timeoutMs, TimeUnit.MILLISECONDS)) {
            return central
        }
        return null
    }

    /** Waits until the ATT payload reaches [payloadBytes] and returns the ATT MTU. */
    fun awaitAttPayload(
        payloadBytes: Int,
        timeoutMs: Long = 10_000,
    ): Int {
        val deadline = System.nanoTime() + TimeUnit.MILLISECONDS.toNanos(timeoutMs)
        while (System.nanoTime() < deadline) {
            if (attPayloadBytes() >= payloadBytes) {
                return mtuBytes
            }
            Thread.sleep(20)
        }
        return mtuBytes
    }

    /** Waits until the central enables notifications on the downlink characteristic. */
    fun awaitNotifications(timeoutMs: Long = 10_000): Boolean = downlinkEnabled.await(timeoutMs, TimeUnit.MILLISECONDS)

    /** Waits for the first fragment of the central. */
    fun awaitFirstUplink(timeoutMs: Long = 10_000): Boolean = firstUplink.await(timeoutMs, TimeUnit.MILLISECONDS)

    /** Returns every complete datagram received from the central. */
    fun takeReceivedDatagrams(): List<ByteArray> {
        synchronized(receiveLock) {
            val datagrams = receivedDatagrams.toList()
            receivedDatagrams.clear()
            return datagrams
        }
    }

    /** Returns a snapshot of the reassembler. */
    fun reassemblyStats(): SpikeReassemblyStats = reassembler.snapshot()

    /** Returns the counters of the peripheral. */
    fun counters(): Map<String, Long> =
        mapOf(
            "fragments_received" to fragmentsReceived.get(),
            "bytes_received" to bytesReceived.get(),
            "fragments_sent" to fragmentsSent.get(),
            "bytes_sent" to bytesSent.get(),
            "flow_timeouts" to flowTimeouts.get().toLong(),
        )

    /** Sends [length] bytes of the fixed payload to the central as datagrams. */
    fun sendBulk(length: Int = SpikeProtocol.BENCHMARK_BYTES): SpikeBulkOutcome {
        val device = central ?: return aborted(length, "no central")
        if (!awaitNotifications(5_000)) {
            return aborted(length, "notifications are not enabled")
        }
        val payload = SpikeSupport.fixedPayload(length)
        val hash = SpikeSupport.sha256Hex(payload)
        val mtu = attPayloadBytes()
        nextFragmentAt = 0L
        val started = System.nanoTime()
        var packets = 0
        var fragments = 0
        var largestBatch = 0
        var offset = 0
        while (offset < payload.size) {
            val size = minOf(SpikeProtocol.BENCHMARK_DATAGRAM_BYTES, payload.size - offset)
            val datagram = payload.copyOfRange(offset, offset + size)
            val batch = SpikeProtocol.split(datagram, SpikeChannel.MAIN, packets + 1, mtu)
            val batchBytes = batch.sumOf { it.size }
            largestBatch = maxOf(largestBatch, batchBytes)
            for (fragment in batch) {
                paceFragment()
                if (!sendNotification(device, downlink, fragment, confirm = false)) {
                    return aborted(length, "the stack refused a notification", packets, fragments, started)
                }
                fragments++
                fragmentsSent.incrementAndGet()
                bytesSent.addAndGet(fragment.size.toLong())
            }
            packets++
            offset += size
        }
        drainNotifications()
        val elapsed = SpikeSupport.elapsedMs(started)
        peakQueuedBytes.set(maxOf(peakQueuedBytes.get(), largestBatch))
        val outcome =
            SpikeBulkOutcome(
                length = length,
                packets = packets,
                fragments = fragments,
                elapsedMs = elapsed,
                sha256Hex = hash,
                peakQueuedBytes = largestBatch,
                flowTimeouts = flowTimeouts.get(),
            )
        downlinkOutcomes.add(outcome)
        return outcome
    }

    /** Sends a pairing-channel probe and reports whether the controller confirmed it. */
    fun probeLink(timeoutMs: Long = 3_000): Boolean {
        val device = central ?: return false
        if (!linkUp) {
            return false
        }
        val datagram = byteArrayOf(0x50, 0x52, 0x4f, 0x42, 0x45)
        val packetId = 0x70000000 + probeSequence.incrementAndGet()
        val fragment = SpikeProtocol.split(datagram, SpikeChannel.PAIRING, packetId, attPayloadBytes()).first()
        val latch = CountDownLatch(1)
        synchronized(notificationLock) { probeLatch = latch }
        val sent = sendNotification(device, downlink, fragment, confirm = false)
        if (!sent) {
            synchronized(notificationLock) { probeLatch = null }
            return false
        }
        val confirmed = latch.await(timeoutMs, TimeUnit.MILLISECONDS)
        synchronized(notificationLock) { probeLatch = null }
        return confirmed
    }

    /** Sends the hello answer over the control characteristic. */
    fun sendHelloAck(): Boolean {
        val device = central ?: return false
        return indicate(
            device,
            SpikeControl.helloAck(attPayloadBytes(), SpikeProtocol.MAX_DATAGRAM_BYTES, SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS),
        )
    }

    /** Sends a bulk report over the control characteristic. */
    fun sendBulkReport(
        opcode: Int,
        outcome: SpikeBulkOutcome,
        hash: ByteArray,
    ): Boolean {
        val device = central ?: return false
        val report =
            SpikeControl.bulkReport(
                opcode = opcode,
                length = outcome.length,
                packets = outcome.packets,
                elapsedMs = outcome.elapsedMs.toLong(),
                sha256 = hash,
            )
        return indicate(device, report)
    }

    /** Checks a central to peripheral bulk transfer against the received bytes. */
    fun checkUplink(report: SpikeBulkReport): Boolean {
        val received =
            synchronized(uplinkDigestLock) {
                (uplinkDigest.clone() as MessageDigest).digest()
            }
        val expected = SpikeSupport.sha256(SpikeSupport.fixedPayload(report.length))
        val bytes = uplinkPayloadBytes.get()
        val intact = bytes == report.length.toLong() && received.contentEquals(expected)
        uplinkVerified = intact
        if (!intact) {
            SpikeReport.note(
                "peripheral: uplink received $bytes of ${report.length} bytes, " +
                    "sha ${if (received.contentEquals(expected)) "matches" else "differs"}",
            )
        }
        return intact
    }

    /** Reports the verification of the last uplink transfer, or null. */
    fun uplinkVerification(): Boolean? = uplinkVerified

    /** Reports the payload bytes the central delivered. */
    fun uplinkBytesReceived(): Long = uplinkPayloadBytes.get()

    /** Reports the SHA-256 of the uplink payload received so far. */
    fun uplinkReceivedSha256(): String {
        val digest = synchronized(uplinkDigestLock) { (uplinkDigest.clone() as MessageDigest).digest() }
        return digest.joinToString("") { "%02x".format(it) }
    }

    /** Reports the datagrams the central delivered. */
    fun uplinkDatagramsReceived(): Long = uplinkDatagrams.get()

    /** Reports the notification callbacks and their spacing. */
    fun notificationTiming(): JSONObject {
        val spacings = callbackSpacings.toList().sorted()

        fun percentile(percent: Int): Double {
            if (spacings.isEmpty()) {
                return 0.0
            }
            val rank = ((percent * spacings.size + 99) / 100).coerceIn(1, spacings.size)
            return spacings[rank - 1].toDouble()
        }

        return JSONObject()
            .put("issued", notificationsIssued.get())
            .put("callbacks", notificationCallbacks.get())
            .put("max_outstanding", maxOutstanding.get())
            .put("spacing_median_ms", percentile(50))
            .put("spacing_p95_ms", percentile(95))
            .put("spacing_max_ms", spacings.lastOrNull()?.toDouble() ?: 0.0)
            .put("spacings", spacings.size)
    }

    private fun aborted(
        length: Int,
        reason: String,
        packets: Int = 0,
        fragments: Int = 0,
        started: Long = System.nanoTime(),
    ): SpikeBulkOutcome =
        SpikeBulkOutcome(
            length = length,
            packets = packets,
            fragments = fragments,
            elapsedMs = SpikeSupport.elapsedMs(started),
            sha256Hex = "",
            peakQueuedBytes = peakQueuedBytes.get(),
            flowTimeouts = flowTimeouts.get(),
            aborted = reason,
        )

    private fun buildService(): BluetoothGattService {
        val service = BluetoothGattService(SpikeProtocol.SERVICE, BluetoothGattService.SERVICE_TYPE_PRIMARY)
        service.addCharacteristic(metadata)
        service.addCharacteristic(uplink)
        service.addCharacteristic(downlink)
        service.addCharacteristic(control)
        metadata.addDescriptor(cccd())
        downlink.addDescriptor(cccd())
        control.addDescriptor(cccd())
        return service
    }

    private fun cccd(): BluetoothGattDescriptor {
        val descriptor =
            BluetoothGattDescriptor(
                SpikeProtocol.CCCD,
                BluetoothGattDescriptor.PERMISSION_READ or BluetoothGattDescriptor.PERMISSION_WRITE,
            )
        descriptor.value = BluetoothGattDescriptor.DISABLE_NOTIFICATION_VALUE
        return descriptor
    }

    private fun advertiseSettings(): AdvertiseSettings =
        AdvertiseSettings
            .Builder()
            .setAdvertiseMode(AdvertiseSettings.ADVERTISE_MODE_LOW_LATENCY)
            .setTxPowerLevel(AdvertiseSettings.ADVERTISE_TX_POWER_HIGH)
            .setConnectable(true)
            .setTimeout(0)
            .build()

    /**
     * Restarts advertising after a disconnect. The legacy advertiser stops when
     * a central connects, so a new cycle needs a new start.
     */
    private fun restartAdvertising() {
        mainHandler.postDelayed({
            if (!adapter.isEnabled) {
                return@postDelayed
            }
            val callback = advertiseCallback ?: return@postDelayed
            runCatching { advertiser?.stopAdvertising(callback) }
            runCatching { advertiser?.startAdvertising(advertiseSettings(), advertiseData(), callback) }
                .onFailure { SpikeReport.note("peripheral: advertising restart failed: ${it.message}") }
        }, 300)
    }

    private fun advertiseData(): AdvertiseData =
        AdvertiseData
            .Builder()
            .addServiceUuid(ParcelUuid(SpikeProtocol.SERVICE))
            .setIncludeDeviceName(false)
            .build()

    private val callback =
        object : BluetoothGattServerCallback() {
            override fun onServiceAdded(
                status: Int,
                service: BluetoothGattService,
            ) {
                if (status == BluetoothGatt.GATT_SUCCESS) {
                    serviceAdded.countDown()
                }
            }

            override fun onConnectionStateChange(
                device: BluetoothDevice,
                status: Int,
                newState: Int,
            ) {
                Log.i("BtSpike", "central state status=$status newState=$newState")
                if (newState == BluetoothGatt.STATE_CONNECTED) {
                    central = device
                    linkUp = true
                    connectedNanos.set(System.nanoTime())
                    connectEvents.add(System.nanoTime())
                    connected.countDown()
                } else if (newState == BluetoothGatt.STATE_DISCONNECTED) {
                    central = null
                    linkUp = false
                    disconnectEvents.add(System.nanoTime())
                    downlinkEnabled = CountDownLatch(1)
                    controlEnabled = CountDownLatch(1)
                    reassembler.reset()
                    nextFragmentAt = 0L
                    restartAdvertising()
                }
            }

            override fun onMtuChanged(
                device: BluetoothDevice,
                mtu: Int,
            ) {
                Log.i("BtSpike", "mtu $mtu")
                mtuBytes = mtu
                mtuEvents.add(mtu)
                reassembler = SpikeReassembler(attPayloadBytes())
            }

            override fun onDescriptorWriteRequest(
                device: BluetoothDevice,
                requestId: Int,
                descriptor: BluetoothGattDescriptor,
                preparedWrite: Boolean,
                responseNeeded: Boolean,
                offset: Int,
                value: ByteArray,
            ) {
                if (responseNeeded) {
                    server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, 0, null)
                }
                if (descriptor.uuid != SpikeProtocol.CCCD) {
                    return
                }
                val enabled = value.isNotEmpty() && value[0].toInt() != 0
                if (!enabled) {
                    return
                }
                when (descriptor.characteristic?.uuid) {
                    SpikeProtocol.DOWNLINK -> downlinkEnabled.countDown()
                    SpikeProtocol.CONTROL -> controlEnabled.countDown()
                }
            }

            override fun onCharacteristicWriteRequest(
                device: BluetoothDevice,
                requestId: Int,
                characteristic: BluetoothGattCharacteristic,
                preparedWrite: Boolean,
                responseNeeded: Boolean,
                offset: Int,
                value: ByteArray,
            ) {
                if (responseNeeded) {
                    server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, 0, null)
                }
                if (preparedWrite || offset != 0) {
                    return
                }
                when (characteristic.uuid) {
                    SpikeProtocol.UPLINK -> acceptFragment(value)
                    SpikeProtocol.CONTROL -> acceptControl(value)
                }
            }

            override fun onExecuteWrite(
                device: BluetoothDevice,
                requestId: Int,
                execute: Boolean,
            ) {
                server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, 0, null)
            }

            override fun onNotificationSent(
                device: BluetoothDevice,
                status: Int,
            ) {
                val now = System.nanoTime()
                val previous = lastCallbackNanos.getAndSet(now)
                if (previous > 0) {
                    if (callbackSpacings.size > 4096) {
                        callbackSpacings.poll()
                    }
                    callbackSpacings.add((now - previous) / 1_000_000)
                }
                val count = notificationCallbacks.incrementAndGet()
                if (count <= 10L || count % 500L == 0L) {
                    Log.i("BtSpike", "onNotificationSent status=$status count=$count")
                }
                synchronized(notificationLock) { probeLatch?.countDown() }
                while (true) {
                    val current = outstandingNotifications.get()
                    if (current <= 0) {
                        break
                    }
                    if (outstandingNotifications.compareAndSet(current, current - 1)) {
                        notifyPermits.release()
                        break
                    }
                }
                synchronized(notificationLock) {
                    indicationLatch?.countDown()
                }
            }

            override fun onCharacteristicReadRequest(
                device: BluetoothDevice,
                requestId: Int,
                offset: Int,
                characteristic: BluetoothGattCharacteristic,
            ) {
                val value = if (characteristic.uuid == SpikeProtocol.METADATA) SpikeProtocol.metadata(1) else ByteArray(0)
                val slice = if (offset >= value.size) ByteArray(0) else value.copyOfRange(offset, value.size)
                server?.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, slice)
            }
        }

    private fun acceptControl(value: ByteArray) {
        if (value.isEmpty()) {
            return
        }
        if (firstUplinkNanos.get() < 0) {
            firstUplinkNanos.compareAndSet(-1, System.nanoTime())
            firstUplink.countDown()
        }
        when (value[0].toInt() and 0xFF) {
            SpikeControlOp.HELLO -> sendHelloAck()
            SpikeControlOp.START_BULK -> {
                val request = java.nio.ByteBuffer.wrap(value)
                request.get()
                val length = if (value.size >= 5) request.int.coerceIn(1, SpikeProtocol.BENCHMARK_BYTES) else SpikeProtocol.BENCHMARK_BYTES
                thread(name = "btspike-peripheral-bulk") {
                    val outcome = sendBulk(length)
                    if (outcome.aborted != null) {
                        SpikeReport.note(
                            "peripheral: downlink stopped after ${outcome.fragments} fragments, " +
                                "${outcome.throughputKiBS} KiB/s: ${outcome.aborted}",
                        )
                    }
                    sendBulkReport(
                        SpikeControlOp.BULK_DONE,
                        outcome,
                        SpikeSupport.sha256(SpikeSupport.fixedPayload(outcome.length)),
                    )
                }
            }
            SpikeControlOp.MTU_REPORT -> {
                if (value.size >= 3) {
                    val payload = (value[1].toInt() and 0xFF shl 8) or (value[2].toInt() and 0xFF)
                    val mtu = payload + 3
                    if (mtu in 23..520) {
                        Log.i("BtSpike", "mtu report $mtu")
                        mtuBytes = mtu
                        mtuEvents.add(mtu)
                        reassembler = SpikeReassembler(attPayloadBytes())
                    }
                }
            }
            SpikeControlOp.BULK_DONE_UP -> {
                if (value.size == SpikeControl.BULK_REPORT_BYTES) {
                    val report = SpikeProtocol.bulkReport(value)
                    uplinkReports.add(report)
                    checkUplink(report)
                } else {
                    SpikeReport.note("peripheral: uplink report of ${value.size} bytes")
                }
            }
        }
    }

    private fun acceptFragment(value: ByteArray) {
        if (firstUplinkNanos.get() < 0) {
            firstUplinkNanos.compareAndSet(-1, System.nanoTime())
            firstUplink.countDown()
        }
        fragmentsReceived.incrementAndGet()
        bytesReceived.addAndGet(value.size.toLong())
        val fragment =
            try {
                SpikeProtocol.parse(value, attPayloadBytes())
            } catch (error: SpikeProtocolException) {
                SpikeReport.note("peripheral: rejected fragment: ${error.message}")
                return
            }
        val datagram =
            try {
                reassembler.push(fragment)
            } catch (error: SpikeProtocolException) {
                SpikeReport.note("peripheral: reassembly error: ${error.message}")
                return
            } ?: return
        if (fragment.channel == SpikeChannel.MAIN) {
            synchronized(uplinkDigestLock) {
                uplinkDigest.update(datagram)
                uplinkPayloadBytes.addAndGet(datagram.size.toLong())
                uplinkDatagrams.incrementAndGet()
            }
        }
        synchronized(receiveLock) {
            if (receivedDatagrams.size >= RECEIVE_QUEUE_DATAGRAMS) {
                receivedDatagrams.removeFirst()
                droppedDatagrams++
            }
            receivedDatagrams.addLast(datagram)
        }
    }

    private fun sendNotification(
        device: BluetoothDevice,
        characteristic: BluetoothGattCharacteristic,
        value: ByteArray,
        confirm: Boolean,
    ): Boolean {
        var attempts = 0
        while (attempts < 3000) {
            acquirePermit()
            val sent =
                synchronized(notificationLock) {
                    val result =
                        if (android.os.Build.VERSION.SDK_INT >= 33) {
                            server?.notifyCharacteristicChanged(device, characteristic, confirm, value) ==
                                android.bluetooth.BluetoothStatusCodes.SUCCESS
                        } else {
                            characteristic.value = value
                            server?.notifyCharacteristicChanged(device, characteristic, confirm) == true
                        }
                    if (result) {
                        outstandingNotifications.incrementAndGet()
                    } else {
                        notifyPermits.release()
                    }
                    result
                }
            if (sent) {
                notificationsIssued.incrementAndGet()
                maxOutstanding.set(maxOf(maxOutstanding.get(), outstandingNotifications.get()))
                return true
            }
            attempts++
            if (attempts % 20 == 0) {
                SpikeReport.note("peripheral: notification refused $attempts times")
            }
            Thread.sleep(10)
        }
        return false
    }

    private fun indicate(
        device: BluetoothDevice,
        value: ByteArray,
    ): Boolean {
        val latch = CountDownLatch(1)
        synchronized(notificationLock) {
            indicationLatch = latch
            val sent =
                if (android.os.Build.VERSION.SDK_INT >= 33) {
                    server?.notifyCharacteristicChanged(device, control, true, value) ==
                        android.bluetooth.BluetoothStatusCodes.SUCCESS
                } else {
                    control.value = value
                    server?.notifyCharacteristicChanged(device, control, true) == true
                }
            if (!sent) {
                indicationLatch = null
                return false
            }
        }
        val confirmed = latch.await(5, TimeUnit.SECONDS)
        synchronized(notificationLock) { indicationLatch = null }
        return confirmed
    }

    /** Spaces fragments so the controller can drain the stack queue between events. */
    private fun paceFragment() {
        val perEvent = window.coerceIn(1, 8)
        val slotNanos = 15_000_000L / perEvent
        val now = System.nanoTime()
        if (nextFragmentAt == 0L) {
            nextFragmentAt = now
        }
        if (now < nextFragmentAt) {
            val waitMs = (nextFragmentAt - now) / 1_000_000
            if (waitMs > 0) {
                Thread.sleep(waitMs)
            }
        }
        nextFragmentAt += slotNanos
        if (System.nanoTime() - nextFragmentAt > 60_000_000L) {
            nextFragmentAt = System.nanoTime()
        }
    }

    private fun acquirePermit() {
        if (!callbacksReliable) {
            Thread.sleep(PACE_MS)
            return
        }
        if (notifyPermits.tryAcquire(FLOW_TIMEOUT_MS, TimeUnit.MILLISECONDS)) {
            consecutiveTimeouts = 0
            return
        }
        flowTimeouts.incrementAndGet()
        consecutiveTimeouts++
        if (consecutiveTimeouts >= 3) {
            if (callbacksReliable) {
                SpikeReport.note("peripheral: notification callbacks stopped, continuing without credits")
            }
            callbacksReliable = false
        }
    }

    private fun drainNotifications() {
        Thread.sleep(50)
        if (!callbacksReliable) {
            Thread.sleep(PACE_MS * 4)
            return
        }
        val drained = notifyPermits.tryAcquire(window.coerceIn(1, 32), FLOW_TIMEOUT_MS, TimeUnit.MILLISECONDS)
        if (drained) {
            notifyPermits.release(window.coerceIn(1, 32))
        } else {
            flowTimeouts.incrementAndGet()
        }
    }
}
