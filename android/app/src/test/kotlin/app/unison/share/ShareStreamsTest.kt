package app.unison.share

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ShareStreamsTest {
    @Test
    fun contentStreamsAreAccepted() {
        assertTrue(ShareIntents.acceptsScheme("content"))
        assertTrue(ShareIntents.acceptsScheme("CONTENT"))
    }

    @Test
    fun fileAndOtherStreamsAreRefused() {
        assertFalse(ShareIntents.acceptsScheme("file"))
        assertFalse(ShareIntents.acceptsScheme("android.resource"))
        assertFalse(ShareIntents.acceptsScheme("https"))
        assertFalse(ShareIntents.acceptsScheme(""))
        assertFalse(ShareIntents.acceptsScheme(null))
    }

    @Test
    fun screenshotNamesAndAlbumsAreDetected() {
        assertTrue(ShareIntents.looksLikeScreenshot("Pictures/Screenshots/20261130.png"))
        assertTrue(ShareIntents.looksLikeScreenshot("Screenshot_20261130.png"))
        assertTrue(ShareIntents.looksLikeScreenshot("Снимок экрана 2026-11-30.png"))
        assertFalse(ShareIntents.looksLikeScreenshot("Pictures/Camera/IMG_20261130.jpg"))
    }
}
