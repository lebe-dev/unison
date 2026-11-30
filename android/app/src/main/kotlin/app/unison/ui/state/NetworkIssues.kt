package app.unison.ui.state

import unison.local.v1.Local

/**
 * Problems the screens report about the peers: devices that do not answer and
 * peers that speak a newer protocol than this client. The screens show them in
 * two levels: a short message in plain words, and technical details on request.
 * The details quote the core and are not translated.
 */
object NetworkIssues {
    /** Whether a paired device is offline and does not answer. */
    fun isUnreachable(device: Local.Device): Boolean = device.unreachable && !device.online

    /** Whether a paired device speaks a newer protocol than this client. */
    fun isNewerProtocol(device: Local.Device): Boolean = device.protocolNewer

    /** Whether a paired device speaks an older protocol than this client. */
    fun isOlderProtocol(device: Local.Device): Boolean = device.protocolOlder

    /** Whether a paired device speaks another protocol than this client. */
    fun hasProtocolMismatch(device: Local.Device): Boolean = device.protocolNewer || device.protocolOlder

    /** Whether the relay, when configured, speaks a newer protocol than this client. */
    fun isNewerProtocol(relay: Local.Relay?): Boolean = relay?.protocolNewer == true

    /** Whether the relay, when configured, speaks an older protocol than this client. */
    fun isOlderProtocol(relay: Local.Relay?): Boolean = relay?.protocolOlder == true

    /**
     * Technical details of a device that does not answer: when it stopped
     * answering, described by since, and the addresses with their failures.
     */
    fun deviceDetails(
        device: Local.Device,
        since: (Long) -> String,
    ): String =
        buildList {
            if (device.unreachableSinceUnixMs > 0) {
                add(since(device.unreachableSinceUnixMs))
            }
            if (device.unreachableDetail.isNotEmpty()) {
                add(device.unreachableDetail)
            }
        }.joinToString("\n")
}
