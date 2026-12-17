package app.unison.ui.screens

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import app.unison.R
import app.unison.bluetooth.BluetoothPathState
import app.unison.bluetooth.BluetoothPermissionAction
import app.unison.bluetooth.BluetoothSettingsState
import app.unison.clipboard.PauseOption
import app.unison.clipboard.PauseRequest
import app.unison.service.OperatingMode
import app.unison.settingsfile.SettingsFile
import app.unison.ui.BottomBarItems
import app.unison.ui.Destination
import app.unison.ui.SectionTitle
import app.unison.ui.pauseLabel
import app.unison.ui.state.CoreState
import app.unison.ui.state.DashboardLimit
import app.unison.ui.state.DeviceNames
import app.unison.ui.state.InactivityThreshold
import kotlinx.coroutines.delay
import unison.local.v1.Local

/** Name announced to the other devices. */
@Composable
internal fun DeviceName(
    deviceName: String,
    onDeviceNameChange: (String) -> Unit,
) {
    var draft by rememberSaveable(deviceName) { mutableStateOf(deviceName) }
    val saved = draft.trim()
    val canSave = DeviceNames.valid(draft) && saved != deviceName

    SectionTitle(text = stringResource(R.string.settings_section_device))
    OutlinedTextField(
        value = draft,
        onValueChange = { draft = it },
        modifier = Modifier.fillMaxWidth(),
        label = { Text(text = stringResource(R.string.settings_name_hint)) },
        singleLine = true,
    )
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.End,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(
            text = stringResource(R.string.settings_name_applies),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.weight(1f),
        )
        TextButton(
            onClick = { onDeviceNameChange(saved) },
            enabled = canSave,
            modifier = Modifier.testTag(NAME_SAVE_TAG),
        ) {
            Text(text = stringResource(R.string.action_save))
        }
    }
}

/** How long the service keeps the core running. */
@Composable
internal fun ServiceMode(
    operatingMode: OperatingMode,
    onOperatingModeChange: (OperatingMode) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_service))
    Column(modifier = Modifier.selectableGroup()) {
        OperatingMode.entries.forEach { mode ->
            Row(
                modifier =
                    Modifier
                        .fillMaxWidth()
                        .selectable(
                            selected = mode == operatingMode,
                            onClick = { onOperatingModeChange(mode) },
                            role = Role.RadioButton,
                        ).padding(vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RadioButton(selected = mode == operatingMode, onClick = null)
                Column(modifier = Modifier.padding(start = 8.dp)) {
                    Text(
                        text = stringResource(mode.label()),
                        style = MaterialTheme.typography.bodyLarge,
                    )
                    Text(
                        text = stringResource(mode.hint()),
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
        }
    }
}

/**
 * Number of newest items each tab of the dashboard shows.
 */
@Composable
internal fun DashboardSettings(
    limit: Int,
    onLimitChange: (Int) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_dashboard))
    Text(
        text = stringResource(R.string.settings_dashboard_items),
        style = MaterialTheme.typography.bodyLarge,
    )
    Text(
        text = stringResource(R.string.settings_dashboard_hint),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Column(
        modifier =
            Modifier
                .padding(top = 4.dp)
                .selectableGroup(),
    ) {
        DashboardLimit.OPTIONS.forEach { option ->
            Row(
                modifier =
                    Modifier
                        .fillMaxWidth()
                        .selectable(
                            selected = option == limit,
                            onClick = { onLimitChange(option) },
                            role = Role.RadioButton,
                        ).testTag(dashboardLimitTag(option))
                        .padding(vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RadioButton(selected = option == limit, onClick = null)
                Text(
                    text = option.toString(),
                    style = MaterialTheme.typography.bodyLarge,
                    modifier = Modifier.padding(start = 8.dp),
                )
            }
        }
    }
}

/**
 * Items of the bottom bar. The dashboard, the devices and the settings always
 * stay, so only the optional items have switches.
 */
@Composable
internal fun NavigationSettings(
    hidden: Set<Destination>,
    onItemVisibleChange: (Destination, Boolean) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_navigation))
    Text(
        text = stringResource(R.string.settings_navigation_hint),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Column(modifier = Modifier.padding(top = 8.dp)) {
        BottomBarItems.OPTIONAL.forEach { item ->
            SettingsSwitch(
                title = stringResource(item.label),
                hint = stringResource(R.string.settings_navigation_visible),
                checked = item !in hidden,
                tag = navItemTag(item),
                onChange = { onItemVisibleChange(item, it) },
            )
        }
    }
}

/**
 * Folder of the received files. The system picker grants access to the picked
 * folder only; the app asks for no storage permission.
 */
@Composable
internal fun DownloadsFolderSection(
    folder: String?,
    onPick: (Uri) -> Unit,
    onReset: () -> Unit,
) {
    val picker =
        rememberLauncherForActivityResult(ActivityResultContracts.OpenDocumentTree()) { uri ->
            if (uri != null) {
                onPick(uri)
            }
        }

    SectionTitle(text = stringResource(R.string.settings_section_downloads))
    Text(
        text = folder ?: stringResource(R.string.settings_downloads_default),
        style = MaterialTheme.typography.bodyLarge,
    )
    Text(
        text = stringResource(R.string.settings_downloads_hint),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Row(
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(top = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        OutlinedButton(
            onClick = { picker.launch(null) },
            modifier = Modifier.testTag(DOWNLOADS_PICK_TAG),
        ) {
            Text(text = stringResource(R.string.settings_downloads_choose))
        }
        OutlinedButton(
            onClick = onReset,
            enabled = folder != null,
            modifier = Modifier.testTag(DOWNLOADS_RESET_TAG),
        ) {
            Text(text = stringResource(R.string.settings_downloads_reset))
        }
    }
}

/**
 * Settings file: the user keeps the settings in a document and restores them.
 * The document is written and read through the system picker, so the app needs
 * no storage permission.
 */
@Composable
internal fun SettingsFileSection(
    onExport: (Uri) -> Unit,
    onImport: (Uri) -> Unit,
) {
    val create =
        rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument(SettingsFile.MIME)) { uri ->
            if (uri != null) {
                onExport(uri)
            }
        }
    val open =
        rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
            if (uri != null) {
                onImport(uri)
            }
        }

    SectionTitle(text = stringResource(R.string.settings_section_settings_file))
    Text(
        text = stringResource(R.string.settings_file_hint),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Row(
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(top = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        OutlinedButton(
            onClick = { create.launch(SettingsFile.fileName()) },
            modifier = Modifier.testTag(SETTINGS_FILE_EXPORT_TAG),
        ) {
            Text(text = stringResource(R.string.settings_file_export))
        }
        OutlinedButton(
            onClick = { open.launch(SETTINGS_FILE_TYPES) },
            modifier = Modifier.testTag(SETTINGS_FILE_IMPORT_TAG),
        ) {
            Text(text = stringResource(R.string.settings_file_import))
        }
    }
}

/** Pause of the clipboard synchronization. */
@Composable
internal fun Pause(
    pause: Local.Pause?,
    onPause: (PauseRequest) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.pause_title))
    Text(
        text = pauseLabel(pause),
        style = MaterialTheme.typography.bodyMedium,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Column(
        modifier = Modifier.padding(top = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (pause?.paused == true) {
            OutlinedButton(
                onClick = { onPause(PauseRequest.resume()) },
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text(text = stringResource(R.string.pause_resume))
            }
        }
        PauseOption.entries.forEach { option ->
            OutlinedButton(
                onClick = { onPause(option.request(System.currentTimeMillis())) },
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text(text = stringResource(option.label))
            }
        }
    }
}

/** Version and identity of the running core. */
@Composable
internal fun About(state: CoreState) {
    val status = state.status ?: return
    SectionTitle(text = stringResource(R.string.settings_section_version))
    Text(
        text = stringResource(R.string.core_version, status.version),
        style = MaterialTheme.typography.bodyLarge,
    )
    Text(
        text = stringResource(R.string.settings_device_id, status.deviceId),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(top = 4.dp),
    )
}

/** Confirmation of the clipboard items of every device. */
@Composable
internal fun ClipboardConfirmation(
    required: Boolean,
    onChange: (Local.ConfirmationScope, Boolean) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_confirmation))
    SettingsSwitch(
        title = stringResource(R.string.settings_confirmation),
        hint = stringResource(R.string.settings_confirmation_hint),
        checked = required,
        tag = CONFIRMATION_TAG,
        onChange = { onChange(Local.ConfirmationScope.CONFIRMATION_SCOPE_CLIPBOARD, it) },
    )
}

/** Confirmation of the files of every device. */
@Composable
internal fun FileConfirmation(
    required: Boolean,
    onChange: (Local.ConfirmationScope, Boolean) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_confirmation))
    SettingsSwitch(
        title = stringResource(R.string.settings_file_confirmation),
        hint = stringResource(R.string.settings_file_confirmation_hint),
        checked = required,
        tag = FILE_CONFIRMATION_TAG,
        onChange = { onChange(Local.ConfirmationScope.CONFIRMATION_SCOPE_FILES, it) },
    )
}

/** Inactivity threshold of Personal devices, in positive whole days. */
@Composable
internal fun InactivityThresholdSection(
    days: Long,
    onSave: (Long) -> Unit,
) {
    var draft by rememberSaveable(days) { mutableStateOf(days.toString()) }
    var invalid by rememberSaveable(days) { mutableStateOf(false) }
    val stored = days.toString()

    SectionTitle(text = stringResource(R.string.settings_section_inactivity))
    Text(
        text = stringResource(R.string.settings_inactivity_hint),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    Row(
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(top = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        OutlinedTextField(
            value = draft,
            onValueChange = { draft = it },
            modifier =
                Modifier
                    .weight(1f)
                    .testTag(INACTIVITY_THRESHOLD_TAG),
            label = { Text(text = stringResource(R.string.settings_inactivity_days)) },
            singleLine = true,
            isError = invalid,
        )
        TextButton(
            onClick = {
                val parsed = InactivityThreshold.parse(draft)
                invalid = parsed == null
                if (parsed != null) {
                    onSave(parsed)
                }
            },
            enabled = draft.trim() != stored,
            modifier = Modifier.testTag(INACTIVITY_THRESHOLD_SAVE_TAG),
        ) {
            Text(text = stringResource(R.string.action_save))
        }
    }
    if (invalid) {
        Text(
            text = stringResource(R.string.settings_inactivity_invalid),
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.error,
            modifier = Modifier.padding(top = 4.dp),
        )
    }
}

/** Removal of the advertising parameters from the links of the clipboard. */
@Composable
internal fun Links(
    enabled: Boolean,
    onChange: (Boolean) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_links))
    SettingsSwitch(
        title = stringResource(R.string.settings_strip_tracking),
        hint = stringResource(R.string.settings_strip_tracking_hint),
        checked = enabled,
        tag = STRIP_TRACKING_TAG,
        onChange = onChange,
    )
}

/** Hiding of the API tokens and passwords found in the clipboard texts. */
@Composable
internal fun SensitiveContent(
    enabled: Boolean,
    onChange: (Boolean) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_sensitive))
    SettingsSwitch(
        title = stringResource(R.string.settings_mask_sensitive),
        hint = stringResource(R.string.settings_mask_sensitive_hint),
        checked = enabled,
        tag = MASK_SENSITIVE_TAG,
        onChange = onChange,
    )
}

/**
 * Temporary search for Friends devices. The core publishes and browses the
 * Friends tags for 15 minutes, and only then can a new Friends pair connect
 * through the local network.
 */
@Composable
internal fun FriendsDiscoverySection(
    search: Local.FriendsDiscovery?,
    onRefresh: () -> Unit,
    onChange: (Boolean) -> Unit,
) {
    val on = search?.on == true
    val until = search?.untilUnixMs ?: 0
    LaunchedEffect(until) {
        if (!on || until <= 0) {
            return@LaunchedEffect
        }
        delay((until - System.currentTimeMillis()).coerceAtLeast(0) + EXPIRY_MARGIN_MS)
        onRefresh()
    }
    val minutes = if (on && until > 0) ((until - System.currentTimeMillis()) / 60_000).coerceAtLeast(1) else 0
    val hint =
        if (minutes > 0) {
            stringResource(R.string.settings_friends_discovery_left, minutes)
        } else {
            stringResource(R.string.settings_friends_discovery_hint)
        }
    SectionTitle(text = stringResource(R.string.settings_section_friends))
    SettingsSwitch(
        title = stringResource(R.string.settings_friends_discovery),
        hint = hint,
        checked = on,
        tag = FRIENDS_DISCOVERY_TAG,
        onChange = onChange,
    )
}

/** Time after the end of the search before the screen reads the state again. */
private const val EXPIRY_MARGIN_MS = 500L

/** Reporting of the crashes and the errors of this device to the developer. */
@Composable
internal fun Diagnostics(
    enabled: Boolean,
    onChange: (Boolean) -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_diagnostics))
    SettingsSwitch(
        title = stringResource(R.string.settings_diagnostics),
        hint = stringResource(R.string.settings_diagnostics_hint),
        checked = enabled,
        tag = DIAGNOSTICS_TAG,
        onChange = onChange,
    )
}

/** One switch of a settings section. */
@Composable
internal fun SettingsSwitch(
    title: String,
    hint: String,
    checked: Boolean,
    tag: String,
    onChange: (Boolean) -> Unit,
    enabled: Boolean = true,
) {
    Row(
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(bottom = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(text = title, style = MaterialTheme.typography.bodyLarge)
            Text(
                text = hint,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        Switch(
            checked = checked,
            enabled = enabled,
            onCheckedChange = onChange,
            modifier = Modifier.testTag(tag),
        )
    }
}

/**
 * Bluetooth path of the clipboard text. The switch, the text preference and the
 * state come from the core; the section explains what stops the path and offers
 * the way out of each state.
 */
@Composable
internal fun BluetoothSection(
    state: BluetoothSettingsState,
    permissionAction: BluetoothPermissionAction,
    onEnabledChange: (Boolean) -> Unit,
    onPreferTextChange: (Boolean) -> Unit,
    onPermissionAction: () -> Unit,
    onOpenBluetoothSettings: () -> Unit,
) {
    SectionTitle(text = stringResource(R.string.settings_section_bluetooth))
    SettingsSwitch(
        title = stringResource(R.string.settings_bluetooth_enabled),
        hint = bluetoothPathHint(state.path),
        checked = state.enabled,
        tag = BLUETOOTH_TAG,
        onChange = onEnabledChange,
        enabled = state.switchEnabled,
    )
    Text(
        text = bluetoothPathText(state),
        style = MaterialTheme.typography.bodyMedium,
        color =
            if (state.path == BluetoothPathState.READY) {
                MaterialTheme.colorScheme.onSurfaceVariant
            } else {
                MaterialTheme.colorScheme.onSurface
            },
        modifier = Modifier.padding(start = 4.dp, top = 4.dp),
    )
    if (state.asksPermission) {
        // A permanent denial has no system prompt left, so the app settings are the way out.
        val toSettings = permissionAction == BluetoothPermissionAction.APP_SETTINGS
        OutlinedButton(
            onClick = onPermissionAction,
            modifier =
                Modifier
                    .fillMaxWidth()
                    .padding(top = 8.dp)
                    .testTag(if (toSettings) BLUETOOTH_APP_SETTINGS_TAG else BLUETOOTH_PERMISSION_TAG),
        ) {
            Text(
                text =
                    stringResource(
                        if (toSettings) {
                            R.string.settings_bluetooth_permission_settings
                        } else {
                            R.string.settings_bluetooth_permission_action
                        },
                    ),
            )
        }
    }
    if (state.opensAdapterSettings) {
        OutlinedButton(
            onClick = onOpenBluetoothSettings,
            modifier =
                Modifier
                    .fillMaxWidth()
                    .padding(top = 8.dp)
                    .testTag(BLUETOOTH_ADAPTER_TAG),
        ) {
            Text(text = stringResource(R.string.settings_bluetooth_adapter_action))
        }
    }
    if (state.supported) {
        Spacer(modifier = Modifier.height(8.dp))
        SettingsSwitch(
            title = stringResource(R.string.settings_bluetooth_prefer_text),
            hint = stringResource(R.string.settings_bluetooth_prefer_text_hint),
            checked = state.preferText,
            tag = BLUETOOTH_PREFER_TEXT_TAG,
            onChange = onPreferTextChange,
        )
    }
    Text(
        text = stringResource(R.string.settings_bluetooth_text_only),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
        modifier = Modifier.padding(start = 4.dp, top = 4.dp),
    )
}

/** Short hint of the switch for the current state of the path. */
@Composable
private fun bluetoothPathHint(path: BluetoothPathState): String =
    stringResource(
        when (path) {
            BluetoothPathState.UNSUPPORTED -> R.string.settings_bluetooth_hint_unsupported
            BluetoothPathState.OFF -> R.string.settings_bluetooth_hint_off
            else -> R.string.settings_bluetooth_hint_on
        },
    )

/** Line under the switch that names the state of the path, or its reason. */
@Composable
private fun bluetoothPathText(state: BluetoothSettingsState): String =
    when (state.path) {
        BluetoothPathState.UNSUPPORTED -> stringResource(R.string.settings_bluetooth_unsupported)
        BluetoothPathState.OFF -> stringResource(R.string.settings_bluetooth_state_off)
        BluetoothPathState.PERMISSION -> stringResource(R.string.settings_bluetooth_state_permission)
        BluetoothPathState.ADAPTER_OFF -> stringResource(R.string.settings_bluetooth_state_adapter_off)
        BluetoothPathState.BACKEND -> state.detail
        BluetoothPathState.READY -> stringResource(R.string.settings_bluetooth_state_on)
    }

/** Membership of this device in the group of Personal devices. */
@Composable
internal fun Group(onLeave: () -> Unit) {
    SectionTitle(text = stringResource(R.string.settings_section_group))
    Text(
        text = stringResource(R.string.settings_leave_hint),
        style = MaterialTheme.typography.bodySmall,
        color = MaterialTheme.colorScheme.onSurfaceVariant,
    )
    OutlinedButton(
        onClick = onLeave,
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(top = 8.dp),
    ) {
        Text(
            text = stringResource(R.string.settings_leave_group),
            color = MaterialTheme.colorScheme.error,
        )
    }
}

internal fun OperatingMode.label(): Int =
    when (this) {
        OperatingMode.ALWAYS -> R.string.mode_always
        OperatingMode.WIFI_ONLY -> R.string.mode_wifi_only
        OperatingMode.APP_OPEN -> R.string.mode_app_open
    }

private fun OperatingMode.hint(): Int =
    when (this) {
        OperatingMode.ALWAYS -> R.string.mode_always_hint
        OperatingMode.WIFI_ONLY -> R.string.mode_wifi_only_hint
        OperatingMode.APP_OPEN -> R.string.mode_app_open_hint
    }

/** Tag of the switch of the clipboard confirmation of this device. */
internal const val CONFIRMATION_TAG = "settings.confirmation"

/** Tag of the switch of the files confirmation of this device. */
internal const val FILE_CONFIRMATION_TAG = "settings.confirmation.files"

/** Tag of the inactivity threshold field. */
internal const val INACTIVITY_THRESHOLD_TAG = "settings.inactivity_threshold"

/** Tag of the button that saves the inactivity threshold. */
internal const val INACTIVITY_THRESHOLD_SAVE_TAG = "settings.inactivity_threshold.save"

/** Tag of the switch of the error reporting. */
internal const val DIAGNOSTICS_TAG = "settings.diagnostics"

/** Tag of the switch of the tracking parameters removal. */
internal const val STRIP_TRACKING_TAG = "settings.strip_tracking"

/** Tag of the switch that hides the secrets of the clipboard texts. */
internal const val MASK_SENSITIVE_TAG = "settings.mask_sensitive"

/** Tag of the switch of the search for Friends devices. */
internal const val FRIENDS_DISCOVERY_TAG = "settings.friends_discovery"

/** Tag of the switch of the Bluetooth path. */
internal const val BLUETOOTH_TAG = "settings.bluetooth"

/** Tag of the switch of the Bluetooth preference of text over the relay. */
internal const val BLUETOOTH_PREFER_TEXT_TAG = "settings.bluetooth.prefer_text"

/** Tag of the button that asks for the nearby devices permission again. */
internal const val BLUETOOTH_PERMISSION_TAG = "settings.bluetooth.permission"

/** Tag of the button that opens the app settings after a permanent denial. */
internal const val BLUETOOTH_APP_SETTINGS_TAG = "settings.bluetooth.app_settings"

/** Tag of the button that opens the system Bluetooth settings. */
internal const val BLUETOOTH_ADAPTER_TAG = "settings.bluetooth.adapter"

/** Tag of the button that opens the folder picker for received files. */
internal const val DOWNLOADS_PICK_TAG = "settings.downloads.pick"

/** Tag of the button that brings back the default folder of received files. */
internal const val DOWNLOADS_RESET_TAG = "settings.downloads.reset"

/** Tag of the button that saves the device name. */
internal const val NAME_SAVE_TAG = "settings.name.save"

/** Tag of the button that keeps the settings in a file. */
internal const val SETTINGS_FILE_EXPORT_TAG = "settings.file.export"

/** Tag of the button that restores the settings of a file. */
internal const val SETTINGS_FILE_IMPORT_TAG = "settings.file.import"

/** Tag of the number of items of a dashboard tab. */
internal fun dashboardLimitTag(option: Int): String = "settings.dashboard.limit.$option"

/** Tag of the switch of a bottom bar item. */
internal fun navItemTag(item: Destination): String = "settings.navigation.${item.name.lowercase()}"

/** Types the system picker offers for an imported document. */
private val SETTINGS_FILE_TYPES =
    arrayOf(
        SettingsFile.MIME,
        "text/plain",
        "application/octet-stream",
    )
