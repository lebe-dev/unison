package app.unison.ui

/** Items of the bottom bar and the ones the settings let hide. */
object BottomBarItems {
    /** Items the user can hide; the dashboard, the devices and the settings always stay. */
    val OPTIONAL = listOf(Destination.REQUESTS, Destination.HISTORY)

    /** Hidden items of the stored names, ignoring the required ones. */
    fun hidden(names: Set<String>): Set<Destination> = OPTIONAL.filterTo(mutableSetOf()) { it.name in names }

    /** Stored names of the [hidden] items. */
    fun names(hidden: Set<Destination>): Set<String> = hidden.mapTo(mutableSetOf()) { it.name }

    /**
     * Items of the bar in their order. An optional item stays while it is open,
     * and the inbox stays while [pending] requests wait for an answer.
     */
    fun visible(
        hidden: Set<Destination>,
        pending: Int,
        open: Destination,
    ): List<Destination> =
        Destination.entries.filter { item ->
            item.inBar &&
                (
                    item !in OPTIONAL ||
                        item == open ||
                        item !in hidden ||
                        (item == Destination.REQUESTS && pending > 0)
                )
        }
}
