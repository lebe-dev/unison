package app.unison.ui.state

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import unison.local.v1.Local

class InactivityThresholdTest {
    @Test
    fun thresholdIsParsedFromPositiveWholeDays() {
        assertEquals(7L, InactivityThreshold.parse("7"))
        assertEquals(14L, InactivityThreshold.parse(" 14 "))
        assertEquals(InactivityThreshold.MAX_DAYS, InactivityThreshold.parse("106751"))
    }

    @Test
    fun unusableThresholdsAreRefused() {
        assertNull(InactivityThreshold.parse(""))
        assertNull(InactivityThreshold.parse("0"))
        assertNull(InactivityThreshold.parse("-1"))
        assertNull(InactivityThreshold.parse("1.5"))
        assertNull(InactivityThreshold.parse("7d"))
        assertNull(InactivityThreshold.parse("106752"))
        assertNull(InactivityThreshold.parse("999999999999999999999999"))
    }

    @Test
    fun missingOrInvalidSettingsUseTheDefaultThreshold() {
        assertEquals(
            InactivityThreshold.DEFAULT_DAYS,
            InactivityThreshold.days(Local.Settings.getDefaultInstance()),
        )
        assertEquals(InactivityThreshold.DEFAULT_DAYS, InactivityThreshold.days(null))
        assertEquals(
            21L,
            InactivityThreshold.days(
                Local.Settings
                    .newBuilder()
                    .setInactivityThresholdDays(21)
                    .build(),
            ),
        )
    }
}
