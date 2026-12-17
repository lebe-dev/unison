package app.unison.bluetooth

/** What the Bluetooth settings offer a user who has no permission yet. */
enum class BluetoothPermissionAction {
    /** Nothing to do, the permission is granted. */
    NONE,

    /** Ask the system again. */
    REQUEST,

    /** The system shows no prompt any more, so the permission comes from the app settings. */
    APP_SETTINGS,
}

/**
 * Chooses the permission action from what the system reports.
 *
 * Android shows the system prompt again only while it reports a rationale. After
 * a denial that stopped the rationale, the app settings are the only way back,
 * and asking again would do nothing.
 */
object BluetoothPrompt {
    fun action(
        granted: Boolean,
        rationale: Boolean,
        asked: Boolean,
    ): BluetoothPermissionAction =
        when {
            granted -> BluetoothPermissionAction.NONE
            asked && !rationale -> BluetoothPermissionAction.APP_SETTINGS
            else -> BluetoothPermissionAction.REQUEST
        }
}
