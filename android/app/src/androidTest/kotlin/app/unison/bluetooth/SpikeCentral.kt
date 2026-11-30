package app.unison.bluetooth

import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCallback
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattDescriptor
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothProfile
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanFilter
import android.bluetooth.le.ScanResult
import android.bluetooth.le.ScanSettings
import android.content.Context
import android.os.ParcelUuid
import java.security.MessageDigest
import java.util.ArrayDeque
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Semaphore
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import java.util.concurrent.atomic.AtomicLong

/** GATT central of the Bluetooth spike. */
class SpikeCentral(
    private val context: Context,
) {
    private companion object {
        const val WRITE_PERMITS = 8
        const val WRITE_TIMEOUT_MS = 1000L
        const val PACE_MS = 8L
        const val RECEIVE_QUEUE_DATAGRAMS = 64
        const val DEFAULT_ATT_MTU = 23
    }

    private val manager = context.getSystemService(BluetoothManager::class.java)
    private val adapter = requireNotNull(manager.adapter) { "no bluetooth adapter" }

    private var gatt: BluetoothGatt? = null
    private val servicesDiscovered = CountDownLatch(1)
    private val connected = CountDownLatch(1)
    private val mtuNegotiated = CountDownLatch(1)

    @Volatile private var connectedState = false

    @Volatile private var mtuBytes = DEFAULT_ATT_MTU

    @Volatile private var controlWriteLatch: CountDownLatch? = null

    @Volatile private var descriptorWriteLatch: CountDownLatch? = null

    @Volatile private var descriptorWriteStatus: Int = BluetoothGatt.GATT_FAILURE

    @Volatile private var indicationReceived = CountDownLatch(1)

    @Volatile private var bulkReport: SpikeBulkReport? = null

    private val writePermits = Semaphore(WRITE_PERMITS)
    private val writeTimeouts = AtomicInteger()

    @Volatile private var callbacksReliable = true
    private var consecutiveTimeouts = 0

    private val receiveLock = Any()
    private val receivedDatagrams = ArrayDeque<ByteArray>()
    private var droppedDatagrams = 0

    @Volatile private var reassembler = SpikeReassembler(SpikeProtocol.MIN_ATT_PAYLOAD)
    private val downlinkDigestLock = Any()
    private var downlinkDigest: MessageDigest = MessageDigest.getInstance("SHA-256")
    private val fragmentsReceived = AtomicLong()
    private val bytesReceived = AtomicLong()
    private val fragmentsSent = AtomicLong()
    private val bytesSent = AtomicLong()
    private val peakQueuedBytes = AtomicInteger()

    /** Payload of one fragment at the current ATT MTU, capped by the matrix. */
    fun attPayloadBytes(): Int = SpikeProtocol.attPayload(mtuBytes).coerceIn(SpikeProtocol.MIN_ATT_PAYLOAD, SpikeProtocol.MAX_ATT_PAYLOAD)

    /** Current ATT MTU of the link. */
    fun attMtu(): Int = mtuBytes

    /** Number of writes the stack did not confirm in time. */
    fun flowTimeoutCount(): Int = writeTimeouts.get()

    /** Number of received datagrams the queue could not hold. */
    fun droppedDatagramCount(): Int = synchronized(receiveLock) { droppedDatagrams }

    /** Returns the counters of the central. */
    fun counters(): Map<String, Long> =
        mapOf(
            "fragments_received" to fragmentsReceived.get(),
            "bytes_received" to bytesReceived.get(),
            "fragments_sent" to fragmentsSent.get(),
            "bytes_sent" to bytesSent.get(),
            "flow_timeouts" to writeTimeouts.get().toLong(),
        )

    /** Returns a snapshot of the reassembler. */
    fun reassemblyStats(): SpikeReassemblyStats = reassembler.snapshot()

    /** Scans for a peripheral advertising the spike service. */
    fun scanForPeer(timeoutMs: Long = 15_000): BluetoothDevice? {
        val scanner = adapter.bluetoothLeScanner ?: return null
        val filters =
            listOf(
                ScanFilter
                    .Builder()
                    .setServiceUuid(ParcelUuid(SpikeProtocol.SERVICE))
                    .build(),
            )
        val settings =
            ScanSettings
                .Builder()
                .setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY)
                .setCallbackType(ScanSettings.CALLBACK_TYPE_ALL_MATCHES)
                .build()
        val found = CountDownLatch(1)
        var device: BluetoothDevice? = null
        val callback =
            object : ScanCallback() {
                override fun onScanResult(
                    callbackType: Int,
                    result: ScanResult,
                ) {
                    if (device == null) {
                        device = result.device
                        found.countDown()
                    }
                }

                override fun onScanFailed(errorCode: Int) {
                    SpikeReport.note("central: scan failed with $errorCode")
                    found.countDown()
                }
            }
        scanner.startScan(filters, settings, callback)
        try {
            found.await(timeoutMs, TimeUnit.MILLISECONDS)
        } finally {
            try {
                scanner.stopScan(callback)
            } catch (_: RuntimeException) {
                // The adapter may already be off.
            }
        }
        return device
    }

    /**
     * Connects to the device, discovers the spike service, subscribes to the
     * downlink and control characteristics and requests [requestedAttPayload].
     */
    fun connect(
        device: BluetoothDevice,
        requestedAttPayload: Int = SpikeProtocol.MIN_ATT_PAYLOAD,
        timeoutMs: Long = 20_000,
    ): Boolean {
        val requestedMtu = SpikeProtocol.attMtu(requestedAttPayload.coerceIn(SpikeProtocol.MIN_ATT_PAYLOAD, SpikeProtocol.MAX_ATT_PAYLOAD))
        val connection = device.connectGatt(context, false, callback, BluetoothDevice.TRANSPORT_LE) ?: return false
        gatt = connection
        if (!connected.await(timeoutMs, TimeUnit.MILLISECONDS) || !connectedState) {
            return false
        }
        if (!connection.discoverServices()) {
            return false
        }
        if (!servicesDiscovered.await(timeoutMs, TimeUnit.MILLISECONDS)) {
            return false
        }
        val downlink = connection.getService(SpikeProtocol.SERVICE)?.getCharacteristic(SpikeProtocol.DOWNLINK) ?: return false
        val control = connection.getService(SpikeProtocol.SERVICE)?.getCharacteristic(SpikeProtocol.CONTROL) ?: return false
        if (!connection.setCharacteristicNotification(downlink, true)) {
            return false
        }
        if (!writeDescriptor(connection, downlink, BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE)) {
            return false
        }
        if (!connection.setCharacteristicNotification(control, true)) {
            return false
        }
        if (!writeDescriptor(connection, control, BluetoothGattDescriptor.ENABLE_INDICATION_VALUE)) {
            return false
        }
        if (requestedMtu > DEFAULT_ATT_MTU) {
            connection.requestMtu(requestedMtu)
            mtuNegotiated.await(5, TimeUnit.SECONDS)
        }
        return true
    }

    /** Writes one control message with a response and waits for its callback. */
    fun writeControl(
        value: ByteArray,
        timeoutMs: Long = 5_000,
    ): Boolean {
        val connection = gatt ?: return false
        val characteristic = connection.getService(SpikeProtocol.SERVICE)?.getCharacteristic(SpikeProtocol.CONTROL) ?: return false
        val latch = CountDownLatch(1)
        indicationReceived = CountDownLatch(1)
        controlWriteLatch = latch
        return try {
            val started =
                if (android.os.Build.VERSION.SDK_INT >= 33) {
                    connection.writeCharacteristic(
                        characteristic,
                        value,
                        BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT,
                    ) == android.bluetooth.BluetoothStatusCodes.SUCCESS
                } else {
                    characteristic.writeType = BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT
                    characteristic.value = value
                    connection.writeCharacteristic(characteristic)
                }
            started && latch.await(timeoutMs, TimeUnit.MILLISECONDS)
        } finally {
            controlWriteLatch = null
        }
    }

    /** Returns the last bulk report of the peripheral. */
    fun takeBulkReport(): SpikeBulkReport? {
        val report = bulkReport
        bulkReport = null
        return report
    }

    /** Returns every complete datagram received from the peripheral. */
    fun takeReceivedDatagrams(): List<ByteArray> {
        synchronized(receiveLock) {
            val datagrams = receivedDatagrams.toList()
            receivedDatagrams.clear()
            return datagrams
        }
    }

    /** Clears the hash of the downlink transfer and prepares it for a new one. */
    fun resetDownlinkDigest() {
        synchronized(downlinkDigestLock) {
            downlinkDigest = MessageDigest.getInstance("SHA-256")
        }
    }

    /** Returns the SHA-256 of the datagrams received since the reset. */
    fun downlinkDigestHex(): String {
        val digest =
            synchronized(downlinkDigestLock) {
                (downlinkDigest.clone() as MessageDigest).digest()
            }
        return digest.joinToString("") { "%02x".format(it) }
    }

    /** Sends [length] bytes of the fixed payload to the peripheral. */
    fun sendBulk(length: Int = SpikeProtocol.BENCHMARK_BYTES): SpikeBulkOutcome {
        val connection = gatt ?: return aborted(length, "no link")
        val characteristic =
            connection.getService(SpikeProtocol.SERVICE)?.getCharacteristic(SpikeProtocol.UPLINK)
                ?: return aborted(length, "no uplink characteristic")
        val payload = SpikeSupport.fixedPayload(length)
        val hash = SpikeSupport.sha256Hex(payload)
        val started = System.nanoTime()
        var packets = 0
        var fragments = 0
        var largestBatch = 0
        var offset = 0
        while (offset < payload.size) {
            val size = minOf(SpikeProtocol.BENCHMARK_DATAGRAM_BYTES, payload.size - offset)
            val datagram = payload.copyOfRange(offset, offset + size)
            val batch = SpikeProtocol.split(datagram, SpikeChannel.MAIN, packets + 1, attPayloadBytes())
            largestBatch = maxOf(largestBatch, batch.sumOf { it.size })
            for (fragment in batch) {
                if (!writeFragment(connection, characteristic, fragment)) {
                    return aborted(length, "the stack refused a write", packets, fragments, started)
                }
                fragments++
                fragmentsSent.incrementAndGet()
                bytesSent.addAndGet(fragment.size.toLong())
            }
            packets++
            offset += size
        }
        drainWrites()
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
                flowTimeouts = writeTimeouts.get(),
            )
        writeControl(
            SpikeControl.bulkReport(
                SpikeControlOp.BULK_DONE_UP,
                outcome.length,
                outcome.packets,
                outcome.elapsedMs.toLong(),
                SpikeSupport.sha256(payload),
            ),
        )
        return outcome
    }

    /** Disconnects and releases the GATT client. */
    fun close() {
        try {
            gatt?.disconnect()
            gatt?.close()
        } catch (_: RuntimeException) {
            // The adapter may already be off.
        }
        gatt = null
        connectedState = false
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
            flowTimeouts = writeTimeouts.get(),
            aborted = reason,
        )

    private fun writeDescriptor(
        connection: BluetoothGatt,
        characteristic: BluetoothGattCharacteristic,
        value: ByteArray,
    ): Boolean {
        val descriptor = characteristic.getDescriptor(SpikeProtocol.CCCD) ?: return false
        val latch = CountDownLatch(1)
        descriptorWriteStatus = BluetoothGatt.GATT_FAILURE
        descriptorWriteLatch = latch
        return try {
            val started =
                if (android.os.Build.VERSION.SDK_INT >= 33) {
                    connection.writeDescriptor(descriptor, value) ==
                        android.bluetooth.BluetoothStatusCodes.SUCCESS
                } else {
                    descriptor.value = value
                    connection.writeDescriptor(descriptor)
                }
            started &&
                latch.await(5, TimeUnit.SECONDS) &&
                descriptorWriteStatus == BluetoothGatt.GATT_SUCCESS
        } finally {
            descriptorWriteLatch = null
        }
    }

    private fun writeFragment(
        connection: BluetoothGatt,
        characteristic: BluetoothGattCharacteristic,
        fragment: ByteArray,
    ): Boolean {
        acquirePermit()
        var written = false
        repeat(3) {
            if (written) {
                return@repeat
            }
            written =
                if (android.os.Build.VERSION.SDK_INT >= 33) {
                    connection.writeCharacteristic(
                        characteristic,
                        fragment,
                        BluetoothGattCharacteristic.WRITE_TYPE_NO_RESPONSE,
                    ) == android.bluetooth.BluetoothStatusCodes.SUCCESS
                } else {
                    characteristic.writeType = BluetoothGattCharacteristic.WRITE_TYPE_NO_RESPONSE
                    characteristic.value = fragment
                    connection.writeCharacteristic(characteristic)
                }
            if (!written) {
                Thread.sleep(2)
            }
        }
        if (!written) {
            releasePermit()
        }
        return written
    }

    private fun acquirePermit() {
        if (!callbacksReliable) {
            Thread.sleep(PACE_MS)
            return
        }
        if (writePermits.tryAcquire(WRITE_TIMEOUT_MS, TimeUnit.MILLISECONDS)) {
            consecutiveTimeouts = 0
            return
        }
        writeTimeouts.incrementAndGet()
        consecutiveTimeouts++
        if (consecutiveTimeouts >= 3) {
            callbacksReliable = false
            SpikeReport.note("central: write callbacks stopped, pacing the link instead of credits")
        }
    }

    private fun releasePermit() {
        writePermits.release()
    }

    private fun drainWrites() {
        if (!callbacksReliable) {
            Thread.sleep(PACE_MS)
            return
        }
        if (writePermits.tryAcquire(WRITE_PERMITS, WRITE_TIMEOUT_MS, TimeUnit.MILLISECONDS)) {
            writePermits.release(WRITE_PERMITS)
        } else {
            writeTimeouts.incrementAndGet()
        }
    }

    private val callback =
        object : BluetoothGattCallback() {
            override fun onConnectionStateChange(
                connection: BluetoothGatt,
                status: Int,
                newState: Int,
            ) {
                if (newState == BluetoothProfile.STATE_CONNECTED) {
                    connectedState = true
                    connected.countDown()
                } else if (newState == BluetoothProfile.STATE_DISCONNECTED) {
                    connectedState = false
                }
            }

            override fun onServicesDiscovered(
                connection: BluetoothGatt,
                status: Int,
            ) {
                if (status == BluetoothGatt.GATT_SUCCESS) {
                    servicesDiscovered.countDown()
                }
            }

            override fun onMtuChanged(
                connection: BluetoothGatt,
                mtu: Int,
                status: Int,
            ) {
                if (status == BluetoothGatt.GATT_SUCCESS) {
                    mtuBytes = mtu
                    reassembler = SpikeReassembler(attPayloadBytes())
                    mtuNegotiated.countDown()
                }
            }

            override fun onDescriptorWrite(
                connection: BluetoothGatt,
                descriptor: BluetoothGattDescriptor,
                status: Int,
            ) {
                descriptorWriteStatus = status
                descriptorWriteLatch?.countDown()
                if (status != BluetoothGatt.GATT_SUCCESS) {
                    SpikeReport.note("central: descriptor ${descriptor.uuid} write failed with $status")
                }
            }

            override fun onCharacteristicWrite(
                connection: BluetoothGatt,
                characteristic: BluetoothGattCharacteristic,
                status: Int,
            ) {
                if (characteristic.uuid == SpikeProtocol.CONTROL) {
                    controlWriteLatch?.countDown()
                    return
                }
                releasePermit()
            }

            @Deprecated("Deprecated in Java")
            override fun onCharacteristicChanged(
                connection: BluetoothGatt,
                characteristic: BluetoothGattCharacteristic,
            ) {
                acceptNotification(characteristic.uuid, characteristic.value ?: return)
            }

            override fun onCharacteristicChanged(
                connection: BluetoothGatt,
                characteristic: BluetoothGattCharacteristic,
                value: ByteArray,
            ) {
                acceptNotification(characteristic.uuid, value)
            }
        }

    private fun acceptNotification(
        uuid: java.util.UUID,
        value: ByteArray,
    ) {
        if (uuid == SpikeProtocol.CONTROL) {
            if (value.isNotEmpty() && value[0].toInt() and 0xFF == SpikeControlOp.BULK_DONE) {
                runCatching { SpikeProtocol.bulkReport(value) }.onSuccess { bulkReport = it }
            }
            indicationReceived.countDown()
            return
        }
        if (uuid != SpikeProtocol.DOWNLINK) {
            return
        }
        fragmentsReceived.incrementAndGet()
        bytesReceived.addAndGet(value.size.toLong())
        val fragment =
            try {
                SpikeProtocol.parse(value, attPayloadBytes())
            } catch (error: SpikeProtocolException) {
                SpikeReport.note("central: rejected fragment: ${error.message}")
                return
            }
        val datagram =
            try {
                reassembler.push(fragment)
            } catch (error: SpikeProtocolException) {
                SpikeReport.note("central: reassembly error: ${error.message}")
                return
            } ?: return
        synchronized(downlinkDigestLock) {
            downlinkDigest.update(datagram)
        }
        synchronized(receiveLock) {
            if (receivedDatagrams.size >= RECEIVE_QUEUE_DATAGRAMS) {
                receivedDatagrams.removeFirst()
                droppedDatagrams++
            }
            receivedDatagrams.addLast(datagram)
        }
    }

    /** Waits for the indication of the peripheral after a control write. */
    fun awaitIndication(timeoutMs: Long = 10_000): Boolean = indicationReceived.await(timeoutMs, TimeUnit.MILLISECONDS)
}
