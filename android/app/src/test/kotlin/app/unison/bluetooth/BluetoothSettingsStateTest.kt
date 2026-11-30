package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import unison.local.v1.Local

class BluetoothSettingsStateTest {
    @Test
    fun missingStateIsUnsupported() {
        val state = BluetoothSettingsState.of(null)

        assertFalse(state.supported)
        assertEquals(BluetoothPathState.UNSUPPORTED, state.path)
        assertFalse(state.switchEnabled)
        assertFalse(state.canTurnOn)
    }

    @Test
    fun unsupportedHardwareKeepsTheStoredValue() {
        val state =
            BluetoothSettingsState.of(
                bluetooth(supported = false, enabled = true),
            )

        assertEquals(BluetoothPathState.UNSUPPORTED, state.path)
        assertTrue("the stored value stays visible so it can be turned off", state.enabled)
        assertTrue(state.switchEnabled)
        assertFalse(state.canTurnOn)
    }

    @Test
    fun offSwitchHasNoProblemToReport() {
        val state =
            BluetoothSettingsState.of(
                bluetooth(enabled = false, permission = Local.BluetoothPermission.BLUETOOTH_PERMISSION_DENIED),
            )

        assertEquals(BluetoothPathState.OFF, state.path)
        assertFalse(state.asksPermission)
        assertTrue(state.canTurnOn)
    }

    @Test
    fun deniedPermissionAsksForIt() {
        val state =
            BluetoothSettingsState.of(
                bluetooth(enabled = true, permission = Local.BluetoothPermission.BLUETOOTH_PERMISSION_DENIED),
            )

        assertEquals(BluetoothPathState.PERMISSION, state.path)
        assertTrue(state.asksPermission)
    }

    @Test
    fun offAdapterOpensTheSystemSettings() {
        val state =
            BluetoothSettingsState.of(
                bluetooth(enabled = true, adapter = Local.BluetoothAdapter.BLUETOOTH_ADAPTER_OFF),
            )

        assertEquals(BluetoothPathState.ADAPTER_OFF, state.path)
        assertTrue(state.opensAdapterSettings)
    }

    @Test
    fun backendFailureKeepsItsDetail() {
        val state =
            BluetoothSettingsState.of(
                bluetooth(enabled = true, detail = "Bluetooth session failed"),
            )

        assertEquals(BluetoothPathState.BACKEND, state.path)
        assertEquals("Bluetooth session failed", state.detail)
    }

    @Test
    fun readyPathCarriesThePreferences() {
        val state =
            BluetoothSettingsState.of(
                bluetooth(enabled = true)
                    .toBuilder()
                    .setPreferText(false)
                    .build(),
            )

        assertEquals(BluetoothPathState.READY, state.path)
        assertTrue(state.enabled)
        assertFalse(state.preferText)
        assertEquals("", state.detail)
    }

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
