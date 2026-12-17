package app.unison.bluetooth

import android.content.Context
import android.content.pm.PackageManager

/** Bluetooth hardware of this device. */
object BluetoothHardware {
    /**
     * The radio carries the Bluetooth Low Energy roles of the app. The check is
     * the system feature only; the backend reports a missing peripheral role as
     * an unsupported state after the start.
     */
    fun present(context: Context): Boolean = context.packageManager.hasSystemFeature(PackageManager.FEATURE_BLUETOOTH_LE)
}
