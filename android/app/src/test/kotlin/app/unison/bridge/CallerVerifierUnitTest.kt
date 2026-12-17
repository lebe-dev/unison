package app.unison.bridge

import android.content.pm.PackageManager
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class CallerVerifierUnitTest {
    @Test
    fun sameSignerIsTrusted() {
        assertTrue(trusted(arrayOf("app.unison.test"), OWN_CERT, PackageManager.CERT_INPUT_RAW_X509))
    }

    @Test
    fun pinnedPackageAndDigestAreTrusted() {
        assertTrue(trusted(arrayOf("other.package", VBOARD), PIN, PackageManager.CERT_INPUT_SHA256))
    }

    @Test
    fun pinnedPackageWithWrongSignerIsRefused() {
        assertFalse(trusted(arrayOf(VBOARD), ByteArray(32), PackageManager.CERT_INPUT_SHA256))
    }

    @Test
    fun pinnedSignerUnderAnotherPackageIsRefused() {
        assertFalse(trusted(arrayOf("other.package"), PIN, PackageManager.CERT_INPUT_SHA256))
    }

    @Test
    fun uidWithoutPackagesIsRefused() {
        assertFalse(trusted(null, PIN, PackageManager.CERT_INPUT_SHA256))
    }

    private fun trusted(
        packages: Array<String>?,
        signer: ByteArray,
        signerType: Int,
    ): Boolean =
        hasTrustedBridgeSigner(packages, listOf(OWN_CERT), mapOf(VBOARD to PIN)) { pkg, certificate, type ->
            pkg == packages?.lastOrNull() && type == signerType && certificate.contentEquals(signer)
        }

    private companion object {
        private const val VBOARD = "ru.tinyops.android.vboard"
        private val PIN = ByteArray(32) { 1 }
        private val OWN_CERT = byteArrayOf(2, 3)
    }
}
