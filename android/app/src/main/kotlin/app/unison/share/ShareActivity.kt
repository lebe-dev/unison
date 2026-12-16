package app.unison.share

import android.content.Intent
import android.os.Bundle
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.lifecycleScope
import app.unison.R
import app.unison.core.CoreApi
import app.unison.core.CoreException
import app.unison.core.RunningCore
import app.unison.ui.screens.ShareScreen
import app.unison.ui.state.CoreFailure
import app.unison.ui.state.CoreState
import app.unison.ui.theme.UnisonTheme
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlin.coroutines.cancellation.CancellationException

/** Share target: sends content of another app to the paired devices. */
class ShareActivity : ComponentActivity() {
    private lateinit var core: CoreApi
    private lateinit var recipients: FileShareRecipients
    private lateinit var session: ShareRecipientsSession
    private var content by mutableStateOf<ShareContent?>(null)
    private var state by mutableStateOf(CoreState())
    private var selection by mutableStateOf<Set<String>>(emptySet())
    private var sending by mutableStateOf(false)
    private var localDeviceId = ""
    private var loadJob: Job? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        core = RunningCore(this)
        recipients = FileShareRecipients.shared(this)
        session = ShareRecipientsSession(recipients)
        if (savedInstanceState != null) {
            session.draft.restore(
                savedInstanceState.getLong(KEY_GENERATION, 0L),
                savedInstanceState.getBoolean(KEY_INITIALIZED),
                savedInstanceState.getStringArrayList(KEY_SELECTION)?.toSet().orEmpty(),
            )
            selection = session.draft.selection
        }
        lifecycleScope.launch {
            recipients.removals.collect { removed ->
                if (content is ShareContent.Files && removed.localDeviceId == localDeviceId) {
                    session.drop(removed.deviceId)
                    selection = session.draft.selection
                }
            }
        }
        setContent {
            UnisonTheme {
                content?.let { shared ->
                    ShareScreen(
                        content = shared,
                        state = state,
                        selection = selection,
                        sending = sending,
                        onToggle = ::toggle,
                        onSend = ::send,
                        onRetry = ::load,
                        onClose = ::finish,
                    )
                }
            }
        }
        takeContent(intent, resetDraft = savedInstanceState == null)
    }

    override fun onStart() {
        super.onStart()
        if (content != null) {
            load()
        }
    }

    /**
     * The activity is a single instance, so another share reaches the running
     * one: the content is replaced and a fresh draft is initialized.
     */
    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        takeContent(intent, resetDraft = true)
        if (content != null) {
            load()
        }
    }

    /** Reads the shared content and closes the screen when it carries nothing to send. */
    private fun takeContent(
        intent: Intent?,
        resetDraft: Boolean,
    ) {
        val metrics = resources.displayMetrics
        val shared =
            ShareIntents.read(
                intent,
                contentResolver,
                metrics.widthPixels,
                metrics.heightPixels,
                referrer?.host ?: callingPackage,
                blockedAuthority = "$packageName.files",
            )
        if (shared == null) {
            Toast.makeText(this, R.string.share_empty, Toast.LENGTH_SHORT).show()
            finish()
            return
        }
        content = shared
        if (resetDraft) {
            session.draft.newDraft()
            selection = session.draft.selection
            sending = false
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putLong(KEY_GENERATION, session.draft.generation)
        outState.putBoolean(KEY_INITIALIZED, session.draft.initialized)
        outState.putStringArrayList(KEY_SELECTION, ArrayList(session.draft.selection))
    }

    /** Reads the devices of the core. */
    private fun load() {
        val shared = content ?: return
        loadJob?.cancel()
        state = state.copy(loading = true, failure = null)
        val loadToken = session.draft.beginLoad()
        val ownerToken = session.beginLoad(shared is ShareContent.Files)
        loadJob =
            lifecycleScope.launch {
                val status =
                    try {
                        core.status()
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        if (session.draft.isCurrent(loadToken)) {
                            state = CoreState(loading = false, failure = failureOf(e))
                        }
                        return@launch
                    }
                if (!session.draft.isCurrent(loadToken)) {
                    return@launch
                }
                if (!status.running) {
                    state = CoreState(loading = false, failure = CoreFailure.STOPPED)
                    return@launch
                }
                if (shared is ShareContent.Files) {
                    val result = session.reconcileFiles(status, ownerToken ?: return@launch)
                    if (!session.draft.isCurrent(loadToken)) {
                        return@launch
                    }
                    if (result == null || !result.applied) {
                        state = state.copy(loading = false)
                        return@launch
                    }
                    localDeviceId = status.deviceId
                    state = CoreState(loading = false, status = status)
                    session.applyFileStatus(status, result.saved)
                    selection = session.draft.selection
                } else {
                    localDeviceId = status.deviceId
                    state = CoreState(loading = false, status = status)
                }
            }
    }

    private fun toggle(
        deviceId: String,
        selected: Boolean,
    ) {
        session.toggle(deviceId, selected)
        selection = session.draft.selection
    }

    /** Saves the file selection on Send, hands the content to the core and closes when it started. */
    private fun send() {
        val shared = content ?: return
        if (sending) {
            return
        }
        val status = state.status ?: return
        if (!status.running) {
            return
        }
        val generation = session.draft.generation
        when (shared) {
            is ShareContent.Files -> {
                val prepared = session.prepareFileSend(status) ?: return
                sending = true
                lifecycleScope.launch {
                    val outcome =
                        session.sendPreparedFiles(prepared) { targets ->
                            ShareSender.send(this@ShareActivity, shared, targets)
                        }
                    if (session.draft.generation == generation) {
                        showOutcome(outcome)
                    }
                }
            }
            is ShareContent.Text -> {
                val targets = session.prepareTextSend(status) ?: return
                sending = true
                lifecycleScope.launch {
                    val outcome =
                        session.sendText(targets) {
                            ShareSender.send(this@ShareActivity, shared, it)
                        }
                    if (session.draft.generation == generation) {
                        showOutcome(outcome)
                    }
                }
            }
        }
    }

    private fun showOutcome(outcome: ShareOutcome) {
        sending = false
        Toast.makeText(this, outcome.message, Toast.LENGTH_SHORT).show()
        if (outcome == ShareOutcome.STARTED) {
            finish()
        }
    }

    private fun failureOf(e: Exception): CoreFailure =
        if (e is CoreException && e.isNotRunning) CoreFailure.STOPPED else CoreFailure.UNAVAILABLE

    private companion object {
        const val KEY_SELECTION = "selection"
        const val KEY_INITIALIZED = "initialized"
        const val KEY_GENERATION = "generation"
    }
}
