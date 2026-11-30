package app.unison.bluetooth

import java.nio.ByteBuffer
import java.util.UUID

/** GATT service and characteristics of the Bluetooth bearer. */
object BluetoothUuids {
    val SERVICE: UUID = UUID.fromString("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a01")
    val METADATA: UUID = UUID.fromString("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a02")
    val UPLINK: UUID = UUID.fromString("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a03")
    val DOWNLINK: UUID = UUID.fromString("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a04")
    val CONTROL: UUID = UUID.fromString("7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a05")

    /** Client characteristic configuration descriptor of the notify and indicate characteristics. */
    val CCCD: UUID = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb")
}

/** ATT payload limits of the fragment path. */
object BluetoothAtt {
    /** Bytes of the ATT header that reduce the negotiated MTU to the fragment payload. */
    const val HEADER_BYTES = 3

    /** Smallest payload the backend accepts, the protocol minimum. */
    const val PAYLOAD_MIN = 20

    /** Largest payload of one fragment, the protocol maximum. */
    const val PAYLOAD_MAX = 512

    /** Payload used before the MTU of a link is known. */
    const val DEFAULT_PAYLOAD = 20

    /** MTU the central asks for to reach the largest payload. */
    const val REQUEST_MTU = 515

    /** Largest metadata record the characteristic carries. */
    const val MAX_METADATA = 256

    /** Fragment payload of a negotiated MTU, clamped to the protocol limits. */
    fun payloadOf(mtu: Int): Int = (mtu - HEADER_BYTES).coerceIn(PAYLOAD_MIN, PAYLOAD_MAX)

    /** Clamps a payload reported by the peer. */
    fun clampPayload(payload: Int): Int = payload.coerceIn(PAYLOAD_MIN, PAYLOAD_MAX)
}

/** Control messages of the link, big endian. */
object BluetoothControl {
    /** The central reports the ATT payload it negotiated for the link. */
    const val MTU_REPORT = 0x04

    private const val MTU_REPORT_BYTES = 3
    private const val BYTE_MASK = 0xFF
    private const val BYTE_BITS = 8
    private const val PAYLOAD_MASK = 0xFFFF

    /** Encodes the ATT payload report of the central. */
    fun mtuReport(payload: Int): ByteArray =
        ByteBuffer
            .allocate(MTU_REPORT_BYTES)
            .put(MTU_REPORT.toByte())
            .putShort(BluetoothAtt.clampPayload(payload).toShort())
            .array()

    /** Reads the ATT payload of an MTU report, or null for another message. */
    fun reportedPayload(value: ByteArray): Int? {
        if (value.size != MTU_REPORT_BYTES || value[0].toInt() and BYTE_MASK != MTU_REPORT) {
            return null
        }
        val payload = (((value[1].toInt() and BYTE_MASK) shl BYTE_BITS) or (value[2].toInt() and BYTE_MASK)) and PAYLOAD_MASK
        return payload.takeIf { it in BluetoothAtt.PAYLOAD_MIN..BluetoothAtt.PAYLOAD_MAX }
    }
}
