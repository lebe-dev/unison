package app.unison.ui.screens

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import androidx.test.ext.junit.runners.AndroidJUnit4
import app.unison.R
import app.unison.bluetooth.BluetoothPermissionAction
import app.unison.bluetooth.BluetoothSettingsState
import app.unison.history.HistoryTtlDefaults
import app.unison.policy.PolicyDefaults
import app.unison.service.NotificationSettings
import app.unison.service.OperatingMode
import app.unison.testString
import app.unison.ui.UpdatePanel
import app.unison.ui.state.CoreState
import app.unison.ui.state.DashboardLimit
import app.unison.ui.theme.UnisonTheme
import app.unison.updater.UpdateUiState
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import unison.local.v1.Local

@RunWith(AndroidJUnit4::class)
class SettingsBluetoothTest {
    @get:Rule
    val compose = createComposeRule()

    @Test
    fun thePageIsReachedFromTheIndexAndTellsTheStoredValue() {
        setScreen(bluetooth = bluetooth(enabled = false))

        compose
            .onNodeWithText(testString(R.string.settings_page_bluetooth_summary_off))
            .performScrollTo()
            .assertIsDisplayed()
        compose.onNodeWithTag(settingsPageTag(SettingsPage.BLUETOOTH)).performScrollTo().performClick()

        compose
            .onNodeWithTag(BLUETOOTH_TAG)
            .performScrollTo()
            .assertIsOff()
            .assertIsEnabled()
        compose.onNodeWithText(testString(R.string.settings_bluetooth_text_only)).performScrollTo().assertIsDisplayed()
    }

    @Test
    fun grantedPermissionShowsThePathAndThePreference() {
        setSection(
            state = BluetoothSettingsState.of(bluetooth(enabled = true)),
            permissionAction = BluetoothPermissionAction.NONE,
        )

        compose.onNodeWithTag(BLUETOOTH_TAG).assertIsOn().assertIsEnabled()
        compose.onNodeWithTag(BLUETOOTH_PREFER_TEXT_TAG).assertIsOn()
        compose.onNodeWithText(testString(R.string.settings_bluetooth_state_on)).assertIsDisplayed()
        compose.onNodeWithTag(BLUETOOTH_PERMISSION_TAG).assertDoesNotExist()
        compose.onNodeWithTag(BLUETOOTH_ADAPTER_TAG).assertDoesNotExist()
    }

    @Test
    fun deniedPermissionAsksAgain() {
        var asked = 0
        setSection(
            state = BluetoothSettingsState.of(bluetooth(enabled = true, permission = denied())),
            permissionAction = BluetoothPermissionAction.REQUEST,
            onPermissionAction = { asked++ },
        )

        compose.onNodeWithText(testString(R.string.settings_bluetooth_state_permission)).assertIsDisplayed()
        compose
            .onNodeWithTag(BLUETOOTH_PERMISSION_TAG)
            .assertIsDisplayed()
            .performClick()

        assertEquals(1, asked)
        compose.onNodeWithTag(BLUETOOTH_APP_SETTINGS_TAG).assertDoesNotExist()
    }

    @Test
    fun permanentDenialOpensTheAppSettings() {
        var opened = 0
        setSection(
            state = BluetoothSettingsState.of(bluetooth(enabled = true, permission = denied())),
            permissionAction = BluetoothPermissionAction.APP_SETTINGS,
            onPermissionAction = { opened++ },
        )

        compose
            .onNodeWithTag(BLUETOOTH_APP_SETTINGS_TAG)
            .assertIsDisplayed()
            .performClick()

        assertEquals(1, opened)
        compose.onNodeWithTag(BLUETOOTH_PERMISSION_TAG).assertDoesNotExist()
    }

    @Test
    fun unavailableHardwareExplainsTheStateAndKeepsTheSwitchOff() {
        setSection(
            state = BluetoothSettingsState.of(bluetooth(supported = false, enabled = false)),
            permissionAction = BluetoothPermissionAction.NONE,
        )

        compose.onNodeWithTag(BLUETOOTH_TAG).assertIsOff().assertIsNotEnabled()
        compose.onNodeWithText(testString(R.string.settings_bluetooth_unsupported)).assertIsDisplayed()
        compose.onNodeWithTag(BLUETOOTH_PREFER_TEXT_TAG).assertDoesNotExist()
    }

    @Test
    fun storedValueOfUnsupportedHardwareCanBeTurnedOff() {
        setSection(
            state = BluetoothSettingsState.of(bluetooth(supported = false, enabled = true)),
            permissionAction = BluetoothPermissionAction.NONE,
        )

        compose.onNodeWithTag(BLUETOOTH_TAG).assertIsOn().assertIsEnabled()
        compose.onNodeWithText(testString(R.string.settings_bluetooth_unsupported)).assertIsDisplayed()
    }

    @Test
    fun offAdapterOpensTheSystemSettings() {
        var opened = 0
        setSection(
            state =
                BluetoothSettingsState.of(
                    bluetooth(enabled = true, adapter = Local.BluetoothAdapter.BLUETOOTH_ADAPTER_OFF),
                ),
            permissionAction = BluetoothPermissionAction.NONE,
            onOpenBluetoothSettings = { opened++ },
        )

        compose.onNodeWithText(testString(R.string.settings_bluetooth_state_adapter_off)).assertIsDisplayed()
        compose.onNodeWithTag(BLUETOOTH_ADAPTER_TAG).performClick()

        assertEquals(1, opened)
    }

    @Test
    fun backendFailureIsExplained() {
        setSection(
            state = BluetoothSettingsState.of(bluetooth(enabled = true, detail = "The Bluetooth backend did not start")),
            permissionAction = BluetoothPermissionAction.NONE,
        )

        compose.onNodeWithText("The Bluetooth backend did not start").assertIsDisplayed()
    }

    @Test
    fun theSwitchReportsTheChangeAndStaysOnTheStoredValue() {
        var reported: Boolean? = null
        setSection(
            state = BluetoothSettingsState.of(bluetooth(enabled = false)),
            onEnabledChange = { reported = it },
        )

        compose.onNodeWithTag(BLUETOOTH_TAG).assertIsOff().performClick()

        assertEquals(true, reported)
        // The switch shows the stored value, not the tap of the user.
        compose.onNodeWithTag(BLUETOOTH_TAG).assertIsOff()
    }

    @Test
    fun thePreferenceReportsTheChange() {
        var reported: Boolean? = null
        setSection(
            state = BluetoothSettingsState.of(bluetooth(enabled = true)),
            onPreferTextChange = { reported = it },
        )

        compose.onNodeWithTag(BLUETOOTH_PREFER_TEXT_TAG).assertIsOn().performClick()

        assertEquals(false, reported)
    }

    private fun setSection(
        state: BluetoothSettingsState,
        permissionAction: BluetoothPermissionAction = BluetoothPermissionAction.NONE,
        onEnabledChange: (Boolean) -> Unit = {},
        onPreferTextChange: (Boolean) -> Unit = {},
        onPermissionAction: () -> Unit = {},
        onOpenBluetoothSettings: () -> Unit = {},
    ) {
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                Column(modifier = Modifier.padding(16.dp)) {
                    BluetoothSection(
                        state = state,
                        permissionAction = permissionAction,
                        onEnabledChange = onEnabledChange,
                        onPreferTextChange = onPreferTextChange,
                        onPermissionAction = onPermissionAction,
                        onOpenBluetoothSettings = onOpenBluetoothSettings,
                    )
                }
            }
        }
    }

    private fun setScreen(bluetooth: Local.BluetoothState) {
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                SettingsScreen(
                    state =
                        CoreState(
                            loading = false,
                            status =
                                Local.GetStatusResponse
                                    .newBuilder()
                                    .setDeviceName("Pixel")
                                    .setBluetooth(bluetooth)
                                    .build(),
                            settings = Local.Settings.getDefaultInstance(),
                        ),
                    panel =
                        SettingsPanel(
                            device =
                                DeviceSettingsPanel(
                                    deviceName = "Pixel",
                                    operatingMode = OperatingMode.ALWAYS,
                                    dashboardLimit = DashboardLimit.DEFAULT,
                                ),
                            clipboard = ClipboardSettingsPanel(stripTracking = true),
                            files = FilesSettingsPanel(),
                            history = HistorySettingsPanel(ttl = HistoryTtlDefaults.values),
                            network = NetworkSettingsPanel(policy = PolicyDefaults.config),
                            bluetooth = BluetoothSettingsPanel(),
                            app =
                                AppSettingsPanel(
                                    notifications = NotificationSettings(),
                                    updates = updates(),
                                ),
                            navigation = NavigationSettingsPanel(hidden = emptySet()),
                        ),
                )
            }
        }
    }

    private fun updates(): UpdatePanel =
        UpdatePanel(
            state = UpdateUiState(currentVersion = "0.2.0"),
            onOpenDialog = {},
            onCloseDialog = {},
            onDismissBanner = {},
            onCheckNow = {},
            onInstall = {},
            onCancel = {},
            onRequestInstallPermission = {},
            onSetEnabled = {},
            onSetBetaChannel = {},
            onSetInterval = {},
        )

    private fun denied(): Local.BluetoothPermission = Local.BluetoothPermission.BLUETOOTH_PERMISSION_DENIED

    private fun bluetooth(
        supported: Boolean = true,
        enabled: Boolean = true,
        permission: Local.BluetoothPermission = Local.BluetoothPermission.BLUETOOTH_PERMISSION_GRANTED,
        adapter: Local.BluetoothAdapter = Local.BluetoothAdapter.BLUETOOTH_ADAPTER_ON,
        detail: String = "",
    ): Local.BluetoothState =
        Local.BluetoothState
            .newBuilder()
            .setSupported(supported)
            .setEnabled(enabled)
            .setPreferText(true)
            .setPermission(permission)
            .setAdapter(adapter)
            .setDetail(detail)
            .build()
}
