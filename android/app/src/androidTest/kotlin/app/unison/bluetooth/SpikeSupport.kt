package app.unison.bluetooth

import android.Manifest
import android.bluetooth.BluetoothAdapter
import android.bluetooth.BluetoothManager
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import android.os.ParcelFileDescriptor
import androidx.test.platform.app.InstrumentationRegistry
import java.io.FileInputStream
import java.security.MessageDigest
import kotlin.math.round

/** Helpers shared by the Bluetooth spike tests. */
object SpikeSupport {
    /** Runtime permissions the spike needs on this platform version. */
    fun requiredPermissions(): List<String> =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            listOf(
                Manifest.permission.BLUETOOTH_SCAN,
                Manifest.permission.BLUETOOTH_CONNECT,
                Manifest.permission.BLUETOOTH_ADVERTISE,
            )
        } else {
            listOf(Manifest.permission.ACCESS_FINE_LOCATION)
        }

    /** Permissions the spike needs but does not hold. */
    fun missingPermissions(context: Context): List<String> =
        requiredPermissions().filter { context.checkSelfPermission(it) != PackageManager.PERMISSION_GRANTED }

    /**
     * Grants the spike permissions through the instrumentation shell identity.
     *
     * Returns the permissions that are still missing afterwards.
     */
    fun grantPermissions(context: Context): List<String> {
        val automation = InstrumentationRegistry.getInstrumentation().uiAutomation
        for (permission in missingPermissions(context)) {
            try {
                automation.grantRuntimePermission(context.packageName, permission)
            } catch (error: RuntimeException) {
                SpikeReport.note("grant $permission failed: ${error.message}")
            }
        }
        return missingPermissions(context)
    }

    /** The Bluetooth adapter of the device, or null when it has none. */
    fun adapter(context: Context): BluetoothAdapter? = context.getSystemService(BluetoothManager::class.java)?.adapter

    /** Runs a shell command through the instrumentation identity and returns its output. */
    fun shell(command: String): String {
        val automation = InstrumentationRegistry.getInstrumentation().uiAutomation
        val descriptor: ParcelFileDescriptor = automation.executeShellCommand(command)
        return descriptor.use { pfd ->
            FileInputStream(pfd.fileDescriptor).use { stream ->
                stream.readBytes().toString(Charsets.UTF_8).trim()
            }
        }
    }

    /** Prepares the display for an unattended run: wake it and dismiss the keyguard. */
    fun wakeAndUnlock() {
        shell("input keyevent KEYCODE_WAKEUP")
        shell("wm dismiss-keyguard")
    }

    /** Locks the screen the way a user does. */
    fun lockScreen() {
        shell("input keyevent KEYCODE_SLEEP")
    }

    /**
     * Returns the deterministic payload of the spike for [size] bytes.
     *
     * The pattern is a SHA-256 chain, so every platform produces the same bytes
     * and can verify the transfer without a shared seed.
     */
    fun fixedPayload(size: Int): ByteArray {
        val digest = MessageDigest.getInstance("SHA-256")
        var block = digest.digest("btspike payload".encodeToByteArray())
        val payload = ByteArray(size)
        var offset = 0
        while (offset < size) {
            block = digest.digest(block)
            val length = minOf(block.size, size - offset)
            System.arraycopy(block, 0, payload, offset, length)
            offset += length
        }
        return payload
    }

    /** Returns the SHA-256 of [bytes]. */
    fun sha256(bytes: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(bytes)

    /** Returns the SHA-256 of [bytes] as lower case hexadecimal. */
    fun sha256Hex(bytes: ByteArray): String = sha256(bytes).joinToString("") { "%02x".format(it) }

    /** Returns the elapsed monotonic milliseconds since [startNanos]. */
    fun elapsedMs(startNanos: Long): Double = (System.nanoTime() - startNanos) / 1_000_000.0

    /** Returns [value] rounded to a thousandth. */
    fun round(value: Double): Double = kotlin.math.round(value * 1000) / 1000

    /** Returns the throughput of [bytes] over [elapsedMs] in KiB per second. */
    fun throughputKiBS(
        bytes: Int,
        elapsedMs: Double,
    ): Double =
        if (elapsedMs <= 0) {
            0.0
        } else {
            round(bytes / 1024.0 / (elapsedMs / 1000.0))
        }

    /** Returns the nearest rank percentile of unsorted samples. */
    fun percentile(
        samples: List<Double>,
        percent: Int,
    ): Double {
        if (samples.isEmpty()) {
            return 0.0
        }
        val sorted = samples.sorted()
        val rank = ((percent * sorted.size + 99) / 100).coerceIn(1, sorted.size)
        return round(sorted[rank - 1])
    }
}
