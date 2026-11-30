package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class SendPumpTest {
    private val sent = mutableListOf<ByteArray>()
    private val results = mutableListOf<Pair<Long, Boolean>>()
    private var accepts = true

    private fun pump(
        window: Int = 2,
        capacity: Int = 8,
    ): SendPump =
        SendPump(
            window = window,
            capacity = capacity,
            sender = {
                sent.add(it)
                accepts
            },
            complete = { seq, ok -> results.add(seq to ok) },
        )

    private fun fragment(value: Byte): ByteArray = byteArrayOf(value)

    @Test
    fun windowBoundsTheFragmentsInFlight() {
        val pump = pump(window = 2)
        assertTrue(pump.submit(1, fragment(1)))
        assertTrue(pump.submit(2, fragment(2)))
        assertTrue(pump.submit(3, fragment(3)))
        assertEquals(2, sent.size)

        pump.onSent(true)
        assertEquals(3, sent.size)
        assertEquals(listOf(1L to true), results)
    }

    @Test
    fun completionsFollowTheFragmentOrder() {
        val pump = pump(window = 2)
        pump.submit(10, fragment(1))
        pump.submit(11, fragment(2))
        pump.onSent(true)
        pump.onSent(true)
        assertEquals(listOf(10L to true, 11L to true), results)
    }

    @Test
    fun fullQueueIsRefusedWithoutTakingTheFragment() {
        val pump = pump(window = 1, capacity = 2)
        assertTrue(pump.submit(1, fragment(1)))
        assertTrue(pump.submit(2, fragment(2)))
        assertFalse(pump.submit(3, fragment(3)))
        assertEquals(1, sent.size)
    }

    @Test
    fun aFailedSendEndsTheLinkAndCompletesTheFragmentOnce() {
        accepts = false
        val pump = pump(window = 2)
        assertTrue(pump.submit(1, fragment(1)))
        assertFalse(pump.submit(2, fragment(2)))
        assertEquals(listOf(1L to false), results)
        pump.onSent(true)
        assertEquals(1, results.size)
    }

    @Test
    fun duplicateCompletionIsIgnored() {
        val pump = pump(window = 2)
        pump.submit(1, fragment(1))
        pump.onSent(true)
        pump.onSent(true)
        assertEquals(listOf(1L to true), results)
    }

    @Test
    fun failAllCompletesTheFragmentsAndIgnoresLaterCallbacks() {
        val pump = pump(window = 2)
        pump.submit(1, fragment(1))
        pump.submit(2, fragment(2))
        pump.failAll()
        assertEquals(listOf(1L to false, 2L to false), results)
        pump.onSent(true)
        assertFalse(pump.submit(3, fragment(3)))
        assertEquals(2, results.size)
    }
}
