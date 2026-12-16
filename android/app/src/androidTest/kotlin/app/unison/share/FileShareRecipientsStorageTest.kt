package app.unison.share

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import app.unison.service.UnisonSettings
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class FileShareRecipientsStorageTest {
    private val context: Context get() = ApplicationProvider.getApplicationContext()
    private val prefs get() = context.getSharedPreferences(UnisonSettings.FILE, Context.MODE_PRIVATE)
    private val localId = "storage-test-local"
    private val key get() = SharedPreferencesFileShareRecipientStorage.key(localId)
    private val storage get() = SharedPreferencesFileShareRecipientStorage(context)

    @Before
    fun clearBefore() {
        prefs.edit().remove(key).commit()
    }

    @After
    fun clearAfter() {
        prefs.edit().remove(key).commit()
    }

    @Test
    fun absentRecordIsNullAndDoesNotCreateTheKey() {
        assertNull(storage.read(localId))
        assertFalse(prefs.contains(key))
    }

    @Test
    fun keyCarriesTheLocalDeviceId() {
        assertEquals("share.file_recipients.$localId", key)
    }

    @Test
    fun savedEmptySetIsDistinctFromAbsent() {
        storage.write(localId, emptySet())

        assertTrue(prefs.contains(key))
        assertEquals(emptySet<String>(), storage.read(localId))
    }

    @Test
    fun storedIdsAreCopiedAndReadIsIndependent() {
        val ids = mutableSetOf("device-a", "device-b")
        storage.write(localId, ids)
        ids.add("device-c")

        val read = storage.read(localId)
        assertEquals(setOf("device-a", "device-b"), read)
        if (read is MutableSet) {
            read.add("device-d")
        }
        assertEquals(setOf("device-a", "device-b"), storage.read(localId))
    }

    @Test
    fun malformedRecordFallsBackToAbsentAndCanBeReplaced() {
        prefs.edit().putString(key, "not-a-set").commit()

        assertNull(storage.read(localId))

        storage.write(localId, setOf("device-a"))
        assertEquals(setOf("device-a"), storage.read(localId))
    }
}
