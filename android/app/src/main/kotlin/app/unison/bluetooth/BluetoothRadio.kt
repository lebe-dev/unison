package app.unison.bluetooth

import android.annotation.SuppressLint
import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothGatt
import android.bluetooth.BluetoothGattCallback
import android.bluetooth.BluetoothGattServer
import android.bluetooth.BluetoothGattServerCallback
import android.bluetooth.BluetoothManager
import android.bluetooth.le.AdvertiseCallback
import android.bluetooth.le.AdvertiseData
import android.bluetooth.le.AdvertiseSettings
import android.bluetooth.le.ScanCallback
import android.bluetooth.le.ScanFilter
import android.bluetooth.le.ScanSettings
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.os.Handler
import android.os.ParcelUuid
import android.util.Log
import androidx.core.content.ContextCompat

/** State of the local adapter. */
enum class AdapterState { UNKNOWN, OFF, ON }

/** State of the radio as the backend reports it. */
data class BluetoothStatus(
    val supported: Boolean,
    val permission: BluetoothPermissionState,
    val adapter: AdapterState,
    val detail: String,
) {
    companion object {
        /** Builds the state and its explanation from the raw platform facts. */
        fun of(
            bluetooth: Boolean,
            advertising: Boolean,
            permission: BluetoothPermissionState,
            adapter: AdapterState,
        ): BluetoothStatus {
            val supported = bluetooth && advertising
            val detail =
                when {
                    !bluetooth -> "Bluetooth Low Energy is not supported on this device"
                    !advertising -> "Bluetooth advertising is not supported on this device"
                    permission != BluetoothPermissionState.GRANTED -> "Bluetooth permission is not granted"
                    adapter == AdapterState.OFF -> "Bluetooth is turned off"
                    else -> ""
                }
            return BluetoothStatus(supported, permission, adapter, detail)
        }
    }
}

/** Reads the permissions of this application. */
class AndroidPermissionSource(
    private val context: Context,
) : PermissionSource {
    override fun granted(permission: String): Boolean =
        ContextCompat.checkSelfPermission(context, permission) == PackageManager.PERMISSION_GRANTED
}

/**
 * Adapter, scanner and advertiser of the Bluetooth backend. It reports the
 * adapter state and publishes the service UUID; links, GATT and metadata belong
 * to the roles. The backend reports the permission state before it touches the
 * radio, so these calls assume the nearby device permission.
 */
@SuppressLint("MissingPermission")
class BluetoothRadio(
    private val context: Context,
    private val permissions: BluetoothPermission,
    private val handler: Handler,
    private val onStateChanged: () -> Unit,
) {
    private val manager = context.getSystemService(BluetoothManager::class.java)
    private val adapter: BluetoothAdapter? = manager?.adapter
    private var registered = false

    private val receiver =
        object : BroadcastReceiver() {
            override fun onReceive(
                context: Context,
                intent: Intent,
            ) {
                if (intent.action == BluetoothAdapter.ACTION_STATE_CHANGED) {
                    onStateChanged()
                }
            }
        }

    /** Starts listening for adapter changes. */
    fun register() {
        if (registered) {
            return
        }
        val filter = IntentFilter(BluetoothAdapter.ACTION_STATE_CHANGED)
        try {
            ContextCompat.registerReceiver(context, receiver, filter, ContextCompat.RECEIVER_NOT_EXPORTED)
            registered = true
        } catch (e: SecurityException) {
            Log.w(TAG, "cannot listen for the adapter state: ${e.message}")
        }
    }

    /** Stops listening for adapter changes. */
    fun unregister() {
        if (!registered) {
            return
        }
        registered = false
        runCatching { context.unregisterReceiver(receiver) }
    }

    /** State of the radio and its explanation. */
    fun status(): BluetoothStatus {
        val permission = permissions.state()
        val adapter = adapter ?: return BluetoothStatus.of(false, false, permission, AdapterState.UNKNOWN)
        val bluetooth = context.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE)
        // Reading the advertising capabilities needs the nearby devices permission;
        // without it the permission itself is the reason the radio cannot run.
        val advertising =
            if (permission == BluetoothPermissionState.GRANTED) {
                try {
                    adapter.isMultipleAdvertisementSupported && adapter.bluetoothLeAdvertiser != null
                } catch (e: SecurityException) {
                    Log.w(TAG, "the advertising capabilities are not readable: ${e.message}")
                    false
                }
            } else {
                bluetooth
            }
        val enabled =
            try {
                adapter.isEnabled
            } catch (_: SecurityException) {
                false
            }
        val state = if (enabled) AdapterState.ON else AdapterState.OFF
        return BluetoothStatus.of(bluetooth, advertising, permission, state)
    }

    /** Starts one discovery burst for the service UUID. */
    fun startScan(callback: ScanCallback): Boolean {
        val filters =
            listOf(
                ScanFilter
                    .Builder()
                    .setServiceUuid(ParcelUuid(BluetoothUuids.SERVICE))
                    .build(),
            )
        val settings =
            ScanSettings
                .Builder()
                .setScanMode(ScanSettings.SCAN_MODE_LOW_LATENCY)
                .setCallbackType(ScanSettings.CALLBACK_TYPE_ALL_MATCHES)
                .build()
        return try {
            val scanner = adapter?.bluetoothLeScanner ?: return false
            scanner.startScan(filters, settings, callback)
            true
        } catch (e: SecurityException) {
            Log.w(TAG, "the scan did not start: ${e.message}")
            false
        }
    }

    /** Stops one discovery burst. */
    fun stopScan(callback: ScanCallback) {
        runCatching { adapter?.bluetoothLeScanner?.stopScan(callback) }
    }

    /**
     * Starts advertising the service UUID. The UUID is part of the main
     * advertisement, and no scan response is configured, so a scan that ignores
     * scan responses still finds the service.
     */
    fun startAdvertising(callback: AdvertiseCallback): Boolean =
        try {
            val advertiser = adapter?.bluetoothLeAdvertiser ?: return false
            advertiser.startAdvertising(advertiseSettings(), advertisement(), callback)
            true
        } catch (e: SecurityException) {
            Log.w(TAG, "advertising did not start: ${e.message}")
            false
        }

    /** Stops advertising. */
    fun stopAdvertising(callback: AdvertiseCallback) {
        runCatching { adapter?.bluetoothLeAdvertiser?.stopAdvertising(callback) }
    }

    /** Opens the GATT server of the peripheral role. */
    fun openGattServer(callback: BluetoothGattServerCallback): BluetoothGattServer? =
        try {
            manager?.openGattServer(context, callback)
        } catch (e: SecurityException) {
            Log.w(TAG, "the GATT server did not open: ${e.message}")
            null
        }

    /** Opens a GATT connection of the central role with its callbacks on the Bluetooth thread. */
    fun connectGatt(
        device: android.bluetooth.BluetoothDevice,
        callback: BluetoothGattCallback,
    ): BluetoothGatt? =
        try {
            device.connectGatt(context, false, callback, BluetoothDevice.TRANSPORT_LE, BluetoothDevice.PHY_LE_1M, handler)
        } catch (e: SecurityException) {
            Log.w(TAG, "the GATT connection did not open: ${e.message}")
            null
        }

    /** Advertisement payload: the service UUID only, without a device name or power level. */
    fun advertisement(): AdvertiseData =
        AdvertiseData
            .Builder()
            .addServiceUuid(ParcelUuid(BluetoothUuids.SERVICE))
            .setIncludeDeviceName(false)
            .setIncludeTxPowerLevel(false)
            .build()

    private fun advertiseSettings(): AdvertiseSettings =
        AdvertiseSettings
            .Builder()
            .setAdvertiseMode(AdvertiseSettings.ADVERTISE_MODE_BALANCED)
            .setTxPowerLevel(AdvertiseSettings.ADVERTISE_TX_POWER_MEDIUM)
            .setConnectable(true)
            .setTimeout(0)
            .build()

    private companion object {
        const val TAG = "BluetoothRadio"
    }
}
