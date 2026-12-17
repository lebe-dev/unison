package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class BluetoothControlTest {
    @Test
    fun mtuReportRoundTrips() {
        assertEquals(512, BluetoothControl.reportedPayload(BluetoothControl.mtuReport(512)))
        assertEquals(20, BluetoothControl.reportedPayload(BluetoothControl.mtuReport(20)))
        assertEquals(247, BluetoothControl.reportedPayload(BluetoothControl.mtuReport(247)))
    }

    @Test
    fun mtuReportIsBigEndian() {
        val value = BluetoothControl.mtuReport(0x01F4)
        assertEquals(BluetoothControl.MTU_REPORT, value[0].toInt() and 0xFF)
        assertEquals(0x01, value[1].toInt() and 0xFF)
        assertEquals(0xF4, value[2].toInt() and 0xFF)
    }

    @Test
    fun reportedPayloadIsClamped() {
        assertEquals(BluetoothAtt.PAYLOAD_MIN, BluetoothControl.reportedPayload(BluetoothControl.mtuReport(1)))
        assertEquals(BluetoothAtt.PAYLOAD_MAX, BluetoothControl.reportedPayload(BluetoothControl.mtuReport(9000)))
    }

    @Test
    fun anotherControlMessageIsIgnored() {
        assertNull(BluetoothControl.reportedPayload(byteArrayOf(0x01, 0x00, 0x20)))
    }

    @Test
    fun wrongLengthIsIgnored() {
        assertNull(BluetoothControl.reportedPayload(byteArrayOf(0x04, 0x00)))
        assertNull(BluetoothControl.reportedPayload(byteArrayOf(0x04, 0x00, 0x20, 0x00)))
    }

    @Test
    fun payloadFollowsTheMtu() {
        assertEquals(20, BluetoothAtt.payloadOf(23))
        assertEquals(64, BluetoothAtt.payloadOf(67))
        assertEquals(512, BluetoothAtt.payloadOf(515))
        assertEquals(BluetoothAtt.PAYLOAD_MIN, BluetoothAtt.payloadOf(1))
        assertEquals(BluetoothAtt.PAYLOAD_MAX, BluetoothAtt.payloadOf(9000))
    }
}
