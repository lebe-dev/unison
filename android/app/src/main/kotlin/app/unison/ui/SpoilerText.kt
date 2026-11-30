package app.unison.ui

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.LinkInteractionListener
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.text.withLink
import app.unison.privacy.SensitiveText

/**
 * Text whose secrets are dots until the user taps one of them. A shown value
 * is hidden again by the next tap.
 */
@Composable
internal fun SpoilerText(
    text: String,
    enabled: Boolean,
    modifier: Modifier = Modifier,
    style: TextStyle = MaterialTheme.typography.bodyMedium,
    maxLines: Int = Int.MAX_VALUE,
    overflow: TextOverflow = TextOverflow.Clip,
) {
    val spans = remember(text) { SensitiveText.spans(text) }
    if (!enabled || spans.isEmpty()) {
        Text(
            text = text,
            modifier = modifier,
            style = style,
            maxLines = maxLines,
            overflow = overflow,
        )
        return
    }
    var revealed by remember(text) { mutableStateOf<Set<Int>>(emptySet()) }
    val colors = MaterialTheme.colorScheme
    val hiddenStyle =
        SpanStyle(
            color = colors.onSurface,
            background = colors.surfaceContainerHighest,
        )
    val annotated =
        buildAnnotatedString {
            var cursor = 0
            spans.forEachIndexed { index, span ->
                if (span.start > cursor) {
                    append(text.substring(cursor, span.start))
                }
                val shown = index in revealed
                withLink(
                    LinkAnnotation.Clickable(
                        tag = "sensitive-$index",
                        styles = TextLinkStyles(style = hiddenStyle),
                        linkInteractionListener =
                            LinkInteractionListener {
                                revealed =
                                    if (shown) {
                                        revealed - index
                                    } else {
                                        revealed + index
                                    }
                            },
                    ),
                ) {
                    append(if (shown) text.substring(span.start, span.end) else SensitiveText.HIDDEN)
                }
                cursor = span.end
            }
            if (cursor < text.length) {
                append(text.substring(cursor))
            }
        }
    Text(
        text = annotated,
        modifier = modifier,
        style = style,
        maxLines = maxLines,
        overflow = overflow,
    )
}
