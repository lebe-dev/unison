package app.unison.ui.screens

import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.junit4.v2.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import app.unison.R
import app.unison.testString
import app.unison.ui.theme.UnisonTheme
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class OnboardingScreenTest {
    @get:Rule
    val compose = createComposeRule()

    @Test
    fun switchStartsTheCore() {
        var enabled = false
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                OnboardingScreen(onEnable = { enabled = true })
            }
        }

        compose.onNodeWithText(testString(R.string.onboarding_title)).assertIsDisplayed()
        compose.onNodeWithText(testString(R.string.onboarding_action)).performClick()

        assertTrue(enabled)
    }

    @Test
    fun bluetoothIsAnOptInThatStartsOff() {
        var optIn by mutableStateOf(false)
        var enabled = false
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                OnboardingScreen(
                    onEnable = { enabled = true },
                    bluetoothAvailable = true,
                    bluetoothOptIn = optIn,
                    onBluetoothOptInChange = { optIn = it },
                )
            }
        }

        compose.onNodeWithText(testString(R.string.onboarding_bluetooth)).assertIsDisplayed()
        compose.onNodeWithTag(ONBOARDING_BLUETOOTH_TAG).assertIsOff()
        assertFalse(optIn)

        compose.onNodeWithText(testString(R.string.onboarding_action)).performClick()
        assertFalse("the core starts without the Bluetooth opt-in", optIn)
        assertTrue(enabled)

        compose.onNodeWithTag(ONBOARDING_BLUETOOTH_TAG).performClick()
        assertTrue(optIn)
        compose.onNodeWithTag(ONBOARDING_BLUETOOTH_TAG).assertIsOn()
    }

    @Test
    fun bluetoothOptInIsHiddenWithoutTheHardware() {
        compose.setContent {
            UnisonTheme(dynamicColor = false) {
                OnboardingScreen(onEnable = {})
            }
        }

        compose.onNodeWithTag(ONBOARDING_BLUETOOTH_TAG).assertDoesNotExist()
        compose.onNodeWithText(testString(R.string.onboarding_bluetooth)).assertDoesNotExist()
    }
}
