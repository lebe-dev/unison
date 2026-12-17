package app.unison.share

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import unison.local.v1.Local

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class FileShareRecipientsTest {
    private class FakeStorage : FileShareRecipientStorage {
        val values = mutableMapOf<String, Set<String>>()
        var writes = 0
        var readFailure: Exception? = null
        var writeFailure: Exception? = null
        var returned: Set<String>? = null

        override fun read(localDeviceId: String): Set<String>? {
            readFailure?.let { throw it }
            val stored = values[localDeviceId] ?: return null
            returned = stored
            return stored
        }

        override fun write(
            localDeviceId: String,
            deviceIds: Set<String>,
        ) {
            writes++
            writeFailure?.let { throw it }
            values[localDeviceId] = deviceIds
        }
    }

    @Test
    fun absentRecordReturnsNullAndDoesNotWrite() =
        runTest {
            val storage = FakeStorage()
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            val result = owner.reconcile(owner.beginStatusRead(), status(device(A)))

            assertTrue(result.applied)
            assertNull(result.saved)
            assertFalse(storage.values.containsKey(LOCAL))
            assertEquals(0, storage.writes)
        }

    @Test
    fun savedEmptySetIsDistinctFromAbsent() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = emptySet() }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            val result = owner.reconcile(owner.beginStatusRead(), status(device(A)))

            assertTrue(result.applied)
            assertEquals(emptySet<String>(), result.saved)
            assertTrue(storage.values.containsKey(LOCAL))
            assertEquals(0, storage.writes)
        }

    @Test
    fun reconcilePrunesMissingAndRevokedButKeepsOfflineAndDoesNotAddNew() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B, C) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            val result =
                owner.reconcile(
                    owner.beginStatusRead(),
                    status(
                        device(A, online = false),
                        device(B, revoked = true),
                        device(D, role = Local.Role.ROLE_FRIENDS),
                    ),
                )

            assertEquals(setOf(A), result.saved)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun pruningLastIdWritesSavedEmptySetAndStaysEmptyOnNextShare() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            val cleared = owner.reconcile(owner.beginStatusRead(), status())
            assertEquals(emptySet<String>(), cleared.saved)
            assertTrue(storage.values.containsKey(LOCAL))
            assertEquals(emptySet<String>(), storage.values[LOCAL])

            val next = owner.reconcile(owner.beginStatusRead(), status(device(B)))
            assertEquals(emptySet<String>(), next.saved)
            assertEquals(emptySet<String>(), storage.values[LOCAL])
        }

    @Test
    fun nonRunningStatusDoesNotTouchPreference() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            val result = owner.reconcile(owner.beginStatusRead(), status(device(A), running = false))

            assertFalse(result.applied)
            assertEquals(setOf(A, B), storage.values[LOCAL])
            assertEquals(0, storage.writes)
        }

    @Test
    fun returnedSetIsNeverMutatedByReconcile() =
        runTest {
            val backing = mutableSetOf(A, B)
            val storage = FakeStorage().apply { values[LOCAL] = backing }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            owner.reconcile(owner.beginStatusRead(), status(device(A)))

            assertEquals(setOf(A, B), backing)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun reconcileEmitsRemovalWhenPairedDeviceDisappearsWithoutSavedRecord() =
        runTest {
            val storage = FakeStorage()
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            owner.reconcile(owner.beginStatusRead(), status(device(A), device(B)))
            val removed = mutableListOf<FileShareRecipients.RemovedRecipient>()
            val collector =
                launch(UnconfinedTestDispatcher(testScheduler)) {
                    owner.removals.collect { removed += it }
                }
            runCurrent()

            owner.reconcile(owner.beginStatusRead(), status(device(A)))

            assertEquals(listOf(FileShareRecipients.RemovedRecipient(LOCAL, B)), removed)
            assertFalse(storage.values.containsKey(LOCAL))
            collector.cancel()
        }

    @Test
    fun removeDeletesStoredIdAndLastIdKeepsEmptySet() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            owner.reconcile(owner.beginStatusRead(), status(device(A), device(B)))
            val removed = mutableListOf<FileShareRecipients.RemovedRecipient>()
            val collector =
                launch(UnconfinedTestDispatcher(testScheduler)) {
                    owner.removals.collect { removed += it }
                }
            runCurrent()

            owner.remove(LOCAL, B)
            assertEquals(setOf(A), storage.values[LOCAL])
            assertEquals(listOf(FileShareRecipients.RemovedRecipient(LOCAL, B)), removed)

            owner.remove(LOCAL, A)
            assertTrue(storage.values.containsKey(LOCAL))
            assertEquals(emptySet<String>(), storage.values[LOCAL])
            collector.cancel()
        }

    @Test
    fun removingIdFromAbsentRecordKeepsRecordAbsent() =
        runTest {
            val storage = FakeStorage()
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            owner.reconcile(owner.beginStatusRead(), status(device(A)))

            owner.remove(LOCAL, A)

            assertFalse(storage.values.containsKey(LOCAL))
            assertEquals(0, storage.writes)
        }

    @Test
    fun saveFiltersRemovedAndNonEligibleIds() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            owner.reconcile(owner.beginStatusRead(), status(device(A), device(B)))
            owner.remove(LOCAL, B)

            val saved = owner.save(LOCAL, setOf(A, B, C))

            assertEquals(setOf(A), saved)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun saveThenRemoveAlsoKeepsCleanupWinning() =
        runTest {
            val storage = FakeStorage()
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            owner.reconcile(owner.beginStatusRead(), status(device(A), device(B)))
            owner.save(LOCAL, setOf(A, B))

            owner.remove(LOCAL, B)

            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun staleStatusReadCannotReintroduceRemovedId() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            owner.reconcile(owner.beginStatusRead(), status(device(A), device(B)))
            val staleToken = owner.beginStatusRead()

            owner.remove(LOCAL, B)
            val stale = owner.reconcile(staleToken, status(device(A), device(B)))
            assertFalse(stale.applied)

            val saved = owner.save(LOCAL, setOf(A, B))
            assertEquals(setOf(A), saved)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun outOfOrderStatusReadCannotWidenEligibleIds() =
        runTest {
            val storage = FakeStorage()
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            val older = owner.beginStatusRead()
            val newer = owner.beginStatusRead()

            val current = owner.reconcile(newer, status(device(A)))
            assertTrue(current.applied)
            val late = owner.reconcile(older, status(device(A), device(B)))
            assertFalse(late.applied)

            val saved = owner.save(LOCAL, setOf(A, B))
            assertEquals(setOf(A), saved)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun storageFailuresFallBackAndDoNotBlockSave() =
        runTest {
            val storage = FakeStorage().apply { readFailure = IllegalStateException("broken") }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)

            val result = owner.reconcile(owner.beginStatusRead(), status(device(A)))
            assertTrue(result.applied)
            assertNull(result.saved)

            storage.readFailure = null
            storage.writeFailure = IllegalStateException("read-only")
            val saved = owner.save(LOCAL, setOf(A))
            assertEquals(setOf(A), saved)
        }

    private fun status(
        vararg devices: Local.Device,
        localDeviceId: String = LOCAL,
        running: Boolean = true,
    ): Local.GetStatusResponse =
        Local.GetStatusResponse
            .newBuilder()
            .setDeviceId(localDeviceId)
            .setRunning(running)
            .addAllDevices(devices.toList())
            .build()

    private fun device(
        id: String,
        role: Local.Role = Local.Role.ROLE_PERSONAL,
        online: Boolean = true,
        revoked: Boolean = false,
    ): Local.Device =
        Local.Device
            .newBuilder()
            .setDeviceId(id)
            .setName(id)
            .setRole(role)
            .setOnline(online)
            .setRevoked(revoked)
            .build()

    private companion object {
        const val LOCAL = "local"
        const val A = "device-a"
        const val B = "device-b"
        const val C = "device-c"
        const val D = "device-d"
    }
}
