package app.unison.ui.screens

import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.isToggleable
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.test.ext.junit.runners.AndroidJUnit4
import app.unison.R
import app.unison.clipboard.ClipboardDraft
import app.unison.testString
import app.unison.ui.state.CoreFailure
import app.unison.ui.state.CoreState
import app.unison.ui.theme.UnisonTheme
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import unison.local.v1.Local

@RunWith(AndroidJUnit4::class)
class DevicesScreenTest {
    @get:Rule
    val compose = createComposeRule()

    @Test
    fun devicesAreSplitByRole() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = true))
                        .addDevices(device("Friend", Local.Role.ROLE_FRIENDS, Local.Path.PATH_RELAY, online = true))
                        .build(),
            )
        setContent(state)

        compose.onNodeWithText(testString(R.string.devices_section_personal)).assertIsDisplayed()
        compose.onNodeWithText(testString(R.string.devices_section_friends)).assertIsDisplayed()
        compose.onNodeWithText("Mac").assertIsDisplayed()
        compose.onNodeWithText("Friend").assertIsDisplayed()
        compose.onNodeWithText(summary(R.string.device_path_lan)).assertIsDisplayed()
        compose.onNodeWithText(summary(R.string.device_path_relay)).assertIsDisplayed()
    }

    @Test
    fun bluetoothPathIsShownNextToTheOtherPaths() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(device("Phone", Local.Role.ROLE_PERSONAL, Local.Path.PATH_BLUETOOTH, online = true))
                        .build(),
            )
        setContent(state)

        compose.onNodeWithText(summary(R.string.device_path_bluetooth)).assertIsDisplayed()
    }

    @Test
    fun emptyListsAreExplained() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .build(),
            )
        setContent(state)

        compose.onNodeWithText(testString(R.string.devices_empty_personal)).assertIsDisplayed()
        compose.onNodeWithText(testString(R.string.devices_empty_friends)).assertIsDisplayed()
    }

    @Test
    fun stoppedCoreShowsRetry() {
        var retried = false
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                DevicesScreen(
                    state = CoreState(loading = false, failure = CoreFailure.STOPPED),
                    clipboardOffer = null,
                    onRefresh = { retried = true },
                    onSendClipboard = {},
                    onDismissClipboard = {},
                    onSetConfirmation = { _, _, _, _ -> },
                    onSetRemoteSettings = { _, _ -> },
                    onRename = { _, _ -> },
                    onRevoke = {},
                )
            }
        }

        compose.onNodeWithText(testString(R.string.error_core_stopped)).assertIsDisplayed()
        compose.onNodeWithText(testString(R.string.action_retry)).performClick()

        assertTrue(retried)
    }

    @Test
    fun clipboardOfferIsSent() {
        val draft = ClipboardDraft(text = "Hello from the desktop", html = null)
        var sent: ClipboardDraft? = null
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                DevicesScreen(
                    state = CoreState(loading = false),
                    clipboardOffer = draft,
                    onRefresh = {},
                    onSendClipboard = { sent = it },
                    onDismissClipboard = {},
                    onSetConfirmation = { _, _, _, _ -> },
                    onSetRemoteSettings = { _, _ -> },
                    onRename = { _, _ -> },
                    onRevoke = {},
                )
            }
        }

        compose.onNodeWithText(testString(R.string.clipboard_offer_title)).assertIsDisplayed()
        compose.onNodeWithText(testString(R.string.action_send)).performClick()

        assertEquals(draft, sent)
    }

    @Test
    fun confirmationIsOfferedForPersonalDevicesOnly() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = true))
                        .addDevices(device("Friend", Local.Role.ROLE_FRIENDS, Local.Path.PATH_RELAY, online = true))
                        .build(),
            )
        var changed: Triple<Local.ConfirmationScope, Local.ConfirmationSide, Boolean>? = null
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                DevicesScreen(
                    state = state,
                    clipboardOffer = null,
                    onRefresh = {},
                    onSendClipboard = {},
                    onDismissClipboard = {},
                    onSetConfirmation = { _, scope, side, require -> changed = Triple(scope, side, require) },
                    onSetRemoteSettings = { _, _ -> },
                    onRename = { _, _ -> },
                    onRevoke = {},
                )
            }
        }

        compose.onAllNodes(isToggleable()).assertCountEquals(0)
        compose.onNodeWithText("Mac").performClick()
        compose.onAllNodes(isToggleable()).assertCountEquals(5)
        compose.onNodeWithContentDescription(testString(R.string.devices_confirm_peer_files, "Mac")).performClick()

        assertEquals(
            Triple(
                Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES,
                Local.ConfirmationSide.CONFIRMATION_SIDE_PEER,
                true,
            ),
            changed,
        )
    }

    @Test
    fun theReportedConfirmationOfADeviceIsShown() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(
                            device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = false)
                                .toBuilder()
                                .setPeerRequireConfirmation(true)
                                .build(),
                        ).build(),
            )
        setContent(state)
        compose.onNodeWithText("Mac").performClick()

        compose
            .onNodeWithContentDescription(testString(R.string.devices_confirm_peer_clipboard, "Mac"))
            .assertIsOn()
            .assertIsNotEnabled()
        compose
            .onNodeWithContentDescription(testString(R.string.devices_confirm_local_files, "Mac"))
            .assertIsOff()
            .assertIsEnabled()
    }

    @Test
    fun remoteSettingsSwitchIsShownEvenWhileTheDeviceIsOffline() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(
                            device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = false)
                                .toBuilder()
                                .setAllowRemoteSettings(true)
                                .build(),
                        ).build(),
            )
        var changed: Pair<String, Boolean>? = null
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                DevicesScreen(
                    state = state,
                    clipboardOffer = null,
                    onRefresh = {},
                    onSendClipboard = {},
                    onDismissClipboard = {},
                    onSetConfirmation = { _, _, _, _ -> },
                    onSetRemoteSettings = { device, allow -> changed = device.name to allow },
                    onRename = { _, _ -> },
                    onRevoke = {},
                )
            }
        }
        compose.onNodeWithText("Mac").performClick()

        compose
            .onNodeWithContentDescription(testString(R.string.devices_allow_remote_hint, "Mac"))
            .performScrollTo()
            .assertIsOn()
            .assertIsEnabled()
            .performClick()

        assertEquals("Mac" to false, changed)
    }

    @Test
    fun restrictedDeviceIsMarkedAndCanBeRestored() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(
                            device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = true)
                                .toBuilder()
                                .setRestricted(true)
                                .build(),
                        ).build(),
            )
        var restored: Local.Device? = null
        setContent(state, onRestore = { restored = it })

        compose.onNodeWithText(testString(R.string.devices_restricted)).assertIsDisplayed()
        compose.onNodeWithText("Mac").performClick()
        compose
            .onNodeWithText(testString(R.string.devices_restricted_title, "Mac"))
            .performScrollTo()
            .assertIsDisplayed()
        compose.onNodeWithText(testString(R.string.devices_restore_action)).performScrollTo().performClick()

        assertEquals("Mac", restored?.name)
        compose
            .onNodeWithText(testString(R.string.devices_restricted_title, "Mac"))
            .assertIsDisplayed()
    }

    @Test
    fun unrestrictedDeviceHasNoRestoreAction() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = true))
                        .build(),
            )
        setContent(state)

        compose.onNodeWithText("Mac").performClick()
        compose.onNodeWithText(testString(R.string.devices_restricted_title, "Mac")).assertDoesNotExist()
        compose.onNodeWithText(testString(R.string.devices_restore_action)).assertDoesNotExist()
    }

    @Test
    fun removalAsksForConfirmation() {
        val state =
            CoreState(
                loading = false,
                status =
                    Local.GetStatusResponse
                        .newBuilder()
                        .setDeviceName("Pixel")
                        .addDevices(device("Mac", Local.Role.ROLE_PERSONAL, Local.Path.PATH_LAN, online = true))
                        .build(),
            )
        var removed: Local.Device? = null
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                DevicesScreen(
                    state = state,
                    clipboardOffer = null,
                    onRefresh = {},
                    onSendClipboard = {},
                    onDismissClipboard = {},
                    onSetConfirmation = { _, _, _, _ -> },
                    onSetRemoteSettings = { _, _ -> },
                    onRename = { _, _ -> },
                    onRevoke = { removed = it },
                )
            }
        }

        compose.onNodeWithText("Mac").performClick()
        compose.onNodeWithText(testString(R.string.devices_remove)).performScrollTo().performClick()
        compose.onNodeWithText(testString(R.string.devices_remove_title, "Mac")).assertIsDisplayed()
        assertNull(removed)

        compose.onNodeWithText(testString(R.string.action_remove)).performClick()

        assertEquals("Mac", removed?.name)
    }

    private fun setContent(
        state: CoreState,
        onRestore: (Local.Device) -> Unit = {},
    ) {
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                DevicesScreen(
                    state = state,
                    clipboardOffer = null,
                    onRefresh = {},
                    onSendClipboard = {},
                    onDismissClipboard = {},
                    onSetConfirmation = { _, _, _, _ -> },
                    onSetRemoteSettings = { _, _ -> },
                    onRename = { _, _ -> },
                    onRevoke = {},
                    onRestore = onRestore,
                )
            }
        }
    }

    private fun summary(path: Int): String =
        testString(
            R.string.device_row_summary,
            testString(R.string.device_online),
            testString(R.string.device_detail, testString(R.string.platform_macos), testString(path)),
        )

    private fun device(
        name: String,
        role: Local.Role,
        path: Local.Path,
        online: Boolean,
    ): Local.Device =
        Local.Device
            .newBuilder()
            .setName(name)
            .setRole(role)
            .setPlatform(Local.Platform.PLATFORM_MACOS)
            .setPath(path)
            .setOnline(online)
            .build()
}
