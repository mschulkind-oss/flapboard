package dev.flapboard.android.widget

import android.app.PendingIntent
import android.content.Intent
import android.service.quicksettings.TileService
import androidx.core.service.quicksettings.PendingIntentActivityWrapper
import androidx.core.service.quicksettings.TileServiceCompat
import dev.flapboard.android.MainActivity

/**
 * Quick Settings tile for minimal pocket-to-dictation launch latency.
 *
 * [TileServiceCompat.startActivityAndCollapse] takes a [PendingIntent] on API 34+ (where a bare
 * Intent is rejected) and an [Intent] below that. The PendingIntent is immutable and unique per
 * action, so the platform can launch it from the tile's process.
 */
class QuickCaptureTileService : TileService() {
    override fun onClick() {
        super.onClick()
        val intent = Intent(this, MainActivity::class.java).apply {
            action = MainActivity.ACTION_QUICK_CAPTURE
            putExtra(MainActivity.EXTRA_START_DICTATION, true)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        }
        // The wrapper builds an immutable PendingIntent on API 34+ and launches directly below it.
        val wrapper = PendingIntentActivityWrapper(
            this,
            REQUEST_CODE,
            intent,
            PendingIntent.FLAG_UPDATE_CURRENT,
            true,
        )
        TileServiceCompat.startActivityAndCollapse(this, wrapper)
    }

    private companion object {
        const val REQUEST_CODE = 0
    }
}
