package app.unison.bluetooth

import android.content.Context
import android.os.Build
import org.json.JSONArray
import org.json.JSONObject
import java.io.File

/**
 * Collects the result document of a spike run and writes it as JSON.
 *
 * The document follows the schema of the shared harness. Numbers that the run
 * did not measure are written as null instead of a made up value, and the phase
 * that should have produced them stays in the document with performed=false.
 */
object SpikeReport {
    private val scenarios = mutableListOf<JSONObject>()
    private val phases = mutableListOf<JSONObject>()
    private val notes = mutableListOf<String>()
    private var environment: JSONObject = defaultEnvironment()
    private var capabilities: JSONObject? = null

    /** Adds a note to the run, for example a skipped permission or a timeout. */
    @Synchronized
    fun note(text: String) {
        notes.add(text)
    }

    /** Returns the notes of the run. */
    @Synchronized
    fun notes(): List<String> = notes.toList()

    /** Stores the environment of the device. */
    @Synchronized
    fun setEnvironment(value: JSONObject) {
        environment = value
    }

    /** Stores the capability checks of the adapter. */
    @Synchronized
    fun setCapabilities(value: JSONObject) {
        capabilities = value
    }

    /** Stores one measured matrix row. */
    @Synchronized
    fun addScenario(value: JSONObject) {
        scenarios.add(value)
    }

    /** Stores the outcome of one phase, measured or not. */
    @Synchronized
    fun addPhase(
        name: String,
        performed: Boolean,
        detail: String,
        metrics: JSONObject? = null,
    ) {
        val phase =
            JSONObject()
                .put("name", name)
                .put("performed", performed)
                .put("detail", detail)
        if (metrics != null) {
            phase.put("metrics", metrics)
        }
        phases.add(phase)
    }

    /** Removes every collected row, so a rerun inside one process starts clean. */
    @Synchronized
    fun clear() {
        scenarios.clear()
        phases.clear()
        notes.clear()
        capabilities = null
    }

    /** Returns the document of the current run. */
    @Synchronized
    fun document(): JSONObject {
        val unmeasured =
            JSONArray().apply {
                phases.filter { !it.getBoolean("performed") }.forEach { put(it.getString("name")) }
            }
        return JSONObject()
            .put("schema", 1)
            .put("harness", harness())
            .put("environment", environment)
            .put("scenarios", JSONArray(scenarios))
            .put("two_peers", twoPeers())
            .put("android", androidSection())
            .put("phases", JSONArray(phases))
            .put("unmeasured", unmeasured)
            .put("notes", JSONArray(notes))
    }

    /** Writes the document into the app external files directory and returns the file. */
    fun write(context: Context): File {
        val directory = File(context.getExternalFilesDir(null) ?: context.filesDir, "btspike")
        directory.mkdirs()
        val file = File(directory, "btspike-results.json")
        file.writeText(document().toString(2) + "\n")
        return file
    }

    private fun harness(): JSONObject =
        JSONObject()
            .put("simulated", false)
            .put("att_mtu_bytes", JSONArray(SpikeProtocol.ATT_PAYLOAD_MATRIX.toList()))
            .put("connect_runs", 5)
            .put("payload_bytes", SpikeProtocol.BENCHMARK_BYTES)
            .put("two_peer_payload_bytes", SpikeProtocol.TWO_PEER_BYTES)
            .put(
                "model",
                JSONObject()
                    .put("connect_setup_ms", 0)
                    .put("connection_interval_ms", 0)
                    .put("fragments_per_event", 0)
                    .put("slot_ms", 0)
                    .put("queue_bytes", SpikeProtocol.REASSEMBLY_BYTES)
                    .put("queue_wait_ms", 0),
            ).put(
                "limits",
                JSONObject()
                    .put("max_datagram_bytes", SpikeProtocol.MAX_DATAGRAM_BYTES)
                    .put("max_fragment_batch_bytes", SpikeProtocol.MAX_FRAGMENT_BATCH_BYTES)
                    .put("fragment_header_bytes", SpikeProtocol.HEADER_SIZE)
                    .put("max_in_flight_datagrams", SpikeProtocol.MAX_IN_FLIGHT_DATAGRAMS)
                    .put("reassembly_bytes", SpikeProtocol.REASSEMBLY_BYTES)
                    .put("reassembly_timeout_ms", SpikeProtocol.REASSEMBLY_TIMEOUT_MS),
            )

    private fun androidSection(): JSONObject =
        JSONObject()
            .put("capabilities", capabilities ?: JSONObject.NULL)
            .put("measured", scenarios.isNotEmpty())

    private fun twoPeers(): JSONObject =
        JSONObject()
            .put("att_mtu", 244)
            .put("payload_bytes_each", SpikeProtocol.TWO_PEER_BYTES)
            .put("peers", JSONArray())
            .put("corrupted", JSONObject.NULL)
            .put("measured", false)

    private fun defaultEnvironment(): JSONObject =
        JSONObject()
            .put("go_version", "n/a")
            .put("goos", "android")
            .put("goarch", Build.SUPPORTED_ABIS.firstOrNull() ?: "unknown")
            .put("quic_go", "n/a")
            .put("android_release", Build.VERSION.RELEASE)
            .put("android_api", Build.VERSION.SDK_INT)
            .put("device", Build.DEVICE)
            .put("model", Build.MODEL)
            .put("manufacturer", Build.MANUFACTURER)
            .put("fingerprint", Build.FINGERPRINT)
}
