package dev.flapboard.android.data

import android.content.Context
import androidx.room.Database
import androidx.room.Room
import androidx.room.RoomDatabase

@Database(entities = [OutboxEntity::class], version = 1, exportSchema = false)
abstract class OutboxDatabase : RoomDatabase() {
    abstract fun outboxDao(): OutboxDao

    companion object {
        @Volatile
        private var instance: OutboxDatabase? = null

        fun getInstance(context: Context): OutboxDatabase =
            instance ?: synchronized(this) {
                instance ?: Room.databaseBuilder(
                    context.applicationContext,
                    OutboxDatabase::class.java,
                    "flapboard_outbox.db",
                ).build().also { instance = it }
            }

        /** Test seam: substitute a database (or null to restore the on-disk singleton). */
        internal fun overrideForTest(database: OutboxDatabase?) {
            synchronized(this) { instance = database }
        }
    }
}
