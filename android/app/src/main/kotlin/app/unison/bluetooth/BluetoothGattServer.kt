package app.unison.bluetooth

import android.annotation.SuppressLint
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCharacteristic
import android.bluetooth.BluetoothGattDescriptor
import android.bluetooth.BluetoothGattServer
import android.bluetooth.BluetoothGattServerCallback
import android.bluetooth.BluetoothGattService
import android.bluetooth.BluetoothProfile
import android.bluetooth.BluetoothStatusCodes
import android.bluetooth.le.AdvertiseCallback
import android.bluetooth.le.AdvertiseSettings
import android.os.Build
import android.os.Handler
import android.util.Log
import java.util.ArrayDeque

/** Reports of the peripheral role to the backend. All calls run on the Bluetooth thread. */
interface PeripheralSink {
    /** Registers an incoming link and returns the core link ID, or null when the core refuses it. */
    fun incoming(
        peer: String,
        mtu: Int,
    ): String?

    /** Delivers one fragment the peer wrote. */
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

    /** Reports a link the peer closed. */
    fun closed(linkId: String)

    /** Reports a session the peripheral cannot serve. */
    fun failed(detail: String)
}

/**
 * GATT peripheral of the Bluetooth bearer.
 *
 * It owns the service, the advertising cycle and the notification window. A
 * connection becomes a link when the peer sends its first fragment, which
 * happens after the MTU report the central writes, so the link starts with the
 * payload the peer reported. Advertising restarts after every disconnect,
 * because a connectable legacy advertisement stops when a central connects.
 * The backend reports the permission state before it touches the radio, so
 * these calls assume the nearby device permission.
 */
@SuppressLint("MissingPermission")
class BluetoothGattServer(
    private val radio: BluetoothRadio,
    private val links: BluetoothLinks,
    private val sink: PeripheralSink,
    private val handler: Handler,
) {
    private enum class SentKind { FRAGMENT, METADATA }

    private inner class Connection(
        val device: BluetoothDevice,
        val peer: String,
    ) {
        var payload: Int = BluetoothAtt.DEFAULT_PAYLOAD
        var linkId: String? = null
        val sentKinds = ArrayDeque<SentKind>()
        val pump =
            SendPump(
                window = NOTIFY_WINDOW,
                capacity = SEND_CAPACITY,
                sender = { data -> notifyDownlink(this@Connection, data) },
                complete = { seq, ok -> completeSend(this@Connection, seq, ok) },
                maxAttempts = ATTEMPTS,
                scheduleRetry = { task -> handler.postDelayed(task, RETRY_PAUSE_MS) },
            )
    }

    @Volatile
    private var server: BluetoothGattServer? = null

    @Volatile
    private var metadata: ByteArray = ByteArray(0)

    private val connections = HashMap<String, Connection>()
    private val connectionsByLinkId = HashMap<String, Connection>()
    private val downlinkSubscribed = HashSet<String>()
    private val metadataSubscribed = HashSet<String>()
    private var sessionActive = false
    private var advertiseWanted = false
    private var advertising = false
    private var downlink: BluetoothGattCharacteristic? = null
    private var uplink: BluetoothGattCharacteristic? = null
    private var metadataCharacteristic: BluetoothGattCharacteristic? = null
    private var control: BluetoothGattCharacteristic? = null

    private val restartAdvertisingTask =
        Runnable {
            if (sessionActive && advertiseWanted) {
                radio.stopAdvertising(advertiseCallback)
                startAdvertising()
            }
        }

    private val advertiseCallback =
        object : AdvertiseCallback() {
            override fun onStartSuccess(settingsInEffect: AdvertiseSettings) {
                handler.post { advertising = true }
            }

            override fun onStartFailure(errorCode: Int) {
                handler.post { handleAdvertiseFailure(errorCode) }
            }
        }

    /** Opens the server and starts advertising when asked to. */
    fun start(
        record: ByteArray,
        advertise: Boolean,
    ) {
        stop()
        metadata = record.copyOf(minOf(record.size, BluetoothAtt.MAX_METADATA))
        sessionActive = true
        advertiseWanted = advertise
        val opened = radio.openGattServer(callback)
        if (opened == null) {
            sessionActive = false
            sink.failed("the GATT server did not open")
            return
        }
        server = opened
        val added =
            try {
                opened.addService(buildService())
            } catch (e: SecurityException) {
                Log.w(TAG, "the GATT service was not added: ${e.message}")
                false
            }
        if (!added) {
            stop()
            sink.failed("the GATT service was not added")
        }
    }

    /** Replaces the metadata a connected peer reads. */
    fun setMetadata(record: ByteArray) {
        val next = record.copyOf(minOf(record.size, BluetoothAtt.MAX_METADATA))
        if (metadata.contentEquals(next)) {
            return
        }
        metadata = next
        metadataCharacteristic?.value = metadata
        for (address in metadataSubscribed.toList()) {
            val connection = connections[address] ?: continue
            indicate(connection, metadata)
        }
    }

    /** Stops advertising and closes every connection and the server. */
    fun stop() {
        sessionActive = false
        advertiseWanted = false
        advertising = false
        handler.removeCallbacks(restartAdvertisingTask)
        radio.stopAdvertising(advertiseCallback)
        val open = connections.values.toList()
        connections.clear()
        connectionsByLinkId.clear()
        downlinkSubscribed.clear()
        metadataSubscribed.clear()
        for (connection in open) {
            runCatching { server?.cancelConnection(connection.device) }
            connection.linkId?.let(links::detach)
            connection.pump.failAll()
        }
        runCatching { server?.clearServices() }
        runCatching { server?.close() }
        server = null
        downlink = null
        uplink = null
        control = null
        metadataCharacteristic = null
    }

    /** Reports whether the peripheral advertises the service. */
    fun isAdvertising(): Boolean = advertising

    /** Queues one fragment for the peer of the link. False means the link is busy. */
    fun send(
        linkId: String,
        seq: Long,
        data: ByteArray,
    ): Boolean {
        val connection = connectionOf(linkId) ?: return false
        if (data.isEmpty() || data.size > connection.payload) {
            return false
        }
        return connection.pump.submit(seq, data)
    }

    /** Closes the link the core asked to close. */
    fun close(linkId: String) {
        val connection = connectionOf(linkId) ?: return
        drop(connection)
    }

    private fun connectionOf(linkId: String): Connection? = connectionsByLinkId[linkId]

    private fun drop(connection: Connection) {
        connections.remove(connection.device.address)
        connection.linkId?.let(connectionsByLinkId::remove)
        downlinkSubscribed.remove(connection.device.address)
        metadataSubscribed.remove(connection.device.address)
        runCatching { server?.cancelConnection(connection.device) }
        connection.linkId?.let(links::detach)
        connection.pump.failAll()
    }

    private fun completeSend(
        connection: Connection,
        seq: Long,
        ok: Boolean,
    ) {
        val linkId = connection.linkId ?: return
        sink.sent(linkId, seq, ok)
    }

    private fun buildService(): BluetoothGattService {
        val service = BluetoothGattService(BluetoothUuids.SERVICE, BluetoothGattService.SERVICE_TYPE_PRIMARY)
        val read =
            BluetoothGattCharacteristic(
                BluetoothUuids.METADATA,
                BluetoothGattCharacteristic.PROPERTY_READ or BluetoothGattCharacteristic.PROPERTY_INDICATE,
                BluetoothGattCharacteristic.PERMISSION_READ,
            )
        val write =
            BluetoothGattCharacteristic(
                BluetoothUuids.UPLINK,
                BluetoothGattCharacteristic.PROPERTY_WRITE_NO_RESPONSE,
                BluetoothGattCharacteristic.PERMISSION_WRITE,
            )
        val notify =
            BluetoothGattCharacteristic(
                BluetoothUuids.DOWNLINK,
                BluetoothGattCharacteristic.PROPERTY_NOTIFY,
                0,
            )
        val ctrl =
            BluetoothGattCharacteristic(
                BluetoothUuids.CONTROL,
                BluetoothGattCharacteristic.PROPERTY_WRITE or BluetoothGattCharacteristic.PROPERTY_INDICATE,
                BluetoothGattCharacteristic.PERMISSION_WRITE,
            )
        read.addDescriptor(cccd())
        notify.addDescriptor(cccd())
        ctrl.addDescriptor(cccd())
        read.value = metadata
        service.addCharacteristic(read)
        service.addCharacteristic(write)
        service.addCharacteristic(notify)
        service.addCharacteristic(ctrl)
        metadataCharacteristic = read
        uplink = write
        downlink = notify
        control = ctrl
        return service
    }

    private fun cccd(): BluetoothGattDescriptor =
        BluetoothGattDescriptor(
            BluetoothUuids.CCCD,
            BluetoothGattDescriptor.PERMISSION_READ or BluetoothGattDescriptor.PERMISSION_WRITE,
        ).also { it.value = BluetoothGattDescriptor.DISABLE_NOTIFICATION_VALUE }

    private fun startAdvertising() {
        if (!sessionActive || !advertiseWanted || server == null) {
            return
        }
        if (!radio.startAdvertising(advertiseCallback)) {
            sink.failed("Bluetooth advertising did not start")
        }
    }

    private fun handleAdvertiseFailure(errorCode: Int) {
        if (!sessionActive || !advertiseWanted) {
            return
        }
        if (errorCode == AdvertiseCallback.ADVERTISE_FAILED_ALREADY_STARTED) {
            advertising = true
            return
        }
        advertising = false
        Log.w(TAG, "advertising failed with $errorCode")
        sink.failed("Bluetooth advertising did not start")
    }

    private fun handleConnection(
        device: BluetoothDevice,
        newState: Int,
    ) {
        val address = device.address
        if (newState == BluetoothProfile.STATE_CONNECTED) {
            if (!sessionActive) {
                // A peer that connects while the session is ending owns no link.
                runCatching { server?.cancelConnection(device) }
                return
            }
            if (!connections.containsKey(address)) {
                connections[address] = Connection(device, links.peerLabel())
            }
            return
        }
        if (newState != BluetoothProfile.STATE_DISCONNECTED) {
            return
        }
        val connection = connections.remove(address) ?: return
        downlinkSubscribed.remove(address)
        metadataSubscribed.remove(address)
        connection.linkId?.let { linkId ->
            connectionsByLinkId.remove(linkId)
            links.detach(linkId)
            connection.pump.failAll()
            sink.closed(linkId)
        }
        restartAdvertising()
    }

    private fun restartAdvertising() {
        if (!sessionActive || !advertiseWanted) {
            return
        }
        handler.removeCallbacks(restartAdvertisingTask)
        handler.postDelayed(restartAdvertisingTask, RESTART_DELAY_MS)
    }

    private fun handleMtu(
        address: String,
        mtu: Int,
    ) {
        val connection = connections[address] ?: return
        if (connection.linkId == null) {
            connection.payload = BluetoothAtt.payloadOf(mtu)
        }
    }

    private fun handleSubscription(
        address: String,
        characteristic: java.util.UUID?,
        value: ByteArray,
    ) {
        val enabled = value.any { it.toInt() != 0 }
        when (characteristic) {
            BluetoothUuids.DOWNLINK -> if (enabled) downlinkSubscribed.add(address) else downlinkSubscribed.remove(address)
            BluetoothUuids.METADATA -> if (enabled) metadataSubscribed.add(address) else metadataSubscribed.remove(address)
            else -> return
        }
    }

    private fun handleWrite(
        address: String,
        characteristic: java.util.UUID?,
        value: ByteArray,
    ) {
        val connection = connections[address] ?: return
        when (characteristic) {
            BluetoothUuids.CONTROL -> {
                val reported = BluetoothControl.reportedPayload(value) ?: return
                if (connection.linkId == null) {
                    connection.payload = reported
                }
            }
            BluetoothUuids.UPLINK -> acceptFragment(connection, value)
            else -> return
        }
    }

    private fun acceptFragment(
        connection: Connection,
        value: ByteArray,
    ) {
        if (value.isEmpty() || value.size > connection.payload) {
            return
        }
        val address = connection.device.address
        var linkId = connection.linkId
        if (linkId == null) {
            linkId = sink.incoming(connection.peer, connection.payload) ?: run {
                drop(connection)
                return
            }
            connection.linkId = linkId
            connectionsByLinkId[linkId] = connection
            links.attach(peripheralLink(linkId))
        }
        sink.fragment(linkId, value)
    }

    private fun peripheralLink(linkId: String): GattLink =
        object : GattLink {
            override val id: String = linkId

            override fun send(
                seq: Long,
                data: ByteArray,
            ): Boolean = this@BluetoothGattServer.send(linkId, seq, data)

            override fun close() {
                this@BluetoothGattServer.close(linkId)
            }
        }

    private fun notifyDownlink(
        connection: Connection,
        data: ByteArray,
    ): Boolean {
        if (!downlinkSubscribed.contains(connection.device.address)) {
            return false
        }
        val characteristic = downlink ?: return false
        val server = server ?: return false
        val started =
            try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    server.notifyCharacteristicChanged(connection.device, characteristic, false, data) ==
                        BluetoothStatusCodes.SUCCESS
                } else {
                    characteristic.value = data
                    server.notifyCharacteristicChanged(connection.device, characteristic, false)
                }
            } catch (e: SecurityException) {
                Log.w(TAG, "the downlink notification failed: ${e.message}")
                false
            }
        if (started) {
            connection.sentKinds.addLast(SentKind.FRAGMENT)
            return true
        }
        return false
    }

    private fun indicate(
        connection: Connection,
        data: ByteArray,
    ) {
        val characteristic = metadataCharacteristic ?: return
        val server = server ?: return
        val started =
            try {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    server.notifyCharacteristicChanged(connection.device, characteristic, true, data) ==
                        BluetoothStatusCodes.SUCCESS
                } else {
                    characteristic.value = data
                    server.notifyCharacteristicChanged(connection.device, characteristic, true)
                }
            } catch (e: SecurityException) {
                Log.w(TAG, "the metadata indication failed: ${e.message}")
                false
            }
        if (started) {
            connection.sentKinds.addLast(SentKind.METADATA)
        }
    }

    private fun handleSent(
        address: String,
        status: Int,
    ) {
        val connection = connections[address] ?: return
        val kind = if (connection.sentKinds.isEmpty()) null else connection.sentKinds.removeFirst()
        when (kind) {
            SentKind.FRAGMENT -> connection.pump.onSent(status == BluetoothGatt.GATT_SUCCESS)
            SentKind.METADATA, null -> Unit
        }
    }

    private val callback =
        object : BluetoothGattServerCallback() {
            override fun onServiceAdded(
                status: Int,
                service: BluetoothGattService,
            ) {
                handler.post {
                    if (!sessionActive) {
                        return@post
                    }
                    if (status != BluetoothGatt.GATT_SUCCESS) {
                        Log.w(TAG, "the service was not added: $status")
                        sink.failed("the GATT service was not added")
                        return@post
                    }
                    if (advertiseWanted) {
                        startAdvertising()
                    }
                }
            }

            override fun onConnectionStateChange(
                device: BluetoothDevice,
                status: Int,
                newState: Int,
            ) {
                handler.post { handleConnection(device, newState) }
            }

            override fun onMtuChanged(
                device: BluetoothDevice,
                mtu: Int,
            ) {
                handler.post { handleMtu(device.address, mtu) }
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
                if (preparedWrite) {
                    return
                }
                val characteristic = descriptor.characteristic?.uuid
                val copied = value.copyOf()
                handler.post { handleSubscription(device.address, characteristic, copied) }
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
                val uuid = characteristic.uuid
                val copied = value.copyOf()
                handler.post { handleWrite(device.address, uuid, copied) }
            }

            override fun onCharacteristicReadRequest(
                device: BluetoothDevice,
                requestId: Int,
                offset: Int,
                characteristic: BluetoothGattCharacteristic,
            ) {
                val server = server
                if (server == null || characteristic.uuid != BluetoothUuids.METADATA) {
                    server?.sendResponse(device, requestId, BluetoothGatt.GATT_READ_NOT_PERMITTED, 0, null)
                    return
                }
                val record = metadata
                val slice = if (offset >= record.size) ByteArray(0) else record.copyOfRange(offset, record.size)
                server.sendResponse(device, requestId, BluetoothGatt.GATT_SUCCESS, offset, slice)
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
                handler.post { handleSent(device.address, status) }
            }
        }

    private companion object {
        const val TAG = "BluetoothServer"
        const val NOTIFY_WINDOW = 2
        const val SEND_CAPACITY = 8
        const val RESTART_DELAY_MS = 300L
        const val ATTEMPTS = 3
        const val RETRY_PAUSE_MS = 2L
    }
}
