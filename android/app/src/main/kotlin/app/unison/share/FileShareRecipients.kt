package app.unison.share

import android.content.Context
import app.unison.service.UnisonSettings
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow
import kotlinx.coroutines.flow.asSharedFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import unison.local.v1.Local
import java.util.concurrent.atomic.AtomicLong

/** Persistent storage of the confirmed file-share recipients, keyed by the local device ID. */
interface FileShareRecipientStorage {
    /** Stored peer device IDs of [localDeviceId], or null when no file share was confirmed there. */
    fun read(localDeviceId: String): Set<String>?

    /** Stores [deviceIds] of [localDeviceId]; an empty set is a saved empty selection. */
    fun write(
        localDeviceId: String,
        deviceIds: Set<String>,
    )
}

/**
 * App-private preferences in `unison.settings`. The key of a local device is
 * `share.file_recipients.<localDeviceId>` and holds a string set of peer device IDs.
 */
class SharedPreferencesFileShareRecipientStorage(
    context: Context,
) : FileShareRecipientStorage {
    private val context = context.applicationContext

    private fun preferences() =
        try {
            context.getSharedPreferences(UnisonSettings.FILE, Context.MODE_PRIVATE)
        } catch (_: RuntimeException) {
            // An unavailable preference file falls back to the first-share defaults.
            null
        }

    override fun read(localDeviceId: String): Set<String>? {
        if (localDeviceId.isEmpty()) {
            return null
        }
        return try {
            val prefs = preferences() ?: return null
            val key = key(localDeviceId)
            if (!prefs.contains(key)) {
                return null
            }
            // Copy before returning, because the stored set must never be mutated.
            prefs.getStringSet(key, null)?.toSet()
        } catch (_: RuntimeException) {
            // A malformed value is treated as absent storage.
            null
        }
    }

    override fun write(
        localDeviceId: String,
        deviceIds: Set<String>,
    ) {
        if (localDeviceId.isEmpty()) {
            return
        }
        val prefs = preferences() ?: return
        val copy = deviceIds.toSet()
        val saved = prefs.edit().putStringSet(key(localDeviceId), copy).commit()
        check(saved) { "cannot save file share recipients" }
    }

    companion object {
        fun key(localDeviceId: String): String = UnisonSettings.KEY_FILE_SHARE_RECIPIENTS_PREFIX + localDeviceId
    }
}

/** Owner of the remembered file-share recipients shared by the app state and the share target. */
class FileShareRecipients(
    private val storage: FileShareRecipientStorage,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) {
    /** Token of a status read, so stale responses can be ignored during reconciliation. */
    class StatusToken internal constructor(
        internal val sequence: Long,
        internal val revision: Long,
    )

    data class ReconcileResult(
        val applied: Boolean,
        val saved: Set<String>?,
    )

    data class RemovedRecipient(
        val localDeviceId: String,
        val deviceId: String,
    )

    private data class DeviceState(
        var eligible: Set<String>? = null,
        var removed: Map<String, Long> = emptyMap(),
        var lastStatusSequence: Long = 0,
    )

    private val mutex = Mutex()
    private val revision = AtomicLong(0)
    private val statusSequence = AtomicLong(0)
    private val devices = mutableMapOf<String, DeviceState>()
    private val mutableRemovals = MutableSharedFlow<RemovedRecipient>(extraBufferCapacity = 32)

    /** IDs dropped from the saved preference or from the known paired set. */
    val removals: SharedFlow<RemovedRecipient> = mutableRemovals.asSharedFlow()

    @Volatile
    private var lastLocalDeviceId: String = ""

    /** Starts a status read; pass the token to [reconcile] with the resulting status. */
    fun beginStatusRead(): StatusToken = StatusToken(statusSequence.incrementAndGet(), revision.get())

    /**
     * Reconciles the saved selection with a successful running status. The saved IDs
     * are intersected with paired non-revoked IDs, including offline ones, and a
     * cleaned set is written back. An absent record stays absent, while a saved empty
     * set stays empty. Stale or non-running statuses are ignored.
     */
    suspend fun reconcile(
        token: StatusToken,
        status: Local.GetStatusResponse,
    ): ReconcileResult {
        if (!status.running || status.deviceId.isEmpty()) {
            return ReconcileResult(applied = false, saved = null)
        }
        val localDeviceId = status.deviceId
        val eligible = ShareRecipientRules.pairedIds(status)
        val removed = mutableSetOf<String>()
        val result =
            mutex.withLock {
                if (token.revision != revision.get()) {
                    return@withLock ReconcileResult(applied = false, saved = null)
                }
                val state = stateOf(localDeviceId)
                if (token.sequence <= state.lastStatusSequence) {
                    return@withLock ReconcileResult(applied = false, saved = null)
                }
                removed += state.eligible?.minus(eligible).orEmpty()
                state.lastStatusSequence = token.sequence
                state.eligible = eligible
                state.removed = state.removed.filterKeys { it !in eligible }
                lastLocalDeviceId = localDeviceId
                val raw = readStorage(localDeviceId)
                if (raw == null) {
                    return@withLock ReconcileResult(applied = true, saved = null)
                }
                val saved = raw.toSet()
                val cleaned = saved.intersect(eligible)
                if (cleaned != saved) {
                    removed += saved - cleaned
                    writeStorage(localDeviceId, cleaned)
                }
                ReconcileResult(applied = true, saved = cleaned)
            }
        removed.forEach { id -> mutableRemovals.tryEmit(RemovedRecipient(localDeviceId, id)) }
        return result
    }

    /**
     * Removes [deviceId] from the saved preference of [localDeviceId] after a local
     * revoke or a confirmed removal. A missing record stays missing, while removing
     * the last saved ID keeps the saved empty set.
     */
    suspend fun remove(
        localDeviceId: String,
        deviceId: String,
    ) {
        if (deviceId.isEmpty()) {
            return
        }
        val removedAt = revision.incrementAndGet()
        val localId = localDeviceId.ifEmpty { lastLocalDeviceId }
        val changed =
            mutex.withLock {
                if (localId.isEmpty()) {
                    return@withLock false
                }
                val state = stateOf(localId)
                state.removed = state.removed + (deviceId to removedAt)
                state.eligible = state.eligible?.minus(deviceId)
                val saved = readStorage(localId)
                if (saved != null && deviceId in saved) {
                    writeStorage(localId, saved - deviceId)
                }
                true
            }
        if (changed) {
            mutableRemovals.tryEmit(RemovedRecipient(localId, deviceId))
        }
    }

    /**
     * Saves the confirmed file-share selection of [localDeviceId]. The selection is
     * filtered against the latest known paired set and removed IDs, so cleanup wins
     * over a stale draft or an overlapping Send. A failed write does not throw.
     */
    suspend fun save(
        localDeviceId: String,
        checkedIds: Set<String>,
    ): Set<String>? {
        if (localDeviceId.isEmpty()) {
            return null
        }
        val original = checkedIds.toSet()
        if (original.isEmpty()) {
            return null
        }
        return mutex.withLock {
            val state = stateOf(localDeviceId)
            var candidate = original
            state.eligible?.let { candidate = candidate.intersect(it) }
            if (state.removed.isNotEmpty()) {
                candidate = candidate - state.removed.keys
            }
            if (candidate.isEmpty()) {
                return@withLock null
            }
            writeStorage(localDeviceId, candidate)
            lastLocalDeviceId = localDeviceId
            candidate
        }
    }

    private fun stateOf(localDeviceId: String): DeviceState = devices.getOrPut(localDeviceId) { DeviceState() }

    private suspend fun readStorage(localDeviceId: String): Set<String>? =
        try {
            withContext(ioDispatcher) { storage.read(localDeviceId)?.toSet() }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // Unavailable or malformed storage falls back to the first-share defaults.
            null
        }

    private suspend fun writeStorage(
        localDeviceId: String,
        deviceIds: Set<String>,
    ): Boolean =
        try {
            withContext(ioDispatcher) { storage.write(localDeviceId, deviceIds.toSet()) }
            true
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // A failed preference write does not block an otherwise valid send.
            false
        }

    companion object {
        @Volatile
        private var sharedInstance: FileShareRecipients? = null

        /** The single preference owner of the process, shared by the app and the share target. */
        fun shared(context: Context): FileShareRecipients =
            sharedInstance ?: synchronized(this) {
                sharedInstance ?: FileShareRecipients(
                    SharedPreferencesFileShareRecipientStorage(context.applicationContext),
                ).also { sharedInstance = it }
            }
    }
}
