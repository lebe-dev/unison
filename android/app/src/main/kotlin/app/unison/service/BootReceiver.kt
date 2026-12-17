package app.unison.service

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log

/** Starts the service after boot when the operating mode asks for it. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(
        context: Context,
        intent: Intent,
    ) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) {
            return
        }
        // The service starts only after the first run screen, and it waits for
        // Wi-Fi in the Wi-Fi only mode on its own.
        if (!UnisonSettings.onboarded(context) || UnisonSettings.operatingMode(context) == OperatingMode.APP_OPEN) {
            return
        }

        // The receiver never touches the radio. The backend opens no scanner or
        // advertiser until the core starts a session, and the core does that
        // only when its Bluetooth setting is on.
        try {
            UnisonService.start(context)
        } catch (e: Exception) {
            Log.w("BootReceiver", "service start after boot failed: ${e.message}")
        }
    }
}
