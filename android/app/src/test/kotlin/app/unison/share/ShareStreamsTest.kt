package app.unison.share

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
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
    fun ownFileProviderAuthorityIsRefused() {
        assertFalse(ShareIntents.acceptsAuthority("content", "app.unison.files", "app.unison.files"))
        assertFalse(ShareIntents.acceptsAuthority("content", "APP.UNISON.FILES", "app.unison.files"))
        assertTrue(ShareIntents.acceptsAuthority("content", "com.example.provider", "app.unison.files"))
        assertTrue(ShareIntents.acceptsAuthority("content", "app.unison.files", null))
        assertFalse(ShareIntents.acceptsAuthority("file", "app.unison.files", null))
    }

    @Test
    fun screenshotNamesAndAlbumsAreDetected() {
        assertTrue(ShareIntents.looksLikeScreenshot("Pictures/Screenshots/20261130.png"))
        assertTrue(ShareIntents.looksLikeScreenshot("Screenshot_20261130.png"))
        assertTrue(ShareIntents.looksLikeScreenshot("Снимок экрана 2026-11-30.png"))
        assertFalse(ShareIntents.looksLikeScreenshot("Pictures/Camera/IMG_20261130.jpg"))
    }

    @Test
    fun croppedPixelScreenshotEditsAreDetectedWithoutTheirOriginalName() {
        val editor = "com.google.android.apps.pixel.creativeassistant"
        assertTrue(ShareIntents.looksLikeEditedScreenshot(editor, "edited_3dc9a533.jpg"))
        assertFalse(ShareIntents.looksLikeEditedScreenshot(editor, "photo.jpg"))
        assertFalse(ShareIntents.looksLikeEditedScreenshot("com.example.editor", "edited_photo.jpg"))
    }

    @Test
    fun declaredImageTypeReplacesOpaqueProviderType() {
        assertEquals("image/png", ShareIntents.mimeTypeOf("application/octet-stream", "image/png"))
        assertEquals("image/jpeg", ShareIntents.mimeTypeOf("image/jpeg", "image/*"))
        assertEquals("application/octet-stream", ShareIntents.mimeTypeOf(null, "*/*"))
    }

    @Test
    fun fullScreenImageDimensionsAreDetectedInEitherOrientation() {
        assertTrue(ShareIntents.sameDimensions(1080, 2410, 1080, 2410))
        assertTrue(ShareIntents.sameDimensions(2410, 1080, 1080, 2410))
        assertFalse(ShareIntents.sameDimensions(1080, 2400, 1080, 2410))
    }

    @Test
    fun mediaDocumentImageIdsAreResolved() {
        val authority = "com.android.providers.media.documents"
        assertEquals(42L, ShareIntents.mediaStoreImageId(authority, "image:42"))
        assertNull(ShareIntents.mediaStoreImageId(authority, "video:42"))
        assertNull(ShareIntents.mediaStoreImageId("com.example.documents", "image:42"))
    }
}
