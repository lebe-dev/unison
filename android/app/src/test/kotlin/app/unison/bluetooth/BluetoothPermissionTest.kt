package app.unison.bluetooth

import android.Manifest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BluetoothPermissionTest {
    private class FakePermissions(
        vararg granted: String,
    ) : PermissionSource {
        private val granted = granted.toSet()

        override fun granted(permission: String): Boolean = permission in granted
    }

    @Test
    fun android12AndLaterNeedTheNearbyTrio() {
        val permission = BluetoothPermission(31, FakePermissions())
        assertEquals(
            listOf(
                Manifest.permission.BLUETOOTH_SCAN,
                Manifest.permission.BLUETOOTH_ADVERTISE,
                Manifest.permission.BLUETOOTH_CONNECT,
            ),
            permission.required(),
        )
        assertEquals(3, permission.missing().size)
        assertEquals(BluetoothPermissionState.DENIED, permission.state())
    }

    @Test
    fun android17KeepsTheNearbyTrio() {
        val permission = BluetoothPermission(37, FakePermissions())
        assertEquals(3, permission.required().size)
        assertFalse(permission.required().contains(Manifest.permission.ACCESS_FINE_LOCATION))
    }

    @Test
    fun olderVersionsScanWithLocation() {
        val permission = BluetoothPermission(30, FakePermissions())
        assertEquals(listOf(Manifest.permission.ACCESS_FINE_LOCATION), permission.required())
        assertEquals(listOf(Manifest.permission.ACCESS_FINE_LOCATION), permission.missing())
        assertEquals(BluetoothPermissionState.DENIED, permission.state())
    }

    @Test
    fun grantedNeedsEveryRequiredPermission() {
        val partial =
            BluetoothPermission(
                31,
                FakePermissions(Manifest.permission.BLUETOOTH_SCAN, Manifest.permission.BLUETOOTH_ADVERTISE),
            )
        assertEquals(listOf(Manifest.permission.BLUETOOTH_CONNECT), partial.missing())
        assertEquals(BluetoothPermissionState.DENIED, partial.state())

        val complete =
            BluetoothPermission(
                31,
                FakePermissions(
                    Manifest.permission.BLUETOOTH_SCAN,
                    Manifest.permission.BLUETOOTH_ADVERTISE,
                    Manifest.permission.BLUETOOTH_CONNECT,
                ),
            )
        assertTrue(complete.missing().isEmpty())
        assertEquals(BluetoothPermissionState.GRANTED, complete.state())
    }

    @Test
    fun locationGrantsTheLegacyScan() {
        val permission = BluetoothPermission(29, FakePermissions(Manifest.permission.ACCESS_FINE_LOCATION))
        assertEquals(BluetoothPermissionState.GRANTED, permission.state())
    }
}
