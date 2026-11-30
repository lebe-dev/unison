package app.unison.bluetooth

import android.content.Context
import android.os.Build
import android.os.Handler
import android.os.HandlerThread
import android.util.Log
import app.unison.diagnostics.Journal
import app.unison.service.BluetoothCallbacks
import com.google.protobuf.ByteString
import unison.local.v1.Local
import app.unison.core.mobile.Mobile as CoreMobile
import unison.mobile.v1.Mobile as MobileProto

/**
 * Android BLE backend behind the core Bluetooth bridge.
 *
 * Every core callback is decoded and posted to one Bluetooth thread, so the
 * radio never runs on a Go or Binder thread. The backend reports the
 * permission and adapter state before a session, and it performs no radio work
 * until the core starts one, which the core does only when its Bluetooth
 * setting is on.
 */
class BluetoothPlatform(
    context: Context,
) : BluetoothCallbacks {
    private val thread = HandlerThread("unison-bluetooth")
    private val handler: Handler

    private val permissions = BluetoothPermission(Build.VERSION.SDK_INT, AndroidPermissionSource(context))
    private val radio: BluetoothRadio
    private val links = BluetoothLinks()
    private val server: BluetoothGattServer
    private val client: BluetoothGattClient

    private var started = false
    private var session = false

    init {
        thread.start()
        handler = Handler(thread.looper)
        radio = BluetoothRadio(context, permissions, handler, ::refreshState)
        server = BluetoothGattServer(radio, links, Peripheral(), handler)
        client = BluetoothGattClient(radio, links, Central(), handler)
    }

    /** Starts listening for adapter changes. */
    fun start() {
        if (started) {
            return
        }
        started = true
        post("start") {
            radio.register()
            reportState()
        }
    }

    /** Stops the session and the thread with the service. */
    fun stop() {
        if (!started) {
            return
        }
        started = false
        post("stop") {
            stopSession()
            radio.unregister()
            thread.quitSafely()
        }
    }

    /** Reads the permission and adapter state again and reports it to the core. */
    fun refreshState() {
        if (!started) {
            return
        }
        post("state") { reportState() }
    }

    /** Permissions the runtime flow has to request on this Android version. */
    fun requiredPermissions(): List<String> = permissions.required()

    /** Performs no radio work outside a core session. */
    override fun onStart(info: ByteArray) =
        post("start session") {
            val message = MobileProto.BluetoothStart.parseFrom(info)
            startSession(message.metadata.toByteArray(), message.advertise)
        }

    override fun onUpdateMetadata(info: ByteArray) =
        post("metadata") {
            if (!session) {
                return@post
            }
            val message = MobileProto.BluetoothMetadata.parseFrom(info)
            server.setMetadata(limit(message.metadata.toByteArray()))
        }

    override fun onScan(info: ByteArray) =
        post("scan") {
            if (!session) {
                return@post
            }
            val message = MobileProto.BluetoothScan.parseFrom(info)
            val scanId = limitID(message.scanId) ?: return@post
            client.scan(scanId, message.active)
        }

    override fun onConnect(info: ByteArray) =
        post("connect") {
            if (!session) {
                return@post
            }
            val message = MobileProto.BluetoothConnect.parseFrom(info)
            val linkId = limitID(message.linkId) ?: return@post
            val candidateId = limitID(message.candidateId) ?: return@post
            client.connect(linkId, candidateId)
        }

    override fun onSend(info: ByteArray) =
        post("send") {
            val message = MobileProto.BluetoothSend.parseFrom(info)
            val linkId = limitID(message.linkId) ?: return@post
            val data = message.data.toByteArray()
            val link = links.find(linkId)
            when {
                link == null -> {
                    BluetoothMetrics.fragmentDropped()
                    sendResult(linkId, message.seq, false, BluetoothFailure.LINK_LOST)
                }
                !link.send(message.seq, data) -> {
                    BluetoothMetrics.fragmentDropped()
                    sendResult(linkId, message.seq, false, BluetoothFailure.BUSY)
                }
                else -> BluetoothMetrics.fragmentSent()
            }
        }

    override fun onClose(info: ByteArray) =
        post("close") {
            val message = MobileProto.BluetoothClose.parseFrom(info)
            val linkId = limitID(message.linkId) ?: return@post
            if (links.find(linkId) != null) {
                BluetoothMetrics.linkClosed(BluetoothCloseReason.LOCAL)
            }
            client.close(linkId)
            server.close(linkId)
            links.detach(linkId)
        }

    override fun onStop(info: ByteArray) = post("stop session") { stopSession() }

    private fun startSession(
        metadata: ByteArray,
        advertise: Boolean,
    ) {
        if (!started) {
            return
        }
        stopSession()
        val status = radio.status()
        when {
            !status.supported -> {
                sessionFailed(BluetoothFailure.UNSUPPORTED, status.detail)
                return
            }
            status.permission != BluetoothPermissionState.GRANTED -> {
                sessionFailed(BluetoothFailure.PERMISSION, status.detail)
                return
            }
            status.adapter != AdapterState.ON -> {
                sessionFailed(BluetoothFailure.ADAPTER_OFF, status.detail)
                return
            }
        }
        session = true
        client.start()
        server.start(limit(metadata), advertise)
        BluetoothMetrics.sessionStarted()
        Journal.info("bluetooth session started", "advertise" to advertise)
    }

    private fun stopSession() {
        if (!session) {
            return
        }
        session = false
        repeat(links.size) { BluetoothMetrics.linkClosed(BluetoothCloseReason.SESSION_ENDED) }
        client.stop()
        server.stop()
        links.closeAll()
        BluetoothMetrics.sessionStopped()
        Journal.info("bluetooth session stopped")
        Journal.debug("bluetooth counters", "counters" to BluetoothMetrics.summary())
    }

    private fun reportState() {
        if (!started) {
            return
        }
        val status = radio.status()
        val message =
            MobileProto.BluetoothRadioState
                .newBuilder()
                .setSupported(status.supported)
                .setPermission(permissionValue(status.permission))
                .setAdapter(adapterValue(status.adapter))
                .setDetail(limitText(status.detail))
                .build()
        call { CoreMobile.bluetoothStateChanged(message.toByteArray()) }
    }

    private fun sendResult(
        linkId: String,
        seq: Long,
        ok: Boolean,
        failure: BluetoothFailure,
    ) {
        val message =
            MobileProto.BluetoothSendResult
                .newBuilder()
                .setLinkId(linkId)
                .setSeq(seq)
                .setOk(ok)
                .setError(errorValue(failure))
                .build()
        call { CoreMobile.bluetoothSendResult(message.toByteArray()) }
    }

    private fun sessionFailed(
        failure: BluetoothFailure,
        detail: String,
    ) {
        Log.w(TAG, "the Bluetooth session failed: ${detail.ifEmpty { failure.name }}")
        Journal.warn("bluetooth session failed", "reason" to failure.name)
        val message =
            MobileProto.BluetoothSessionFailed
                .newBuilder()
                .setError(errorValue(failure))
                .setDetail(limitText(detail))
                .build()
        call { CoreMobile.bluetoothSessionFailed(message.toByteArray()) }
    }

    /** Calls one Go entry point and keeps its failure away from the Bluetooth thread. */
    @Suppress("TooGenericExceptionCaught")
    private inline fun call(block: () -> Unit) {
        try {
            block()
        } catch (e: Exception) {
            Log.w(TAG, "the core call failed: ${e.message}")
        }
    }

    private inner class Peripheral : PeripheralSink {
        @Suppress("TooGenericExceptionCaught")
        override fun incoming(
            peer: String,
            mtu: Int,
        ): String? {
            if (!session) {
                return null
            }
            val message =
                MobileProto.BluetoothIncomingLink
                    .newBuilder()
                    .setPeer(limitText(peer))
                    .setMtu(BluetoothAtt.clampPayload(mtu))
                    .build()
            val id =
                try {
                    CoreMobile.bluetoothIncomingLink(message.toByteArray())
                } catch (e: Exception) {
                    Log.w(TAG, "registering the incoming link failed: ${e.message}")
                    null
                }
            val accepted = limitID(id)
            if (accepted != null) {
                val payload = BluetoothAtt.clampPayload(mtu)
                BluetoothMetrics.linkOpened()
                BluetoothMetrics.mtu(payload)
                Journal.debug(
                    "bluetooth link opened",
                    "mtu" to BluetoothMetrics.MTU_BUCKETS[BluetoothMetrics.mtuBucket(payload)],
                    "incoming" to true,
                )
            }
            return accepted
        }

        override fun fragment(
            linkId: String,
            data: ByteArray,
        ) {
            if (!session || data.isEmpty() || data.size > BluetoothAtt.PAYLOAD_MAX) {
                return
            }
            val message =
                MobileProto.BluetoothFragment
                    .newBuilder()
                    .setLinkId(linkId)
                    .setData(ByteString.copyFrom(data))
                    .build()
            call { CoreMobile.bluetoothFragment(message.toByteArray()) }
        }

        override fun sent(
            linkId: String,
            seq: Long,
            ok: Boolean,
        ) {
            if (!session) {
                return
            }
            sendResult(linkId, seq, ok, if (ok) BluetoothFailure.UNSPECIFIED else BluetoothFailure.LINK_LOST)
        }

        override fun closed(linkId: String) {
            if (!session) {
                return
            }
            linkClosed(linkId)
        }

        override fun failed(detail: String) {
            // The core ends a failed session itself; release the radio first so no
            // GATT resource outlives the report.
            stopSession()
            sessionFailed(BluetoothFailure.FAILED, detail)
        }
    }

    private inner class Central : CentralSink {
        override fun candidate(
            scanId: String,
            candidateId: String,
            metadata: ByteArray,
        ) {
            if (!session) {
                return
            }
            BluetoothMetrics.candidate()
            val message =
                MobileProto.BluetoothCandidate
                    .newBuilder()
                    .setScanId(scanId)
                    .setCandidateId(candidateId)
                    .setMetadata(ByteString.copyFrom(limit(metadata)))
                    .build()
            call { CoreMobile.bluetoothCandidateFound(message.toByteArray()) }
        }

        override fun fragment(
            linkId: String,
            data: ByteArray,
        ) {
            if (!session || data.isEmpty() || data.size > BluetoothAtt.PAYLOAD_MAX) {
                return
            }
            val message =
                MobileProto.BluetoothFragment
                    .newBuilder()
                    .setLinkId(linkId)
                    .setData(ByteString.copyFrom(data))
                    .build()
            call { CoreMobile.bluetoothFragment(message.toByteArray()) }
        }

        override fun sent(
            linkId: String,
            seq: Long,
            ok: Boolean,
        ) {
            if (!session) {
                return
            }
            sendResult(linkId, seq, ok, if (ok) BluetoothFailure.UNSPECIFIED else BluetoothFailure.LINK_LOST)
        }

        override fun connectResult(
            linkId: String,
            ok: Boolean,
            mtu: Int,
            failure: BluetoothFailure,
            detail: String,
        ) {
            if (!session) {
                return
            }
            val payload = if (ok) BluetoothAtt.clampPayload(mtu) else 0
            if (ok) {
                BluetoothMetrics.linkOpened()
                BluetoothMetrics.mtu(payload)
                Journal.debug(
                    "bluetooth link opened",
                    "mtu" to BluetoothMetrics.MTU_BUCKETS[BluetoothMetrics.mtuBucket(payload)],
                )
            } else {
                Journal.debug("bluetooth connect failed", "reason" to failure.name)
            }
            val message =
                MobileProto.BluetoothConnectResult
                    .newBuilder()
                    .setLinkId(linkId)
                    .setOk(ok)
                    .setMtu(payload)
                    .setError(errorValue(failure))
                    .setDetail(limitText(detail))
                    .build()
            call { CoreMobile.bluetoothConnectResult(message.toByteArray()) }
        }

        override fun closed(linkId: String) {
            if (!session) {
                return
            }
            linkClosed(linkId)
        }

        override fun failed(detail: String) {
            stopSession()
            sessionFailed(BluetoothFailure.FAILED, detail)
        }
    }

    private fun linkClosed(linkId: String) {
        BluetoothMetrics.linkClosed(BluetoothCloseReason.LINK_LOST)
        Journal.debug("bluetooth link closed", "reason" to BluetoothCloseReason.LINK_LOST.token)
        val message =
            MobileProto.BluetoothLinkClosed
                .newBuilder()
                .setLinkId(linkId)
                .setError(errorValue(BluetoothFailure.LINK_LOST))
                .build()
        call { CoreMobile.bluetoothLinkClosed(message.toByteArray()) }
    }

    @Suppress("TooGenericExceptionCaught")
    private fun post(
        what: String,
        block: () -> Unit,
    ) {
        try {
            handler.post {
                try {
                    block()
                } catch (e: Exception) {
                    Log.w(TAG, "the Bluetooth work failed at $what: ${e.message}")
                }
            }
        } catch (e: Exception) {
            Log.w(TAG, "the Bluetooth work was not queued at $what: ${e.message}")
        }
    }

    private companion object {
        const val TAG = "BluetoothPlatform"
        const val MAX_MESSAGE = 4096
        const val MAX_ID = 64
        const val MAX_DETAIL = 256

        fun permissionValue(state: BluetoothPermissionState): Local.BluetoothPermission =
            when (state) {
                BluetoothPermissionState.GRANTED -> Local.BluetoothPermission.BLUETOOTH_PERMISSION_GRANTED
                BluetoothPermissionState.DENIED -> Local.BluetoothPermission.BLUETOOTH_PERMISSION_DENIED
                BluetoothPermissionState.UNKNOWN -> Local.BluetoothPermission.BLUETOOTH_PERMISSION_UNSPECIFIED
            }

        fun adapterValue(state: AdapterState): Local.BluetoothAdapter =
            when (state) {
                AdapterState.ON -> Local.BluetoothAdapter.BLUETOOTH_ADAPTER_ON
                AdapterState.OFF -> Local.BluetoothAdapter.BLUETOOTH_ADAPTER_OFF
                AdapterState.UNKNOWN -> Local.BluetoothAdapter.BLUETOOTH_ADAPTER_UNSPECIFIED
            }

        fun errorValue(failure: BluetoothFailure): MobileProto.BluetoothError =
            when (failure) {
                BluetoothFailure.UNSUPPORTED -> MobileProto.BluetoothError.BLUETOOTH_ERROR_UNSUPPORTED
                BluetoothFailure.PERMISSION -> MobileProto.BluetoothError.BLUETOOTH_ERROR_PERMISSION
                BluetoothFailure.ADAPTER_OFF -> MobileProto.BluetoothError.BLUETOOTH_ERROR_ADAPTER_OFF
                BluetoothFailure.BUSY -> MobileProto.BluetoothError.BLUETOOTH_ERROR_BUSY
                BluetoothFailure.LINK_LOST -> MobileProto.BluetoothError.BLUETOOTH_ERROR_LINK_LOST
                BluetoothFailure.TIMEOUT -> MobileProto.BluetoothError.BLUETOOTH_ERROR_TIMEOUT
                BluetoothFailure.FAILED -> MobileProto.BluetoothError.BLUETOOTH_ERROR_FAILED
                BluetoothFailure.UNSPECIFIED -> MobileProto.BluetoothError.BLUETOOTH_ERROR_UNSPECIFIED
            }

        fun limitID(value: String?): String? {
            val id = value.orEmpty()
            return id.takeIf { it.isNotEmpty() && it.length <= MAX_ID }
        }

        fun limitText(value: String): String = if (value.length <= MAX_DETAIL) value else value.take(MAX_DETAIL)

        fun limit(metadata: ByteArray): ByteArray =
            if (metadata.size <= BluetoothAtt.MAX_METADATA) metadata else metadata.copyOf(BluetoothAtt.MAX_METADATA)
    }
}
