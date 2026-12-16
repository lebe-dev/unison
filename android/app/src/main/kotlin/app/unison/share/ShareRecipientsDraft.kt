package app.unison.share

import unison.local.v1.Local

/** Selection rules of the file-share and text share targets. */
object ShareRecipientRules {
    /** Every paired non-revoked peer ID, including offline devices. */
    fun pairedIds(status: Local.GetStatusResponse): Set<String> =
        status.devicesList
            .asSequence()
            .filter { !it.revoked && it.deviceId.isNotEmpty() }
            .map { it.deviceId }
            .toSet()

    /** First-share file defaults: online Personal devices only, Friends stay unchecked. */
    fun defaultFileSelection(status: Local.GetStatusResponse): Set<String> =
        status.devicesList
            .asSequence()
            .filter {
                !it.revoked &&
                    it.deviceId.isNotEmpty() &&
                    it.role == Local.Role.ROLE_PERSONAL &&
                    it.online
            }.map { it.deviceId }
            .toSet()

    /** Restores saved file IDs that are still paired and not revoked, including offline ones. */
    fun restoreFileSelection(
        status: Local.GetStatusResponse,
        saved: Set<String>,
    ): Set<String> = saved.intersect(pairedIds(status))

    /** Checked paired non-revoked IDs of a file draft, including offline ones. */
    fun checkedFileSelection(
        status: Local.GetStatusResponse,
        selection: Set<String>,
    ): Set<String> = selection.intersect(pairedIds(status))

    /** Online checked file recipients; only these are passed to the sender. */
    fun fileTargets(
        status: Local.GetStatusResponse,
        selection: Set<String>,
    ): List<String> =
        status.devicesList
            .asSequence()
            .filter { device ->
                !device.revoked &&
                    device.online &&
                    device.deviceId in selection &&
                    (device.role == Local.Role.ROLE_PERSONAL || device.role == Local.Role.ROLE_FRIENDS)
            }.map { it.deviceId }
            .distinct()
            .toList()

    /** Every online Personal device receives text shares. */
    fun textTargets(status: Local.GetStatusResponse): List<String> =
        status.devicesList
            .asSequence()
            .filter {
                !it.revoked &&
                    it.deviceId.isNotEmpty() &&
                    it.role == Local.Role.ROLE_PERSONAL &&
                    it.online
            }.map { it.deviceId }
            .distinct()
            .toList()
}

/** Recipient state of one share draft, independent of Android UI types. */
class ShareDraft {
    /** Token of one status load, bound to the draft it started from. */
    class LoadToken internal constructor(
        internal val generation: Long,
        internal val request: Long,
    )

    var generation: Long = 0L
        private set
    var initialized: Boolean = false
        private set
    var selection: Set<String> = emptySet()
        private set
    private var activeLoad = 0L
    private var nextLoad = 0L

    /** Starts a fresh draft for a replacement share intent and invalidates old loads and sends. */
    fun newDraft(): Long {
        generation += 1
        initialized = false
        selection = emptySet()
        activeLoad = 0L
        return generation
    }

    /** Restores the draft after an activity recreation. */
    fun restore(
        generation: Long,
        initialized: Boolean,
        selection: Set<String>,
    ) {
        this.generation = generation
        this.initialized = initialized
        this.selection = selection.toSet()
        activeLoad = 0L
    }

    /** Starts a status load and invalidates the previous load token. */
    fun beginLoad(): LoadToken {
        nextLoad += 1
        activeLoad = nextLoad
        return LoadToken(generation, activeLoad)
    }

    /** True while [token] belongs to the current draft and the latest load request. */
    fun isCurrent(token: LoadToken): Boolean = token.generation == generation && token.request == activeLoad

    /** Drops the active load so its late result is ignored. */
    fun cancelLoad() {
        activeLoad = 0L
    }

    fun toggle(
        deviceId: String,
        selected: Boolean,
    ) {
        if (deviceId.isEmpty()) {
            return
        }
        selection = if (selected) selection + deviceId else selection - deviceId
    }

    fun drop(deviceId: String) {
        if (deviceId.isEmpty()) {
            return
        }
        selection = selection - deviceId
    }

    /**
     * Applies a successful running status to a file draft. The first usable status
     * restores [saved] IDs or first-share defaults. Later refreshes preserve active
     * edits and drop IDs that are no longer paired and not revoked.
     */
    fun applyStatus(
        status: Local.GetStatusResponse,
        saved: Set<String>?,
    ): Boolean {
        if (!status.running) {
            return false
        }
        val paired = ShareRecipientRules.pairedIds(status)
        selection =
            if (initialized) {
                selection.intersect(paired)
            } else {
                initialized = true
                if (saved != null) {
                    ShareRecipientRules.restoreFileSelection(status, saved)
                } else {
                    ShareRecipientRules.defaultFileSelection(status)
                }
            }
        return true
    }
}

/** Prepares and confirms a file share: the preference is saved before dispatch. */
object ShareFileSend {
    data class Prepared(
        val localDeviceId: String,
        val remembered: Set<String>,
        val targets: List<String>,
    )

    /** Captures checked paired IDs and online targets, or null when no online checked device exists. */
    fun prepare(
        status: Local.GetStatusResponse,
        selection: Set<String>,
    ): Prepared? {
        if (!status.running) {
            return null
        }
        val targets = ShareRecipientRules.fileTargets(status, selection)
        if (targets.isEmpty()) {
            return null
        }
        val remembered = ShareRecipientRules.checkedFileSelection(status, selection)
        return Prepared(status.deviceId, remembered, targets)
    }

    /** Saves the confirmed selection off the UI thread, then hands only online targets to [send]. */
    suspend fun confirmAndSend(
        recipients: FileShareRecipients,
        prepared: Prepared,
        send: suspend (List<String>) -> ShareOutcome,
    ): ShareOutcome {
        recipients.save(prepared.localDeviceId, prepared.remembered)
        return send(prepared.targets)
    }
}

/** Recipient behavior of the share target, shared by the activity and JVM tests. */
class ShareRecipientsSession(
    private val recipients: FileShareRecipients,
) {
    val draft = ShareDraft()

    /** Starts a load; text shares do not read the file-share preference. */
    fun beginLoad(isFile: Boolean): FileShareRecipients.StatusToken? = if (isFile) recipients.beginStatusRead() else null

    /** Reconciles a running file status with the preference, or null when it cannot apply. */
    suspend fun reconcileFiles(
        status: Local.GetStatusResponse,
        token: FileShareRecipients.StatusToken,
    ): FileShareRecipients.ReconcileResult? {
        if (!status.running) {
            return null
        }
        return recipients.reconcile(token, status)
    }

    /** Applies a reconciled status to the active file draft. */
    fun applyFileStatus(
        status: Local.GetStatusResponse,
        saved: Set<String>?,
    ): Boolean = draft.applyStatus(status, saved)

    fun toggle(
        deviceId: String,
        selected: Boolean,
    ) {
        draft.toggle(deviceId, selected)
    }

    fun drop(deviceId: String) {
        draft.drop(deviceId)
    }

    fun prepareFileSend(status: Local.GetStatusResponse): ShareFileSend.Prepared? = ShareFileSend.prepare(status, draft.selection)

    suspend fun sendPreparedFiles(
        prepared: ShareFileSend.Prepared,
        send: suspend (List<String>) -> ShareOutcome,
    ): ShareOutcome = ShareFileSend.confirmAndSend(recipients, prepared, send)

    /** Sends files through the save-on-Send flow, or null when no online checked recipient exists. */
    suspend fun sendFiles(
        status: Local.GetStatusResponse,
        send: suspend (List<String>) -> ShareOutcome,
    ): ShareOutcome? {
        val prepared = prepareFileSend(status) ?: return null
        return sendPreparedFiles(prepared, send)
    }

    /** Online Personal recipients of a text share, or null when none is available. */
    fun prepareTextSend(status: Local.GetStatusResponse): List<String>? {
        if (!status.running) {
            return null
        }
        return ShareRecipientRules
            .textTargets(status)
            .ifEmpty { null }
    }

    /** Text shares do not touch the remembered file-share selection. */
    suspend fun sendText(
        targets: List<String>,
        send: suspend (List<String>) -> ShareOutcome,
    ): ShareOutcome = send(targets)
}
