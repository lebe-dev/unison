package app.unison.core

import app.unison.policy.PolicyDefaults
import com.google.protobuf.ByteString
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import unison.local.v1.Local
import unison.mobile.v1.Mobile

class CoreClientTest {
    private class FakeTransport(
        private val respond: (Mobile.CallRequest) -> Mobile.CallResponse?,
    ) : CoreTransport {
        var lastRequest: Mobile.CallRequest? = null

        override fun call(request: ByteArray): ByteArray? {
            val call = Mobile.CallRequest.parseFrom(request)
            lastRequest = call
            return respond(call)?.toByteArray()
        }
    }

    @Test
    fun statusSendsMethodAndDecodesResponse() =
        runBlocking {
            val status =
                Local.GetStatusResponse
                    .newBuilder()
                    .setDeviceId("abcd")
                    .setDeviceName("Pixel")
                    .setRunning(true)
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(status.toByteString())
                        .build()
                }

            val response = CoreClient(transport).status()

            assertEquals("Pixel", response.deviceName)
            assertEquals("abcd", response.deviceId)
            assertTrue(response.running)
            assertEquals("GetStatus", transport.lastRequest?.method)
            assertEquals(0, transport.lastRequest?.payload?.size())
        }

    @Test
    fun failureBecomesCoreException() =
        runBlocking {
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setCode(CoreException.CODE_FAILED_PRECONDITION)
                        .setMessage("mobile: core is not running")
                        .build()
                }

            val error = runCatching { CoreClient(transport).status() }.exceptionOrNull()

            assertTrue(error is CoreException)
            error as CoreException
            assertEquals(CoreException.CODE_FAILED_PRECONDITION, error.code)
            assertTrue(error.isNotRunning)
            assertEquals("mobile: core is not running", error.message)
        }

    @Test
    fun transportFailureBecomesCoreException() =
        runBlocking {
            val transport = CoreTransport { throw IllegalStateException("mobile: panic: boom") }

            val error = runCatching { CoreClient(transport).status() }.exceptionOrNull()

            assertTrue(error is CoreException)
            error as CoreException
            assertEquals(CoreException.CODE_INTERNAL, error.code)
            assertEquals("mobile: panic: boom", error.message)
        }

    @Test
    fun undecodableResponseBecomesCoreException() =
        runBlocking {
            val transport = CoreTransport { byteArrayOf(0xFF.toByte(), 0xFF.toByte()) }

            val error = runCatching { CoreClient(transport).status() }.exceptionOrNull()

            assertTrue(error is CoreException)
            assertEquals(CoreException.CODE_INTERNAL, (error as CoreException).code)
        }

    @Test
    fun undecodablePayloadBecomesCoreException() =
        runBlocking {
            val transport =
                CoreTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            com.google.protobuf.ByteString
                                .copyFrom(byteArrayOf(0xFF.toByte(), 0xFF.toByte())),
                        ).build()
                        .toByteArray()
                }

            val error = runCatching { CoreClient(transport).status() }.exceptionOrNull()

            assertTrue(error is CoreException)
            assertEquals(CoreException.CODE_INTERNAL, (error as CoreException).code)
        }

    @Test
    fun emptyResponseIsAccepted() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).deleteHistoryItem("item")

            assertEquals("DeleteHistoryItem", transport.lastRequest?.method)
        }

    @Test
    fun answerSendsTheRequestIdAndTheDecision() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).decideRequest("request-id", accept = false)

            assertEquals("DecideRequest", transport.lastRequest?.method)
            val request = Local.DecideRequestRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("request-id", request.id)
            assertTrue(!request.accept)
        }

    @Test
    fun requestsAreDecoded() =
        runBlocking {
            val response =
                Local.ListRequestsResponse
                    .newBuilder()
                    .addRequests(
                        Local.ShareRequest
                            .newBuilder()
                            .setId("one")
                            .setDeviceName("Friend")
                            .build(),
                    ).build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(response.toByteString())
                        .build()
                }

            val requests = CoreClient(transport).requests()

            assertEquals("ListRequests", transport.lastRequest?.method)
            assertEquals("Friend", requests.requestsList.single().deviceName)
        }

    @Test
    fun peerConfirmationSendsTheFlag() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).setDeviceConfirmation(
                deviceId = "abcd",
                scope = Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES,
                side = Local.ConfirmationSide.CONFIRMATION_SIDE_PEER,
                require = true,
            )

            assertEquals("SetDeviceConfirmation", transport.lastRequest?.method)
            val request = Local.SetDeviceConfirmationRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("abcd", request.deviceId)
            assertTrue(request.require)
            assertEquals(Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES, request.scope)
            assertEquals(Local.ConfirmationSide.CONFIRMATION_SIDE_PEER, request.side)
        }

    @Test
    fun selfFileConfirmationUpdatesTheSettings() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).setSelfConfirmation(Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES, require = true)

            assertEquals("UpdateSettings", transport.lastRequest?.method)
            val request = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(request.hasRequireFileConfirmation())
            assertTrue(request.requireFileConfirmation)
            assertTrue(!request.hasRequireConfirmation())
        }

    @Test
    fun inactivityThresholdUpdatesTheSettings() =
        runBlocking {
            val settings =
                Local.Settings
                    .newBuilder()
                    .setInactivityThresholdDays(14)
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.UpdateSettingsResponse
                                .newBuilder()
                                .setSettings(settings)
                                .build()
                                .toByteString(),
                        ).build()
                }

            val response = CoreClient(transport).setInactivityThresholdDays(14)

            assertEquals("UpdateSettings", transport.lastRequest?.method)
            val request = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(request.hasInactivityThresholdDays())
            assertEquals(14L, request.inactivityThresholdDays)
            assertEquals(14L, response.inactivityThresholdDays)
        }

    @Test
    fun restoreDeviceSendsTheDeviceId() =
        runBlocking {
            val device =
                Local.Device
                    .newBuilder()
                    .setDeviceId("abcd")
                    .setRestricted(false)
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.RestoreDeviceResponse
                                .newBuilder()
                                .setDevice(device)
                                .build()
                                .toByteString(),
                        ).build()
                }

            val response = CoreClient(transport).restoreDevice("abcd")

            assertEquals("RestoreDevice", transport.lastRequest?.method)
            assertEquals("abcd", Local.RestoreDeviceRequest.parseFrom(transport.lastRequest?.payload).deviceId)
            assertEquals("abcd", response.deviceId)
            assertFalse(response.restricted)
        }

    @Test
    fun deviceRemoteSettingsAreSent() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).setDeviceRemoteSettings("abcd", allow = false)

            assertEquals("SetDeviceRemoteSettings", transport.lastRequest?.method)
            val request = Local.SetDeviceRemoteSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("abcd", request.deviceId)
            assertFalse(request.allow)
        }

    @Test
    fun globalRemoteSettingsUpdateTheSettings() =
        runBlocking {
            val settings =
                Local.Settings
                    .newBuilder()
                    .setAllowRemoteSettings(false)
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.UpdateSettingsResponse
                                .newBuilder()
                                .setSettings(settings)
                                .build()
                                .toByteString(),
                        ).build()
                }

            val response = CoreClient(transport).setAllowRemoteSettings(false)

            assertEquals("UpdateSettings", transport.lastRequest?.method)
            val request = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(request.hasAllowRemoteSettings())
            assertFalse(request.allowRemoteSettings)
            assertFalse(response.allowRemoteSettings)
        }

    @Test
    fun revokeSendsTheDeviceId() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).revokeDevice("abcd")

            assertEquals("RevokeDevice", transport.lastRequest?.method)
            assertEquals("abcd", Local.RevokeDeviceRequest.parseFrom(transport.lastRequest?.payload).deviceId)
        }

    @Test
    fun exportSendsTheLocalSettings() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).exportSettings("""{"android": {}}""")

            assertEquals("ExportSettings", transport.lastRequest?.method)
            val request = Local.ExportSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("""{"android": {}}""", request.appSettings)
        }

    @Test
    fun importSendsTheDocument() =
        runBlocking {
            val transport = FakeTransport { null }
            val document = """{"schema": "unison-settings"}""".toByteArray()

            CoreClient(transport).importSettings(document)

            assertEquals("ImportSettings", transport.lastRequest?.method)
            val request = Local.ImportSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("""{"schema": "unison-settings"}""", request.document.toStringUtf8())
        }

    @Test
    fun applySendsTheItemId() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).applyHistoryItem("item")

            assertEquals("ApplyHistoryItem", transport.lastRequest?.method)
            assertEquals("item", Local.ApplyHistoryItemRequest.parseFrom(transport.lastRequest?.payload).id)
        }

    @Test
    fun thumbnailSendsTheItemAndTheSide() =
        runBlocking {
            val response =
                Local.GetHistoryThumbnailResponse
                    .newBuilder()
                    .setWidth(2)
                    .setHeight(1)
                    .setRgba(ByteString.copyFrom(ByteArray(8)))
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(response.toByteString())
                        .build()
                }

            val thumbnail = CoreClient(transport).historyThumbnail("item", maxSide = 256)

            assertEquals("GetHistoryThumbnail", transport.lastRequest?.method)
            val request = Local.GetHistoryThumbnailRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("item", request.id)
            assertEquals(256, request.maxSide)
            assertEquals(2, thumbnail.width)
            assertEquals(1, thumbnail.height)
        }

    @Test
    fun sendFilesSendsThePathsAndTheDevices() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).sendFiles(listOf("/cache/outbox/a/report.pdf"), listOf("abcd"))

            assertEquals("SendFiles", transport.lastRequest?.method)
            val request = Local.SendFilesRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals(listOf("/cache/outbox/a/report.pdf"), request.pathsList)
            assertEquals(listOf("abcd"), request.deviceIdsList)
        }

    @Test
    fun settingsAndRuntimeFlagsReachTheCore() =
        runBlocking {
            val transport = FakeTransport { null }
            val client = CoreClient(transport)

            client.setDeviceName("Pixel")
            assertEquals("UpdateSettings", transport.lastRequest?.method)
            val name = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(name.hasDeviceName())
            assertEquals("Pixel", name.deviceName)

            client.setSentryEnabled(true)
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).sentryEnabled)

            client.setJournalEnabled(true)
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).journalEnabled)

            client.setStripTracking(true)
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).stripTracking)

            client.setBluetoothEnabled(true)
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).bluetoothEnabled)

            client.setBluetoothPreferText(true)
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).bluetoothPreferText)
        }

    @Test
    fun clipboardConfirmationUpdatesTheGeneralSetting() =
        runBlocking {
            val transport = FakeTransport { null }

            CoreClient(transport).setSelfConfirmation(Local.ConfirmationScope.CONFIRMATION_SCOPE_CLIPBOARD, require = true)

            assertEquals("UpdateSettings", transport.lastRequest?.method)
            val request = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(request.hasRequireConfirmation())
            assertTrue(request.requireConfirmation)
            assertFalse(request.hasRequireFileConfirmation())
        }

    @Test
    fun settingsAreDecoded() =
        runBlocking {
            val settings =
                Local.Settings
                    .newBuilder()
                    .setDeviceName("Pixel")
                    .setJournalEnabled(true)
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.GetSettingsResponse
                                .newBuilder()
                                .setSettings(settings)
                                .build()
                                .toByteString(),
                        ).build()
                }

            val response = CoreClient(transport).settings()

            assertEquals("GetSettings", transport.lastRequest?.method)
            assertEquals(0, transport.lastRequest?.payload?.size())
            assertEquals("Pixel", response.deviceName)
            assertTrue(response.journalEnabled)
        }

    @Test
    fun policyAndHistoryTtlUpdatesAreSent() =
        runBlocking {
            val transport = FakeTransport { null }
            val client = CoreClient(transport)

            client.updatePolicy(PolicyDefaults.config)
            assertEquals("UpdateSettings", transport.lastRequest?.method)
            val policy = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals(PolicyDefaults.RELAY_MAX_SIZE, policy.relayMaxSizeBytes)
            assertEquals(Local.PolicyAction.POLICY_ACTION_AUTO, policy.unmetered.text.action)
            assertEquals(Local.PolicyAction.POLICY_ACTION_METADATA, policy.unmetered.files.action)

            client.resetPolicy()
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).resetPolicy)

            client.setHistoryTtl(Local.Kind.KIND_IMAGE, 3600)
            val ttl = Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals(3600L, ttl.historyTtlImageSeconds)
            assertEquals(0L, ttl.historyTtlTextSeconds)
            assertEquals(0L, ttl.historyTtlFilesSeconds)

            client.resetHistoryTtl()
            assertTrue(Local.UpdateSettingsRequest.parseFrom(transport.lastRequest?.payload).resetHistoryTtl)
        }

    @Test
    fun pauseCallsSendTheModeAndTheDeadline() =
        runBlocking {
            val pause =
                Local.Pause
                    .newBuilder()
                    .setPaused(true)
                    .setUntilUnixMs(1234)
                    .build()
            val getTransport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.GetPauseResponse
                                .newBuilder()
                                .setPause(pause)
                                .build()
                                .toByteString(),
                        ).build()
                }

            val read = CoreClient(getTransport).pause()

            assertEquals("GetPause", getTransport.lastRequest?.method)
            assertEquals(0, getTransport.lastRequest?.payload?.size())
            assertEquals(pause, read)

            val setTransport = FakeTransport { null }
            CoreClient(setTransport).setPause(Local.PauseMode.PAUSE_MODE_UNTIL, 4321)

            assertEquals("SetPause", setTransport.lastRequest?.method)
            val request = Local.SetPauseRequest.parseFrom(setTransport.lastRequest?.payload)
            assertEquals(Local.PauseMode.PAUSE_MODE_UNTIL, request.mode)
            assertEquals(4321L, request.untilUnixMs)
        }

    @Test
    fun relayCallsSendTheirArguments() =
        runBlocking {
            val relay =
                Local.Relay
                    .newBuilder()
                    .setUrl("https://relay.example")
                    .setTokenSet(true)
                    .build()
            val getTransport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.GetRelayResponse
                                .newBuilder()
                                .setRelay(relay)
                                .build()
                                .toByteString(),
                        ).build()
                }

            assertEquals(relay, CoreClient(getTransport).relay())
            assertEquals("GetRelay", getTransport.lastRequest?.method)
            assertEquals(0, getTransport.lastRequest?.payload?.size())

            val transport = FakeTransport { null }
            val client = CoreClient(transport)
            client.setRelay("https://relay.example", token = null, filesOnRequest = null)
            assertEquals("SetRelay", transport.lastRequest?.method)
            val minimal = Local.SetRelayRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("https://relay.example", minimal.url)
            assertFalse(minimal.hasToken())
            assertFalse(minimal.hasFilesOnRequest())

            client.setRelay("https://relay.example", token = "secret", filesOnRequest = true)
            val full = Local.SetRelayRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(full.hasToken())
            assertEquals("secret", full.token)
            assertTrue(full.hasFilesOnRequest())
            assertTrue(full.filesOnRequest)

            client.relayOff()
            assertEquals("RelayOff", transport.lastRequest?.method)
            assertEquals(0, transport.lastRequest?.payload?.size())

            client.testRelay("https://relay.example", token = null)
            assertEquals("TestRelay", transport.lastRequest?.method)
            assertFalse(Local.TestRelayRequest.parseFrom(transport.lastRequest?.payload).hasToken())

            client.testRelay("https://relay.example", token = "secret")
            val test = Local.TestRelayRequest.parseFrom(transport.lastRequest?.payload)
            assertTrue(test.hasToken())
            assertEquals("secret", test.token)
        }

    @Test
    fun historyCallsSendFiltersAndPaths() =
        runBlocking {
            val response =
                Local.ListHistoryResponse
                    .newBuilder()
                    .addItems(
                        Local.HistoryItem
                            .newBuilder()
                            .setItem(Local.ClipItem.newBuilder().setId("item")),
                    ).build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(response.toByteString())
                        .build()
                }
            val client = CoreClient(transport)

            val history =
                client.listHistory(
                    kind = Local.Kind.KIND_IMAGE,
                    deviceId = "peer",
                    limit = 5,
                    screenshotFilter = Local.ScreenshotFilter.SCREENSHOT_FILTER_ONLY,
                )

            assertEquals("ListHistory", transport.lastRequest?.method)
            val request = Local.ListHistoryRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals(Local.Kind.KIND_IMAGE, request.kind)
            assertEquals("peer", request.deviceId)
            assertEquals(5, request.limit)
            assertEquals(Local.ScreenshotFilter.SCREENSHOT_FILTER_ONLY, request.screenshotFilter)
            val listed = history.itemsList.single()
            assertEquals("item", listed.item.id)

            val actions = FakeTransport { null }
            val actionClient = CoreClient(actions)
            actionClient.copyHistoryItem("item")
            assertEquals("CopyHistoryItem", actions.lastRequest?.method)
            val copy = Local.CopyHistoryItemRequest.parseFrom(actions.lastRequest?.payload)
            assertEquals("item", copy.id)

            actionClient.clearHistory()
            assertEquals("ClearHistory", actions.lastRequest?.method)
            assertEquals(0, actions.lastRequest?.payload?.size())

            actionClient.fetchHistoryItem("item", "/cache/outbox")
            assertEquals("FetchHistoryItem", actions.lastRequest?.method)
            val fetch = Local.FetchHistoryItemRequest.parseFrom(actions.lastRequest?.payload)
            assertEquals("item", fetch.id)
            assertEquals("/cache/outbox", fetch.path)

            actionClient.listTransfers()
            assertEquals("ListTransfers", actions.lastRequest?.method)

            actionClient.cancelTransfer("transfer")
            assertEquals("CancelTransfer", actions.lastRequest?.method)
            assertEquals("transfer", Local.CancelTransferRequest.parseFrom(actions.lastRequest?.payload).id)
        }

    @Test
    fun renameSendsTheDeviceAndTheNewName() =
        runBlocking {
            val device =
                Local.Device
                    .newBuilder()
                    .setDeviceId("abcd")
                    .setName("New name")
                    .build()
            val transport =
                FakeTransport {
                    Mobile.CallResponse
                        .newBuilder()
                        .setPayload(
                            Local.RenameDeviceResponse
                                .newBuilder()
                                .setDevice(device)
                                .build()
                                .toByteString(),
                        ).build()
                }

            val renamed = CoreClient(transport).renameDevice("abcd", "New name")

            assertEquals("RenameDevice", transport.lastRequest?.method)
            val request = Local.RenameDeviceRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("abcd", request.deviceId)
            assertEquals("New name", request.name)
            assertEquals(device, renamed)
        }

    @Test
    fun pairingCallsSendTheirArguments() =
        runBlocking {
            val transport = FakeTransport { null }
            val client = CoreClient(transport)

            client.openPairingWindow(Local.Role.ROLE_FRIENDS)
            assertEquals("OpenPairingWindow", transport.lastRequest?.method)
            assertEquals(
                Local.Role.ROLE_FRIENDS,
                Local.OpenPairingWindowRequest.parseFrom(transport.lastRequest?.payload).role,
            )

            client.extendPairingWindow()
            assertEquals("ExtendPairingWindow", transport.lastRequest?.method)
            assertEquals(0, transport.lastRequest?.payload?.size())

            client.closePairingWindow()
            assertEquals("ClosePairingWindow", transport.lastRequest?.method)

            client.pairingQr(listOf("192.168.1.5:41234"))
            assertEquals("GetPairingQr", transport.lastRequest?.method)
            assertEquals(
                listOf("192.168.1.5:41234"),
                Local.GetPairingQrRequest.parseFrom(transport.lastRequest?.payload).addrsList,
            )

            client.scanPairingQr("unison://pair?v=1&id=abc")
            assertEquals("ScanPairingQr", transport.lastRequest?.method)
            assertEquals(
                "unison://pair?v=1&id=abc",
                Local.ScanPairingQrRequest.parseFrom(transport.lastRequest?.payload).uri,
            )

            client.pairingCandidates()
            assertEquals("ListPairingCandidates", transport.lastRequest?.method)

            client.startPairing("192.168.1.5:41234")
            assertEquals("StartSas", transport.lastRequest?.method)
            assertEquals("192.168.1.5:41234", Local.StartSasRequest.parseFrom(transport.lastRequest?.payload).addr)

            client.confirmPairing("abcd")
            assertEquals("ConfirmSas", transport.lastRequest?.method)
            assertEquals("abcd", Local.ConfirmSasRequest.parseFrom(transport.lastRequest?.payload).deviceId)

            client.rejectPairing("abcd")
            assertEquals("RejectSas", transport.lastRequest?.method)
            assertEquals("abcd", Local.RejectSasRequest.parseFrom(transport.lastRequest?.payload).deviceId)

            client.setFriendsDiscovery(true)
            assertEquals("SetFriendsDiscovery", transport.lastRequest?.method)
            assertTrue(Local.SetFriendsDiscoveryRequest.parseFrom(transport.lastRequest?.payload).on)
        }

    @Test
    fun mediatedPairCallsSendTheirArguments() =
        runBlocking {
            val transport = FakeTransport { null }
            val client = CoreClient(transport)

            client.mediatedPairs()
            assertEquals("ListMediatedPairs", transport.lastRequest?.method)

            client.startMediatedPair("peer-a", "peer-b", Local.Role.ROLE_PERSONAL)
            assertEquals("StartMediatedPair", transport.lastRequest?.method)
            val start = Local.StartMediatedPairRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("peer-a", start.peerA)
            assertEquals("peer-b", start.peerB)
            assertEquals(Local.Role.ROLE_PERSONAL, start.role)

            client.confirmMediatedPair("session", enableFriendsDiscovery = true)
            assertEquals("ConfirmMediatedPair", transport.lastRequest?.method)
            val confirm = Local.ConfirmMediatedPairRequest.parseFrom(transport.lastRequest?.payload)
            assertEquals("session", confirm.sessionId)
            assertTrue(confirm.enableFriendsDiscovery)

            client.rejectMediatedPair("session")
            assertEquals("RejectMediatedPair", transport.lastRequest?.method)
            assertEquals(
                "session",
                Local.RejectMediatedPairRequest.parseFrom(transport.lastRequest?.payload).sessionId,
            )

            client.cancelMediatedPair("session")
            assertEquals("CancelMediatedPair", transport.lastRequest?.method)
            assertEquals(
                "session",
                Local.CancelMediatedPairRequest.parseFrom(transport.lastRequest?.payload).sessionId,
            )
        }
}
