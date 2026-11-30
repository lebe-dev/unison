package app.unison.ui

import android.text.format.DateFormat
import androidx.compose.runtime.Composable
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import app.unison.R
import app.unison.history.SizeUnits
import unison.local.v1.Local
import java.util.Date

/** Unit names and number format of the sizes in the current locale. */
@Composable
fun sizeUnits(): SizeUnits = SizeUnits.of(LocalContext.current)

/** Label of the operating system of a paired device. */
@Composable
fun platformLabel(platform: Local.Platform): String =
    when (platform) {
        Local.Platform.PLATFORM_MACOS -> stringResource(R.string.platform_macos)
        Local.Platform.PLATFORM_WINDOWS -> stringResource(R.string.platform_windows)
        Local.Platform.PLATFORM_ANDROID -> stringResource(R.string.platform_android)
        Local.Platform.PLATFORM_LINUX -> stringResource(R.string.platform_linux)
        else -> stringResource(R.string.platform_unknown)
    }

/** Label of the network path to a device, null when the path is unknown. */
@Composable
fun pathLabel(path: Local.Path): String? =
    when (path) {
        Local.Path.PATH_LAN -> stringResource(R.string.device_path_lan)
        Local.Path.PATH_RELAY -> stringResource(R.string.device_path_relay)
        Local.Path.PATH_BLUETOOTH -> stringResource(R.string.device_path_bluetooth)
        else -> null
    }

/** Label of the role a device is added as, null when the role is unknown. */
@Composable
fun roleLabel(role: Local.Role): String? =
    when (role) {
        Local.Role.ROLE_PERSONAL -> stringResource(R.string.pairing_role_personal)
        Local.Role.ROLE_FRIENDS -> stringResource(R.string.pairing_role_friends)
        else -> null
    }

/** Label of the network state of this device. */
@Composable
fun networkLabel(network: Local.NetworkState?): String =
    when {
        network == null || !network.online -> stringResource(R.string.network_offline)
        network.wifi -> stringResource(R.string.network_wifi)
        network.cellular -> stringResource(R.string.network_cellular)
        else -> stringResource(R.string.network_connected)
    }

/** Label of the clipboard pause in the form the notification uses. */
@Composable
fun pauseLabel(pause: Local.Pause?): String {
    if (pause == null || !pause.paused) {
        return stringResource(R.string.tile_pause_off)
    }
    if (pause.indefinite) {
        return stringResource(R.string.tile_pause_indefinite)
    }
    val format = DateFormat.getTimeFormat(LocalContext.current)
    return stringResource(R.string.tile_pause_until, format.format(Date(pause.untilUnixMs)))
}

/** Progress of an introduction through a trusted device in plain English. */
@Composable
fun mediatedStateLabel(state: Local.MediatedPairState): String =
    stringResource(
        when (state) {
            Local.MediatedPairState.MEDIATED_PAIR_STATE_READY -> R.string.mediated_state_ready
            Local.MediatedPairState.MEDIATED_PAIR_STATE_AWAITING_FINISH -> R.string.mediated_state_finishing
            Local.MediatedPairState.MEDIATED_PAIR_STATE_COMPLETED -> R.string.mediated_state_completed
            Local.MediatedPairState.MEDIATED_PAIR_STATE_CANCELED -> R.string.mediated_state_canceled
            else -> R.string.mediated_state_waiting
        },
    )
