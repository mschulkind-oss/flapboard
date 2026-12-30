package dev.flapboard.android.widget

import android.app.PendingIntent
import android.content.Intent
import androidx.core.service.quicksettings.TileServiceCompat
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/**
 * The tile launches capture through TileServiceCompat. A recording wrapper replaces the platform
 * TileService binder, which Robolectric does not bind, so each API level's launch path is asserted.
 */
@RunWith(RobolectricTestRunner::class)
class QuickCaptureTileServiceTest {
    private val pendingLaunches = mutableListOf<PendingIntent>()
    private val intentLaunches = mutableListOf<Intent>()

    /**
     * TileServiceWrapper is package-private, so it is implemented as a dynamic proxy and installed
     * through reflection. The proxy records which launch overload TileServiceCompat chose.
     */
    private fun installRecorder() {
        val ifaceClass = Class.forName(
            "androidx.core.service.quicksettings.TileServiceCompat\$TileServiceWrapper",
        )
        val proxy = java.lang.reflect.Proxy.newProxyInstance(
            ifaceClass.classLoader,
            arrayOf(ifaceClass),
        ) { _, method, args ->
            when (args?.firstOrNull()) {
                is PendingIntent -> pendingLaunches += args[0] as PendingIntent
                is Intent -> intentLaunches += args[0] as Intent
            }
            null
        }
        val setter = TileServiceCompat::class.java.getMethod("setTileServiceWrapper", ifaceClass)
        setter.invoke(null, proxy)
    }

    @After
    fun tearDown() {
        TileServiceCompat.clearTileServiceWrapper()
    }

    @Test
    @Config(sdk = [33])
    fun clickUsesIntentPathOnApi33() = assertClickLaunches(expectPending = false)

    @Test
    @Config(sdk = [34])
    fun clickUsesPendingIntentPathOnApi34() = assertClickLaunches(expectPending = true)

    @Test
    @Config(sdk = [35])
    fun clickUsesPendingIntentPathOnApi35() = assertClickLaunches(expectPending = true)

    private fun assertClickLaunches(expectPending: Boolean) {
        installRecorder()
        val service = Robolectric.buildService(QuickCaptureTileService::class.java).create().get()
        service.onClick()
        if (expectPending) {
            assertEquals(1, pendingLaunches.size)
            assertEquals(0, intentLaunches.size)
        } else {
            assertEquals(1, intentLaunches.size)
            assertEquals(0, pendingLaunches.size)
            assertEquals(
                dev.flapboard.android.MainActivity.ACTION_QUICK_CAPTURE,
                intentLaunches.single().action,
            )
        }
    }
}
