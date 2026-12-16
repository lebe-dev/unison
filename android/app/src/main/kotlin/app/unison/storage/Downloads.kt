package app.unison.storage

import android.app.DownloadManager
import android.content.ActivityNotFoundException
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Environment
import android.provider.DocumentsContract
import android.provider.MediaStore
import android.util.Log
import android.webkit.MimeTypeMap
import java.io.File

/**
 * Files the app puts into the shared Downloads collection. Entries are created
 * as pending, so a half written file never becomes visible to other apps.
 */
object Downloads {
    /** Directory of the app inside the Downloads collection. */
    val RELATIVE_PATH = Environment.DIRECTORY_DOWNLOADS + "/Unison"

    /** MIME type used when the real one is unknown. */
    const val DEFAULT_MIME = "application/octet-stream"

    /** Creates a pending entry and returns the URI of its content. */
    fun create(
        context: Context,
        name: String,
        mimeType: String,
    ): Uri? {
        DownloadsFolder.current(context)?.let { tree ->
            try {
                DownloadsFolder.create(context, tree, name, mimeType)?.let { return it }
            } catch (e: Exception) {
                Log.w(TAG, "cannot create a file in the chosen folder: ${e.message}")
            }
        }
        return try {
            context.contentResolver.insert(collection(), values(name, mimeType))
        } catch (e: Exception) {
            Log.w(TAG, "cannot create an entry: ${e.message}")
            null
        }
    }

    /** Copies a file into a new entry and publishes it. */
    fun save(
        context: Context,
        file: File,
        name: String,
        mimeType: String,
    ): Boolean {
        val uri = create(context, name, mimeType) ?: return false
        val written =
            try {
                context.contentResolver.openOutputStream(uri)?.use { target ->
                    file.inputStream().use { it.copyTo(target) }
                }
            } catch (e: Exception) {
                Log.w(TAG, "cannot write an entry: ${e.message}")
                null
            }
        if (written == null || !publish(context, uri)) {
            discard(context, uri)
            return false
        }
        return true
    }

    /** Makes a finished entry visible to other apps. */
    fun publish(
        context: Context,
        uri: Uri,
    ): Boolean {
        // Files in a picked folder are visible from the start.
        if (DocumentsContract.isDocumentUri(context, uri)) {
            return true
        }
        val values = ContentValues().apply { put(MediaStore.Downloads.IS_PENDING, 0) }
        return try {
            context.contentResolver.update(uri, values, null, null) > 0
        } catch (e: Exception) {
            Log.w(TAG, "cannot publish an entry: ${e.message}")
            false
        }
    }

    /** Removes an entry that was not finished. */
    fun discard(
        context: Context,
        uri: Uri,
    ) {
        try {
            if (DocumentsContract.isDocumentUri(context, uri)) {
                DocumentsContract.deleteDocument(context.contentResolver, uri)
                return
            }
            context.contentResolver.delete(uri, null, null)
        } catch (e: Exception) {
            Log.w(TAG, "cannot remove an entry: ${e.message}")
        }
    }

    /** MIME type of a file name, or [DEFAULT_MIME]. */
    fun mimeTypeOf(name: String): String {
        val extension = name.substringAfterLast('.', "").lowercase()
        return MimeTypeMap.getSingleton().getMimeTypeFromExtension(extension) ?: DEFAULT_MIME
    }

    /** File name without directories, with an extension that fits the MIME type. */
    fun nameWithExtension(
        name: String,
        mimeType: String,
    ): String {
        val base =
            name
                .substringAfterLast('/')
                .substringAfterLast('\\')
                .trim()
                .ifBlank { FALLBACK_NAME }
        if (base.contains('.')) {
            return base
        }
        val extension = MimeTypeMap.getSingleton().getExtensionFromMimeType(mimeType) ?: return base
        return "$base.$extension"
    }

    private fun collection(): Uri = MediaStore.Downloads.getContentUri(MediaStore.VOLUME_EXTERNAL_PRIMARY)

    /**
     * Opens the folder where received and downloaded files live. Uses the
     * picked SAF folder when set, or the system Downloads viewer otherwise.
     */
    fun openFolder(context: Context): Boolean {
        val picked = DownloadsFolder.current(context)
        if (picked != null) {
            val folder =
                DocumentsContract.buildDocumentUriUsingTree(
                    picked,
                    DocumentsContract.getTreeDocumentId(picked),
                )
            val intent =
                Intent(Intent.ACTION_VIEW)
                    .setDataAndType(folder, DocumentsContract.Document.MIME_TYPE_DIR)
                    .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
            if (launchActivity(context, intent)) {
                return true
            }
        }
        val downloads =
            Intent(DownloadManager.ACTION_VIEW_DOWNLOADS)
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        return launchActivity(context, downloads)
    }

    private fun launchActivity(
        context: Context,
        intent: Intent,
    ): Boolean {
        if (intent.resolveActivity(context.packageManager) == null) {
            return false
        }
        return try {
            context.startActivity(intent)
            true
        } catch (_: ActivityNotFoundException) {
            false
        }
    }

    private fun values(
        name: String,
        mimeType: String,
    ): ContentValues =
        ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, name)
            put(MediaStore.Downloads.MIME_TYPE, mimeType)
            put(MediaStore.Downloads.RELATIVE_PATH, RELATIVE_PATH)
            put(MediaStore.Downloads.IS_PENDING, 1)
        }

    private const val TAG = "Downloads"
    private const val FALLBACK_NAME = "unison"
}
