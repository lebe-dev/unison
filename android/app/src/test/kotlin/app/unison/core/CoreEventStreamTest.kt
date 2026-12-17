package app.unison.core

import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import unison.local.v1.Local
import unison.mobile.v1.Mobile

class CoreEventStreamTest {
    @Test
    fun eventReachesCollectors() =
        runTest {
            val stream = CoreEventStream()
            val event =
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_PEER_ONLINE)
                    .setTsUnixMs(42)
                    .build()
            val received = async(start = CoroutineStart.UNDISPATCHED) { stream.events.first() }

            stream.publish(event.toByteArray())

            assertEquals(Mobile.EventType.EVENT_TYPE_PEER_ONLINE, received.await().type)
            assertEquals(42, received.await().tsUnixMs)
        }

    @Test
    fun malformedEventIsDropped() {
        assertNull(decodeEvent(byteArrayOf(0xFF.toByte(), 0xFF.toByte())))
    }

    @Test
    fun malformedEventIsDroppedByTheStream() =
        runTest {
            val stream = CoreEventStream()
            val received = async(start = CoroutineStart.UNDISPATCHED) { stream.events.first() }

            stream.publish(byteArrayOf(0xFF.toByte(), 0xFF.toByte()))
            assertTrue(received.isActive)

            stream.publish(
                Mobile.Event
                    .newBuilder()
                    .setType(Mobile.EventType.EVENT_TYPE_CLIP_RECEIVED)
                    .build()
                    .toByteArray(),
            )
            assertEquals(Mobile.EventType.EVENT_TYPE_CLIP_RECEIVED, received.await().type)
        }

    @Test
    fun mediatedEventsAreRecognized() {
        val kinds =
            listOf(
                Local.EventKind.EVENT_KIND_MEDIATED_PAIR_OFFER,
                Local.EventKind.EVENT_KIND_MEDIATED_PAIR_UPDATED,
                Local.EventKind.EVENT_KIND_MEDIATED_PAIR_COMPLETED,
                Local.EventKind.EVENT_KIND_MEDIATED_PAIR_CANCELED,
            )
        for (kind in kinds) {
            val event =
                Mobile.Event
                    .newBuilder()
                    .setEvent(Local.Event.newBuilder().setKind(kind))
                    .build()
            assertTrue("$kind is not a mediated event", event.isMediatedEvent())
        }

        val clipboard =
            Mobile.Event
                .newBuilder()
                .setEvent(Local.Event.newBuilder().setKind(Local.EventKind.EVENT_KIND_CLIPBOARD))
                .build()
        assertFalse(clipboard.isMediatedEvent())
        assertFalse(Mobile.Event.getDefaultInstance().isMediatedEvent())
    }
}
