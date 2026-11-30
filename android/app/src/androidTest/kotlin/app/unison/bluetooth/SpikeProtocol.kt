package app.unison.bluetooth

import java.nio.ByteBuffer
import java.util.UUID

/** Rejected input of the fragment format or of a control message. */
class SpikeProtocolException(
    message: String,
) : Exception(message)

/** Logical packet channel of one link. */
enum class SpikeChannel(
    val wire: Int,
) {
    MAIN(1),
    PAIRING(2),
    ;

    companion object {
        fun fromWire(value: Int): SpikeChannel? = entries.firstOrNull { it.wire == value }
    }
}

/** Fragment flag bits. */
object SpikeFlags {
    const val FIRST = 1
    const val LAST = 2
    const val RESET = 4
    const val MASK = FIRST or LAST or RESET
}

/** One parsed fragment of a datagram. */
class SpikeFragment(
    val channel: SpikeChannel,
    val packetId: Int,
    val packetLen: Int,
    val number: Int,
    val flags: Int,
    val payload: ByteArray,
) {
    val first: Boolean get() = flags and SpikeFlags.FIRST != 0
    val last: Boolean get() = flags and SpikeFlags.LAST != 0
    val reset: Boolean get() = flags and SpikeFlags.RESET != 0
}

/** Control opcodes of the spike control characteristic. */
object SpikeControlOp {
    /** Central to peripheral handshake probe. */
    const val HELLO = 0x01

    /** Peripheral to central answer with the link limits. */
    const val HELLO_ACK = 0x81

    /** Central asks for a peripheral to central bulk transfer. */
    const val START_BULK = 0x02

    /** Peripheral reports its finished peripheral to central transfer. */
    const val BULK_DONE = 0x82

    /** Central reports its finished central to peripheral transfer. */
    const val BULK_DONE_UP = 0x03

    /** Central reports the ATT payload it negotiated for the link. */
    const val MTU_REPORT = 0x04
}

/** Field layout of the spike control characteristic, big endian. */
object SpikeControl {
    /** Hello answer: opcode, version, att payload bytes, max datagram, max in flight. */
    const val HELLO_ACK_BYTES = 1 + 1 + 2 + 2 + 1

    /** Bulk report: opcode, length, packets, elapsed ms, sha256. */
    const val BULK_REPORT_BYTES = 1 + 4 + 4 + 4 + 32

    /** Encodes the handshake probe. */
    fun hello(): ByteArray = byteArrayOf(SpikeControlOp.HELLO.toByte())

    /** Encodes the negotiated ATT payload report from the central. */
    fun mtuReport(attPayloadBytes: Int): ByteArray =
        ByteBuffer
            .allocate(1 + 2)
            .put(SpikeControlOp.MTU_REPORT.toByte())
            .putShort(attPayloadBytes.toShort())
            .array()

    /** Encodes the answer to the handshake probe. */
    fun helloAck(
        attPayloadBytes: Int,
        maxDatagramBytes: Int,
        maxInFlight: Int,
    ): ByteArray =
        ByteBuffer
            .allocate(HELLO_ACK_BYTES)
            .put(SpikeControlOp.HELLO_ACK.toByte())
            .put(SpikeProtocol.VERSION.toByte())
            .putShort(attPayloadBytes.toShort())
            .putShort(maxDatagramBytes.toShort())
            .put(maxInFlight.toByte())
            .array()

    /** Encodes the request of a peripheral to central bulk transfer. */
    fun startBulk(length: Int): ByteArray =
        ByteBuffer
            .allocate(1 + 4)
            .put(SpikeControlOp.START_BULK.toByte())
            .putInt(length)
            .array()

    /** Encodes the report of a finished bulk transfer. */
    fun bulkReport(
        opcode: Int,
        length: Int,
        packets: Int,
        elapsedMs: Long,
        sha256: ByteArray,
    ): ByteArray {
        require(sha256.size == 32) { "sha256 must be 32 bytes" }
        return ByteBuffer
            .allocate(BULK_REPORT_BYTES)
            .put(opcode.toByte())
            .putInt(length)
            .putInt(packets)
            .putInt(elapsedMs.coerceAtMost(Int.MAX_VALUE.toLong()).toInt())
            .put(sha256)
            .array()
    }
}

/** A decoded bulk transfer report. */
class SpikeBulkReport(
    val opcode: Int,
    val length: Int,
    val packets: Int,
    val elapsedMs: Long,
    val sha256: ByteArray,
)

/** Wire layout of the Bluetooth spike, shared with the other platforms. */
object SpikeProtocol {
    /** Fragment format version. */
    const val VERSION = 1

    /** Header of every fragment. */
    const val HEADER_SIZE = 11

    /** Largest datagram a link carries. */
    const val MAX_DATAGRAM_BYTES = 1452

    /** Largest fragment batch of one datagram, headers included. */
    const val MAX_FRAGMENT_BATCH_BYTES = 3234

    /** Number of datagrams that may be incomplete at once on one link. */
    const val MAX_IN_FLIGHT_DATAGRAMS = 8

    /** Payload memory of the incomplete datagrams of one link. */
    const val REASSEMBLY_BYTES = 64 * 1024

    /** Incomplete datagram timeout. */
    const val REASSEMBLY_TIMEOUT_MS = 10_000L

    /** Smallest ATT payload the format works with. */
    const val MIN_ATT_PAYLOAD = 20

    /** Largest ATT payload of the matrix. */
    const val MAX_ATT_PAYLOAD = 512

    /** ATT MTU that carries the smallest payload of the matrix. */
    const val MIN_ATT_MTU = MIN_ATT_PAYLOAD + 3

    /** ATT payload sizes of the matrix, in bytes. */
    val ATT_PAYLOAD_MATRIX = intArrayOf(20, 64, 182, 244, 512)

    /** Datagram size of the benchmark, equal to the QUIC initial packet. */
    const val BENCHMARK_DATAGRAM_BYTES = 1200

    /** Payload of the benchmark. */
    const val BENCHMARK_BYTES = 1 shl 20

    /** Payload of each peer of the two peer scenario. */
    const val TWO_PEER_BYTES = 256 shl 10

    /** Reports the ATT payload carried by an ATT MTU. */
    fun attPayload(attMtu: Int): Int = attMtu - 3

    /** Reports the ATT MTU that carries an ATT payload. */
    fun attMtu(attPayload: Int): Int = attPayload + 3

    /**
     * Provisional service and characteristic UUIDs of the spike.
     *
     * The advertisement carries only the service UUID. The four
     * characteristics follow the product layout: metadata, uplink, downlink and
     * control.
     */
    private const val UUID_PREFIX = "7a1c9e00-2b4f-4a6d-9e51-8c3d2f6b0a"

    val SERVICE: UUID = UUID.fromString(UUID_PREFIX + "01")
    val METADATA: UUID = UUID.fromString(UUID_PREFIX + "02")
    val UPLINK: UUID = UUID.fromString(UUID_PREFIX + "03")
    val DOWNLINK: UUID = UUID.fromString(UUID_PREFIX + "04")
    val CONTROL: UUID = UUID.fromString(UUID_PREFIX + "05")

    /** Client characteristic configuration descriptor. */
    val CCCD: UUID = UUID.fromString("00002902-0000-1000-8000-00805f9b34fb")

    /** Encodes the metadata value: version, flags, payload, datagram and limits. */
    fun metadata(flags: Int): ByteArray =
        ByteBuffer
            .allocate(8)
            .put(VERSION.toByte())
            .put(flags.toByte())
            .putShort(MIN_ATT_PAYLOAD.toShort())
            .putShort(MAX_DATAGRAM_BYTES.toShort())
            .put(MAX_IN_FLIGHT_DATAGRAMS.toByte())
            .put((REASSEMBLY_TIMEOUT_MS / 1000).toByte())
            .array()

    /** Cuts a datagram into fragments of at most [mtu] bytes. */
    fun split(
        datagram: ByteArray,
        channel: SpikeChannel,
        packetId: Int,
        mtu: Int,
    ): List<ByteArray> {
        checkMtu(mtu)
        require(datagram.isNotEmpty()) { "empty datagram" }
        require(datagram.size <= MAX_DATAGRAM_BYTES) { "datagram of ${datagram.size} bytes" }

        val payloadLen = mtu - HEADER_SIZE
        val count = (datagram.size + payloadLen - 1) / payloadLen
        val fragments = ArrayList<ByteArray>(count)
        var offset = 0
        var number = 0
        while (offset < datagram.size) {
            val size = minOf(datagram.size - offset, payloadLen)
            val fragment = ByteArray(HEADER_SIZE + size)
            fragment[0] = VERSION.toByte()
            fragment[1] = channel.wire.toByte()
            putInt(fragment, 2, packetId)
            if (number == 0) {
                putShort(fragment, 6, datagram.size)
            }
            putShort(fragment, 8, number)
            var flags = 0
            if (number == 0) {
                flags = flags or SpikeFlags.FIRST
            }
            if (offset + size == datagram.size) {
                flags = flags or SpikeFlags.LAST
            }
            fragment[10] = flags.toByte()
            System.arraycopy(datagram, offset, fragment, HEADER_SIZE, size)
            fragments.add(fragment)
            offset += size
            number++
        }
        return fragments
    }

    /** Reads one fragment of at most [mtu] bytes. */
    fun parse(
        raw: ByteArray,
        mtu: Int,
    ): SpikeFragment {
        checkMtu(mtu)
        if (raw.size > mtu) {
            throw SpikeProtocolException("fragment of ${raw.size} bytes above $mtu")
        }
        if (raw.size < HEADER_SIZE) {
            throw SpikeProtocolException("fragment of ${raw.size} bytes")
        }
        if (raw[0].toInt() and 0xFF != VERSION) {
            throw SpikeProtocolException("unsupported fragment version ${raw[0]}")
        }
        val channel =
            SpikeChannel.fromWire(raw[1].toInt() and 0xFF)
                ?: throw SpikeProtocolException("unknown channel ${raw[1]}")
        val fragment =
            SpikeFragment(
                channel = channel,
                packetId = getInt(raw, 2),
                packetLen = getShort(raw, 6),
                number = getShort(raw, 8),
                flags = raw[10].toInt() and 0xFF,
                payload = raw.copyOfRange(HEADER_SIZE, raw.size),
            )
        if (fragment.flags and SpikeFlags.MASK.inv() != 0) {
            throw SpikeProtocolException("fragment flags 0x%02x".format(fragment.flags))
        }
        when {
            fragment.first && fragment.number != 0 ->
                throw SpikeProtocolException("first fragment has number ${fragment.number}")
            !fragment.first && fragment.number == 0 ->
                throw SpikeProtocolException("fragment 0 without the first flag")
            fragment.first && (fragment.packetLen < 1 || fragment.packetLen > MAX_DATAGRAM_BYTES) ->
                throw SpikeProtocolException("datagram length ${fragment.packetLen}")
            !fragment.first && fragment.packetLen != 0 ->
                throw SpikeProtocolException("datagram length in a later fragment")
            fragment.payload.isEmpty() ->
                throw SpikeProtocolException("fragment without payload")
        }
        return fragment
    }

    /** Decodes a bulk transfer report. */
    fun bulkReport(raw: ByteArray): SpikeBulkReport {
        if (raw.size != SpikeControl.BULK_REPORT_BYTES) {
            throw SpikeProtocolException("bulk report of ${raw.size} bytes")
        }
        val buffer = ByteBuffer.wrap(raw)
        val opcode = buffer.get().toInt() and 0xFF
        val length = buffer.int
        val packets = buffer.int
        val elapsed = buffer.int.toLong()
        val sha256 = ByteArray(32).also { buffer.get(it) }
        return SpikeBulkReport(opcode, length, packets, elapsed, sha256)
    }

    private fun checkMtu(mtu: Int) {
        if (mtu < MIN_ATT_PAYLOAD || mtu > MAX_ATT_PAYLOAD) {
            throw SpikeProtocolException("unsupported mtu $mtu")
        }
    }

    private fun putShort(
        target: ByteArray,
        offset: Int,
        value: Int,
    ) {
        target[offset] = (value ushr 8).toByte()
        target[offset + 1] = value.toByte()
    }

    private fun putInt(
        target: ByteArray,
        offset: Int,
        value: Int,
    ) {
        target[offset] = (value ushr 24).toByte()
        target[offset + 1] = (value ushr 16).toByte()
        target[offset + 2] = (value ushr 8).toByte()
        target[offset + 3] = value.toByte()
    }

    private fun getShort(
        source: ByteArray,
        offset: Int,
    ): Int = ((source[offset].toInt() and 0xFF) shl 8) or (source[offset + 1].toInt() and 0xFF)

    private fun getInt(
        source: ByteArray,
        offset: Int,
    ): Int =
        ((source[offset].toInt() and 0xFF) shl 24) or
            ((source[offset + 1].toInt() and 0xFF) shl 16) or
            ((source[offset + 2].toInt() and 0xFF) shl 8) or
            (source[offset + 3].toInt() and 0xFF)
}
