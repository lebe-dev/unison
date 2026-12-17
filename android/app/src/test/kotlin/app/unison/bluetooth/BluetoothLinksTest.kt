package app.unison.bluetooth

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BluetoothLinksTest {
    private class FakeLink(
        override val id: String,
    ) : GattLink {
        var closed = 0

        override fun send(
            seq: Long,
            data: ByteArray,
        ): Boolean = true

        override fun close() {
            closed++
        }
    }

    @Test
    fun linksAreFoundByTheirCoreId() {
        val links = BluetoothLinks()
        val link = FakeLink("link-1")
        links.attach(link)
        assertEquals(1, links.size)
        assertEquals(link, links.find("link-1"))
        links.detach("link-1")
        assertEquals(0, links.size)
        assertEquals(0, link.closed)
    }

    @Test
    fun closeAllClosesEveryLink() {
        val links = BluetoothLinks()
        val first = FakeLink("link-1")
        val second = FakeLink("link-2")
        links.attach(first)
        links.attach(second)
        links.closeAll()
        assertEquals(1, first.closed)
        assertEquals(1, second.closed)
        assertEquals(0, links.size)
    }

    @Test
    fun peerLabelsAreOpaqueAndDistinct() {
        val links = BluetoothLinks()
        val first = links.peerLabel()
        val second = links.peerLabel()
        assertEquals("ble-1", first)
        assertEquals("ble-2", second)
    }
}

class RateWindowTest {
    private var now = 0L

    @Test
    fun theWindowBoundsStartsInTime() {
        val window = RateWindow(spanMs = 1_000, limit = 2) { now }
        assertTrue(window.allow())
        assertTrue(window.allow())
        assertFalse(window.allow())
        now = 1_001
        assertTrue(window.allow())
    }

    @Test
    fun startsOlderThanTheSpanAreForgotten() {
        val window = RateWindow(spanMs = 100, limit = 1) { now }
        assertTrue(window.allow())
        now = 99
        assertFalse(window.allow())
        now = 100
        assertTrue(window.allow())
    }
}
