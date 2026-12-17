package app.unison.updater

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

@RunWith(AndroidJUnit4::class)
class ApkInstallerTest {
    private val context: Context get() = ApplicationProvider.getApplicationContext()

    @Test
    fun installedArchivePassesTheCheck() {
        val apk = File(context.applicationInfo.sourceDir)

        assertNull(ApkInstaller.check(context, apk))
    }

    @Test
    fun missingArchiveIsRejected() {
        val apk = File(context.cacheDir, "missing-update.apk").apply { delete() }

        assertEquals(ApkInstallProblem.ARCHIVE, ApkInstaller.check(context, apk))
    }
}
