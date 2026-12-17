package app.unison.share

import android.content.ContentResolver
import android.content.ContentUris
import android.content.Intent
import android.graphics.BitmapFactory
import android.net.Uri
import android.provider.MediaStore
import android.provider.OpenableColumns
import android.util.Log
import androidx.core.content.IntentCompat
import app.unison.clipboard.ClipboardDraft
import app.unison.clipboard.ClipboardReader

/** Content another app shares with Unison. */
sealed interface ShareContent {
    /** Text of another app. */
    data class Text(
        val draft: ClipboardDraft,
    ) : ShareContent

    /** Files of another app. */
    data class Files(
        val files: List<SharedFile>,
    ) : ShareContent
}

/** One file of a share request. */
data class SharedFile(
    val uri: Uri,
    val name: String,
    val size: Long,
    val mimeType: String,
    val screenshot: Boolean = false,
)

/** True when the content can go to Friends devices. */
val ShareContent.allowsFriends: Boolean
    get() = this is ShareContent.Files

/** Reads the content of the intent that opened the share screen. */
object ShareIntents {
    private const val TAG = "ShareIntents"

    /** Files of one share request, the limit of the core. */
    const val MAX_FILES = 32

    /** MIME type of a file whose type the sender does not know. */
    const val DEFAULT_MIME = "application/octet-stream"

    /** Content of a share intent, or null when it carries nothing to send. */
    fun read(
        intent: Intent?,
        resolver: ContentResolver,
        screenWidth: Int = 0,
        screenHeight: Int = 0,
        sourcePackage: String? = null,
        blockedAuthority: String? = null,
    ): ShareContent? {
        if (intent == null) {
            return null
        }
        val uris = streams(intent, blockedAuthority)
        if (uris.isNotEmpty()) {
            return files(uris, intent.type, screenshotHints(intent), sourcePackage, screenWidth, screenHeight, resolver)
        }
        val draft = text(intent) ?: return null
        if (draft.isEmpty) {
            return null
        }
        return ShareContent.Text(draft)
    }

    /** Shared streams of the intent, in the order the sender put them. */
    private fun streams(
        intent: Intent,
        blockedAuthority: String?,
    ): List<Uri> {
        val streams =
            when (intent.action) {
                Intent.ACTION_SEND_MULTIPLE -> intent.multipleStreams()
                Intent.ACTION_SEND -> listOfNotNull(intent.singleStream())
                else -> emptyList()
            }
        return (streams + clipStreams(intent))
            .distinct()
            .filter { acceptsAuthority(it.scheme, it.authority, blockedAuthority) }
    }

    private fun Intent.singleStream(): Uri? = IntentCompat.getParcelableExtra(this, Intent.EXTRA_STREAM, Uri::class.java)

    private fun Intent.multipleStreams(): List<Uri> =
        IntentCompat.getParcelableArrayListExtra(this, Intent.EXTRA_STREAM, Uri::class.java).orEmpty()

    /** Streams some senders put into the clip data instead of the extras. */
    private fun clipStreams(intent: Intent): List<Uri> {
        val clip = intent.clipData ?: return emptyList()
        return (0 until clip.itemCount).mapNotNull { clip.getItemAt(it).uri }
    }

    /** Shared text of the intent, with its HTML form when the sender provides one. */
    private fun text(intent: Intent): ClipboardDraft? {
        val text = intent.getCharSequenceExtra(Intent.EXTRA_TEXT)?.toString()
        val html = intent.getStringExtra(Intent.EXTRA_HTML_TEXT)
        if (text.isNullOrEmpty() && html.isNullOrEmpty()) {
            return null
        }
        val plain = text ?: ClipboardReader.plainTextOf(html.orEmpty())
        return ClipboardDraft(text = plain, html = html)
    }

    /** Files behind the shared streams, without the ones that cannot be read. */
    private fun files(
        uris: List<Uri>,
        type: String?,
        hints: List<String>,
        sourcePackage: String?,
        screenWidth: Int,
        screenHeight: Int,
        resolver: ContentResolver,
    ): ShareContent? {
        val files =
            uris
                .mapNotNull { descriptorOf(it, type, hints, sourcePackage, screenWidth, screenHeight, resolver) }
        if (files.isEmpty()) {
            return null
        }
        return ShareContent.Files(files)
    }

    /**
     * True for a stream that a content provider serves. A file link is opened
     * with the permissions of Unison, so another app could hand over a private
     * file of Unison that way.
     */
    fun acceptsScheme(scheme: String?): Boolean = scheme.equals(ContentResolver.SCHEME_CONTENT, ignoreCase = true)

    /**
     * True for a stream that is a content link and does not point at the file
     * provider of this app. Unison can read its own cached files without a
     * grant, so another app could otherwise hand over a private cache file.
     */
    fun acceptsAuthority(
        scheme: String?,
        authority: String?,
        blockedAuthority: String?,
    ): Boolean {
        if (!acceptsScheme(scheme)) {
            return false
        }
        if (blockedAuthority.isNullOrEmpty()) {
            return true
        }
        return !authority.equals(blockedAuthority, ignoreCase = true)
    }

    /** Name, size and type of one shared stream, or null when it cannot be read. */
    private fun descriptorOf(
        uri: Uri,
        type: String?,
        hints: List<String>,
        sourcePackage: String?,
        screenWidth: Int,
        screenHeight: Int,
        resolver: ContentResolver,
    ): SharedFile? =
        try {
            val (name, size) = openableMetadata(uri, resolver)
            val mime = mimeTypeOf(resolver.getType(uri), type)
            SharedFile(
                uri = uri,
                name = name.ifBlank { nameOf(uri) },
                size = size.coerceAtLeast(0),
                mimeType = mime,
                screenshot =
                    screenshotOf(
                        uri,
                        name.ifBlank { nameOf(uri) },
                        mime,
                        hints,
                        sourcePackage,
                        screenWidth,
                        screenHeight,
                        resolver,
                    ),
            )
        } catch (e: Exception) {
            Log.w(TAG, "cannot read a shared file: ${e.message}")
            null
        }

    private fun openableMetadata(
        uri: Uri,
        resolver: ContentResolver,
    ): Pair<String, Long> {
        var name = ""
        var size = 0L
        resolver.query(uri, COLUMNS, null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val nameIndex = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (nameIndex >= 0 && !cursor.isNull(nameIndex)) {
                    name = cursor.getString(nameIndex)
                }
                val sizeIndex = cursor.getColumnIndex(OpenableColumns.SIZE)
                if (sizeIndex >= 0 && !cursor.isNull(sizeIndex)) {
                    size = cursor.getLong(sizeIndex)
                }
            }
        }
        return name to size
    }

    /** Last path segment of a stream as a file name. */
    private fun nameOf(uri: Uri): String = uri.lastPathSegment?.substringAfterLast('/')?.ifBlank { null } ?: DEFAULT_NAME

    /** True when the provider metadata or common file naming identifies a screenshot. */
    private fun screenshotOf(
        uri: Uri,
        name: String,
        mimeType: String,
        hints: List<String>,
        sourcePackage: String?,
        screenWidth: Int,
        screenHeight: Int,
        resolver: ContentResolver,
    ): Boolean {
        if (!mimeType.lowercase().startsWith(IMAGE_MIME_PREFIX)) {
            return false
        }
        val locations = mutableListOf(Uri.decode(uri.toString()), name)
        locations += hints
        val metadataUris = listOfNotNull(uri, mediaStoreImageUri(uri)).distinct()
        locations += metadataUris.mapNotNull { screenshotLocation(it, resolver) }
        return locations.any(::looksLikeScreenshot) ||
            looksLikeEditedScreenshot(sourcePackage, name) ||
            looksLikeFullScreenCapture(uri, screenWidth, screenHeight, resolver)
    }

    /** Intent metadata used by providers that hide the original file name. */
    private fun screenshotHints(intent: Intent): List<String> =
        listOfNotNull(
            intent.getStringExtra(Intent.EXTRA_TITLE),
            intent.getStringExtra(Intent.EXTRA_SUBJECT),
            intent.clipData
                ?.description
                ?.label
                ?.toString(),
        )

    /** A full-size image matching the current display is usually a native Android screenshot. */
    private fun looksLikeFullScreenCapture(
        uri: Uri,
        screenWidth: Int,
        screenHeight: Int,
        resolver: ContentResolver,
    ): Boolean {
        if (screenWidth <= 0 || screenHeight <= 0) {
            return false
        }
        return try {
            resolver.openFileDescriptor(uri, READ_MODE)?.use { descriptor ->
                val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                BitmapFactory.decodeFileDescriptor(descriptor.fileDescriptor, null, options)
                sameDimensions(options.outWidth, options.outHeight, screenWidth, screenHeight)
            } == true
        } catch (_: Exception) {
            false
        }
    }

    internal fun sameDimensions(
        imageWidth: Int,
        imageHeight: Int,
        screenWidth: Int,
        screenHeight: Int,
    ): Boolean =
        (imageWidth == screenWidth && imageHeight == screenHeight) ||
            (imageWidth == screenHeight && imageHeight == screenWidth)

    /** Screenshot album path exposed by MediaStore, when the provider supports it. */
    private fun screenshotLocation(
        uri: Uri,
        resolver: ContentResolver,
    ): String? =
        try {
            resolver.query(uri, SCREENSHOT_COLUMNS, null, null, null)?.use { cursor ->
                cursor.takeIf { it.moveToFirst() && !it.isNull(0) }?.getString(0)
            }
        } catch (_: Exception) {
            // Document providers do not have to expose MediaStore columns.
            null
        }

    /** Prefers a useful declared type when a provider only reports opaque bytes. */
    internal fun mimeTypeOf(
        providerType: String?,
        declaredType: String?,
    ): String {
        val provider = providerType?.takeIf { it.isNotBlank() && it != ANY_MIME }
        val declared = declaredType?.takeIf { it.isNotBlank() && it != ANY_MIME }
        return if (provider == DEFAULT_MIME && declared != null) declared else provider ?: declared ?: DEFAULT_MIME
    }

    /** MediaStore image id hidden behind the system media document provider. */
    internal fun mediaStoreImageId(
        authority: String?,
        documentId: String,
    ): Long? {
        if (authority != MEDIA_DOCUMENTS_AUTHORITY) {
            return null
        }
        val parts = documentId.split(':', limit = 2)
        if (parts.size != 2 || parts[0] != MEDIA_DOCUMENT_IMAGE) {
            return null
        }
        return parts[1].toLongOrNull()
    }

    private fun mediaStoreImageUri(uri: Uri): Uri? {
        val id = mediaStoreImageId(uri.authority, Uri.decode(uri.lastPathSegment.orEmpty())) ?: return null
        return ContentUris.withAppendedId(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, id)
    }

    internal fun looksLikeScreenshot(value: String): Boolean {
        val normalized = value.lowercase().replace('\\', '/')
        if (normalized.split('/').any { it == "screenshots" || it == "screenshot" }) {
            return true
        }
        val name = normalized.substringAfterLast('/')
        return SCREENSHOT_PREFIXES.any(name::startsWith)
    }

    internal fun looksLikeEditedScreenshot(
        sourcePackage: String?,
        name: String,
    ): Boolean =
        sourcePackage in SCREENSHOT_EDITOR_PACKAGES &&
            name.substringAfterLast('/').lowercase().startsWith(EDITED_FILE_PREFIX)

    private const val ANY_MIME = "*/*"
    private const val IMAGE_MIME_PREFIX = "image/"
    private const val MEDIA_DOCUMENTS_AUTHORITY = "com.android.providers.media.documents"
    private const val MEDIA_DOCUMENT_IMAGE = "image"
    private const val DEFAULT_NAME = "file"
    private const val READ_MODE = "r"
    private const val EDITED_FILE_PREFIX = "edited_"
    private val SCREENSHOT_EDITOR_PACKAGES = setOf("com.google.android.apps.pixel.creativeassistant")
    private val COLUMNS = arrayOf(OpenableColumns.DISPLAY_NAME, OpenableColumns.SIZE)
    private val SCREENSHOT_COLUMNS = arrayOf(MediaStore.MediaColumns.RELATIVE_PATH)
    private val SCREENSHOT_PREFIXES =
        listOf(
            "screenshot",
            "screen shot",
            "screen-shot",
            "screen_capture",
            "screen capture",
            "screencap",
            "скриншот",
            "снимок экрана",
        )
}
