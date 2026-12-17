package app.unison.bridge

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import app.unison.privacy.SensitiveText
import app.unison.service.UnisonSettings
import com.google.protobuf.ByteString
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import unison.local.v1.Local

@RunWith(AndroidJUnit4::class)
class BridgeSummariesTest {
    private val context: Context get() = ApplicationProvider.getApplicationContext()

    @Test
    fun textSummaryMasksSecretsOnlyWhenTheSettingIsOn() {
        val secret = "sk-abcdefghijklmnopqrstuvwxyz012345"
        val item = textItem("token=$secret")
        val previous = UnisonSettings.maskSensitive(context)
        try {
            UnisonSettings.setMaskSensitive(context, true)
            val masked = BridgeSummaries.of(context, item, "Laptop")

            assertEquals("item", masked.id)
            assertEquals("Laptop", masked.deviceName)
            assertEquals(BridgeContract.KIND_TEXT, masked.kind)
            assertEquals(listOf("text/plain"), masked.mimeTypes.toList())
            assertFalse(masked.preview.contains(secret))
            assertTrue(masked.preview.contains(SensitiveText.HIDDEN))

            UnisonSettings.setMaskSensitive(context, false)
            val visible = BridgeSummaries.of(context, item, "Laptop")
            assertTrue(visible.preview.contains(secret))
        } finally {
            UnisonSettings.setMaskSensitive(context, previous)
        }
    }

    private fun textItem(text: String): Local.ClipItem =
        Local.ClipItem
            .newBuilder()
            .setId("item")
            .setKind(Local.Kind.KIND_TEXT)
            .setCreatedAtUnixMs(42)
            .addRepresentations(
                Local.Representation
                    .newBuilder()
                    .setMimeType("text/plain")
                    .setInlineBytes(ByteString.copyFromUtf8(text)),
            ).build()
}
