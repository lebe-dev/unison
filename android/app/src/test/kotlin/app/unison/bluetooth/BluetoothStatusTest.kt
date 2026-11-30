package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BluetoothStatusTest {
    @Test
    fun aWorkingAdapterHasNoDetail() {
        val status =
            BluetoothStatus.of(
                bluetooth = true,
                advertising = true,
                permission = BluetoothPermissionState.GRANTED,
                adapter = AdapterState.ON,
            )
        assertTrue(status.supported)
        assertEquals("", status.detail)
    }

    @Test
    fun aDeviceWithoutLowEnergyIsUnsupported() {
        val status = BluetoothStatus.of(false, false, BluetoothPermissionState.GRANTED, AdapterState.UNKNOWN)
        assertFalse(status.supported)
        assertTrue(status.detail.contains("not supported"))
    }

    @Test
    fun aDeviceWithoutAdvertisingIsUnsupported() {
        val status = BluetoothStatus.of(true, false, BluetoothPermissionState.GRANTED, AdapterState.ON)
        assertFalse(status.supported)
        assertTrue(status.detail.contains("advertising"))
    }

    @Test
    fun aMissingPermissionIsTheReasonBeforeTheAdapter() {
        val status = BluetoothStatus.of(true, true, BluetoothPermissionState.DENIED, AdapterState.OFF)
        assertTrue(status.supported)
        assertEquals("Bluetooth permission is not granted", status.detail)
    }

    @Test
    fun anAdapterThatIsOffIsReported() {
        val status = BluetoothStatus.of(true, true, BluetoothPermissionState.GRANTED, AdapterState.OFF)
        assertTrue(status.supported)
        assertEquals("Bluetooth is turned off", status.detail)
    }

    @Test
    fun anUnknownAdapterIsNotReportedAsSupportedWork() {
        val status = BluetoothStatus.of(true, true, BluetoothPermissionState.GRANTED, AdapterState.UNKNOWN)
        assertTrue(status.supported)
        assertEquals("", status.detail)
        assertEquals(AdapterState.UNKNOWN, status.adapter)
    }
}
