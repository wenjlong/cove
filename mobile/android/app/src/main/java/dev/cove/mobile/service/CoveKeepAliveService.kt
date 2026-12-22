package dev.cove.mobile.service

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import dev.cove.mobile.MainActivity
import dev.cove.mobile.R

data class KeepAliveSnapshot(
    val active: Boolean,
    val title: String,
    val body: String
)

/**
 * Pure policy helper deciding whether the optional foreground keep-alive service
 * should run (ADR-0003: zero FCM dependency).
 */
fun shouldRunKeepAlive(
    isLiveMode: Boolean,
    userEnabled: Boolean,
    runningCount: Int,
    pendingApprovalCount: Int
): Boolean = isLiveMode && (userEnabled || runningCount > 0 || pendingApprovalCount > 0)

/**
 * Optional foreground service that maintains a visible low-importance ongoing
 * notification so Android keeps the app's SSE stream alive without requiring Google FCM.
 */
class CoveKeepAliveService : Service() {
    companion object {
        const val CHANNEL_ID = "cove_keep_alive"
        const val NOTIFICATION_ID = 41001
        private const val EXTRA_TITLE = "extra_title"
        private const val EXTRA_BODY = "extra_body"

        fun sync(context: Context, snapshot: KeepAliveSnapshot) {
            if (!snapshot.active) {
                stop(context)
                return
            }
            val intent = Intent(context, CoveKeepAliveService::class.java).apply {
                putExtra(EXTRA_TITLE, snapshot.title)
                putExtra(EXTRA_BODY, snapshot.body)
            }
            try {
                ContextCompat.startForegroundService(context, intent)
            } catch (_: IllegalStateException) {
                // Android 12+ may restrict starting a foreground service while backgrounded.
            } catch (_: SecurityException) {
                // Missing runtime notification/foreground permission.
            }
        }

        fun stop(context: Context) {
            runCatching {
                context.stopService(Intent(context, CoveKeepAliveService::class.java))
            }
        }
    }

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        createChannel()
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val title = intent?.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { getString(R.string.app_name) }
        val body = intent?.getStringExtra(EXTRA_BODY).orEmpty()

        val openIntent = Intent(this, MainActivity::class.java).apply {
            this.flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val pending = PendingIntent.getActivity(
            this,
            NOTIFICATION_ID,
            openIntent,
            PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
        )

        val notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_launcher_foreground)
            .setContentTitle(title)
            .setContentText(body)
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setContentIntent(pending)
            .build()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
        return START_STICKY
    }

    private fun createChannel() {
        val manager = getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
        val channel = NotificationChannel(
            CHANNEL_ID,
            "Cove Background Connection",
            NotificationManager.IMPORTANCE_LOW
        ).apply {
            description = "Keeps the self-hosted SSE connection active without Google FCM"
            setShowBadge(false)
        }
        manager.createNotificationChannel(channel)
    }
}
