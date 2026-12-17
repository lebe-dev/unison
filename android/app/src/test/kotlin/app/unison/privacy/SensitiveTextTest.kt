package app.unison.privacy

import org.junit.Assert.assertEquals
import org.junit.Test

class SensitiveTextTest {
    /** Values that the detector has to hide in a text. */
    private fun hidden(text: String): List<String> = SensitiveText.spans(text).map { text.substring(it.start, it.end) }

    @Test
    fun findsTokensWithKnownPrefixes() {
        val text =
            listOf(
                "openai sk-abcdefghijklmnopqrstuvwxyz012345",
                "github ghp_abcdefghijklmnopqrstuvwxyz0123456789",
                "gitlab glpat-abcdefghijklmnopqrst",
                "slack xoxb-123456789012-abcdefghij",
                "google AIzaSyA1234567890abcdefghijklmnopqrstuvw",
                "aws AKIAIOSFODNN7EXAMPLE",
                "npm npm_abcdefghijklmnopqrstuvwxyz0123456789",
            ).joinToString("\n")

        assertEquals(
            listOf(
                "sk-abcdefghijklmnopqrstuvwxyz012345",
                "ghp_abcdefghijklmnopqrstuvwxyz0123456789",
                "glpat-abcdefghijklmnopqrst",
                "xoxb-123456789012-abcdefghij",
                "AIzaSyA1234567890abcdefghijklmnopqrstuvw",
                "AKIAIOSFODNN7EXAMPLE",
                "npm_abcdefghijklmnopqrstuvwxyz0123456789",
            ),
            hidden(text),
        )
    }

    @Test
    fun findsJsonWebTokens() {
        val token = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.abcdefghijklmnopqrstuvwxyz012345"

        assertEquals(listOf(token), hidden("Authorization: $token"))
    }

    @Test
    fun findsPrivateKeysAsOneBlock() {
        val key = "-----BEGIN RSA PRIVATE KEY-----\nMIIEow\n-----END RSA PRIVATE KEY-----"

        assertEquals(listOf(key), hidden("before\n$key\nafter"))
    }

    @Test
    fun findsThePasswordOfAUrl() {
        assertEquals(listOf("supersecret"), hidden("https://user:supersecret@example.com/path"))
    }

    @Test
    fun findsCredentialsOfAnAuthorizationHeader() {
        assertEquals(
            listOf("abcdefghijklmnopqrstuvwxyz012345"),
            hidden("Authorization: Bearer abcdefghijklmnopqrstuvwxyz012345"),
        )
    }

    @Test
    fun findsValuesAssignedToSecretNames() {
        val text =
            listOf(
                "password=hunter2",
                "api_key: abcd1234efgh5678",
                "token = 'abcdefgh'",
                "\"client_secret\": \"s3cr3t-value\"",
                "db_pwd=topsecret",
            ).joinToString("\n")

        assertEquals(
            listOf("hunter2", "abcd1234efgh5678", "abcdefgh", "s3cr3t-value", "topsecret"),
            hidden(text),
        )
    }

    @Test
    fun skipsPlaceholdersAndEmptyValues() {
        val text = "token=<your token>\npassword={{ password }}\nsecret=\napi_key=null"

        assertEquals(emptyList<SensitiveSpan>(), SensitiveText.spans(text))
    }

    @Test
    fun doesNotHideOrdinaryWords() {
        assertEquals(emptyList<SensitiveSpan>(), SensitiveText.spans("the password manager and the token bucket"))
    }

    @Test
    fun returnsSortedSpansThatDoNotOverlap() {
        val spans = SensitiveText.spans("api_key=sk-abcdefghijklmnopqrstuvwxyz012345")

        assertEquals(1, spans.size)
        assertEquals("api_key=".length, spans[0].start)
    }

    @Test
    fun maskReplacesTheSecretAndKeepsTheRest() {
        assertEquals(
            "password=${SensitiveText.HIDDEN} and more",
            SensitiveText.mask("password=hunter2 and more"),
        )
    }

    @Test
    fun maskKeepsTheQuotesOfAnAssignedValue() {
        assertEquals(
            "\"password\": \"${SensitiveText.HIDDEN}\"",
            SensitiveText.mask("\"password\": \"hunter2\""),
        )
    }
}
