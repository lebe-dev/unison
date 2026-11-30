package app.unison.privacy

/** Kind of a value that has to stay hidden until the user asks for it. */
enum class SensitiveKind {
    TOKEN,
    PASSWORD,
    PRIVATE_KEY,
    CREDENTIALS,
}

/** Range of a sensitive value in a text. */
data class SensitiveSpan(
    val start: Int,
    val end: Int,
    val kind: SensitiveKind,
)

/**
 * Finds the API tokens, passwords and private keys of a text that the screens
 * hide behind a spoiler. The rules are the same on every client, so the same
 * text is hidden everywhere.
 */
object SensitiveText {
    /** Replaces a sensitive value in a shortened text. */
    const val HIDDEN = "••••••"

    private val TOKEN_PATTERNS =
        listOf(
            Regex("""\bsk-[A-Za-z0-9_-]{16,}"""),
            Regex("""\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}"""),
            Regex("""\bgh[pousr]_[A-Za-z0-9]{20,}"""),
            Regex("""\bgithub_pat_[A-Za-z0-9_]{20,}"""),
            Regex("""\bglpat-[A-Za-z0-9_-]{20,}"""),
            Regex("""\bnpm_[A-Za-z0-9]{30,}"""),
            Regex("""\b(?:AKIA|ASIA)[0-9A-Z]{16}\b"""),
            Regex("""\bxox[abposr]-[A-Za-z0-9-]{10,}"""),
            Regex("""\bAIza[0-9A-Za-z_-]{35,}"""),
            Regex("""\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}"""),
            Regex("""\b[0-9]{8,10}:[A-Za-z0-9_-]{35}\b"""),
        )

    private val PRIVATE_KEY =
        Regex(
            "-----BEGIN (?:[A-Z0-9 ]+ )?PRIVATE KEY-----" +
                """[\s\S]*?-----END (?:[A-Z0-9 ]+ )?PRIVATE KEY-----""",
        )

    private val URL_PASSWORD = Regex("""\b(?:https?|ftp)://[^\s/:@]+:([^\s/@]+)@""")

    private val AUTHORIZATION =
        Regex(
            """\b(?:Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{8,})""",
            RegexOption.IGNORE_CASE,
        )

    private val SECRET_ASSIGNMENT =
        Regex(
            "(?:^|[^A-Za-z0-9])" +
                """((?:password|passwd|pwd|pass|secret|client[_-]?secret|api[_-]?key|apikey|""" +
                """access[_-]?key|access[_-]?token|auth[_-]?token|refresh[_-]?token|token|private[_-]?key))""" +
                """["']?[ \t]*[:=][ \t]*""" +
                """(<[^>\n]*>|\{\{[^}\n]*\}\}|"[^"\n]*"|'[^'\n]*'|[^\s,;]{4,})""",
            RegexOption.IGNORE_CASE,
        )

    private val PLACEHOLDER =
        Regex(
            """^(?:\*+|x+|null|true|false|undefined|none|n/a|<.*>|\{\{.*\}\}|\$\{.*\})$""",
            RegexOption.IGNORE_CASE,
        )

    /** Shorter values are names, not secrets. */
    private const val MIN_SECRET_LENGTH = 4

    /** Ranges of the values that have to be hidden, sorted and not overlapping. */
    fun spans(text: String): List<SensitiveSpan> {
        if (text.isEmpty()) {
            return emptyList()
        }
        val spans = mutableListOf<SensitiveSpan>()
        collect(text, PRIVATE_KEY, SensitiveKind.PRIVATE_KEY, spans)
        collect(text, URL_PASSWORD, SensitiveKind.CREDENTIALS, spans, group = 1)
        collect(text, AUTHORIZATION, SensitiveKind.CREDENTIALS, spans, group = 1)
        TOKEN_PATTERNS.forEach { collect(text, it, SensitiveKind.TOKEN, spans) }
        collect(text, SECRET_ASSIGNMENT, SensitiveKind.PASSWORD, spans, group = 2)
        return merge(spans)
    }

    /** Replaces every sensitive value with dots. */
    fun mask(
        text: String,
        placeholder: String = HIDDEN,
    ): String {
        val spans = spans(text)
        if (spans.isEmpty()) {
            return text
        }
        val out = StringBuilder(text.length)
        var cursor = 0
        spans.forEach { span ->
            out.append(text, cursor, span.start)
            out.append(placeholder)
            cursor = span.end
        }
        out.append(text, cursor, text.length)
        return out.toString()
    }

    private fun collect(
        text: String,
        pattern: Regex,
        kind: SensitiveKind,
        spans: MutableList<SensitiveSpan>,
        group: Int = 0,
    ) {
        pattern.findAll(text).forEach { match ->
            val raw = match.groupValues[group]
            if (raw.isEmpty()) {
                return@forEach
            }
            val offset = if (group == 0) 0 else match.value.lastIndexOf(raw)
            if (offset < 0) {
                return@forEach
            }
            var start = match.range.first + offset
            var end = start + raw.length
            while (start < end && (text[start] == '"' || text[start] == '\'')) {
                start++
            }
            while (end > start && (text[end - 1] == '"' || text[end - 1] == '\'')) {
                end--
            }
            if (end - start < MIN_SECRET_LENGTH) {
                return@forEach
            }
            if (PLACEHOLDER.matches(text.substring(start, end))) {
                return@forEach
            }
            spans += SensitiveSpan(start, end, kind)
        }
    }

    private fun merge(spans: List<SensitiveSpan>): List<SensitiveSpan> {
        if (spans.isEmpty()) {
            return spans
        }
        val sorted = spans.sortedWith(compareBy({ it.start }, { it.end }))
        val merged = mutableListOf(sorted.first())
        sorted.drop(1).forEach { span ->
            val last = merged.last()
            if (span.start < last.end) {
                if (span.end > last.end) {
                    merged[merged.lastIndex] = last.copy(end = span.end)
                }
            } else {
                merged += span
            }
        }
        return merged
    }
}
