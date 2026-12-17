package app.unison.settingsfile

import android.content.Context
import android.net.Uri
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.io.IOException

@RunWith(AndroidJUnit4::class)
class SettingsFileTransferTest {
    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val files = mutableListOf<File>()

    @After
    fun removeFiles() {
        files.forEach(File::delete)
    }

    @Test
    fun documentRoundTripsThroughTheResolver() {
        val document = """{"schema":"unison-settings"}""".toByteArray()
        val file = tempFile("settings.json")
        val uri = Uri.fromFile(file)

        SettingsFileTransfer.writeDocument(context.contentResolver, uri, document)

        assertArrayEquals(document, SettingsFileTransfer.readDocument(context.contentResolver, uri))
    }

    @Test
    fun oversizedDocumentIsRefused() {
        val file = tempFile("oversized.json").apply { writeBytes(ByteArray(MAX_DOCUMENT_BYTES + 1)) }

        assertThrows(IOException::class.java) {
            SettingsFileTransfer.readDocument(context.contentResolver, Uri.fromFile(file))
        }
    }

    @Test
    fun missingDocumentIsAnError() {
        val file = File(context.cacheDir, "missing-settings.json").apply { delete() }

        assertThrows(IOException::class.java) {
            SettingsFileTransfer.readDocument(context.contentResolver, Uri.fromFile(file))
        }
    }

    private fun tempFile(name: String): File =
        File(context.cacheDir, "settings-test-$name").also {
            it.delete()
            files += it
        }

    private companion object {
        const val MAX_DOCUMENT_BYTES = 512 shl 10
    }
}
