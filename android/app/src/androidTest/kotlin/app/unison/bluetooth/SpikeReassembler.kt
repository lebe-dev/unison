package app.unison.bluetooth

/** Counters of a reassembler. */
class SpikeReassemblyStats {
    /** Datagrams that are incomplete now. */
    var inFlight: Int = 0

    /** Payload memory of the incomplete datagrams now. */
    var bytes: Int = 0

    /** Largest payload memory of incomplete datagrams. */
    var peakBytes: Int = 0

    /** Reassembled datagrams. */
    var datagrams: Int = 0

    /** Fragments of a datagram that arrived twice. */
    var duplicates: Int = 0

    /** Datagrams dropped for a newer one. */
    var evicted: Int = 0

    /** Datagrams dropped by the timeout. */
    var expired: Int = 0

    /** Fragments without a first fragment. */
    var orphans: Int = 0

    /** Partial datagrams dropped by a reset flag. */
    var resets: Int = 0
}

/**
 * Collects fragments into datagrams under fixed limits.
 *
 * An incomplete datagram that would exceed the limits is evicted oldest first,
 * because the sender retransmits it; a fragment that disagrees with its
 * datagram is a protocol error.
 */
class SpikeReassembler(
    private val mtu: Int,
    private val maxDatagrams: Int = SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS,
    private val maxBytes: Int = SpikeProtocol.REASSEMBLY_BYTES,
    private val timeoutMs: Long = SpikeProtocol.REASSEMBLY_TIMEOUT_MS,
    private val now: () -> Long = System::currentTimeMillis,
) {
    private class Entry(
        val channel: SpikeChannel,
        val packetLen: Int,
        val total: Int,
        val maxPayload: Int,
        val started: Long,
    ) {
        val fragments = arrayOfNulls<ByteArray>(total)
        var received: Int = 0

        fun payloadLen(number: Int): Int = if (number < total - 1) maxPayload else packetLen - (total - 1) * maxPayload
    }

    private val entries = LinkedHashMap<Int, Entry>()
    private var bytes = 0
    private val stats = SpikeReassemblyStats()

    init {
        require(mtu >= SpikeProtocol.MIN_ATT_PAYLOAD && mtu <= SpikeProtocol.MAX_ATT_PAYLOAD) {
            "unsupported mtu $mtu"
        }
    }

    /**
     * Adds one fragment and returns the datagram when it completes it.
     *
     * Throws [SpikeProtocolException] when the fragment disagrees with its
     * datagram or the limits.
     */
    fun push(fragment: SpikeFragment): ByteArray? {
        expire()
        if (fragment.reset) {
            entries.remove(fragment.packetId)?.let {
                bytes -= it.packetLen
                stats.resets++
            }
            return null
        }
        if (fragment.first) {
            val existing = entries[fragment.packetId]
            if (existing != null) {
                if (existing.channel != fragment.channel) {
                    throw SpikeProtocolException(
                        "channel ${fragment.channel.wire} of ${existing.channel.wire}",
                    )
                }
                if (existing.packetLen != fragment.packetLen) {
                    throw SpikeProtocolException(
                        "datagram length ${fragment.packetLen} of ${existing.packetLen}",
                    )
                }
                stats.duplicates++
                return null
            }
            if (fragment.packetLen > maxBytes) {
                throw SpikeProtocolException("datagram of ${fragment.packetLen} bytes")
            }
            makeRoom(fragment.packetLen)
            val payloadLen = payloadLen()
            val total = (fragment.packetLen + payloadLen - 1) / payloadLen
            entries[fragment.packetId] =
                Entry(fragment.channel, fragment.packetLen, total, payloadLen, now())
            bytes += fragment.packetLen
            stats.peakBytes = maxOf(stats.peakBytes, bytes)
        }
        val entry = entries[fragment.packetId]
        if (entry == null) {
            stats.orphans++
            return null
        }
        if (entry.channel != fragment.channel) {
            throw SpikeProtocolException("channel ${fragment.channel.wire} of ${entry.channel.wire}")
        }
        if (fragment.number >= entry.total) {
            throw SpikeProtocolException("fragment ${fragment.number} of ${entry.total}")
        }
        if (entry.fragments[fragment.number] != null) {
            stats.duplicates++
            return null
        }
        val want = entry.payloadLen(fragment.number)
        if (fragment.payload.size != want) {
            throw SpikeProtocolException(
                "fragment ${fragment.number} has ${fragment.payload.size} bytes, want $want",
            )
        }
        if (fragment.last != (fragment.number == entry.total - 1)) {
            throw SpikeProtocolException("last flag of fragment ${fragment.number}")
        }
        entry.fragments[fragment.number] = fragment.payload
        entry.received++
        if (entry.received < entry.total) {
            return null
        }
        val datagram = ByteArray(entry.packetLen)
        var offset = 0
        for (part in entry.fragments) {
            val chunk = part ?: throw SpikeProtocolException("missing fragment of ${fragment.packetId}")
            System.arraycopy(chunk, 0, datagram, offset, chunk.size)
            offset += chunk.size
        }
        entries.remove(fragment.packetId)
        bytes -= entry.packetLen
        stats.datagrams++
        return datagram
    }

    /** Returns a snapshot of the counters. */
    fun snapshot(): SpikeReassemblyStats {
        val copy = SpikeReassemblyStats()
        copy.inFlight = entries.size
        copy.bytes = bytes
        copy.peakBytes = stats.peakBytes
        copy.datagrams = stats.datagrams
        copy.duplicates = stats.duplicates
        copy.evicted = stats.evicted
        copy.expired = stats.expired
        copy.orphans = stats.orphans
        copy.resets = stats.resets
        return copy
    }

    /** Drops every incomplete datagram. */
    fun reset() {
        entries.clear()
        bytes = 0
    }

    /** Drops the datagrams that stayed incomplete for longer than the timeout. */
    fun expire(now: Long = this.now()): Int {
        var dropped = 0
        val iterator = entries.values.iterator()
        while (iterator.hasNext()) {
            val entry = iterator.next()
            if (now - entry.started < timeoutMs) {
                continue
            }
            iterator.remove()
            bytes -= entry.packetLen
            stats.expired++
            dropped++
        }
        return dropped
    }

    private fun payloadLen(): Int = mtu - SpikeProtocol.HEADER_SIZE

    private fun makeRoom(size: Int) {
        while (entries.size >= maxDatagrams || bytes + size > maxBytes) {
            val oldest = entries.entries.firstOrNull() ?: break
            entries.remove(oldest.key)
            bytes -= oldest.value.packetLen
            stats.evicted++
        }
        if (bytes + size > maxBytes) {
            throw SpikeProtocolException("no room for $size bytes")
        }
    }
}
