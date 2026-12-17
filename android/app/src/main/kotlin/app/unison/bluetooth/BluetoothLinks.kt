package app.unison.bluetooth

import java.util.ArrayDeque

private const val NANOS_PER_MILLI = 1_000_000L

internal fun monotonicMillis(): Long = System.nanoTime() / NANOS_PER_MILLI

/** Error of one platform operation, in the vocabulary of the bridge. */
enum class BluetoothFailure { UNSPECIFIED, UNSUPPORTED, PERMISSION, ADAPTER_OFF, BUSY, LINK_LOST, TIMEOUT, FAILED }

/**
 * Ordered sender with a credit window.
 *
 * The platform confirms fragments in the order they were sent, so a completion
 * always belongs to the oldest fragment in flight. Every submitted fragment is
 * completed exactly once: by [onSent], by a failed send or by [failAll]. A
 * duplicate or late confirmation finds no fragment and is ignored.
 */
class SendPump(
    private val window: Int,
    private val capacity: Int,
    private val sender: (ByteArray) -> Boolean,
    private val complete: (seq: Long, ok: Boolean) -> Unit,
    private val maxAttempts: Int = 1,
    private val scheduleRetry: ((Runnable) -> Unit)? = null,
) {
    private class Pending(
        val seq: Long,
        val data: ByteArray,
        var attempts: Int = 0,
    )

    private val pending = ArrayDeque<Pending>()
    private val inflight = ArrayDeque<Long>()
    private var failed = false
    private var retrying = false

    private val retryTask =
        Runnable {
            retrying = false
            pump()
        }

    /** Queues one fragment. False means the queue is full and the fragment was not taken. */
    fun submit(
        seq: Long,
        data: ByteArray,
    ): Boolean {
        if (failed || pending.size + inflight.size >= capacity) {
            return false
        }
        pending.addLast(Pending(seq, data))
        pump()
        return true
    }

    /** Completes the oldest fragment in flight. */
    fun onSent(ok: Boolean) {
        if (inflight.isEmpty()) {
            return
        }
        val seq = inflight.removeFirst()
        complete(seq, ok)
        if (ok) {
            pump()
        } else {
            failRest()
        }
    }

    /** Completes every fragment the pump still holds. */
    fun failAll() {
        failRest()
    }

    private fun pump() {
        if (retrying) {
            return
        }
        while (!failed && inflight.size < window && pending.isNotEmpty()) {
            val next = pending.first()
            if (sender(next.data)) {
                pending.removeFirst()
                inflight.addLast(next.seq)
                continue
            }
            next.attempts++
            val retry = scheduleRetry
            if (retry != null && next.attempts < maxAttempts) {
                retrying = true
                retry(retryTask)
                return
            }
            pending.removeFirst()
            complete(next.seq, false)
            failRest()
            return
        }
    }

    private fun failRest() {
        failed = true
        retrying = false
        while (inflight.isNotEmpty()) {
            complete(inflight.removeFirst(), false)
        }
        while (pending.isNotEmpty()) {
            complete(pending.removeFirst().seq, false)
        }
    }
}

/** Sliding window that limits how often an action starts. */
class RateWindow(
    private val spanMs: Long,
    private val limit: Int,
    private val now: () -> Long = ::monotonicMillis,
) {
    private val starts = ArrayDeque<Long>()

    /** Takes one slot when the window is free. */
    fun allow(): Boolean {
        val current = now()
        while (starts.isNotEmpty() && current - starts.first() >= spanMs) {
            starts.removeFirst()
        }
        if (starts.size >= limit) {
            return false
        }
        starts.addLast(current)
        return true
    }
}

/**
 * Candidate IDs of the peers found in this process. The ID stands for one
 * target for a limited time; the target itself never leaves the backend.
 */
class CandidateRegistry<T>(
    private val capacity: Int = 32,
    private val ttlMs: Long = 600_000L,
    private val now: () -> Long = ::monotonicMillis,
) {
    private class Entry<T>(
        val key: String,
        val id: String,
        val target: T,
        val createdAt: Long,
    )

    private val byKey = LinkedHashMap<String, Entry<T>>()
    private val byId = HashMap<String, Entry<T>>()
    private var next = 0

    /** ID of a live candidate of the key, or null when it expired. */
    fun idFor(key: String): String? {
        val entry = byKey[key] ?: return null
        if (now() - entry.createdAt < ttlMs) {
            return entry.id
        }
        byKey.remove(key)
        byId.remove(entry.id)
        return null
    }

    /** Stores a target under its key and returns the stable ID of the key. */
    fun put(
        key: String,
        target: T,
    ): String {
        idFor(key)?.let { id ->
            // A repeated find refreshes the target without changing the ID.
            byKey[key] = Entry(key, id, target, now())
            byId[id] = byKey.getValue(key)
            return id
        }
        next++
        val entry = Entry(key, "candidate-$next", target, now())
        byKey[key] = entry
        byId[entry.id] = entry
        evict()
        return entry.id
    }

    /** Target of a live candidate ID, or null when it expired. */
    fun find(id: String): T? {
        val entry = byId[id] ?: return null
        if (now() - entry.createdAt < ttlMs) {
            return entry.target
        }
        byId.remove(id)
        byKey.remove(entry.key)
        return null
    }

    /** Drops every candidate. */
    fun clear() {
        byKey.clear()
        byId.clear()
    }

    private fun evict() {
        while (byKey.size > capacity) {
            val oldest = byKey.entries.firstOrNull() ?: return
            byKey.remove(oldest.key)
            byId.remove(oldest.value.id)
        }
    }
}

/** One GATT link that moves fragments for a core link. */
interface GattLink {
    val id: String

    /** Queues one fragment. False means the link is busy. */
    fun send(
        seq: Long,
        data: ByteArray,
    ): Boolean

    /** Releases the platform link. */
    fun close()
}

/** Live links of the radio session. All calls run on the Bluetooth thread. */
class BluetoothLinks {
    private val links = LinkedHashMap<String, GattLink>()
    private var peers = 0

    val size: Int get() = links.size

    /** Registers a link under its core ID. */
    fun attach(link: GattLink) {
        val previous = links.remove(link.id)
        if (previous !== link) {
            previous?.close()
        }
        links[link.id] = link
    }

    /** Removes a link without closing it. */
    fun detach(id: String) {
        links.remove(id)
    }

    /** Link of a core ID, or null. */
    fun find(id: String): GattLink? = links[id]

    /** Closes and forgets every link. */
    fun closeAll() {
        val open = links.values.toList()
        links.clear()
        for (link in open) {
            link.close()
        }
    }

    /** Label of one incoming peer for logs and the redacted link address. */
    fun peerLabel(): String {
        peers++
        return "ble-$peers"
    }
}
