package app.unison.bluetooth

import unison.local.v1.Local

/** State of the Bluetooth path the settings explain to the user. */
enum class BluetoothPathState {
    /** This device has no Bluetooth backend. */
    UNSUPPORTED,

    /** The user keeps the path off. */
    OFF,

    /** The path is on but the nearby devices permission is missing. */
    PERMISSION,

    /** The path is on but the system Bluetooth is off. */
    ADAPTER_OFF,

    /** The backend cannot start and reports the reason. */
    BACKEND,

    /** The path can run. */
    READY,
}

/**
 * Values of the Bluetooth settings, derived from the state of the core. The
 * switch and the text preference come from the core only, so the screen never
 * holds a second copy of them.
 */
data class BluetoothSettingsState(
    val supported: Boolean,
    val enabled: Boolean,
    val preferText: Boolean,
    val path: BluetoothPathState,
    val detail: String,
) {
    /** The switch can turn the path on only when the hardware can carry it. */
    val canTurnOn: Boolean
        get() = supported

    /** The switch stays usable while a turned on path has to be turned off. */
    val switchEnabled: Boolean
        get() = supported || enabled

    /** The permission is asked again, or the app settings open, while the path waits for it. */
    val asksPermission: Boolean
        get() = path == BluetoothPathState.PERMISSION

    /** The system Bluetooth settings are the way out of an off adapter. */
    val opensAdapterSettings: Boolean
        get() = path == BluetoothPathState.ADAPTER_OFF

    companion object {
        /** State of a core that reports nothing yet, treated as unsupported hardware. */
        fun of(state: Local.BluetoothState?): BluetoothSettingsState {
            if (state == null || !state.supported) {
                return BluetoothSettingsState(
                    supported = false,
                    enabled = state?.enabled == true,
                    preferText = state?.preferText ?: true,
                    path = BluetoothPathState.UNSUPPORTED,
                    detail = state?.detail.orEmpty(),
                )
            }
            val path =
                when {
                    !state.enabled -> BluetoothPathState.OFF
                    state.permission == Local.BluetoothPermission.BLUETOOTH_PERMISSION_DENIED ->
                        BluetoothPathState.PERMISSION
                    state.adapter == Local.BluetoothAdapter.BLUETOOTH_ADAPTER_OFF ->
                        BluetoothPathState.ADAPTER_OFF
                    state.detail.isNotEmpty() -> BluetoothPathState.BACKEND
                    else -> BluetoothPathState.READY
                }
            return BluetoothSettingsState(
                supported = true,
                enabled = state.enabled,
                preferText = state.preferText,
                path = path,
                detail = state.detail,
            )
        }
    }
}
