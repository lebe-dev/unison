package app.unison.ui.screens

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.AwaitPointerEventScope
import androidx.compose.ui.input.pointer.PointerEvent
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import app.unison.R
import app.unison.history.HistoryThumbnailLoader
import app.unison.history.HistoryThumbnails
import unison.local.v1.Local
import kotlin.math.abs

/**
 * Fullscreen viewer of an image with pinch zoom, pan and double tap. A
 * horizontal swipe moves to the neighbouring image of the gallery.
 */
@Composable
internal fun DashboardImageViewer(
    entry: Local.HistoryItem,
    thumbnail: HistoryThumbnailLoader,
    busy: Boolean = false,
    hasPrevious: Boolean = false,
    hasNext: Boolean = false,
    positionLabel: String? = null,
    onPrevious: () -> Unit = {},
    onNext: () -> Unit = {},
    onDownload: () -> Unit = {},
    onClose: () -> Unit,
) {
    var image by remember(entry.item.id) { mutableStateOf<ImageBitmap?>(null) }
    var loading by remember(entry.item.id, entry.complete) { mutableStateOf(entry.complete) }
    val transform = remember(entry.item.id) { ViewerTransform() }

    LaunchedEffect(entry.item.id) {
        if (!entry.complete && !busy) {
            onDownload()
        }
    }

    LaunchedEffect(entry.item.id, entry.complete) {
        if (entry.complete) {
            image = thumbnail(entry.item.id, HistoryThumbnails.FULLSCREEN_SIDE)
        }
        loading = false
    }

    Dialog(
        onDismissRequest = onClose,
        properties =
            DialogProperties(
                usePlatformDefaultWidth = false,
                decorFitsSystemWindows = false,
            ),
    ) {
        Box(
            modifier =
                Modifier
                    .fillMaxSize()
                    .background(Color.Black)
                    .onSizeChanged { transform.viewport = it }
                    .testTag(FULLSCREEN_TAG),
        ) {
            Box(
                modifier =
                    Modifier
                        .fillMaxSize()
                        .galleryGestures(
                            itemId = entry.item.id,
                            hasPrevious = hasPrevious,
                            hasNext = hasNext,
                            transform = transform,
                            onPrevious = onPrevious,
                            onNext = onNext,
                        ),
                contentAlignment = Alignment.Center,
            ) {
                ViewerContent(
                    image = image,
                    loading = loading,
                    busy = busy,
                    complete = entry.complete,
                    transform = transform,
                    onDownload = onDownload,
                )
            }
            if (hasPrevious) {
                ViewerButton(
                    icon = R.drawable.ic_chevron_left,
                    contentDescription = R.string.dashboard_previous_image,
                    modifier = Modifier.align(Alignment.CenterStart),
                    tag = FULLSCREEN_PREVIOUS_TAG,
                    onClick = onPrevious,
                )
            }
            if (hasNext) {
                ViewerButton(
                    icon = R.drawable.ic_chevron_right,
                    contentDescription = R.string.dashboard_next_image,
                    modifier = Modifier.align(Alignment.CenterEnd),
                    tag = FULLSCREEN_NEXT_TAG,
                    onClick = onNext,
                )
            }
            if (positionLabel != null) {
                Text(
                    text = positionLabel,
                    style = MaterialTheme.typography.labelLarge,
                    color = Color.White,
                    modifier =
                        Modifier
                            .align(Alignment.BottomCenter)
                            .navigationBarsPadding()
                            .padding(bottom = 24.dp),
                )
            }
            IconButton(
                onClick = onClose,
                modifier =
                    Modifier
                        .align(Alignment.TopEnd)
                        .statusBarsPadding()
                        .padding(8.dp)
                        .testTag(FULLSCREEN_CLOSE_TAG),
            ) {
                Icon(
                    painter = painterResource(R.drawable.ic_close),
                    contentDescription = stringResource(R.string.action_close),
                    tint = Color.White,
                )
            }
        }
    }
}

/** Image, spinner or the button that downloads the payload. */
@Composable
private fun ViewerContent(
    image: ImageBitmap?,
    loading: Boolean,
    busy: Boolean,
    complete: Boolean,
    transform: ViewerTransform,
    onDownload: () -> Unit,
) {
    when {
        image != null ->
            Image(
                bitmap = image,
                contentDescription = null,
                contentScale = ContentScale.Fit,
                modifier =
                    Modifier
                        .fillMaxSize()
                        .graphicsLayer(
                            scaleX = transform.scale,
                            scaleY = transform.scale,
                            translationX = transform.offset.x,
                            translationY = transform.offset.y,
                        ),
            )
        loading || busy -> CircularProgressIndicator(color = Color.White)
        else ->
            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Text(
                    text = stringResource(R.string.dashboard_not_downloaded),
                    style = MaterialTheme.typography.bodyMedium,
                    color = Color.White,
                )
                if (!complete) {
                    Button(
                        onClick = onDownload,
                        modifier = Modifier.testTag(FULLSCREEN_DOWNLOAD_TAG),
                    ) {
                        Text(text = stringResource(R.string.action_download))
                    }
                }
            }
    }
}

/** Zoom, pan and swipe of the fullscreen viewer. */
private fun Modifier.galleryGestures(
    itemId: String,
    hasPrevious: Boolean,
    hasNext: Boolean,
    transform: ViewerTransform,
    onPrevious: () -> Unit,
    onNext: () -> Unit,
): Modifier =
    pointerInput(itemId, hasPrevious, hasNext) {
        val threshold = SWIPE_THRESHOLD.dp.toPx()
        awaitEachGesture {
            awaitFirstDown(requireUnconsumed = false)
            val swipe = trackGalleryGesture(transform)
            if (!swipe.swiped) {
                return@awaitEachGesture
            }
            when {
                swipe.distance <= -threshold && hasNext -> onNext()
                swipe.distance >= threshold && hasPrevious -> onPrevious()
            }
        }
    }.pointerInput(itemId) {
        detectTapGestures(
            onDoubleTap = {
                if (transform.scale > MIN_ZOOM) {
                    transform.reset()
                } else {
                    transform.scale = DOUBLE_TAP_ZOOM
                }
            },
        )
    }

/** One gesture of the viewer: a pan of a zoomed image or a swipe of the gallery. */
private suspend fun AwaitPointerEventScope.trackGalleryGesture(transform: ViewerTransform): GallerySwipe {
    val swipe = SwipeState()
    var multiTouch = false
    val zoomed = transform.scale > MIN_ZOOM
    val slop = viewConfiguration.touchSlop
    do {
        val event = awaitPointerEvent()
        if (event.changes.count { it.pressed } > 1) {
            multiTouch = true
        }
        val zoomChange = event.calculateZoom()
        val panChange = event.calculatePan()
        if (multiTouch || zoomed || zoomChange != 1f) {
            transform.zoomAndPan(event, panChange, zoomChange)
        } else {
            swipe.accumulate(event, panChange.x, slop)
        }
    } while (event.changes.any { it.pressed })
    return GallerySwipe(
        distance = swipe.distance,
        swiped = swipe.pastSlop && !multiTouch && transform.scale <= MIN_ZOOM,
    )
}

/** Applies a zoom and a pan of one event to the image. */
private fun ViewerTransform.zoomAndPan(
    event: PointerEvent,
    panChange: Offset,
    zoomChange: Float,
) {
    if (panChange == Offset.Zero && zoomChange == 1f) {
        return
    }
    val updated = (scale * zoomChange).coerceIn(MIN_ZOOM, MAX_ZOOM)
    scale = updated
    offset = clampOffset(offset + panChange, updated, viewport)
    event.changes.forEach { it.consume() }
}

/** Travel of the finger during one gesture of the viewer. */
private class SwipeState {
    var distance = 0f
    var pastSlop = false

    fun accumulate(
        event: PointerEvent,
        delta: Float,
        slop: Float,
    ) {
        distance += delta
        if (abs(distance) > slop) {
            pastSlop = true
        }
        if (pastSlop) {
            event.changes.forEach { it.consume() }
        }
    }
}

/** Horizontal swipe of one gesture of the viewer. */
private data class GallerySwipe(
    val distance: Float,
    val swiped: Boolean,
)

/** Zoom and pan of one image of the viewer. */
@Stable
private class ViewerTransform {
    var scale by mutableFloatStateOf(MIN_ZOOM)
    var offset by mutableStateOf(Offset.Zero)
    var viewport by mutableStateOf(IntSize.Zero)

    fun reset() {
        scale = MIN_ZOOM
        offset = Offset.Zero
    }
}

/** Round translucent button of the fullscreen viewer. */
@Composable
private fun ViewerButton(
    icon: Int,
    contentDescription: Int,
    modifier: Modifier,
    tag: String,
    onClick: () -> Unit,
) {
    IconButton(
        onClick = onClick,
        modifier =
            modifier
                .padding(12.dp)
                .background(Color.Black.copy(alpha = 0.35f), CircleShape)
                .testTag(tag),
    ) {
        Icon(
            painter = painterResource(icon),
            contentDescription = stringResource(contentDescription),
            tint = Color.White,
        )
    }
}

private fun clampOffset(
    candidate: Offset,
    scale: Float,
    viewport: IntSize,
): Offset {
    if (scale <= MIN_ZOOM) {
        return Offset.Zero
    }
    val maxX = viewport.width * (scale - MIN_ZOOM) / 2f
    val maxY = viewport.height * (scale - MIN_ZOOM) / 2f
    return Offset(
        x = candidate.x.coerceIn(-maxX, maxX),
        y = candidate.y.coerceIn(-maxY, maxY),
    )
}

/** Tag of the fullscreen viewer. */
internal const val FULLSCREEN_TAG = "dashboard.fullscreen"

/** Tag of the close button of the fullscreen viewer. */
internal const val FULLSCREEN_CLOSE_TAG = "dashboard.fullscreen.close"

/** Tag of the download button of the fullscreen viewer. */
internal const val FULLSCREEN_DOWNLOAD_TAG = "dashboard.fullscreen.download"

/** Tag of the button that shows the previous image of the gallery. */
internal const val FULLSCREEN_PREVIOUS_TAG = "dashboard.fullscreen.previous"

/** Tag of the button that shows the next image of the gallery. */
internal const val FULLSCREEN_NEXT_TAG = "dashboard.fullscreen.next"

/** Zoom limits of the fullscreen viewer. */
private const val MIN_ZOOM = 1f
private const val MAX_ZOOM = 4f

/** Zoom of a double tap in the fullscreen viewer. */
private const val DOUBLE_TAP_ZOOM = 2.5f

/** Horizontal travel that turns a swipe into a step of the gallery. */
private const val SWIPE_THRESHOLD = 72
