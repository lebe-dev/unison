package app.unison.ui

import org.junit.Assert.assertEquals
import org.junit.Test

class BottomBarItemsTest {
    @Test
    fun namesOfRequiredItemsAreIgnored() {
        val hidden = BottomBarItems.hidden(setOf("DASHBOARD", "DEVICES", "SETTINGS", "ADD"))

        assertEquals(emptySet<Destination>(), hidden)
    }

    @Test
    fun optionalItemsRoundTripThroughTheirNames() {
        val hidden = setOf(Destination.HISTORY)

        assertEquals(hidden, BottomBarItems.hidden(BottomBarItems.names(hidden)))
    }

    @Test
    fun requiredItemsAlwaysStay() {
        val hidden = BottomBarItems.hidden(setOf("DASHBOARD", "DEVICES", "SETTINGS"))

        val items = BottomBarItems.visible(hidden, pending = 0, open = Destination.DASHBOARD)

        assertEquals(
            listOf(
                Destination.DASHBOARD,
                Destination.DEVICES,
                Destination.REQUESTS,
                Destination.HISTORY,
                Destination.SETTINGS,
            ),
            items,
        )
    }

    @Test
    fun hiddenOptionalItemsLeaveTheBar() {
        val hidden = setOf(Destination.REQUESTS, Destination.HISTORY)

        val items = BottomBarItems.visible(hidden, pending = 0, open = Destination.DASHBOARD)

        assertEquals(listOf(Destination.DASHBOARD, Destination.DEVICES, Destination.SETTINGS), items)
    }

    @Test
    fun hiddenInboxComesBackWhileRequestsWait() {
        val hidden = setOf(Destination.REQUESTS)

        val items = BottomBarItems.visible(hidden, pending = 2, open = Destination.DASHBOARD)

        assertEquals(
            listOf(
                Destination.DASHBOARD,
                Destination.DEVICES,
                Destination.REQUESTS,
                Destination.HISTORY,
                Destination.SETTINGS,
            ),
            items,
        )
    }

    @Test
    fun hiddenHistoryNeverComesBack() {
        val hidden = setOf(Destination.HISTORY)

        val items = BottomBarItems.visible(hidden, pending = 2, open = Destination.DASHBOARD)

        assertEquals(
            listOf(Destination.DASHBOARD, Destination.DEVICES, Destination.REQUESTS, Destination.SETTINGS),
            items,
        )
    }

    @Test
    fun openOptionalItemStaysInTheBar() {
        val hidden = setOf(Destination.REQUESTS)

        val items = BottomBarItems.visible(hidden, pending = 0, open = Destination.REQUESTS)

        assertEquals(
            listOf(
                Destination.DASHBOARD,
                Destination.DEVICES,
                Destination.REQUESTS,
                Destination.HISTORY,
                Destination.SETTINGS,
            ),
            items,
        )
    }
}
