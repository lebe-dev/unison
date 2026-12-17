package app.unison.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import app.unison.R

/**
 * First run explanation with the switch that starts the core. Bluetooth is an
 * opt-in of this screen: it starts off, nothing is turned on without it, and the
 * nearby devices permission is asked only after the user turns it on.
 */
@Composable
fun OnboardingScreen(
    onEnable: () -> Unit,
    modifier: Modifier = Modifier,
    bluetoothAvailable: Boolean = false,
    bluetoothOptIn: Boolean = false,
    onBluetoothOptInChange: (Boolean) -> Unit = {},
) {
    Surface(
        modifier =
            modifier
                .fillMaxSize()
                .safeDrawingPadding(),
        color = MaterialTheme.colorScheme.background,
    ) {
        Column(
            modifier =
                Modifier
                    .fillMaxSize()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 24.dp, vertical = 32.dp),
            verticalArrangement = Arrangement.Center,
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            Text(
                text = stringResource(R.string.onboarding_title),
                style = MaterialTheme.typography.headlineMedium,
                textAlign = TextAlign.Center,
            )
            Text(
                text = stringResource(R.string.onboarding_body),
                style = MaterialTheme.typography.bodyLarge,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = 16.dp),
            )
            Spacer(modifier = Modifier.height(24.dp))
            Bullet(text = stringResource(R.string.onboarding_bullet_network))
            Bullet(text = stringResource(R.string.onboarding_bullet_background))
            Bullet(text = stringResource(R.string.onboarding_bullet_notifications))
            if (bluetoothAvailable) {
                Spacer(modifier = Modifier.height(16.dp))
                BluetoothOptIn(
                    checked = bluetoothOptIn,
                    onChange = onBluetoothOptInChange,
                )
            }
            Spacer(modifier = Modifier.height(32.dp))
            Button(
                onClick = onEnable,
                modifier = Modifier.fillMaxWidth(),
            ) {
                Text(text = stringResource(R.string.onboarding_action))
            }
        }
    }
}

/** Offer of the Bluetooth path on the first run, off until the user turns it on. */
@Composable
private fun BluetoothOptIn(
    checked: Boolean,
    onChange: (Boolean) -> Unit,
) {
    Row(
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = stringResource(R.string.onboarding_bluetooth),
                style = MaterialTheme.typography.bodyLarge,
            )
            Text(
                text = stringResource(R.string.onboarding_bluetooth_hint),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        Switch(
            checked = checked,
            onCheckedChange = onChange,
            modifier = Modifier.testTag(ONBOARDING_BLUETOOTH_TAG),
        )
    }
}

/** Tag of the switch that turns Bluetooth on during the first run. */
internal const val ONBOARDING_BLUETOOTH_TAG = "onboarding.bluetooth"

/** One statement of the explanation with a leading dot. */
@Composable
private fun Bullet(text: String) {
    Row(
        modifier =
            Modifier
                .fillMaxWidth()
                .padding(vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(
            modifier =
                Modifier
                    .size(6.dp)
                    .clip(CircleShape)
                    .background(MaterialTheme.colorScheme.primary),
        )
        Text(
            text = text,
            style = MaterialTheme.typography.bodyMedium,
            modifier = Modifier.padding(start = 12.dp),
        )
    }
}
