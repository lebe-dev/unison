package app.unison.ui.state

import app.unison.R
import app.unison.clipboard.HeldItems
import app.unison.clipboard.PauseRequest
import app.unison.core.CoreApi
import app.unison.core.CoreException
import app.unison.history.HistorySaver
import app.unison.history.HistorySender
import app.unison.share.FileShareRecipientStorage
import app.unison.share.FileShareRecipients
import com.google.protobuf.ByteString
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceUntilIdle
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import unison.local.v1.Local
import unison.mobile.v1.Mobile

@OptIn(kotlinx.coroutines.ExperimentalCoroutinesApi::class)
class AppStateTest {
    private class FakeCore : CoreApi {
        var response: Local.GetStatusResponse = sampleStatus()
        var failure: Exception? = null
        var pauseFailure: Exception? = null
        var statusCalls = 0
        val pauses = mutableListOf<Pair<Local.PauseMode, Long>>()
        val names = mutableListOf<String>()
        var history: List<Local.HistoryItem> = emptyList()
        var historyFailure: Exception? = null
        val historyCalls = mutableListOf<Pair<Local.Kind, String>>()
        val historyLimits = mutableListOf<Int>()
        val historyScreenshotFilters = mutableListOf<Local.ScreenshotFilter>()
        val copied = mutableListOf<String>()
        val deleted = mutableListOf<String>()
        val applied = mutableListOf<String>()
        var clearCalls = 0
        var clearFailure: Exception? = null
        var settings: Local.Settings = Local.Settings.getDefaultInstance()
        val selfConfirmations = mutableListOf<Pair<Local.ConfirmationScope, Boolean>>()
        val confirmations = mutableListOf<DeviceConfirmation>()
        val deviceRemoteSettings = mutableListOf<Pair<String, Boolean>>()
        val allowRemoteSettings = mutableListOf<Boolean>()
        var remoteSettingsFailure: Exception? = null
        val sentrySettings = mutableListOf<Boolean>()
        val journalSettings = mutableListOf<Boolean>()
        val stripTrackingSettings = mutableListOf<Boolean>()
        var confirmationFailure: Exception? = null
        var revokeFailure: Exception? = null
        val revoked = mutableListOf<String>()
        val renamed = mutableListOf<Pair<String, String>>()
        var requests: List<Local.ShareRequest> = emptyList()
        var requestsFailure: Exception? = null
        val decided = mutableListOf<Pair<String, Boolean>>()

        override suspend fun status(): Local.GetStatusResponse {
            statusCalls++
            failure?.let { throw it }
            return response
        }

        override suspend fun setDeviceName(name: String): Local.Settings {
            names += name
            return Local.Settings.getDefaultInstance()
        }

        override suspend fun setPause(
            mode: Local.PauseMode,
            untilUnixMs: Long,
        ): Local.Pause {
            pauseFailure?.let { throw it }
            pauses += mode to untilUnixMs
            return Local.Pause
                .newBuilder()
                .setPaused(true)
                .build()
        }

        override suspend fun listHistory(
            kind: Local.Kind,
            deviceId: String,
            limit: Int,
            screenshotFilter: Local.ScreenshotFilter,
        ): Local.ListHistoryResponse {
            historyCalls += kind to deviceId
            historyLimits += limit
            historyScreenshotFilters += screenshotFilter
            historyFailure?.let { throw it }
            val selected =
                history.filter { item ->
                    val kindMatches = kind == Local.Kind.KIND_UNSPECIFIED || item.item.kind == kind
                    val screenshotMatches =
                        when (screenshotFilter) {
                            Local.ScreenshotFilter.SCREENSHOT_FILTER_ONLY -> item.item.screenshot
                            Local.ScreenshotFilter.SCREENSHOT_FILTER_EXCLUDE -> !item.item.screenshot
                            else -> true
                        }
                    kindMatches && screenshotMatches
                }
            return Local.ListHistoryResponse
                .newBuilder()
                .addAllItems(selected)
                .build()
        }

        override suspend fun historyThumbnail(
            id: String,
            maxSide: Int,
        ): Local.GetHistoryThumbnailResponse {
            historyFailure?.let { throw it }
            return Local.GetHistoryThumbnailResponse
                .newBuilder()
                .setWidth(1)
                .setHeight(1)
                .setRgba(ByteString.copyFrom(byteArrayOf(0, 0, 0, 0)))
                .build()
        }

        override suspend fun copyHistoryItem(id: String) {
            copied += id
        }

        override suspend fun deleteHistoryItem(id: String) {
            deleted += id
        }

        override suspend fun clearHistory(): Local.ClearHistoryResponse {
            clearCalls++
            clearFailure?.let { throw it }
            return Local.ClearHistoryResponse
                .newBuilder()
                .setRemoved(2L)
                .build()
        }

        override suspend fun applyHistoryItem(id: String) {
            applied += id
        }

        override suspend fun settings(): Local.Settings = settings

        val inactivityThresholds = mutableListOf<Long>()
        var inactivityThresholdFailure: Exception? = null

        override suspend fun setInactivityThresholdDays(days: Long): Local.Settings {
            inactivityThresholds += days
            inactivityThresholdFailure?.let { throw it }
            settings = settings.toBuilder().setInactivityThresholdDays(days).build()
            return settings
        }

        override suspend fun setSentryEnabled(enabled: Boolean): Local.Settings {
            sentrySettings += enabled
            settings = settings.toBuilder().setSentryEnabled(enabled).build()
            return settings
        }

        override suspend fun setJournalEnabled(enabled: Boolean): Local.Settings {
            journalSettings += enabled
            settings = settings.toBuilder().setJournalEnabled(enabled).build()
            return settings
        }

        override suspend fun setStripTracking(enabled: Boolean): Local.Settings {
            stripTrackingSettings += enabled
            settings = settings.toBuilder().setStripTracking(enabled).build()
            return settings
        }

        val bluetoothEnabledSettings = mutableListOf<Boolean>()
        val bluetoothPreferTextSettings = mutableListOf<Boolean>()
        var bluetoothFailure: Exception? = null

        override suspend fun setBluetoothEnabled(enabled: Boolean): Local.Settings {
            bluetoothFailure?.let { throw it }
            bluetoothEnabledSettings += enabled
            settings = settings.toBuilder().setBluetoothEnabled(enabled).build()
            return settings
        }

        override suspend fun setBluetoothPreferText(preferText: Boolean): Local.Settings {
            bluetoothFailure?.let { throw it }
            bluetoothPreferTextSettings += preferText
            settings = settings.toBuilder().setBluetoothPreferText(preferText).build()
            return settings
        }

        var relay: Local.Relay = Local.Relay.getDefaultInstance()
        var relayFailure: Exception? = null
        val relaySaved = mutableListOf<Triple<String, String?, Boolean?>>()
        var relayOffCalls = 0

        override suspend fun relay(): Local.Relay {
            relayFailure?.let { throw it }
            return relay
        }

        override suspend fun setRelay(
            url: String,
            token: String?,
            filesOnRequest: Boolean?,
        ): Local.Relay {
            relayFailure?.let { throw it }
            relaySaved += Triple(url, token, filesOnRequest)
            relay =
                relay
                    .toBuilder()
                    .setUrl(url)
                    .setTokenSet(token != null || relay.tokenSet)
                    .setFilesOnRequest(filesOnRequest ?: relay.filesOnRequest)
                    .build()
            return relay
        }

        override suspend fun relayOff(): Local.Relay {
            relayFailure?.let { throw it }
            relayOffCalls++
            relay = Local.Relay.getDefaultInstance()
            return relay
        }

        var relayCheck: Local.TestRelayResponse = Local.TestRelayResponse.getDefaultInstance()
        val relayChecks = mutableListOf<Pair<String, String?>>()

        override suspend fun testRelay(
            url: String,
            token: String?,
        ): Local.TestRelayResponse {
            relayFailure?.let { throw it }
            relayChecks += url to token
            return relayCheck
        }

        override suspend fun setSelfConfirmation(
            scope: Local.ConfirmationScope,
            require: Boolean,
        ): Local.Settings {
            selfConfirmations += scope to require
            settings =
                when (scope) {
                    Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES ->
                        settings.toBuilder().setRequireFileConfirmation(require).build()
                    else -> settings.toBuilder().setRequireConfirmation(require).build()
                }
            return settings
        }

        override suspend fun setDeviceConfirmation(
            deviceId: String,
            scope: Local.ConfirmationScope,
            side: Local.ConfirmationSide,
            require: Boolean,
        ) {
            confirmationFailure?.let { throw it }
            confirmations += DeviceConfirmation(deviceId, scope, side, require)
        }

        override suspend fun setDeviceRemoteSettings(
            deviceId: String,
            allow: Boolean,
        ) {
            remoteSettingsFailure?.let { throw it }
            deviceRemoteSettings += deviceId to allow
        }

        override suspend fun setAllowRemoteSettings(allow: Boolean): Local.Settings {
            remoteSettingsFailure?.let { throw it }
            allowRemoteSettings += allow
            settings = settings.toBuilder().setAllowRemoteSettings(allow).build()
            return settings
        }

        override suspend fun revokeDevice(deviceId: String) {
            revokeFailure?.let { throw it }
            revoked += deviceId
        }

        val restored = mutableListOf<String>()
        var restoreFailure: Exception? = null

        override suspend fun restoreDevice(deviceId: String): Local.Device {
            restored += deviceId
            restoreFailure?.let { throw it }
            val current =
                response.devicesList.firstOrNull { it.deviceId == deviceId }
                    ?: Local.Device
                        .newBuilder()
                        .setDeviceId(deviceId)
                        .build()
            val cleared = current.toBuilder().setRestricted(false).build()
            response =
                response
                    .toBuilder()
                    .clearDevices()
                    .addAllDevices(response.devicesList.map { if (it.deviceId == deviceId) cleared else it })
                    .build()
            return cleared
        }

        override suspend fun renameDevice(
            deviceId: String,
            name: String,
        ): Local.Device {
            renamed += deviceId to name
            return Local.Device
                .newBuilder()
                .setDeviceId(deviceId)
                .setName(name)
                .build()
        }

        override suspend fun fetchHistoryItem(
            id: String,
            path: String,
        ): Local.FetchHistoryItemResponse = Local.FetchHistoryItemResponse.getDefaultInstance()

        val sentFiles = mutableListOf<Pair<List<String>, List<String>>>()

        override suspend fun sendFiles(
            paths: List<String>,
            deviceIds: List<String>,
            screenshot: Boolean,
        ): Local.SendFilesResponse {
            sentFiles += paths to deviceIds
            return Local.SendFilesResponse.getDefaultInstance()
        }

        override suspend fun listTransfers(): Local.ListTransfersResponse = Local.ListTransfersResponse.getDefaultInstance()

        override suspend fun cancelTransfer(id: String) = Unit

        override suspend fun requests(): Local.ListRequestsResponse {
            requestsFailure?.let { throw it }
            return Local.ListRequestsResponse
                .newBuilder()
                .addAllRequests(requests)
                .build()
        }

        override suspend fun decideRequest(
            id: String,
            accept: Boolean,
        ) {
            requestsFailure?.let { throw it }
            decided += id to accept
            requests = requests.filter { it.id != id }
        }

        var window: Local.PairingWindow =
            Local.PairingWindow
                .newBuilder()
                .setOpen(true)
                .setAddr("192.168.1.5:41234")
                .setExpiresAtUnixMs(System.currentTimeMillis() + WINDOW_MS)
                .build()
        var qr: Local.PairingQr =
            Local.PairingQr
                .newBuilder()
                .setUri("unison://pair?v=1&id=00&fp=00&t=00&a=192.168.1.5:41234&role=personal")
                .setExpiresAtUnixMs(System.currentTimeMillis() + WINDOW_MS)
                .build()
        var candidates: List<Local.PairingCandidate> = emptyList()
        var scanFailure: Exception? = null
        val openedRoles = mutableListOf<Local.Role>()
        val started = mutableListOf<String>()
        val confirmed = mutableListOf<String>()
        val rejected = mutableListOf<String>()
        val scanned = mutableListOf<String>()
        var closeCalls = 0

        override suspend fun openPairingWindow(role: Local.Role): Local.PairingWindow {
            openedRoles += role
            return window
        }

        override suspend fun extendPairingWindow(): Local.PairingWindow {
            window = window.toBuilder().setExpiresAtUnixMs(System.currentTimeMillis() + WINDOW_MS).build()
            return window
        }

        override suspend fun closePairingWindow() {
            closeCalls++
        }

        override suspend fun pairingQr(addrs: List<String>): Local.PairingQr = qr

        override suspend fun scanPairingQr(uri: String) {
            scanFailure?.let { throw it }
            scanned += uri
        }

        override suspend fun pairingCandidates(): List<Local.PairingCandidate> = candidates

        override suspend fun startPairing(addr: String) {
            started += addr
        }

        override suspend fun confirmPairing(deviceId: String) {
            confirmed += deviceId
        }

        override suspend fun rejectPairing(deviceId: String) {
            rejected += deviceId
        }

        var friendsDiscovery: Local.FriendsDiscovery = Local.FriendsDiscovery.getDefaultInstance()
        val friendsDiscoveryChanges = mutableListOf<Boolean>()

        override suspend fun setFriendsDiscovery(on: Boolean): Local.FriendsDiscovery {
            friendsDiscoveryChanges += on
            friendsDiscovery =
                if (on) {
                    Local.FriendsDiscovery
                        .newBuilder()
                        .setOn(true)
                        .setUntilUnixMs(System.currentTimeMillis() + DISCOVERY_MS)
                        .build()
                } else {
                    Local.FriendsDiscovery.getDefaultInstance()
                }
            response = response.toBuilder().setFriendsDiscovery(friendsDiscovery).build()
            return friendsDiscovery
        }

        var mediated: List<Local.MediatedPair> = emptyList()
        var mediatedFailure: Exception? = null
        val startedMediated = mutableListOf<Triple<String, String, Local.Role>>()
        val confirmedMediated = mutableListOf<Pair<String, Boolean>>()
        val rejectedMediated = mutableListOf<String>()
        val canceledMediated = mutableListOf<String>()

        override suspend fun mediatedPairs(): List<Local.MediatedPair> {
            mediatedFailure?.let { throw it }
            return mediated
        }

        override suspend fun startMediatedPair(
            peerA: String,
            peerB: String,
            role: Local.Role,
        ): Local.MediatedPair {
            mediatedFailure?.let { throw it }
            startedMediated += Triple(peerA, peerB, role)
            val pair =
                Local.MediatedPair
                    .newBuilder()
                    .setSessionId("started")
                    .setDirection(Local.MediatedPairDirection.MEDIATED_PAIR_DIRECTION_MEDIATOR)
                    .setState(Local.MediatedPairState.MEDIATED_PAIR_STATE_WAITING)
                    .setRole(role)
                    .setPeerA(mediatedDevice(peerA, "Mac"))
                    .setPeerB(mediatedDevice(peerB, "Windows"))
                    .build()
            mediated = mediated + pair
            return pair
        }

        override suspend fun confirmMediatedPair(
            sessionId: String,
            enableFriendsDiscovery: Boolean,
        ): Local.MediatedPair {
            mediatedFailure?.let { throw it }
            confirmedMediated += sessionId to enableFriendsDiscovery
            mediated = mediated.filter { it.sessionId != sessionId }
            return Local.MediatedPair
                .newBuilder()
                .setSessionId(sessionId)
                .setState(Local.MediatedPairState.MEDIATED_PAIR_STATE_AWAITING_FINISH)
                .build()
        }

        override suspend fun rejectMediatedPair(sessionId: String): Local.MediatedPair {
            mediatedFailure?.let { throw it }
            rejectedMediated += sessionId
            mediated = mediated.filter { it.sessionId != sessionId }
            return Local.MediatedPair
                .newBuilder()
                .setSessionId(sessionId)
                .setState(Local.MediatedPairState.MEDIATED_PAIR_STATE_CANCELED)
                .build()
        }

        override suspend fun cancelMediatedPair(sessionId: String): Local.MediatedPair {
            mediatedFailure?.let { throw it }
            canceledMediated += sessionId
            mediated = mediated.filter { it.sessionId != sessionId }
            return Local.MediatedPair
                .newBuilder()
                .setSessionId(sessionId)
                .setState(Local.MediatedPairState.MEDIATED_PAIR_STATE_CANCELED)
                .build()
        }
    }

    private class FakeRecipientStorage : FileShareRecipientStorage {
        val values = mutableMapOf<String, Set<String>>()
        var writes = 0

        override fun read(localDeviceId: String): Set<String>? = values[localDeviceId]

        override fun write(
            localDeviceId: String,
            deviceIds: Set<String>,
        ) {
            writes++
            values[localDeviceId] = deviceIds
        }
    }

    private class FakeSaver(
        private var saved: Int = 1,
    ) : HistorySaver {
        var failure: Exception? = null
        val ids = mutableListOf<String>()

        override suspend fun save(id: String): Int {
            ids += id
            failure?.let { throw it }
            return saved
        }
    }

    private class FakeSender : HistorySender {
        var failure: Exception? = null
        val sent = mutableListOf<Pair<String, String>>()

        override suspend fun send(
            id: String,
            deviceId: String,
        ) {
            sent += id to deviceId
            failure?.let { throw it }
        }
    }

    private val events = MutableSharedFlow<Mobile.Event>()

    @Test
    fun refreshPublishesTheStatus() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertEquals(
                "Pixel",
                state.state.value.status
                    ?.deviceName,
            )
            assertFalse(state.state.value.loading)
            assertNull(state.state.value.failure)
        }

    @Test
    fun stoppedCoreIsReported() =
        runTest {
            val core = FakeCore()
            core.failure = CoreException(CoreException.CODE_FAILED_PRECONDITION, "core is not running")
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertEquals(CoreFailure.STOPPED, state.state.value.failure)
            assertNull(state.state.value.status)
        }

    @Test
    fun otherFailureKeepsTheLastStatus() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()

            core.failure = IllegalStateException("timeout")
            state.refresh()
            advanceUntilIdle()

            assertEquals(CoreFailure.UNAVAILABLE, state.state.value.failure)
            assertEquals(
                "Pixel",
                state.state.value.status
                    ?.deviceName,
            )
        }

    @Test
    fun bluetoothSettingIsStoredAndTheStatusIsReadAgain() =
        runTest {
            val core = FakeCore()
            core.response =
                sampleStatus()
                    .toBuilder()
                    .setBluetooth(
                        Local.BluetoothState
                            .newBuilder()
                            .setSupported(true)
                            .setEnabled(true)
                            .build(),
                    ).build()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            val before = core.statusCalls

            state.setBluetoothEnabled(true)
            advanceUntilIdle()

            assertEquals(listOf(true), core.bluetoothEnabledSettings)
            assertTrue("the status was not read again", core.statusCalls > before)
            val loaded = state.state.value.status
            assertEquals(true, loaded?.bluetooth?.enabled)
        }

    @Test
    fun bluetoothPreferenceIsStored() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setBluetoothPreferText(false)
            advanceUntilIdle()

            assertEquals(listOf(false), core.bluetoothPreferTextSettings)
        }

    @Test
    fun failedBluetoothWriteIsReported() =
        runTest {
            val core = FakeCore()
            core.bluetoothFailure = CoreException(CoreException.CODE_UNAVAILABLE, "busy")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val job = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setBluetoothEnabled(true)
            advanceUntilIdle()
            job.cancel()

            assertEquals(listOf(R.string.settings_bluetooth_failed), notices)
            val loaded = state.state.value.status
            assertFalse(loaded?.bluetooth?.enabled ?: false)
        }

    @Test
    fun bluetoothEventReloadsTheStatus() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            val before = core.statusCalls

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_BLUETOOTH)
                            .build(),
                    ).build(),
            )
            advanceUntilIdle()

            assertTrue("the status was not read again", core.statusCalls > before)
        }

    @Test
    fun peerEventReloadsTheStatus() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            val before = core.statusCalls

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PEER_ONLINE)
                    .build(),
            )
            advanceUntilIdle()

            assertTrue(core.statusCalls > before)
        }

    @Test
    fun historyEventReloadsTheList() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshHistory()
            advanceUntilIdle()
            val before = core.historyCalls.size

            core.history = listOf(entry("2", Local.Kind.KIND_TEXT))
            events.emit(historyEvent())
            advanceUntilIdle()

            assertTrue("the list was not read again", core.historyCalls.size > before)
            assertEquals(1, state.history.value.items.size)
        }

    @Test
    fun clipboardEventReloadsTheList() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshHistory()
            advanceUntilIdle()
            val before = core.historyCalls.size

            events.emit(historyEvent(Local.EventKind.EVENT_KIND_CLIPBOARD))
            advanceUntilIdle()

            assertTrue("the list was not read again", core.historyCalls.size > before)
        }

    @Test
    fun pauseIsSentAndReloaded() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setPause(PauseRequest(Local.PauseMode.PAUSE_MODE_UNTIL, 42L))
            advanceUntilIdle()

            assertEquals(listOf(Local.PauseMode.PAUSE_MODE_UNTIL to 42L), core.pauses)
            assertEquals(1, core.statusCalls)
        }

    @Test
    fun failedPauseEmitsNotice() =
        runTest {
            val core = FakeCore()
            core.pauseFailure = IllegalStateException("core is busy")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setPause(PauseRequest(Local.PauseMode.PAUSE_MODE_OFF, 0L))
            advanceUntilIdle()

            assertEquals(listOf(R.string.pause_failed), notices)
            collector.cancel()
        }

    @Test
    fun deviceNameIsTrimmed() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setDeviceName("  Pixel  ")
            advanceUntilIdle()

            assertEquals(listOf("Pixel"), core.names)
        }

    @Test
    fun refreshLoadsTheRelay() =
        runTest {
            val core = FakeCore()
            core.relay =
                Local.Relay
                    .newBuilder()
                    .setUrl("relay.example.com:443")
                    .setTokenSet(true)
                    .setConnected(true)
                    .setTransport(Local.RelayTransport.RELAY_TRANSPORT_QUIC)
                    .build()
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertEquals(
                "relay.example.com:443",
                state.state.value.relay
                    ?.url,
            )
            assertTrue(
                state.state.value.relay
                    ?.connected == true,
            )
        }

    @Test
    fun relayTokenIsOptional() =
        runTest {
            val core = FakeCore()
            core.relay =
                Local.Relay
                    .newBuilder()
                    .setUrl("relay.example.com:443")
                    .setTokenSet(true)
                    .build()
            val state = appState(core)

            state.setRelay("  relay.example.com:443  ", "  ", true)
            advanceUntilIdle()

            assertEquals(Triple("relay.example.com:443", null, true), core.relaySaved.single())
        }

    @Test
    fun relayIsTurnedOff() =
        runTest {
            val core = FakeCore()
            core.relay =
                Local.Relay
                    .newBuilder()
                    .setUrl("relay.example.com:443")
                    .setTokenSet(true)
                    .build()
            val state = appState(core)

            state.relayOff()
            advanceUntilIdle()

            assertEquals(1, core.relayOffCalls)
            assertTrue(
                state.state.value.relay
                    ?.url
                    .isNullOrEmpty(),
            )
        }

    @Test
    fun relayCheckReportsEachTransport() =
        runTest {
            val core = FakeCore()
            core.relayCheck =
                Local.TestRelayResponse
                    .newBuilder()
                    .setQuic(
                        Local.RelayCheck
                            .newBuilder()
                            .setTransport(Local.RelayTransport.RELAY_TRANSPORT_QUIC)
                            .setFailure(Local.RelayCheckFailure.RELAY_CHECK_FAILURE_TIMEOUT),
                    ).setWebsocket(
                        Local.RelayCheck
                            .newBuilder()
                            .setTransport(Local.RelayTransport.RELAY_TRANSPORT_WSS)
                            .setOk(true)
                            .setFailure(Local.RelayCheckFailure.RELAY_CHECK_FAILURE_NONE)
                            .setLatencyMs(85),
                    ).build()
            val state = appState(core)

            state.testRelay("  relay.example.com:443  ", "  ")
            advanceUntilIdle()

            assertEquals(listOf("relay.example.com:443" to null), core.relayChecks)
            assertEquals(core.relayCheck, state.state.value.relayCheck)
            assertFalse(state.state.value.relayChecking)
        }

    @Test
    fun failedRelayCheckEmitsNotice() =
        runTest {
            val core = FakeCore()
            core.relayFailure = IllegalStateException("core is busy")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.testRelay("relay.example.com:443", "secret")
            advanceUntilIdle()

            assertEquals(listOf(R.string.relay_check_failed), notices)
            assertEquals(null, state.state.value.relayCheck)
            assertFalse(state.state.value.relayChecking)
            collector.cancel()
        }

    @Test
    fun historyIsLoaded() =
        runTest {
            val core = FakeCore()
            core.history = listOf(entry("1", Local.Kind.KIND_TEXT))
            val state = appState(core)

            state.refreshHistory()
            advanceUntilIdle()

            assertEquals(1, state.history.value.items.size)
            assertTrue(state.history.value.loaded)
            assertFalse(state.history.value.isEmpty)
        }

    @Test
    fun emptyHistoryIsExplained() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.refreshHistory()
            advanceUntilIdle()

            assertTrue(state.history.value.isEmpty)
        }

    @Test
    fun filtersAreSentAndReloadTheList() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.refreshHistory()
            advanceUntilIdle()
            state.setHistoryKind(Local.Kind.KIND_IMAGE)
            advanceUntilIdle()
            state.setHistoryDevice("abc")
            advanceUntilIdle()

            assertEquals(
                listOf(
                    Local.Kind.KIND_UNSPECIFIED to "",
                    Local.Kind.KIND_IMAGE to "",
                    Local.Kind.KIND_IMAGE to "abc",
                ),
                core.historyCalls,
            )
        }

    @Test
    fun failedHistoryLoadIsReported() =
        runTest {
            val core = FakeCore()
            core.historyFailure = IllegalStateException("core is busy")
            val state = appState(core)

            state.refreshHistory()
            advanceUntilIdle()

            assertEquals(CoreFailure.UNAVAILABLE, state.history.value.failure)
        }

    @Test
    fun copyCallsTheCore() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.copyHistoryItem("item")
            advanceUntilIdle()

            assertEquals(listOf("item"), core.copied)
            assertTrue(R.string.history_copied in notices)
            collector.cancel()
        }

    @Test
    fun downloadSavesThePayloads() =
        runTest {
            val core = FakeCore()
            val saver = FakeSaver(saved = 2)
            val state = appState(core, saver)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.downloadHistoryItem("item")
            advanceUntilIdle()

            assertEquals(listOf("item"), saver.ids)
            assertTrue(R.string.history_downloaded in notices)
            assertEquals(emptySet<String>(), state.history.value.busy)
            collector.cancel()
        }

    @Test
    fun failedDownloadEmitsNotice() =
        runTest {
            val core = FakeCore()
            val saver = FakeSaver()
            saver.failure = IllegalStateException("no space")
            val state = appState(core, saver)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.downloadHistoryItem("item")
            advanceUntilIdle()

            assertTrue(notices.isNotEmpty())
            assertEquals(R.string.history_download_failed, notices.last())
            collector.cancel()
        }

    @Test
    fun showInFolderSavesOnceAndOpensDownloads() =
        runTest {
            val core = FakeCore()
            val saver = FakeSaver(saved = 1)
            var opened = 0
            val state =
                appState(
                    core = core,
                    saver = saver,
                    openDownloadsFolder = {
                        opened++
                        true
                    },
                )

            state.showHistoryItemInFolder("item")
            advanceUntilIdle()
            state.showHistoryItemInFolder("item")
            advanceUntilIdle()

            assertEquals(listOf("item"), saver.ids)
            assertEquals(2, opened)
        }

    @Test
    fun failedShowInFolderEmitsNotice() =
        runTest {
            val core = FakeCore()
            val saver = FakeSaver(saved = 1)
            val state = appState(core = core, saver = saver, openDownloadsFolder = { false })
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.showHistoryItemInFolder("item")
            advanceUntilIdle()

            assertEquals(R.string.dashboard_show_in_folder_failed, notices.last())
            collector.cancel()
        }

    @Test
    fun sendStagesTheEntryAndReloadsTheDashboard() =
        runTest {
            val core = FakeCore()
            val sender = FakeSender()
            val state = appState(core, sender = sender)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()
            state.refreshDashboard()
            advanceUntilIdle()
            val before = dashboardCalls(core)

            state.sendHistoryItem("item", "device")
            advanceUntilIdle()

            assertEquals(listOf("item" to "device"), sender.sent)
            assertTrue(R.string.dashboard_sent in notices)
            assertEquals(before + DASHBOARD_TABS, dashboardCalls(core))
            assertTrue(
                state.history.value.busy
                    .isEmpty(),
            )
            collector.cancel()
        }

    @Test
    fun failedSendEmitsNotice() =
        runTest {
            val core = FakeCore()
            val sender = FakeSender()
            sender.failure = IllegalStateException("the device is offline")
            val state = appState(core, sender = sender)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.sendHistoryItem("item", "device")
            advanceUntilIdle()

            assertEquals(listOf(R.string.dashboard_send_failed), notices)
            assertTrue(
                state.history.value.busy
                    .isEmpty(),
            )
            collector.cancel()
        }

    @Test
    fun deleteCallsTheCore() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.deleteHistoryItem("item")
            advanceUntilIdle()

            assertEquals(listOf("item"), core.deleted)
        }

    @Test
    fun clearCallsTheCoreAndReloadsTheHistory() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()
            state.refreshHistory()
            advanceUntilIdle()
            val before = core.historyCalls.size

            state.clearHistory()
            advanceUntilIdle()

            assertEquals(1, core.clearCalls)
            assertTrue(core.historyCalls.size > before)
            assertTrue(R.string.history_cleared in notices)
            assertFalse(state.history.value.clearing)
            collector.cancel()
        }

    @Test
    fun failedClearEmitsNotice() =
        runTest {
            val core = FakeCore()
            core.clearFailure = IllegalStateException("core is busy")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.clearHistory()
            advanceUntilIdle()

            assertEquals(R.string.history_clear_failed, notices.last())
            assertFalse(state.history.value.clearing)
            collector.cancel()
        }

    @Test
    fun clipEventReloadsTheHistory() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshHistory()
            advanceUntilIdle()
            val before = core.historyCalls.size

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_CLIP_RECEIVED)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_CLIP_DOWNLOAD)
                            .build(),
                    ).build(),
            )
            advanceUntilIdle()

            assertTrue(core.historyCalls.size > before)
        }

    @Test
    fun dashboardLoadsTheNewestItemsOfEachKind() =
        runTest {
            val core = FakeCore()
            core.history =
                listOf(
                    entry("shot1", Local.Kind.KIND_IMAGE, screenshot = true),
                    entry("img1", Local.Kind.KIND_IMAGE),
                    entry("img2", Local.Kind.KIND_IMAGE),
                    entry("file1", Local.Kind.KIND_FILES),
                    entry("txt1", Local.Kind.KIND_TEXT),
                )
            val state = appState(core, dashboardLimit = 24)

            state.refreshDashboard()
            advanceUntilIdle()

            assertEquals(
                listOf(
                    Local.Kind.KIND_IMAGE to "",
                    Local.Kind.KIND_IMAGE to "",
                    Local.Kind.KIND_FILES to "",
                    Local.Kind.KIND_TEXT to "",
                ),
                core.historyCalls,
            )
            assertEquals(listOf(24, 24, 24, 24), core.historyLimits)
            assertEquals(
                listOf(
                    Local.ScreenshotFilter.SCREENSHOT_FILTER_ONLY,
                    Local.ScreenshotFilter.SCREENSHOT_FILTER_EXCLUDE,
                    Local.ScreenshotFilter.SCREENSHOT_FILTER_UNSPECIFIED,
                    Local.ScreenshotFilter.SCREENSHOT_FILTER_UNSPECIFIED,
                ),
                core.historyScreenshotFilters,
            )
            val dashboard = state.dashboard.value
            assertTrue(dashboard.loaded)
            assertNull(dashboard.failure)
            assertEquals(listOf("shot1"), dashboard.screenshots.map { it.item.id })
            assertEquals(listOf("img1", "img2"), dashboard.images.map { it.item.id })
            assertEquals(listOf("file1"), dashboard.files.map { it.item.id })
            assertEquals(listOf("txt1"), dashboard.text.map { it.item.id })
            state.close()
        }

    @Test
    fun dashboardKeepsAtMostTheConfiguredNumber() =
        runTest {
            val core = FakeCore()
            core.history = (1..8).map { entry("img$it", Local.Kind.KIND_IMAGE) }
            val state = appState(core, dashboardLimit = 6)

            state.refreshDashboard()
            advanceUntilIdle()

            assertEquals(6, state.dashboard.value.images.size)
            state.close()
        }

    @Test
    fun dashboardLimitIsNormalizedAndReloadsTheLists() =
        runTest {
            val core = FakeCore()
            val state = appState(core, dashboardLimit = 12)

            state.setDashboardLimit(48)
            advanceUntilIdle()
            assertEquals(48, state.dashboard.value.limit)
            assertEquals(48, core.historyLimits.last())

            state.setDashboardLimit(7)
            advanceUntilIdle()

            assertEquals(DashboardLimit.DEFAULT, state.dashboard.value.limit)
            assertEquals(DashboardLimit.DEFAULT, core.historyLimits.last())
            state.close()
        }

    @Test
    fun dashboardLimitThatDoesNotChangeSkipsTheReload() =
        runTest {
            val core = FakeCore()
            val state = appState(core, dashboardLimit = 12)
            state.refreshDashboard()
            advanceUntilIdle()
            val before = core.historyCalls.size

            state.setDashboardLimit(12)
            advanceUntilIdle()

            assertEquals(before, core.historyCalls.size)
            state.close()
        }

    @Test
    fun failedDashboardLoadIsReported() =
        runTest {
            val core = FakeCore()
            core.historyFailure = IllegalStateException("core is busy")
            val state = appState(core)

            state.refreshDashboard()
            advanceUntilIdle()

            assertEquals(CoreFailure.UNAVAILABLE, state.dashboard.value.failure)
            assertFalse(state.dashboard.value.loaded)
            state.close()
        }

    @Test
    fun dashboardEventReloadsEveryTab() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshDashboard()
            advanceUntilIdle()
            val before = dashboardCalls(core)

            events.emit(historyEvent(Local.EventKind.EVENT_KIND_CLIPBOARD))
            advanceUntilIdle()

            assertEquals(before + DASHBOARD_TABS, dashboardCalls(core))
            state.close()
        }

    @Test
    fun historyActionsReloadTheDashboard() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshDashboard()
            advanceUntilIdle()
            val before = dashboardCalls(core)

            state.copyHistoryItem("item")
            advanceUntilIdle()

            assertEquals(before + DASHBOARD_TABS, dashboardCalls(core))
            state.close()
        }

    @Test
    fun clearReloadsTheDashboard() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshDashboard()
            advanceUntilIdle()
            val before = dashboardCalls(core)

            state.clearHistory()
            advanceUntilIdle()

            assertEquals(before + DASHBOARD_TABS, dashboardCalls(core))
            state.close()
        }

    @Test
    fun refreshLoadsTheSettings() =
        runTest {
            val core = FakeCore()
            core.settings =
                Local.Settings
                    .newBuilder()
                    .setRequireConfirmation(true)
                    .build()
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertTrue(state.state.value.requiresConfirmation)
        }

    @Test
    fun selfConfirmationIsSaved() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setSelfConfirmation(Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES, true)
            advanceUntilIdle()

            assertEquals(listOf(Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES to true), core.selfConfirmations)
            assertTrue(state.state.value.requiresFileConfirmation)
            assertTrue(!state.state.value.requiresConfirmation)
            assertTrue(R.string.settings_confirmation_saved in notices)
            collector.cancel()
        }

    @Test
    fun inactivityThresholdIsSaved() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setInactivityThresholdDays(14)
            advanceUntilIdle()

            assertEquals(listOf(14L), core.inactivityThresholds)
            assertEquals(14L, state.state.value.inactivityThresholdDays)
            assertTrue(R.string.settings_inactivity_threshold_saved in notices)
            collector.cancel()
        }

    @Test
    fun inactivityThresholdFailureKeepsTheStoredValue() =
        runTest {
            val core = FakeCore()
            core.settings =
                Local.Settings
                    .newBuilder()
                    .setInactivityThresholdDays(7)
                    .build()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            core.inactivityThresholdFailure = CoreException(CoreException.CODE_INVALID_ARGUMENT, "invalid threshold")
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setInactivityThresholdDays(0)
            state.setInactivityThresholdDays(21)
            advanceUntilIdle()

            assertEquals(listOf(21L), core.inactivityThresholds)
            assertEquals(listOf(R.string.settings_inactivity_threshold_failed), notices)
            assertEquals(7L, state.state.value.inactivityThresholdDays)
            collector.cancel()
        }

    @Test
    fun restoreDeviceClearsTheRestrictionOnSuccess() =
        runTest {
            val core = FakeCore()
            core.response =
                status(
                    "local",
                    device("abcd").toBuilder().setRestricted(true).build(),
                )
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            val restricted =
                state.state.value.status
                    ?.devicesList
                    ?.single()
                    ?.restricted
            assertTrue(restricted == true)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.restoreDevice("abcd")
            advanceUntilIdle()

            val cleared =
                state.state.value.status
                    ?.devicesList
                    ?.single()
                    ?.restricted
            assertEquals(listOf("abcd"), core.restored)
            assertFalse(cleared ?: true)
            assertTrue(R.string.devices_restored in notices)
            collector.cancel()
        }

    @Test
    fun failedRestoreKeepsTheRestriction() =
        runTest {
            val core = FakeCore()
            core.response =
                status(
                    "local",
                    device("abcd").toBuilder().setRestricted(true).build(),
                )
            core.restoreFailure = CoreException(CoreException.CODE_UNAVAILABLE, "device offline")
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.restoreDevice("abcd")
            advanceUntilIdle()

            val restricted =
                state.state.value.status
                    ?.devicesList
                    ?.single()
                    ?.restricted
            assertEquals(listOf("abcd"), core.restored)
            assertEquals(listOf(R.string.devices_restore_failed), notices)
            assertTrue(restricted == true)
            collector.cancel()
        }

    @Test
    fun sentryConsentIsSaved() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setSentryEnabled(true)
            advanceUntilIdle()

            assertEquals(listOf(true), core.sentrySettings)
            assertTrue(state.state.value.reportsErrors)
        }

    @Test
    fun journalSettingIsSaved() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setJournalEnabled(true)
            advanceUntilIdle()

            assertEquals(listOf(true), core.journalSettings)
            assertTrue(state.state.value.journalEnabled)
        }

    @Test
    fun refreshLoadsTheJournalSetting() =
        runTest {
            val core = FakeCore()
            core.settings =
                Local.Settings
                    .newBuilder()
                    .setJournalEnabled(true)
                    .build()
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertTrue(state.state.value.journalEnabled)
        }

    @Test
    fun refreshLoadsTheSentryConsent() =
        runTest {
            val core = FakeCore()
            core.settings =
                Local.Settings
                    .newBuilder()
                    .setSentryEnabled(true)
                    .build()
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertTrue(state.state.value.reportsErrors)
        }

    @Test
    fun trackingStripIsSaved() =
        runTest {
            val core = FakeCore()
            core.settings =
                Local.Settings
                    .newBuilder()
                    .setStripTracking(true)
                    .build()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            assertTrue(state.state.value.stripTracking)

            state.setStripTracking(false)
            advanceUntilIdle()

            assertEquals(listOf(false), core.stripTrackingSettings)
            assertFalse(state.state.value.stripTracking)
        }

    @Test
    fun deviceConfirmationIsSent() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setDeviceConfirmation(
                "abcd",
                Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES,
                Local.ConfirmationSide.CONFIRMATION_SIDE_PEER,
                true,
            )
            advanceUntilIdle()

            assertEquals(
                listOf(
                    DeviceConfirmation(
                        "abcd",
                        Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES,
                        Local.ConfirmationSide.CONFIRMATION_SIDE_PEER,
                        true,
                    ),
                ),
                core.confirmations,
            )
        }

    @Test
    fun deviceConfirmationReportsAnOfflineDevice() =
        runTest {
            val core = FakeCore()
            core.confirmationFailure = CoreException(CoreException.CODE_UNAVAILABLE, "peer offline")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setDeviceConfirmation(
                "abcd",
                Local.ConfirmationScope.CONFIRMATION_SCOPE_CLIPBOARD,
                Local.ConfirmationSide.CONFIRMATION_SIDE_PEER,
                true,
            )
            advanceUntilIdle()

            assertEquals(listOf(R.string.devices_confirmation_offline), notices)
            collector.cancel()
        }

    @Test
    fun deviceRemoteSettingsAreSent() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setDeviceRemoteSettings("abcd", false)
            advanceUntilIdle()

            assertEquals(listOf("abcd" to false), core.deviceRemoteSettings)
            assertTrue(R.string.devices_remote_settings_saved in notices)
            collector.cancel()
        }

    @Test
    fun deviceRemoteSettingsFailureIsReported() =
        runTest {
            val core = FakeCore()
            core.remoteSettingsFailure = CoreException(CoreException.CODE_INVALID_ARGUMENT, "unknown device")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setDeviceRemoteSettings("abcd", true)
            advanceUntilIdle()

            assertEquals(listOf(R.string.devices_remote_settings_failed), notices)
            collector.cancel()
        }

    @Test
    fun emptyDeviceIdSkipsTheRemoteSettingsCall() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setDeviceRemoteSettings("", true)
            advanceUntilIdle()

            assertTrue(core.deviceRemoteSettings.isEmpty())
        }

    @Test
    fun allowRemoteSettingsIsSaved() =
        runTest {
            val core = FakeCore()
            core.settings =
                Local.Settings
                    .newBuilder()
                    .setAllowRemoteSettings(true)
                    .build()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()
            assertTrue(state.state.value.allowsRemoteSettings)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setAllowRemoteSettings(false)
            advanceUntilIdle()

            assertEquals(listOf(false), core.allowRemoteSettings)
            assertFalse(state.state.value.allowsRemoteSettings)
            assertTrue(R.string.settings_remote_settings_saved in notices)
            collector.cancel()
        }

    @Test
    fun allowRemoteSettingsFailureIsReported() =
        runTest {
            val core = FakeCore()
            core.remoteSettingsFailure = CoreException(CoreException.CODE_INTERNAL, "cannot store")
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()

            state.setAllowRemoteSettings(true)
            advanceUntilIdle()

            assertEquals(listOf(R.string.settings_remote_settings_failed), notices)
            collector.cancel()
        }

    @Test
    fun remoteSettingsAreAllowedUntilTheSettingsLoad() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            assertTrue(state.state.value.allowsRemoteSettings)

            core.settings =
                Local.Settings
                    .newBuilder()
                    .setAllowRemoteSettings(false)
                    .build()
            state.refresh()
            advanceUntilIdle()

            assertFalse(state.state.value.allowsRemoteSettings)
        }

    @Test
    fun deviceUpdateReloadsTheStatus() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val before = core.statusCalls

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_DEVICE_UPDATED)
                            .build(),
                    ).build(),
            )
            advanceUntilIdle()

            assertTrue(core.statusCalls > before)
            state.close()
        }

    @Test
    fun unreachableDeviceReloadsTheStatus() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val before = core.statusCalls

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_PEER_UNREACHABLE)
                            .build(),
                    ).build(),
            )
            advanceUntilIdle()

            assertTrue(core.statusCalls > before)
            state.close()
        }

    @Test
    fun unreachablePairingKeepsTheTechnicalDetails() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PAIRING_FAILED)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_PAIRING_FAILED)
                            .setFailureReason(Local.FailureReason.FAILURE_REASON_UNREACHABLE)
                            .setError("pairing: device is not reachable over the network: 192.168.1.2:4000: timeout")
                            .build(),
                    ).build(),
            )
            runCurrent()

            val result = state.pairing.value.result
            assertNotNull(result)
            assertFalse(result!!.paired)
            assertTrue(result.unreachable)
            assertTrue(result.error.contains("192.168.1.2:4000"))
            assertFalse(state.pairing.value.scanning)
            state.close()
        }

    @Test
    fun promptsListHeldItemsThenOffers() =
        runTest {
            val core = FakeCore()
            core.requests =
                listOf(
                    Local.ShareRequest
                        .newBuilder()
                        .setId("newer")
                        .setDeviceName("Pixel")
                        .addFiles(Local.TransferFile.newBuilder().setName("a.txt"))
                        .build(),
                    Local.ShareRequest
                        .newBuilder()
                        .setId("older")
                        .setDeviceName("Pixel")
                        .addFiles(Local.TransferFile.newBuilder().setName("b.txt"))
                        .setTotalBytes(4)
                        .build(),
                )
            val held = HeldItems()
            val state = appState(core, held = held)
            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_CLIP_APPLY)
                            .setName("MacBook")
                            .setItem(
                                Local.ClipItem
                                    .newBuilder()
                                    .setId("item")
                                    .setKind(Local.Kind.KIND_TEXT)
                                    .addRepresentations(Local.Representation.newBuilder().setSize(12)),
                            ).build(),
                    ).build(),
            )
            state.refreshRequests()
            advanceUntilIdle()

            val prompts = state.prompts.value
            assertEquals(listOf("item", "older", "newer"), prompts.map { it.id })
            assertEquals(PendingPrompt.Kind.CLIPBOARD, prompts[0].kind)
            assertEquals("MacBook", prompts[0].device)
            assertEquals(12L, prompts[0].sizeBytes)
            assertEquals(listOf("b.txt"), prompts[1].files)

            state.skipHeldItem("item")
            advanceUntilIdle()

            assertEquals(listOf("older", "newer"), state.prompts.value.map { it.id })
            assertTrue(held.ids.value.isEmpty())
            state.close()
        }

    @Test
    fun revokeUsesTheDeviceId() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.revokeDevice("abcd")
            advanceUntilIdle()

            assertEquals(listOf("abcd"), core.revoked)
        }

    @Test
    fun revokeRemovesRememberedRecipientWithPickerClosed() =
        runTest {
            val core = FakeCore()
            core.response =
                status(
                    "self",
                    device("device-a", online = true),
                    device("device-b", online = false),
                )
            val storage = FakeRecipientStorage().apply { values["self"] = setOf("device-a", "device-b") }
            val recipients = FileShareRecipients(storage, UnconfinedTestDispatcher(testScheduler))
            val state = appState(core, recipients = recipients)
            state.refresh()
            advanceUntilIdle()

            state.revokeDevice("device-b")
            advanceUntilIdle()

            assertEquals(setOf("device-a"), storage.values["self"])
            state.close()
        }

    @Test
    fun failedRevokeKeepsRememberedRecipient() =
        runTest {
            val core = FakeCore()
            core.response = status("self", device("device-a"), device("device-b"))
            core.revokeFailure = IllegalStateException("core is busy")
            val storage = FakeRecipientStorage().apply { values["self"] = setOf("device-a", "device-b") }
            val recipients = FileShareRecipients(storage, UnconfinedTestDispatcher(testScheduler))
            val state = appState(core, recipients = recipients)
            state.refresh()
            advanceUntilIdle()

            state.revokeDevice("device-b")
            advanceUntilIdle()

            assertEquals(setOf("device-a", "device-b"), storage.values["self"])
            assertTrue(core.revoked.isEmpty())
            state.close()
        }

    @Test
    fun refreshPrunesRemovedAndRevokedRecipientsButKeepsOffline() =
        runTest {
            val core = FakeCore()
            core.response =
                status(
                    "self",
                    device("device-a", online = false),
                    device("device-b", revoked = true),
                    device("device-d"),
                )
            val storage =
                FakeRecipientStorage().apply {
                    values["self"] = setOf("device-a", "device-b", "device-c")
                }
            val recipients = FileShareRecipients(storage, UnconfinedTestDispatcher(testScheduler))
            val state = appState(core, recipients = recipients)

            state.refresh()
            advanceUntilIdle()

            assertEquals(setOf("device-a"), storage.values["self"])
            state.close()
        }

    @Test
    fun runningStatusWithEmptyPairedListClearsSavedSelectionAndKeepsEmptySet() =
        runTest {
            val core = FakeCore()
            core.response = status("self")
            val storage = FakeRecipientStorage().apply { values["self"] = setOf("device-a") }
            val recipients = FileShareRecipients(storage, UnconfinedTestDispatcher(testScheduler))
            val state = appState(core, recipients = recipients)

            state.refresh()
            advanceUntilIdle()

            assertTrue(storage.values.containsKey("self"))
            assertEquals(emptySet<String>(), storage.values["self"])
            state.close()
        }

    @Test
    fun failedOrNonRunningRefreshPreservesSavedSelection() =
        runTest {
            val storage = FakeRecipientStorage().apply { values["self"] = setOf("device-a", "device-b") }
            val recipients = FileShareRecipients(storage, UnconfinedTestDispatcher(testScheduler))
            val core = FakeCore()
            core.failure = IllegalStateException("core is busy")
            val state = appState(core, recipients = recipients)

            state.refresh()
            advanceUntilIdle()

            assertEquals(setOf("device-a", "device-b"), storage.values["self"])

            core.failure = null
            core.response = status("self", device("device-a"), running = false)
            state.refresh()
            advanceUntilIdle()

            assertEquals(setOf("device-a", "device-b"), storage.values["self"])
            state.close()
        }

    @Test
    fun renameUsesTheDeviceId() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.renameDevice("abcd", "  kitchen  ")
            advanceUntilIdle()

            assertEquals(listOf("abcd" to "kitchen"), core.renamed)
        }

    @Test
    fun leaveGroupRevokesThisDevice() =
        runTest {
            val core = FakeCore()
            core.response = sampleStatus().toBuilder().setDeviceId("self0").build()
            val state = appState(core)
            state.refresh()
            advanceUntilIdle()

            state.leaveGroup()
            advanceUntilIdle()

            assertEquals(listOf("self0"), core.revoked)
        }

    @Test
    fun requestsAreLoaded() =
        runTest {
            val core = FakeCore()
            core.requests = listOf(request("req1"))
            val state = appState(core)

            state.refreshRequests()
            advanceUntilIdle()

            assertEquals(1, state.requests.value.pending)
            assertFalse(state.requests.value.isEmpty)
        }

    @Test
    fun emptyRequestsAreExplained() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.refreshRequests()
            advanceUntilIdle()

            assertTrue(state.requests.value.isEmpty)
        }

    @Test
    fun failedRequestsAreReported() =
        runTest {
            val core = FakeCore()
            core.requestsFailure = IllegalStateException("core is busy")
            val state = appState(core)

            state.refreshRequests()
            advanceUntilIdle()

            assertEquals(CoreFailure.UNAVAILABLE, state.requests.value.failure)
        }

    @Test
    fun offerIsAnsweredAndDropped() =
        runTest {
            val core = FakeCore()
            core.requests = listOf(request("req1"))
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()
            state.refreshRequests()
            advanceUntilIdle()

            state.decideRequest("req1", accept = true)
            advanceUntilIdle()

            assertEquals(listOf("req1" to true), core.decided)
            assertTrue(
                state.requests.value.requests
                    .isEmpty(),
            )
            assertTrue(R.string.requests_accepted in notices)
            collector.cancel()
        }

    @Test
    fun failedAnswerKeepsTheOffer() =
        runTest {
            val core = FakeCore()
            core.requests = listOf(request("req1"))
            val state = appState(core)
            val notices = mutableListOf<Int>()
            val collector = launch { state.notices.collect { notices += it } }
            runCurrent()
            state.refreshRequests()
            advanceUntilIdle()
            core.requestsFailure = IllegalStateException("core is busy")

            state.decideRequest("req1", accept = false)
            advanceUntilIdle()

            assertEquals(1, state.requests.value.requests.size)
            assertTrue(R.string.requests_answer_failed in notices)
            collector.cancel()
        }

    @Test
    fun transferEventReloadsTheRequests() =
        runTest {
            val core = FakeCore()
            core.requests = listOf(request("req1"))
            val state = appState(core)

            events.emit(transferEvent("req1", Local.TransferState.TRANSFER_STATE_PENDING))
            advanceUntilIdle()

            assertEquals(1, state.requests.value.pending)
        }

    @Test
    fun transferProgressLeavesTheRequests() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            core.requests = listOf(request("req1"))

            events.emit(transferEvent("other", Local.TransferState.TRANSFER_STATE_TRANSFERRING))
            advanceUntilIdle()

            assertEquals(0, state.requests.value.pending)
        }

    @Test
    fun hiddenStateIgnoresReloadingEvents() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refresh()
            state.refreshHistory()
            advanceUntilIdle()
            val statusBefore = core.statusCalls
            val historyBefore = core.historyCalls.size
            core.requests = listOf(request("req1"))

            state.setVisible(false)
            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PEER_ONLINE)
                    .build(),
            )
            events.emit(historyEvent(Local.EventKind.EVENT_KIND_CLIPBOARD))
            events.emit(transferEvent("req1", Local.TransferState.TRANSFER_STATE_PENDING))
            advanceUntilIdle()

            assertEquals(statusBefore, core.statusCalls)
            assertEquals(historyBefore, core.historyCalls.size)
            assertEquals(0, state.requests.value.pending)

            state.setVisible(true)
            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PEER_ONLINE)
                    .build(),
            )
            advanceUntilIdle()

            assertTrue(core.statusCalls > statusBefore)
        }

    private fun transferEvent(
        id: String,
        state: Local.TransferState,
    ): Mobile.Event =
        Mobile.Event
            .newBuilder()
            .setType(Mobile.EventType.EVENT_TYPE_UNSPECIFIED)
            .setEvent(
                Local.Event
                    .newBuilder()
                    .setKind(Local.EventKind.EVENT_KIND_TRANSFER)
                    .setTransfer(
                        Local.Transfer
                            .newBuilder()
                            .setId(id)
                            .setDirection(Local.TransferDirection.TRANSFER_DIRECTION_INCOMING)
                            .setState(state),
                    ),
            ).build()

    @Test
    fun heldItemIsApplied() =
        runTest {
            val core = FakeCore()
            val held = HeldItems()
            val state = appState(core, held = held)
            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_CLIP_RECEIVED)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_CLIP_APPLY)
                            .setItem(
                                Local.ClipItem
                                    .newBuilder()
                                    .setId("item")
                                    .build(),
                            ).build(),
                    ).build(),
            )
            runCurrent()

            assertTrue("item" in held.ids.value)

            state.applyHistoryItem("item")
            advanceUntilIdle()

            assertEquals(listOf("item"), core.applied)
            assertTrue(held.ids.value.isEmpty())
        }

    @Test
    fun windowShowsTheRoleTheCodeAndTheCandidates() =
        runTest {
            val core = FakeCore()
            core.candidates =
                listOf(
                    Local.PairingCandidate
                        .newBuilder()
                        .setAddr("192.168.1.7:41234")
                        .build(),
                )
            val state = appState(core)

            state.setPairingRole(Local.Role.ROLE_FRIENDS)
            state.openPairingWindow()
            runCurrent()

            assertEquals(listOf(Local.Role.ROLE_FRIENDS), core.openedRoles)
            assertEquals(
                "192.168.1.5:41234",
                state.pairing.value.window
                    ?.addr,
            )
            assertEquals(Local.Role.ROLE_FRIENDS, state.pairing.value.role)
            assertNotNull(state.pairing.value.qr)
            assertEquals(
                listOf("192.168.1.7:41234"),
                state.pairing.value.candidates
                    .map { it.addr },
            )
            state.close()
        }

    @Test
    fun relayCandidateIsListedAndPassedToStartPairing() =
        runTest {
            val relayAddr = "relay:0123456789abcdef"
            val core = FakeCore()
            core.candidates =
                listOf(
                    Local.PairingCandidate
                        .newBuilder()
                        .setAddr(relayAddr)
                        .putTxt("transport", "relay")
                        .build(),
                )
            val state = appState(core)

            state.openPairingWindow()
            runCurrent()

            assertEquals(
                listOf(relayAddr),
                state.pairing.value.candidates
                    .map { it.addr },
            )
            assertEquals(
                "relay",
                state.pairing.value.candidates
                    .single()
                    .txtMap["transport"],
            )

            state.startPairing(relayAddr)
            runCurrent()

            assertEquals(listOf(relayAddr), core.started)
            assertEquals(relayAddr, state.pairing.value.dialing)
            state.close()
        }

    @Test
    fun requestIsConfirmedThroughTheCore() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.openPairingWindow()
            runCurrent()

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PAIRING_REQUEST)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_PAIRING_REQUEST)
                            .setDeviceId("abcd")
                            .setName("Mac")
                            .setRole(Local.Role.ROLE_PERSONAL)
                            .setPairingMethod(Local.PairingMethod.PAIRING_METHOD_SAS)
                            .setSas(
                                Local.Sas
                                    .newBuilder()
                                    .setDigits("123456")
                                    .addEmoji("A")
                                    .build(),
                            ).build(),
                    ).build(),
            )
            runCurrent()

            val request = state.pairing.value.request
            assertEquals("Mac", request?.name)
            assertEquals("123456", request?.sas?.digits)

            state.confirmPairing()
            runCurrent()

            assertEquals(listOf("abcd"), core.confirmed)
            state.close()
        }

    @Test
    fun pairedEventClosesTheWindowAndShowsTheResult() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.openPairingWindow()
            runCurrent()

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PAIRING_PAIRED)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_PAIRING_PAIRED)
                            .setDeviceId("abcd")
                            .setName("Mac")
                            .setPairingMethod(Local.PairingMethod.PAIRING_METHOD_QR)
                            .build(),
                    ).build(),
            )
            runCurrent()

            val result = state.pairing.value.result
            assertNotNull(result)
            assertTrue(result?.paired == true)
            assertEquals("Mac", result?.name)
            assertNull(state.pairing.value.window)
            assertNull(state.pairing.value.qr)
            assertTrue(
                state.pairing.value.candidates
                    .isEmpty(),
            )
            assertEquals(1, core.closeCalls)
            state.close()
        }

    @Test
    fun malformedCodeIsReported() =
        runTest {
            val core = FakeCore()
            core.scanFailure = CoreException(CoreException.CODE_INVALID_ARGUMENT, "bad code")
            val state = appState(core)

            state.scanPairingCode(" nonsense ")
            runCurrent()

            assertEquals(R.string.pairing_code_invalid, state.pairing.value.failure)
            assertFalse(state.pairing.value.scanning)
            state.close()
        }

    @Test
    fun scannedCodeWaitsForTheOtherDevice() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.scanPairingCode("unison://pair?v=1")
            runCurrent()

            assertEquals(listOf("unison://pair?v=1"), core.scanned)
            assertTrue(state.pairing.value.scanning)
            state.close()
        }

    @Test
    fun linkedCodeWaitsForTheUser() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val uri = "unison://pair?v=1&role=personal"

            state.offerPairingLink(uri)
            runCurrent()

            assertTrue(core.scanned.isEmpty())
            assertFalse(state.pairing.value.scanning)
            assertEquals(
                uri,
                state.pairing.value.link
                    ?.uri,
            )
            assertEquals(
                Local.Role.ROLE_PERSONAL,
                state.pairing.value.link
                    ?.role,
            )
            state.close()
        }

    @Test
    fun acceptedLinkScansTheCode() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            val uri = "unison://pair?v=1&role=friends"

            state.offerPairingLink(uri)
            state.acceptPairingLink()
            runCurrent()

            assertEquals(listOf(uri), core.scanned)
            assertNull(state.pairing.value.link)
            assertTrue(state.pairing.value.scanning)
            state.close()
        }

    @Test
    fun dismissedLinkIsDropped() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.offerPairingLink("unison://pair?v=1&role=personal")
            state.dismissPairingLink()
            state.acceptPairingLink()
            runCurrent()

            assertTrue(core.scanned.isEmpty())
            assertNull(state.pairing.value.link)
            state.close()
        }

    @Test
    fun closedWindowIsDropped() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.openPairingWindow()
            runCurrent()

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PAIRING_CLOSED)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_PAIRING_CLOSED)
                            .build(),
                    ).build(),
            )
            runCurrent()

            assertNull(state.pairing.value.window)
            assertNull(state.pairing.value.qr)
            assertTrue(
                state.pairing.value.candidates
                    .isEmpty(),
            )
            state.close()
        }

    @Test
    fun friendsDiscoveryComesFromTheStatus() =
        runTest {
            val core = FakeCore()
            core.response =
                sampleStatus()
                    .toBuilder()
                    .setFriendsDiscovery(
                        Local.FriendsDiscovery
                            .newBuilder()
                            .setOn(true)
                            .setUntilUnixMs(4_000L)
                            .build(),
                    ).build()
            val state = appState(core)

            state.refresh()
            advanceUntilIdle()

            assertTrue(state.state.value.friendsDiscoveryOn)
            assertEquals(4_000L, state.state.value.friendsDiscoveryUntilUnixMs)
        }

    @Test
    fun friendsDiscoveryIsSwitchedThroughTheCore() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.setFriendsDiscovery(true)
            advanceUntilIdle()

            assertEquals(listOf(true), core.friendsDiscoveryChanges)
            assertTrue(state.state.value.friendsDiscoveryOn)
        }

    @Test
    fun incomingOfferIsAsked() =
        runTest {
            val core = FakeCore()
            core.mediated = listOf(mediatedOffer("session-one"))
            val state = appState(core)

            state.refreshMediated()
            runCurrent()

            val prompt =
                state.prompts.value
                    .firstOrNull { it.kind == PendingPrompt.Kind.MEDIATED }
            assertEquals("session-one", prompt?.id)
            assertEquals("session-one", prompt?.mediated?.sessionId)
            assertEquals("Trusted Mac", prompt?.device)
            state.close()
        }

    @Test
    fun acceptedOfferIsForwarded() =
        runTest {
            val core = FakeCore()
            core.mediated = listOf(mediatedOffer("session-one"))
            val state = appState(core)
            state.refreshMediated()
            runCurrent()

            state.confirmMediatedPair("session-one", enableFriendsDiscovery = true)
            advanceUntilIdle()

            assertEquals(listOf("session-one" to true), core.confirmedMediated)
            assertTrue(
                state.prompts.value.none { it.kind == PendingPrompt.Kind.MEDIATED },
            )
            state.close()
        }

    @Test
    fun rejectedOfferLeavesTheList() =
        runTest {
            val core = FakeCore()
            core.mediated = listOf(mediatedOffer("session-one"))
            val state = appState(core)
            state.refreshMediated()
            runCurrent()

            state.rejectMediatedPair("session-one")
            advanceUntilIdle()

            assertEquals(listOf("session-one"), core.rejectedMediated)
            assertTrue(state.prompts.value.isEmpty())
            state.close()
        }

    @Test
    fun startedIntroductionIsExposed() =
        runTest {
            val core = FakeCore()
            val state = appState(core)

            state.startMediatedPair("mac", "windows", Local.Role.ROLE_FRIENDS)
            advanceUntilIdle()

            assertEquals(
                listOf(Triple("mac", "windows", Local.Role.ROLE_FRIENDS)),
                core.startedMediated,
            )
            assertEquals(1, state.mediated.value.outgoing.size)
            assertFalse(state.mediated.value.starting)
            state.close()
        }

    @Test
    fun canceledIntroductionLeavesTheList() =
        runTest {
            val core = FakeCore()
            core.mediated =
                listOf(
                    mediatedOffer("session-one")
                        .toBuilder()
                        .setDirection(Local.MediatedPairDirection.MEDIATED_PAIR_DIRECTION_MEDIATOR)
                        .build(),
                )
            val state = appState(core)
            state.refreshMediated()
            runCurrent()

            state.cancelMediatedPair("session-one")
            advanceUntilIdle()

            assertEquals(listOf("session-one"), core.canceledMediated)
            assertTrue(
                state.mediated.value.outgoing
                    .isEmpty(),
            )
            state.close()
        }

    @Test
    fun mediatedOfferEventReloadsTheList() =
        runTest {
            val core = FakeCore()
            val state = appState(core)
            state.refreshMediated()
            runCurrent()
            core.mediated = listOf(mediatedOffer("session-two"))

            events.emit(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_MEDIATED_PAIR_OFFER)
                    .setEvent(
                        Local.Event
                            .newBuilder()
                            .setKind(Local.EventKind.EVENT_KIND_MEDIATED_PAIR_OFFER)
                            .build(),
                    ).build(),
            )
            runCurrent()

            assertEquals(
                "session-two",
                state.mediated.value
                    .offers
                    .single()
                    .sessionId,
            )
            state.close()
        }

    /** Calls that only the dashboard makes, one per tab. */
    private fun dashboardCalls(core: FakeCore): Int = core.historyCalls.count { (kind, _) -> kind != Local.Kind.KIND_UNSPECIFIED }

    private fun TestScope.appState(
        core: CoreApi,
        saver: HistorySaver = FakeSaver(),
        sender: HistorySender = FakeSender(),
        held: HeldItems = HeldItems(),
        dashboardLimit: Int = DashboardLimit.DEFAULT,
        openDownloadsFolder: () -> Boolean = { false },
        recipients: FileShareRecipients? = null,
    ): AppState =
        AppState(
            core = core,
            events = events,
            saver = saver,
            sender = sender,
            scope = CoroutineScope(UnconfinedTestDispatcher(testScheduler)),
            held = held,
            dashboardLimit = dashboardLimit,
            openDownloadsFolder = openDownloadsFolder,
            fileShareRecipients = recipients,
        )

    /** One call of setDeviceConfirmation. */
    data class DeviceConfirmation(
        val deviceId: String,
        val scope: Local.ConfirmationScope,
        val side: Local.ConfirmationSide,
        val require: Boolean,
    )

    private companion object {
        const val WINDOW_MS = 180_000L
        const val DISCOVERY_MS = 900_000L

        /** Number of tabs the dashboard loads at once. */
        const val DASHBOARD_TABS = 4

        fun sampleStatus(): Local.GetStatusResponse =
            Local.GetStatusResponse
                .newBuilder()
                .setDeviceName("Pixel")
                .setRunning(true)
                .addDevices(
                    Local.Device
                        .newBuilder()
                        .setName("Mac")
                        .setRole(Local.Role.ROLE_PERSONAL)
                        .setOnline(true)
                        .build(),
                ).build()

        fun status(
            localDeviceId: String,
            vararg devices: Local.Device,
            running: Boolean = true,
        ): Local.GetStatusResponse =
            Local.GetStatusResponse
                .newBuilder()
                .setDeviceId(localDeviceId)
                .setDeviceName("Pixel")
                .setRunning(running)
                .addAllDevices(devices.toList())
                .build()

        fun device(
            id: String,
            online: Boolean = true,
            revoked: Boolean = false,
        ): Local.Device =
            Local.Device
                .newBuilder()
                .setDeviceId(id)
                .setName(id)
                .setRole(Local.Role.ROLE_PERSONAL)
                .setOnline(online)
                .setRevoked(revoked)
                .build()

        fun entry(
            id: String,
            kind: Local.Kind,
            screenshot: Boolean = false,
        ): Local.HistoryItem =
            Local.HistoryItem
                .newBuilder()
                .setItem(
                    Local.ClipItem
                        .newBuilder()
                        .setId(id)
                        .setKind(kind)
                        .setScreenshot(screenshot)
                        .build(),
                ).setComplete(true)
                .build()

        fun historyEvent(kind: Local.EventKind = Local.EventKind.EVENT_KIND_HISTORY): Mobile.Event =
            Mobile.Event
                .newBuilder()
                .setType(Mobile.EventType.EVENT_TYPE_HISTORY)
                .setEvent(
                    Local.Event
                        .newBuilder()
                        .setKind(kind)
                        .build(),
                ).build()

        fun request(id: String): Local.ShareRequest =
            Local.ShareRequest
                .newBuilder()
                .setId(id)
                .setDeviceId("friend")
                .setDeviceName("Friend")
                .addFiles(
                    Local.TransferFile
                        .newBuilder()
                        .setName("notes.txt")
                        .setSize(11)
                        .build(),
                ).setTotalBytes(11)
                .build()

        fun mediatedDevice(
            deviceId: String,
            name: String,
        ): Local.MediatedDevice =
            Local.MediatedDevice
                .newBuilder()
                .setDeviceId(deviceId)
                .setName(name)
                .setPlatform(Local.Platform.PLATFORM_MACOS)
                .build()

        fun mediatedOffer(
            sessionId: String,
            role: Local.Role = Local.Role.ROLE_FRIENDS,
        ): Local.MediatedPair =
            Local.MediatedPair
                .newBuilder()
                .setSessionId(sessionId)
                .setDirection(Local.MediatedPairDirection.MEDIATED_PAIR_DIRECTION_INCOMING)
                .setState(Local.MediatedPairState.MEDIATED_PAIR_STATE_WAITING)
                .setRole(role)
                .setMediator(mediatedDevice("mediator", "Trusted Mac"))
                .setPeer(mediatedDevice("new-device", "New Windows"))
                .setSas(
                    Local.Sas
                        .newBuilder()
                        .setDigits("123456")
                        .addEmoji("A")
                        .build(),
                ).setExpiresAtUnixMs(System.currentTimeMillis() + WINDOW_MS)
                .build()
    }
}
