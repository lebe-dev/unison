package app.unison.diagnostics

import org.junit.Assert.assertEquals
import org.junit.Test

class IdentifierRedactionTest {
    @Test
    fun macAddressIsReplaced() {
        assertEquals("peer [mac] answered", redactIdentifiers("peer A4:C1:38:9F:12:6B answered"))
        assertEquals("peer [mac] answered", redactIdentifiers("peer a4-c1-38-9f-12-6b answered"))
    }

    @Test
    fun operatingSystemUuidIsReplaced() {
        assertEquals(
            "peripheral [uuid] connected",
            redactIdentifiers("peripheral 6ba7b810-9dad-11d1-80b4-00c04fd430c8 connected"),
        )
    }

    @Test
    fun platformHandleIsReplaced() {
        assertEquals("opened [handle]", redactIdentifiers("opened peer-17"))
        assertEquals("opened [handle]", redactIdentifiers("opened link-1a2b3c4d"))
        assertEquals("opened [handle]", redactIdentifiers("opened ble-3"))
    }

    @Test
    fun discoveryTagAndLocatorAreReplaced() {
        assertEquals("tag [bytes] matched", redactIdentifiers("tag 9f3a1c0b2d4e5f60 matched"))
        assertEquals("locator [bytes]", redactIdentifiers("locator 0123456789abcdef"))
    }

    @Test
    fun certificateFingerprintIsReplaced() {
        assertEquals(
            "fingerprint [bytes] pinned",
            redactIdentifiers("fingerprint 9f3a1c0b2d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8 pinned"),
        )
        assertEquals(
            "fingerprint [fingerprint] pinned",
            redactIdentifiers(
                "fingerprint 9f:3a:1c:0b:2d:4e:5f:60:71:82:93:a4:b5:c6:d7:e8:" +
                    "f9:0a:1b:2c:3d:4e:5f:60:71:82:93:a4:b5:c6:d7:e8 pinned",
            ),
        )
    }

    @Test
    fun payloadBytesAreReplaced() {
        assertEquals("fragment [bytes]", redactIdentifiers("fragment 0x0102030405"))
        assertEquals("payload [bytes]", redactIdentifiers("payload c2VjcmV0IHRleHQgYnl0ZXMgaGVyZSBhbmQgbW9yZQ=="))
    }

    @Test
    fun plainTextIsKept() {
        val text = "the peer is offline, retrying in 2s"
        assertEquals(text, redactIdentifiers(text))
        assertEquals("sent 1452 bytes in 3 attempts", redactIdentifiers("sent 1452 bytes in 3 attempts"))
    }
}
