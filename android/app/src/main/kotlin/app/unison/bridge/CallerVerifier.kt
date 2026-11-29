package app.unison.bridge

import android.content.Context
import android.content.pm.PackageManager
import android.os.Process
import android.util.Log
import app.unison.diagnostics.Journal

/** Authorizes each binder call by the UID and signing certificates supplied by Android. */
class CallerVerifier(
    private val manager: PackageManager,
    private val ownPackage: String,
) {
    private val ownCertificates: List<ByteArray> by lazy(::loadOwnCertificates)

    /** Throws SecurityException unless the caller is this app or a trusted package. */
    fun verify(uid: Int) {
        if (uid == Process.myUid()) return

        val packages = manager.getPackagesForUid(uid)
        if (hasTrustedBridgeSigner(packages, ownCertificates, TRUSTED_CALLERS, manager::hasSigningCertificate)) return

        Log.w(TAG, "refused a caller with uid $uid")
        Journal.warn("bridge caller refused", "uid" to uid, "packages" to packages?.joinToString(",").orEmpty())
        throw SecurityException("caller is not trusted by $ownPackage")
    }

    /** Certificates of this app, empty when they cannot be read. */
    private fun loadOwnCertificates(): List<ByteArray> =
        try {
            val info = manager.getPackageInfo(ownPackage, PackageManager.GET_SIGNING_CERTIFICATES)
            info.signingInfo
                ?.apkContentsSigners
                ?.map { it.toByteArray() }
                .orEmpty()
        } catch (e: PackageManager.NameNotFoundException) {
            Log.w(TAG, "cannot read the signing key: ${e.message}")
            emptyList()
        }

    companion object {
        private const val TAG = "CallerVerifier"
        private val TRUSTED_CALLERS =
            mapOf("ru.tinyops.android.vboard" to "27b68e6435698b4f7b93e683532c5f4664972e4534f01315ae8088edd141b25b".hexToByteArray())

        /** Verifier for the package of the context. */
        fun of(context: Context): CallerVerifier = CallerVerifier(context.packageManager, context.packageName)
    }
}

internal fun hasTrustedBridgeSigner(
    packages: Array<String>?,
    ownCertificates: List<ByteArray>,
    trustedCallers: Map<String, ByteArray>,
    hasSigningCertificate: (String, ByteArray, Int) -> Boolean,
): Boolean =
    packages.orEmpty().any { pkg ->
        ownCertificates.any { hasSigningCertificate(pkg, it, PackageManager.CERT_INPUT_RAW_X509) } ||
            trustedCallers[pkg]?.let { hasSigningCertificate(pkg, it, PackageManager.CERT_INPUT_SHA256) } == true
    }
