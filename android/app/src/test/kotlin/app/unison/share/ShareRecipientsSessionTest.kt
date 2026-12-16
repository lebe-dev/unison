package app.unison.share

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import unison.local.v1.Local

class ShareRecipientsSessionTest {
    private class FakeStorage : FileShareRecipientStorage {
        val values = mutableMapOf<String, Set<String>>()
        var reads = 0
        var writes = 0

        override fun read(localDeviceId: String): Set<String>? {
            reads++
            return values[localDeviceId]
        }

        override fun write(
            localDeviceId: String,
            deviceIds: Set<String>,
        ) {
            writes++
            values[localDeviceId] = deviceIds
        }
    }

    @Test
    fun firstShareDefaultsCheckOnlinePersonalOnly() =
        runTest {
            val storage = FakeStorage()
            val session = session(storage)

            val result =
                load(
                    session,
                    status(device(A), device(B, online = false), device(C, role = Local.Role.ROLE_FRIENDS)),
                )

            assertNull(result.saved)
            assertEquals(setOf(A), session.draft.selection)
            assertTrue(session.draft.initialized)
            assertEquals(0, storage.writes)
        }

    @Test
    fun savedSelectionRestoresOnlineAndOfflineAndFriends() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B, C) }
            val session = session(storage)
            val status =
                status(
                    device(A),
                    device(B, online = false),
                    device(C, role = Local.Role.ROLE_FRIENDS),
                    device(D, role = Local.Role.ROLE_FRIENDS),
                )

            load(session, status)

            assertEquals(setOf(A, B, C), session.draft.selection)
            assertFalse(D in session.draft.selection)
        }

    @Test
    fun savedEmptySetRestoresNothingInsteadOfDefaults() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = emptySet() }
            val session = session(storage)

            val result = load(session, status(device(A)))

            assertEquals(emptySet<String>(), result.saved)
            assertEquals(emptySet<String>(), session.draft.selection)
        }

    @Test
    fun activeEditsSurviveRefreshAndRecreation() =
        runTest {
            val storage = FakeStorage()
            val session = session(storage)
            val friend = Local.Role.ROLE_FRIENDS
            val initial = status(device(A), device(B), device(C, role = friend))
            load(session, initial)
            assertEquals(setOf(A, B), session.draft.selection)

            session.toggle(A, false)
            session.toggle(C, true)
            assertEquals(setOf(B, C), session.draft.selection)

            val refreshed = status(device(A), device(B, online = false), device(C, role = friend))
            val result = load(session, refreshed)
            assertEquals(setOf(B, C), session.draft.selection)
            assertNull(result.saved)

            val recreated = session(storage)
            recreated.draft.restore(
                session.draft.generation,
                session.draft.initialized,
                session.draft.selection,
            )
            load(recreated, refreshed)
            assertEquals(setOf(B, C), recreated.draft.selection)
        }

    @Test
    fun replacementIntentResetsDraftAndIgnoresStaleLoad() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val session = session(storage)
            val status = status(device(A), device(B))
            load(session, status)
            session.toggle(A, false)
            assertEquals(setOf(B), session.draft.selection)

            val oldToken = session.draft.beginLoad()
            session.draft.newDraft()
            val freshToken = session.draft.beginLoad()
            assertFalse(session.draft.isCurrent(oldToken))
            assertTrue(session.draft.isCurrent(freshToken))
            assertEquals(emptySet<String>(), session.draft.selection)
            assertFalse(session.draft.initialized)

            load(session, status)

            assertEquals(setOf(A, B), session.draft.selection)
        }

    @Test
    fun staleLoadIsInvalidatedByNewLoadOrCancellation() =
        runTest {
            val session = session(FakeStorage())
            session.draft.newDraft()
            val first = session.draft.beginLoad()
            val second = session.draft.beginLoad()

            assertFalse(session.draft.isCurrent(first))
            assertTrue(session.draft.isCurrent(second))
            session.draft.cancelLoad()
            assertFalse(session.draft.isCurrent(second))
        }

    @Test
    fun cancelOrClearKeepsConfirmedSelection() =
        runTest {
            val storage = FakeStorage()
            val session = session(storage)
            val status = status(device(A), device(B))
            load(session, status)
            session.toggle(A, false)
            val outcome = session.sendFiles(status) { ShareOutcome.STARTED }
            assertEquals(ShareOutcome.STARTED, outcome)
            assertEquals(setOf(B), storage.values[LOCAL])
            val writes = storage.writes

            session.toggle(A, true)
            session.toggle(B, false)
            session.draft.newDraft()
            load(session, status)

            assertEquals(setOf(B), session.draft.selection)
            assertEquals(setOf(B), storage.values[LOCAL])
            assertEquals(writes, storage.writes)
        }

    @Test
    fun sendFailureStillSavesConfirmedSelectionAndResultDoesNotOverwrite() =
        runTest {
            val storage = FakeStorage()
            val session = session(storage)
            val status = status(device(A), device(B))
            load(session, status)
            session.toggle(A, false)
            var savedAtDispatch: Set<String>? = null

            val outcome =
                session.sendFiles(status) {
                    savedAtDispatch = storage.values[LOCAL]
                    session.toggle(A, true)
                    ShareOutcome.FAILED
                }

            assertEquals(ShareOutcome.FAILED, outcome)
            assertEquals(setOf(B), savedAtDispatch)
            assertEquals(setOf(B), storage.values[LOCAL])
        }

    @Test
    fun onlyCheckedOnlineIdsAreSentWhileOfflineAreRemembered() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B, C) }
            val session = session(storage)
            val status =
                status(
                    device(A),
                    device(B, online = false),
                    device(C, role = Local.Role.ROLE_FRIENDS),
                    device(D),
                )
            load(session, status)
            var sent: List<String>? = null

            val outcome =
                session.sendFiles(status) { targets ->
                    sent = targets
                    ShareOutcome.STARTED
                }

            assertEquals(ShareOutcome.STARTED, outcome)
            assertEquals(listOf(A, C), sent)
            assertEquals(setOf(A, B, C), storage.values[LOCAL])
        }

    @Test
    fun revokedPeerIsNotRestoredOrSent() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val session = session(storage)
            val status = status(device(A), device(B, revoked = true))
            load(session, status)
            var sent: List<String>? = null

            session.sendFiles(status) { targets ->
                sent = targets
                ShareOutcome.STARTED
            }

            assertEquals(setOf(A), session.draft.selection)
            assertEquals(listOf(A), sent)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun noOnlineCheckedDeviceSavesNothingAndDoesNotSend() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A) }
            val session = session(storage)
            val status = status(device(A, online = false), device(B))
            load(session, status)
            var sent = false
            val writes = storage.writes

            val outcome =
                session.sendFiles(status) {
                    sent = true
                    ShareOutcome.STARTED
                }

            assertNull(outcome)
            assertFalse(sent)
            assertEquals(writes, storage.writes)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun offlinePairedSelectionSurvivesRefresh() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val session = session(storage)
            load(session, status(device(A), device(B, online = false)))
            assertEquals(setOf(A, B), session.draft.selection)

            load(session, status(device(A, online = false), device(B, online = false)))

            assertEquals(setOf(A, B), session.draft.selection)
            assertEquals(setOf(A, B), storage.values[LOCAL])
        }

    @Test
    fun pruningLastIdKeepsSavedEmptySetInsteadOfDefaults() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            val session = ShareRecipientsSession(owner)
            load(session, status(device(A), device(B)))
            assertEquals(setOf(A), session.draft.selection)

            owner.remove(LOCAL, A)
            val next = ShareRecipientsSession(owner)
            val nextStatus = status(device(A), device(B))
            val result = load(next, nextStatus)

            assertEquals(emptySet<String>(), result.saved)
            assertEquals(emptySet<String>(), next.draft.selection)
            assertTrue(storage.values.containsKey(LOCAL))
            assertEquals(emptySet<String>(), storage.values[LOCAL])
        }

    @Test
    fun recreationCannotRestoreRemovedId() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val owner = FileShareRecipients(storage, Dispatchers.Unconfined)
            val session = ShareRecipientsSession(owner)
            load(session, status(device(A), device(B)))
            assertEquals(setOf(A, B), session.draft.selection)

            owner.remove(LOCAL, B)
            val recreated = ShareRecipientsSession(owner)
            recreated.draft.restore(1L, initialized = true, selection = setOf(A, B))
            val afterRemoval = status(device(A), device(B, revoked = true))
            val result = load(recreated, afterRemoval)

            assertNotNull(result)
            assertEquals(setOf(A), result.saved)
            assertEquals(setOf(A), recreated.draft.selection)
            assertEquals(setOf(A), storage.values[LOCAL])
        }

    @Test
    fun textShareDoesNotReadOrWriteRememberedSelection() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(B) }
            val session = session(storage)
            val status = status(device(A), device(B, online = false))
            session.draft.newDraft()

            val ownerToken = session.beginLoad(isFile = false)
            assertNull(ownerToken)
            var sent: List<String>? = null
            val targets = session.prepareTextSend(status)
            val outcome =
                session.sendText(targets.orEmpty()) {
                    sent = it
                    ShareOutcome.STARTED
                }

            assertEquals(listOf(A), sent)
            assertEquals(ShareOutcome.STARTED, outcome)
            assertEquals(0, storage.reads)
            assertEquals(0, storage.writes)
            assertEquals(setOf(B), storage.values[LOCAL])
            assertEquals(emptySet<String>(), session.draft.selection)
            assertFalse(session.draft.initialized)
        }

    @Test
    fun nonRunningStatusIsIgnored() =
        runTest {
            val storage = FakeStorage().apply { values[LOCAL] = setOf(A, B) }
            val session = session(storage)
            val token = session.beginLoad(isFile = true)
            assertNotNull(token)

            val result = session.reconcileFiles(status(device(A), running = false), token!!)

            assertNull(result)
            assertEquals(setOf(A, B), storage.values[LOCAL])
        }

    private fun session(storage: FakeStorage): ShareRecipientsSession =
        ShareRecipientsSession(FileShareRecipients(storage, Dispatchers.Unconfined))

    private suspend fun load(
        session: ShareRecipientsSession,
        status: Local.GetStatusResponse,
    ): FileShareRecipients.ReconcileResult {
        val token = session.beginLoad(isFile = true)
        assertNotNull(token)
        val result = session.reconcileFiles(status, token!!)
        assertNotNull(result)
        assertTrue(result!!.applied)
        session.applyFileStatus(status, result.saved)
        return result
    }

    private fun status(
        vararg devices: Local.Device,
        running: Boolean = true,
    ): Local.GetStatusResponse =
        Local.GetStatusResponse
            .newBuilder()
            .setDeviceId(LOCAL)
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
