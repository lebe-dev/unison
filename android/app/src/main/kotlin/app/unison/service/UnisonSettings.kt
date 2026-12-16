package app.unison.service

import android.content.Context
import android.os.Build
import androidx.core.content.edit
import app.unison.ui.state.DashboardLimit

/** How long the core stays running. */
enum class OperatingMode(
    val value: String,
) {
    /** The core runs from boot until the user stops it. */
    ALWAYS("always"),

    /** The core runs while the device is on Wi-Fi. */
    WIFI_ONLY("wifi_only"),

    /** The core runs only while the app is in the foreground. */
    APP_OPEN("app_open"),
    ;

    companion object {
        val DEFAULT = ALWAYS

        fun fromValue(value: String?): OperatingMode = entries.firstOrNull { it.value == value } ?: DEFAULT
    }
}

/** Settings the service needs before the core is up. */
object UnisonSettings {
    const val FILE = "unison.settings"

    /** Stored [OperatingMode.value]. */
    const val KEY_OPERATING_MODE = "service.operating_mode"

    /** Device name passed to the core at start. */
    const val KEY_DEVICE_NAME = "device.name"

    /** Hash of the last clipboard content this device sent or applied. */
    const val KEY_LAST_CLIP = "clipboard.last_hash"

    /** URI of the folder the user picked for received files, absent for the default one. */
    const val KEY_DOWNLOADS_TREE = "downloads.tree"

    /** Set once the first run screen was completed. */
    const val KEY_ONBOARDED = "onboarding.done"

    /** Set by the user to report errors to the developer. */
    const val KEY_SENTRY_ENABLED = "diagnostics.sentry_enabled"

    /** Notifications of the transfers; see [NotificationSettings]. */
    const val KEY_NOTIFICATIONS_TRANSFERS = "notifications.transfers"

    /** Notifications of the file offers. */
    const val KEY_NOTIFICATIONS_REQUESTS = "notifications.requests"

    /** Notifications of the clipboard items. */
    const val KEY_NOTIFICATIONS_CLIPBOARD = "notifications.clipboard"

    /** Notifications of the clipboard items that wait for an apply. */
    const val KEY_NOTIFICATIONS_CONFIRMATIONS = "notifications.confirmations"

    /** Keep the status notification hidden after the user dismisses it. */
    const val KEY_NOTIFICATIONS_HIDE_STATUS = "notifications.hide_status"

    /** Show the device name and the online devices in the status notification. */
    const val KEY_NOTIFICATIONS_STATUS_DETAILS = "notifications.status_details"

    /** Number of newest items each tab of the dashboard shows. */
    const val KEY_DASHBOARD_LIMIT = "dashboard.limit"

    /** Names of the optional bottom bar items the user hid. */
    const val KEY_HIDDEN_NAV_ITEMS = "navigation.hidden"

    /** Prefix of the saved file-share recipient IDs; the full key appends the local device ID. */
    const val KEY_FILE_SHARE_RECIPIENTS_PREFIX = "share.file_recipients."

    /** Hide the secrets that the screens find in the clipboard texts. */
    const val KEY_MASK_SENSITIVE = "privacy.mask_sensitive"

    /** Set once the nearby devices permission was requested, so a denial past the prompt is known. */
    const val KEY_BLUETOOTH_PERMISSION_ASKED = "bluetooth.permission_asked"

    /** True when the app looks for a new release in the background. */
    const val KEY_UPDATES_ENABLED = "updates.enabled"

    /** True when the release channel includes the pre-releases of GitHub. */
    const val KEY_UPDATES_BETA_CHANNEL = "updates.beta_channel"

    /** How often the background check runs. */
    const val KEY_UPDATES_INTERVAL = "updates.interval"

    /** Time of the last finished check in unix milliseconds. */
    const val KEY_UPDATES_LAST_CHECKED_MS = "updates.last_checked_ms"

    /** Version the user put away in the dashboard banner. */
    const val KEY_UPDATES_DISMISSED_VERSION = "updates.dismissed_version"

    /** Entity tag of the last answer of GitHub. */
    const val KEY_UPDATES_LAST_ETAG = "updates.last_etag"

    /** Release of the last background check, so the banner opens without a request. */
    const val KEY_UPDATES_CACHED_RELEASE = "updates.cached_release_json"

    fun operatingMode(context: Context): OperatingMode {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return OperatingMode.fromValue(prefs.getString(KEY_OPERATING_MODE, null))
    }

    fun setOperatingMode(
        context: Context,
        mode: OperatingMode,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putString(KEY_OPERATING_MODE, mode.value) }
    }

    /** Name of this device, always within the limit of the core. */
    fun deviceName(context: Context): String {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        val stored = prefs.getString(KEY_DEVICE_NAME, null)?.let(DeviceNames::fit)
        return stored?.ifEmpty { null } ?: DeviceNames.fit(Build.MODEL.orEmpty())
    }

    fun setDeviceName(
        context: Context,
        name: String,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putString(KEY_DEVICE_NAME, DeviceNames.fit(name)) }
    }

    /** Hash of the content this device sent or applied last, null when there was none. */
    fun lastClipHash(context: Context): String? {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getString(KEY_LAST_CLIP, null)
    }

    fun setLastClipHash(
        context: Context,
        hash: String,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putString(KEY_LAST_CLIP, hash) }
    }

    /** URI of the folder chosen for received files, null for the default folder. */
    fun downloadsTree(context: Context): String? {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getString(KEY_DOWNLOADS_TREE, null)
    }

    fun setDownloadsTree(
        context: Context,
        uri: String?,
    ) {
        context.getSharedPreferences(FILE, Context.MODE_PRIVATE).edit {
            if (uri == null) remove(KEY_DOWNLOADS_TREE) else putString(KEY_DOWNLOADS_TREE, uri)
        }
    }

    /** True when the user already saw the first run screen. */
    fun onboarded(context: Context): Boolean {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getBoolean(KEY_ONBOARDED, false)
    }

    fun setOnboarded(
        context: Context,
        done: Boolean,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putBoolean(KEY_ONBOARDED, done) }
    }

    /** True when the user allows the app to send errors to the developer. */
    fun sentryEnabled(context: Context): Boolean {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getBoolean(KEY_SENTRY_ENABLED, false)
    }

    fun setSentryEnabled(
        context: Context,
        value: Boolean,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putBoolean(KEY_SENTRY_ENABLED, value) }
    }

    /** Number of newest items each tab of the dashboard shows. */
    fun dashboardLimit(context: Context): Int {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return DashboardLimit.normalize(prefs.getInt(KEY_DASHBOARD_LIMIT, DashboardLimit.DEFAULT))
    }

    fun setDashboardLimit(
        context: Context,
        value: Int,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putInt(KEY_DASHBOARD_LIMIT, DashboardLimit.normalize(value)) }
    }

    /** Names of the optional bottom bar items the user hid. */
    fun hiddenNavItems(context: Context): Set<String> {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getStringSet(KEY_HIDDEN_NAV_ITEMS, emptySet()).orEmpty().toSet()
    }

    fun setHiddenNavItems(
        context: Context,
        value: Set<String>,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putStringSet(KEY_HIDDEN_NAV_ITEMS, value) }
    }

    /** True when the screens hide the secrets of the clipboard texts. */
    fun maskSensitive(context: Context): Boolean {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getBoolean(KEY_MASK_SENSITIVE, true)
    }

    fun setMaskSensitive(
        context: Context,
        value: Boolean,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putBoolean(KEY_MASK_SENSITIVE, value) }
    }

    /** True when the app asked for the nearby devices permission at least once. */
    fun bluetoothPermissionAsked(context: Context): Boolean {
        val prefs = context.getSharedPreferences(FILE, Context.MODE_PRIVATE)
        return prefs.getBoolean(KEY_BLUETOOTH_PERMISSION_ASKED, false)
    }

    fun setBluetoothPermissionAsked(
        context: Context,
        value: Boolean,
    ) {
        context
            .getSharedPreferences(FILE, Context.MODE_PRIVATE)
            .edit { putBoolean(KEY_BLUETOOTH_PERMISSION_ASKED, value) }
    }
}
