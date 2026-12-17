package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Test

class BluetoothPromptTest {
    @Test
    fun grantedPermissionNeedsNoAction() {
        assertEquals(
            BluetoothPermissionAction.NONE,
            BluetoothPrompt.action(granted = true, rationale = true, asked = true),
        )
    }

    @Test
    fun firstRequestAsksTheSystem() {
        assertEquals(
            BluetoothPermissionAction.REQUEST,
            BluetoothPrompt.action(granted = false, rationale = false, asked = false),
        )
    }

    @Test
    fun denialWithRationaleAsksAgain() {
        assertEquals(
            BluetoothPermissionAction.REQUEST,
            BluetoothPrompt.action(granted = false, rationale = true, asked = true),
        )
    }

    @Test
    fun denialWithoutRationaleOpensTheAppSettings() {
        assertEquals(
            BluetoothPermissionAction.APP_SETTINGS,
            BluetoothPrompt.action(granted = false, rationale = false, asked = true),
        )
    }
}
