package app.unison.bluetooth

import android.annotation.SuppressLint
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCallback
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattDescriptor
import android.bluetooth.BluetoothProfile
import android.bluetooth.BluetoothStatusCodes
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanResult
import android.os.Build
import android.os.Handler
import android.util.Log
import java.util.concurrent.ConcurrentHashMap

/** Reports of the central role to the backend. All calls run on the Bluetooth thread. */
interface CentralSink {
    /** Reports a peer found by a discovery burst. */
    fun candidate(
        scanId: String,
        candidateId: String,
        metadata: ByteArray,
    )

    /** Delivers one fragment the peer notified. */
    fun fragment(
        linkId: String,
        data: ByteArray,
    )

    /** Completes one send. */
    fun sent(
        linkId: String,
        seq: Long,
        ok: Boolean,
    )

    /** Completes an outgoing connect. */
    fun connectResult(
        linkId: String,
        ok: Boolean,
        mtu: Int,
        failure: BluetoothFailure,
        detail: String,
    )

    /** Reports a link that ended after it was ready. */
    fun closed(linkId: String)

    /** Reports a session the central cannot serve. */
    fun failed(detail: String)
}

/**
 * GATT central of the Bluetooth bearer.
 *
 * Discovery reads the metadata characteristic over a short connection and
 * reports a candidate. An outgoing link keeps its connection, subscribes to the
 * downlink and control characteristics, requests the MTU and reports the
 * negotiated payload over the control characteristic before the core may send
 * fragments. Every GATT step is asynchronous and bounded by a timeout. The
 * backend reports the permission state before it touches the radio, so these
 * calls assume the nearby device permission.
 */
@SuppressLint("MissingPermission")
class BluetoothGattClient(
    private val radio: BluetoothRadio,
    private val links: BluetoothLinks,
    private val sink: CentralSink,
    private val handler: Handler,
) {
    private enum class Step { CONNECTING, DISCOVERING, SUBSCRIBE_DOWNLINK, SUBSCRIBE_CONTROL, MTU, REPORT_MTU, READY, DONE }

    private val candidates = CandidateRegistry<BluetoothDevice>(CANDIDATE_CAPACITY, CANDIDATE_TTL_MS)
    private val probes = HashMap<String, Probe>()
    private val scans = HashMap<String, ScanCallback>()
    private val centrals = HashMap<String, CentralLink>()
    private val probedAt = HashMap<String, Long>()
    private val probedMetadata = HashMap<String, ByteArray>()
    private val probeStarts = RateWindow(PROBE_WINDOW_MS, PROBE_LIMIT)
    private var sessionActive = false

    /** Starts the role for one radio session. */
    fun start() {
        sessionActive = true
    }

    /** Stops scanning, probing and every link. */
    fun stop() {
        sessionActive = false
        for (scanId in scans.keys.toList()) {
            stopScan(scanId)
        }
        for (probe in probes.values.toList()) {
            probe.cancel()
        }
        probes.clear()
        for (link in centrals.values.toList()) {
            link.close()
        }
        centrals.clear()
        candidates.clear()
        probedAt.clear()
        probedMetadata.clear()
    }

    /** Starts or stops one discovery burst. */
    fun scan(
        scanId: String,
        active: Boolean,
    ) {
        if (!active) {
            stopScan(scanId)
            return
        }
        if (!sessionActive || scans.containsKey(scanId)) {
            return
        }
        val seen = ConcurrentHashMap.newKeySet<String>()
        lateinit var callback: ScanCallback
        callback =
            object : ScanCallback() {
                override fun onScanResult(
                    callbackType: Int,
                    result: ScanResult,
                ) {
                    if (!seen.add(result.device.address)) {
                        return
                    }
                    handler.post { handleResult(scanId, callback, result) }
                }

                override fun onScanFailed(errorCode: Int) {
                    handler.post { handleScanFailure(scanId, callback, errorCode) }
                }
            }
        scans[scanId] = callback
        BluetoothMetrics.scanBurstStarted()
        if (!radio.startScan(callback)) {
            scans.remove(scanId)
            BluetoothMetrics.scanBurstFailed()
            sink.failed("the Bluetooth scanner did not start")
        }
    }

    /** Opens one outgoing link to a candidate. */
    fun connect(
        linkId: String,
        candidateId: String,
    ) {
        if (!sessionActive) {
            sink.connectResult(linkId, false, 0, BluetoothFailure.FAILED, "there is no radio session")
            return
        }
        if (centrals.containsKey(linkId)) {
            sink.connectResult(linkId, false, 0, BluetoothFailure.BUSY, "the link is already open")
            return
        }
        val device = candidates.find(candidateId)
        if (device == null) {
            sink.connectResult(linkId, false, 0, BluetoothFailure.UNSPECIFIED, "the candidate is gone")
            return
        }
        val link = CentralLink(linkId, device)
        centrals[linkId] = link
        link.start()
    }

    /** Queues one fragment for the peer of the link. False means the link is busy. */
    fun send(
        linkId: String,
        seq: Long,
        data: ByteArray,
    ): Boolean = centrals[linkId]?.send(seq, data) ?: false

    /** Releases the link the core asked to close. */
    fun close(linkId: String) {
        val link = centrals.remove(linkId) ?: return
        link.close()
    }

    /** Starts service discovery, false when the permission was revoked or the stack refused it. */
    private fun discoverServices(gatt: BluetoothGatt): Boolean =
        try {
            gatt.discoverServices()
        } catch (e: SecurityException) {
            Log.w(TAG, "the service discovery failed: ${e.message}")
            false
        }

    /** Enables or disables notifications of a characteristic, false when the permission was revoked. */
    private fun setCharacteristicNotification(
        gatt: BluetoothGatt,
        characteristic: BluetoothGattCharacteristic,
        enabled: Boolean,
    ): Boolean =
        try {
            gatt.setCharacteristicNotification(characteristic, enabled)
        } catch (e: SecurityException) {
            Log.w(TAG, "the notification subscription failed: ${e.message}")
            false
        }

    private fun stopScan(scanId: String) {
        val callback = scans.remove(scanId) ?: return
        BluetoothMetrics.scanBurstFinished()
        radio.stopScan(callback)
    }

    private fun handleScanFailure(
        scanId: String,
        callback: ScanCallback,
        errorCode: Int,
    ) {
        if (scans[scanId] !== callback) {
            return
        }
        BluetoothMetrics.scanBurstFailed()
        Log.w(TAG, "the scan failed with $errorCode")
        for (scanId in scans.keys.toList()) {
            stopScan(scanId)
        }
        if (sessionActive) {
            sink.failed("the Bluetooth scanner stopped")
        }
    }

    private fun handleResult(
        scanId: String,
        callback: ScanCallback,
        result: ScanResult,
    ) {
        if (!sessionActive || scans[scanId] !== callback) {
            return
        }
        val device = result.device
        val address = device.address
        if (probes.containsKey(address)) {
            return
        }
        if (!probeAllowed(address)) {
            val cached = probedMetadata[address] ?: return
            val id = candidates.put(address, device)
            sink.candidate(scanId, id, cached.copyOf())
            return
        }
        if (!probeStarts.allow()) {
            BluetoothMetrics.probeRateLimited()
            return
        }
        BluetoothMetrics.probeStarted()
        probedAt[address] = monotonicMillis()
        trimProbed()
        val probe = Probe(scanId, device)
        probes[address] = probe
        probe.start()
    }

    private fun probeAllowed(address: String): Boolean {
        val last = probedAt[address] ?: return true
        return monotonicMillis() - last >= PROBE_TTL_MS
    }

    private fun trimProbed() {
        if (probedAt.size <= PROBED_CAPACITY) {
            return
        }
        val cutoff = monotonicMillis() - PROBE_TTL_MS
        probedAt.entries.removeAll { it.value < cutoff }
        probedMetadata.keys.retainAll(probedAt.keys)
        while (probedAt.size > PROBED_CAPACITY) {
            val oldest = probedAt.entries.minByOrNull { it.value } ?: return
            probedAt.remove(oldest.key)
            probedMetadata.remove(oldest.key)
        }
    }

    /** Reads the metadata of one peer over a short connection. */
    private inner class Probe(
        private val scanId: String,
        private val device: BluetoothDevice,
    ) {
        private var gatt: BluetoothGatt? = null
        private var done = false
        private var metadata: ByteArray? = null

        private val timeout = Runnable { finish() }

        fun start() {
            handler.postDelayed(timeout, PROBE_TIMEOUT_MS)
            val opened = radio.connectGatt(device, callback)
            if (opened == null) {
                finish()
                return
            }
            gatt = opened
        }

        fun cancel() {
            finish()
        }

        private fun finish() {
            if (done) {
                return
            }
            done = true
            handler.removeCallbacks(timeout)
            probes.remove(device.address)
            release()
            val value = metadata
            if (value != null && sessionActive) {
                BluetoothMetrics.probeSucceeded()
                probedMetadata[device.address] = value.copyOf()
                val id = candidates.put(device.address, device)
                sink.candidate(scanId, id, value)
            }
        }

        private fun release() {
            val opened = gatt ?: return
            gatt = null
            runCatching { opened.disconnect() }
            runCatching { opened.close() }
        }

        private fun active(callbackGatt: BluetoothGatt): Boolean = !done && gatt === callbackGatt

        private val callback =
            object : BluetoothGattCallback() {
                override fun onConnectionStateChange(
                    gatt: BluetoothGatt,
                    status: Int,
                    newState: Int,
                ) {
                    if (!active(gatt)) {
                        return
                    }
                    if (status != BluetoothGatt.GATT_SUCCESS || newState == BluetoothProfile.STATE_DISCONNECTED) {
                        finish()
                        return
                    }
                    if (newState != BluetoothProfile.STATE_CONNECTED) {
                        return
                    }
                    if (!discoverServices(gatt)) {
                        finish()
                    }
                }

                override fun onServicesDiscovered(
                    gatt: BluetoothGatt,
                    status: Int,
                ) {
                    if (!active(gatt)) {
                        return
                    }
                    val characteristic =
                        if (status == BluetoothGatt.GATT_SUCCESS) {
                            gatt.getService(BluetoothUuids.SERVICE)?.getCharacteristic(BluetoothUuids.METADATA)
                        } else {
                            null
                        }
                    if (characteristic == null || !read(gatt, characteristic)) {
                        finish()
                    }
                }

                override fun onCharacteristicRead(
                    gatt: BluetoothGatt,
                    characteristic: BluetoothGattCharacteristic,
                    value: ByteArray,
                    status: Int,
                ) {
                    if (!active(gatt)) {
                        return
                    }
                    if (status == BluetoothGatt.GATT_SUCCESS) {
                        metadata = value.copyOf()
                    }
                    finish()
                }

                @Deprecated("Deprecated in Java")
                override fun onCharacteristicRead(
                    gatt: BluetoothGatt,
                    characteristic: BluetoothGattCharacteristic,
                    status: Int,
                ) {
                    if (!active(gatt)) {
                        return
                    }
                    if (status == BluetoothGatt.GATT_SUCCESS) {
                        metadata = characteristic.value?.copyOf()
                    }
                    finish()
                }
            }

        private fun read(
            gatt: BluetoothGatt,
            characteristic: BluetoothGattCharacteristic,
        ): Boolean =
            try {
                gatt.readCharacteristic(characteristic)
            } catch (e: SecurityException) {
                Log.w(TAG, "the metadata read failed: ${e.message}")
                false
            }
    }

    /** One outgoing link. Its GATT steps run in order on the Bluetooth thread. */
    private inner class CentralLink(
        override val id: String,
        private val device: BluetoothDevice,
    ) : GattLink {
        private var gatt: BluetoothGatt? = null
        private var step = Step.CONNECTING
        private var payload = BluetoothAtt.DEFAULT_PAYLOAD
        private var uplink: BluetoothGattCharacteristic? = null
        private var downlink: BluetoothGattCharacteristic? = null
        private var control: BluetoothGattCharacteristic? = null

        private val pump =
            SendPump(
                window = SEND_WINDOW,
                capacity = SEND_CAPACITY,
                sender = { data -> writeFragment(data) },
                complete = { seq, ok -> sink.sent(id, seq, ok) },
                maxAttempts = ATTEMPTS,
                scheduleRetry = { task -> handler.postDelayed(task, RETRY_PAUSE_MS) },
            )

        private val deadline = Runnable { fail(BluetoothFailure.TIMEOUT, "the link did not open in time") }

        fun start() {
            handler.postDelayed(deadline, CONNECT_TIMEOUT_MS)
            val opened = radio.connectGatt(device, callback)
            if (opened == null) {
                fail(BluetoothFailure.FAILED, "the GATT connection did not open")
                return
            }
            gatt = opened
        }

        override fun send(
            seq: Long,
            data: ByteArray,
        ): Boolean {
            if (step != Step.READY || data.isEmpty() || data.size > payload) {
                return false
            }
            return pump.submit(seq, data)
        }

        override fun close() {
            if (step == Step.DONE) {
                return
            }
            step = Step.DONE
            handler.removeCallbacks(deadline)
            pump.failAll()
            links.detach(id)
            release()
        }

        private fun fail(
            failure: BluetoothFailure,
            detail: String,
        ) {
            if (step == Step.DONE) {
                return
            }
            val wasReady = step == Step.READY
            step = Step.DONE
            handler.removeCallbacks(deadline)
            pump.failAll()
            links.detach(id)
            centrals.remove(id)
            release()
            if (wasReady) {
                sink.closed(id)
            } else {
                sink.connectResult(id, false, 0, failure, detail)
            }
        }

        private fun release() {
            val opened = gatt ?: return
            gatt = null
            runCatching { opened.disconnect() }
            runCatching { opened.close() }
        }

        private fun stepTimeout() {
            handler.removeCallbacks(deadline)
            handler.postDelayed(deadline, STEP_TIMEOUT_MS)
        }

        private fun servesBearer(service: android.bluetooth.BluetoothGattService?): Boolean =
            service?.getCharacteristic(BluetoothUuids.DOWNLINK) != null &&
                service.getCharacteristic(BluetoothUuids.UPLINK) != null &&
                service.getCharacteristic(BluetoothUuids.CONTROL) != null

        private fun subscribeDownlink(gatt: BluetoothGatt) {
            val characteristic = downlink ?: return
            step = Step.SUBSCRIBE_DOWNLINK
            stepTimeout()
            if (!setCharacteristicNotification(gatt, characteristic, true) ||
                !writeDescriptor(gatt, characteristic, BluetoothGattDescriptor.ENABLE_NOTIFICATION_VALUE)
            ) {
                fail(BluetoothFailure.FAILED, "the downlink subscription failed")
            }
        }

        private fun subscribeControl(gatt: BluetoothGatt) {
            val characteristic = control ?: return
            step = Step.SUBSCRIBE_CONTROL
            stepTimeout()
            if (!setCharacteristicNotification(gatt, characteristic, true) ||
                !writeDescriptor(gatt, characteristic, BluetoothGattDescriptor.ENABLE_INDICATION_VALUE)
            ) {
                fail(BluetoothFailure.FAILED, "the control subscription failed")
            }
        }

        private fun requestMtu(gatt: BluetoothGatt) {
            step = Step.MTU
            stepTimeout()
            try {
                if (!gatt.requestMtu(BluetoothAtt.REQUEST_MTU)) {
                    payload = BluetoothAtt.DEFAULT_PAYLOAD
                    reportMtu(gatt)
                }
            } catch (e: SecurityException) {
                Log.w(TAG, "the MTU request failed: ${e.message}")
                fail(BluetoothFailure.FAILED, "the MTU request failed")
            }
        }

        private fun reportMtu(gatt: BluetoothGatt) {
            step = Step.REPORT_MTU
            stepTimeout()
            val characteristic = control ?: return
            if (!write(characteristic, BluetoothControl.mtuReport(payload), BluetoothGattCharacteristic.WRITE_TYPE_DEFAULT, gatt)) {
                fail(BluetoothFailure.FAILED, "the MTU report failed")
            }
        }

        private fun becomeReady() {
            step = Step.READY
            handler.removeCallbacks(deadline)
            links.attach(this)
            sink.connectResult(id, true, payload, BluetoothFailure.UNSPECIFIED, "")
        }

        private fun writeFragment(data: ByteArray): Boolean {
            val gatt = gatt ?: return false
            val characteristic = uplink ?: return false
            return write(characteristic, data, BluetoothGattCharacteristic.WRITE_TYPE_NO_RESPONSE, gatt)
        }

        private fun write(
            characteristic: BluetoothGattCharacteristic,
            value: ByteArray,
            writeType: Int,
            gatt: BluetoothGatt,
        ): Boolean =
            try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    gatt.writeCharacteristic(characteristic, value, writeType) == BluetoothStatusCodes.SUCCESS
                } else {
                    characteristic.writeType = writeType
                    characteristic.value = value
                    gatt.writeCharacteristic(characteristic)
                }
            } catch (e: SecurityException) {
                Log.w(TAG, "the write failed: ${e.message}")
                false
            }

        private fun writeDescriptor(
            gatt: BluetoothGatt,
            characteristic: BluetoothGattCharacteristic,
            value: ByteArray,
        ): Boolean {
            val descriptor =
                try {
                    characteristic.getDescriptor(BluetoothUuids.CCCD)
                } catch (e: SecurityException) {
                    Log.w(TAG, "the descriptor is not readable: ${e.message}")
                    null
                } ?: return false
            return try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    gatt.writeDescriptor(descriptor, value) == BluetoothStatusCodes.SUCCESS
                } else {
                    descriptor.value = value
                    gatt.writeDescriptor(descriptor)
                }
            } catch (e: SecurityException) {
                Log.w(TAG, "the descriptor write failed: ${e.message}")
                false
            }
        }

        private val callback =
            object : BluetoothGattCallback() {
                override fun onConnectionStateChange(
                    gatt: BluetoothGatt,
                    status: Int,
                    newState: Int,
                ) {
                    if (this@CentralLink.gatt !== gatt || step == Step.DONE) {
                        return
                    }
                    if (status != BluetoothGatt.GATT_SUCCESS || newState == BluetoothProfile.STATE_DISCONNECTED) {
                        fail(BluetoothFailure.LINK_LOST, "the peer disconnected")
                        return
                    }
                    if (newState != BluetoothProfile.STATE_CONNECTED || step != Step.CONNECTING) {
                        return
                    }
                    step = Step.DISCOVERING
                    stepTimeout()
                    if (!discoverServices(gatt)) {
                        fail(BluetoothFailure.FAILED, "the service discovery failed")
                    }
                }

                override fun onServicesDiscovered(
                    gatt: BluetoothGatt,
                    status: Int,
                ) {
                    if (step != Step.DISCOVERING) {
                        return
                    }
                    val service = if (status == BluetoothGatt.GATT_SUCCESS) gatt.getService(BluetoothUuids.SERVICE) else null
                    if (!servesBearer(service)) {
                        fail(BluetoothFailure.UNSUPPORTED, "the peer does not serve the Bluetooth service")
                        return
                    }
                    val down = service?.getCharacteristic(BluetoothUuids.DOWNLINK) ?: return
                    val up = service?.getCharacteristic(BluetoothUuids.UPLINK) ?: return
                    downlink = down
                    uplink = up
                    control = service?.getCharacteristic(BluetoothUuids.CONTROL)
                    subscribeDownlink(gatt)
                }

                override fun onDescriptorWrite(
                    gatt: BluetoothGatt,
                    descriptor: BluetoothGattDescriptor,
                    status: Int,
                ) {
                    if (status != BluetoothGatt.GATT_SUCCESS) {
                        fail(BluetoothFailure.FAILED, "the subscription was rejected")
                        return
                    }
                    when (step) {
                        Step.SUBSCRIBE_DOWNLINK -> subscribeControl(gatt)
                        Step.SUBSCRIBE_CONTROL -> requestMtu(gatt)
                        else -> Unit
                    }
                }

                override fun onMtuChanged(
                    gatt: BluetoothGatt,
                    mtu: Int,
                    status: Int,
                ) {
                    if (step != Step.MTU) {
                        return
                    }
                    payload = if (status == BluetoothGatt.GATT_SUCCESS) BluetoothAtt.payloadOf(mtu) else BluetoothAtt.DEFAULT_PAYLOAD
                    reportMtu(gatt)
                }

                override fun onCharacteristicWrite(
                    gatt: BluetoothGatt,
                    characteristic: BluetoothGattCharacteristic,
                    status: Int,
                ) {
                    val ok = status == BluetoothGatt.GATT_SUCCESS
                    if (characteristic.uuid == BluetoothUuids.CONTROL && step == Step.REPORT_MTU) {
                        if (ok) {
                            becomeReady()
                        } else {
                            fail(BluetoothFailure.FAILED, "the MTU report was rejected")
                        }
                        return
                    }
                    pump.onSent(ok)
                }

                override fun onCharacteristicChanged(
                    gatt: BluetoothGatt,
                    characteristic: BluetoothGattCharacteristic,
                    value: ByteArray,
                ) {
                    acceptNotification(characteristic, value)
                }

                @Deprecated("Deprecated in Java")
                override fun onCharacteristicChanged(
                    gatt: BluetoothGatt,
                    characteristic: BluetoothGattCharacteristic,
                ) {
                    acceptNotification(characteristic, characteristic.value ?: return)
                }
            }

        private fun acceptNotification(
            characteristic: BluetoothGattCharacteristic,
            value: ByteArray,
        ) {
            if (characteristic.uuid != BluetoothUuids.DOWNLINK || step != Step.READY) {
                return
            }
            if (value.isEmpty() || value.size > payload) {
                return
            }
            sink.fragment(id, value)
        }
    }

    private companion object {
        const val TAG = "BluetoothClient"
        const val CONNECT_TIMEOUT_MS = 20_000L
        const val STEP_TIMEOUT_MS = 8_000L
        const val PROBE_TIMEOUT_MS = 10_000L
        const val PROBE_TTL_MS = 10_000L
        const val PROBE_WINDOW_MS = 10_000L
        const val PROBE_LIMIT = 4
        const val PROBED_CAPACITY = 64
        const val CANDIDATE_CAPACITY = 32
        const val CANDIDATE_TTL_MS = 600_000L
        const val SEND_WINDOW = 2
        const val SEND_CAPACITY = 8
        const val ATTEMPTS = 3
        const val RETRY_PAUSE_MS = 2L
    }
}
