package app.unison.bluetooth

import android.Manifest
import android.bluetooth.le.ScanCallback
import android.content.pm.PackageManager
import android.os.Handler
import android.os.HandlerThread
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit

/**
 * Hardware checks of the Bluetooth backend. The run needs the nearby device
 * permissions, which the test grants through the instrumentation shell. The
 * central check needs a second device that advertises the service and is
 * skipped when the `btPeer` argument is absent.
 */
@RunWith(AndroidJUnit4::class)
class BluetoothBackendTest {
    private lateinit var thread: HandlerThread
    private lateinit var handler: Handler
    private lateinit var radio: BluetoothRadio
    private lateinit var links: BluetoothLinks

    @Before
    fun setUp() {
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        val context = instrumentation.targetContext
        grant(context.packageName, Manifest.permission.BLUETOOTH_SCAN)
        grant(context.packageName, Manifest.permission.BLUETOOTH_ADVERTISE)
        grant(context.packageName, Manifest.permission.BLUETOOTH_CONNECT)
        thread = HandlerThread("bluetooth-test")
        thread.start()
        handler = Handler(thread.looper)
        val permissions = BluetoothPermission(android.os.Build.VERSION.SDK_INT, AndroidPermissionSource(context))
        radio = BluetoothRadio(context, permissions, handler) {}
        links = BluetoothLinks()
    }

    @After
    fun tearDown() {
        thread.quitSafely()
    }

    @Test
    fun thePermissionsTheBackendNeedsAreGranted() {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        val permissions = BluetoothPermission(android.os.Build.VERSION.SDK_INT, AndroidPermissionSource(context))
        assertEquals(BluetoothPermissionState.GRANTED, permissions.state())
    }

    @Test
    fun theRadioIsUsable() {
        val status = radio.status()
        assertTrue(status.detail, status.supported)
        assertEquals(AdapterState.ON, status.adapter)
    }

    @Test
    fun theMainAdvertisementCarriesOnlyTheService() {
        val advertisement = radio.advertisement()
        assertEquals(1, advertisement.serviceUuids.size)
        assertEquals(BluetoothUuids.SERVICE, advertisement.serviceUuids[0].uuid)
        assertFalse(advertisement.includeDeviceName)
        assertFalse(advertisement.includeTxPowerLevel)
        assertTrue(advertisement.serviceSolicitationUuids.isEmpty())
    }

    @Test
    fun thePeripheralAdvertisesTheService() {
        val sink = RecordingSink()
        val server = BluetoothGattServer(radio, links, sink, handler)
        try {
            server.start(byteArrayOf(1, 2, 3), advertise = true)
            assertNull(waitForAdvertising(server), sink.failure)
        } finally {
            server.stop()
        }
    }

    @Test
    fun theScannerStartsAndStops() {
        val callback = object : ScanCallback() {}
        assertTrue("the scanner did not start", radio.startScan(callback))
        radio.stopScan(callback)
    }

    @Test
    fun theCentralReachesAPeerWhenOneIsPresent() {
        assumeTrue(
            "no Bluetooth peer was given",
            InstrumentationRegistry.getArguments().getString("btPeer") == "true",
        )
        val sink = RecordingSink()
        val client = BluetoothGattClient(radio, links, sink, handler)
        try {
            client.start()
            client.scan("scan-1", true)
            val candidate = sink.awaitCandidate(15_000)
            assumeTrue("no peer advertised the service", candidate != null)
            val id = candidate ?: return
            client.connect("link-1", id)
            assertTrue("the link did not open", sink.awaitConnect(20_000))
        } finally {
            client.stop()
        }
    }

    private fun grant(
        packageName: String,
        permission: String,
    ) {
        val context = InstrumentationRegistry.getInstrumentation().targetContext
        if (context.checkSelfPermission(permission) != PackageManager.PERMISSION_GRANTED) {
            InstrumentationRegistry.getInstrumentation().uiAutomation.grantRuntimePermission(packageName, permission)
        }
    }

    /** Waits until the peripheral advertises, or returns the failure of the sink. */
    private fun waitForAdvertising(server: BluetoothGattServer): String? {
        val deadline = System.currentTimeMillis() + 5_000
        while (System.currentTimeMillis() < deadline) {
            if (server.isAdvertising()) {
                return null
            }
            Thread.sleep(50)
        }
        return "the peripheral did not advertise"
    }

    private class RecordingSink :
        PeripheralSink,
        CentralSink {
        private val candidate = CountDownLatch(1)
        private val connected = CountDownLatch(1)

        @Volatile
        var failure: String? = null

        @Volatile
        private var candidateId: String? = null

        @Volatile
        private var linkOpen = false

        fun awaitCandidate(timeoutMs: Long): String? {
            candidate.await(timeoutMs, TimeUnit.MILLISECONDS)
            return candidateId
        }

        fun awaitConnect(timeoutMs: Long): Boolean {
            connected.await(timeoutMs, TimeUnit.MILLISECONDS)
            return linkOpen
        }

        override fun incoming(
            peer: String,
            mtu: Int,
        ): String? = null

        override fun fragment(
            linkId: String,
            data: ByteArray,
        ) = Unit

        override fun sent(
            linkId: String,
            seq: Long,
            ok: Boolean,
        ) = Unit

        override fun closed(linkId: String) = Unit

        override fun failed(detail: String) {
            failure = detail
        }

        override fun candidate(
            scanId: String,
            candidateId: String,
            metadata: ByteArray,
        ) {
            this.candidateId = candidateId
            candidate.countDown()
        }

        override fun connectResult(
            linkId: String,
            ok: Boolean,
            mtu: Int,
            failure: BluetoothFailure,
            detail: String,
        ) {
            linkOpen = ok
            connected.countDown()
        }
    }
}
