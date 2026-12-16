package app.unison.ui.state

import unison.local.v1.Local

/** Inactivity threshold of Personal devices, in positive whole days. */
object InactivityThreshold {
    /** Default threshold before the settings load. */
    const val DEFAULT_DAYS = 7L

    /** Longest threshold the core accepts. */
    const val MAX_DAYS = 106751L

    /** Threshold stored in [settings], or the default when it is absent. */
    fun days(settings: Local.Settings?): Long {
        val value = settings?.inactivityThresholdDays ?: 0L
        return if (value in 1..MAX_DAYS) value else DEFAULT_DAYS
    }

    /** Days of a positive whole number, null when it is not usable. */
    fun parse(value: String): Long? {
        val text = value.trim()
        if (text.isEmpty() || text.any { it !in '0'..'9' }) {
            return null
        }
        val days = text.toLongOrNull() ?: return null
        return days.takeIf { it in 1..MAX_DAYS }
    }
}
