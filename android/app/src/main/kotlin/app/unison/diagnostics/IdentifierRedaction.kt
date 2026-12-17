package app.unison.diagnostics

/** Fixed text that replaces a hardware or protocol identifier. */
private const val MAC_PLACEHOLDER = "[mac]"
private const val UUID_PLACEHOLDER = "[uuid]"
private const val FINGERPRINT_PLACEHOLDER = "[fingerprint]"
private const val HANDLE_PLACEHOLDER = "[handle]"
private const val BYTES_PLACEHOLDER = "[bytes]"

/**
 * Hardware and protocol identifiers a log line or an export must not carry. The
 * order matters: a separated fingerprint, a MAC address and a UUID are matched
 * before the generic hexadecimal runs, so the placeholder names the shape.
 */
private val IDENTIFIERS =
    listOf(
        Regex(
            """(?i)\b(?:[0-9a-f]{2}[:-]){15,}[0-9a-f]{2}\b""",
        ) to FINGERPRINT_PLACEHOLDER,
        Regex(
            """(?i)\b(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}\b""",
        ) to MAC_PLACEHOLDER,
        Regex(
            """(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b""",
        ) to UUID_PLACEHOLDER,
        Regex(
            """(?i)\b(?:peer|central|peripheral|candidate|handle|gatt|link|device|ble)-[0-9a-z]{1,32}\b""",
        ) to HANDLE_PLACEHOLDER,
        Regex(
            """(?i)\b0x[0-9a-f]{2,}\b""",
        ) to BYTES_PLACEHOLDER,
        Regex(
            """(?i)\b[0-9a-f]{16,}\b""",
        ) to BYTES_PLACEHOLDER,
        Regex(
            """\b[A-Za-z0-9+/]{32,}={1,2}""",
        ) to BYTES_PLACEHOLDER,
    )

/** Replaces the hardware and protocol identifiers of a value with a placeholder. */
internal fun redactIdentifiers(value: String): String =
    IDENTIFIERS.fold(value) { text, (pattern, placeholder) ->
        pattern.replace(text, placeholder)
    }
