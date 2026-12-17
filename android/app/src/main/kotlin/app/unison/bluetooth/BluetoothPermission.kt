package app.unison.bluetooth

import android.Manifest
import android.annotation.SuppressLint
import android.os.Build

/** State of the Bluetooth permissions. */
enum class BluetoothPermissionState { UNKNOWN, GRANTED, DENIED }

/** Reads the granted state of a permission. */
interface PermissionSource {
    fun granted(permission: String): Boolean
}

/**
 * Version aware Bluetooth permission state.
 *
 * Android 12 and later need the three nearby device permissions. Older
 * versions keep the install time Bluetooth permissions and scan with the
 * location permission, which is the only runtime permission there.
 */
class BluetoothPermission(
    private val sdk: Int,
    private val source: PermissionSource,
) {
    /** Permissions the runtime flow has to request. */
    fun required(): List<String> =
        if (sdk >= Build.VERSION_CODES.S) {
            NEARBY_DEVICES
        } else {
            listOf(Manifest.permission.ACCESS_FINE_LOCATION)
        }

    /** Permissions of [required] the user did not grant. */
    fun missing(): List<String> = required().filterNot(source::granted)

    /** State of the permission for the bridge. */
    fun state(): BluetoothPermissionState =
        when {
            missing().isEmpty() -> BluetoothPermissionState.GRANTED
            // A missing required permission is a refusal for the bridge, so the
            // core stops trying until the flow grants it.
            else -> BluetoothPermissionState.DENIED
        }

    private companion object {
        // The permission strings are inlined constants, so the older versions never
        // resolve the field at run time.
        @SuppressLint("InlinedApi")
        val NEARBY_DEVICES =
            listOf(
                Manifest.permission.BLUETOOTH_SCAN,
                Manifest.permission.BLUETOOTH_ADVERTISE,
                Manifest.permission.BLUETOOTH_CONNECT,
            )
    }
}
