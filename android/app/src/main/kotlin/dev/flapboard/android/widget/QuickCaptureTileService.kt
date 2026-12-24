package dev.flapboard.android.widget

import android.content.Intent
import android.service.quicksettings.TileService
import dev.flapboard.android.MainActivity

/**
 * Quick Settings tile for minimal pocket-to-dictation launch latency.
 */
class QuickCaptureTileService : TileService() {
    override fun onClick() {
        super.onClick()
        val intent = Intent(this, MainActivity::class.java).apply {
            action = MainActivity.ACTION_QUICK_CAPTURE
            putExtra(MainActivity.EXTRA_START_DICTATION, true)
            addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
        }
        startActivityAndCollapse(intent)
    }
}
