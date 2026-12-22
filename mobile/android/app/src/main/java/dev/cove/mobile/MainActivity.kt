package dev.cove.mobile

import android.content.Intent
import android.content.res.Configuration
import android.graphics.Color
import android.os.Bundle
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.core.view.WindowCompat
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.lifecycleScope
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.AppThemeMode
import dev.cove.mobile.ui.screens.RootScreen
import dev.cove.mobile.ui.theme.CoveTheme
import kotlinx.coroutines.launch

class MainActivity : FragmentActivity() {
    private val coveApp: CoveApp get() = application as CoveApp

    private fun applySystemBars(isDark: Boolean) {
        val barStyle = if (isDark) {
            SystemBarStyle.dark(Color.TRANSPARENT)
        } else {
            SystemBarStyle.light(Color.TRANSPARENT, Color.TRANSPARENT)
        }
        enableEdgeToEdge(statusBarStyle = barStyle, navigationBarStyle = barStyle)
        WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = !isDark
            isAppearanceLightNavigationBars = !isDark
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val systemDark = (resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK) == Configuration.UI_MODE_NIGHT_YES
        val initialDark = when (coveApp.store.state.value.themeMode) {
            AppThemeMode.SYSTEM -> systemDark
            AppThemeMode.LIGHT -> false
            AppThemeMode.DARK -> true
        }
        applySystemBars(initialDark)
        coveApp.biometricAuth.attach(this)

        setContent {
            val state by coveApp.store.state.collectAsState()
            val l10n = CoveL10n.fromContext(this@MainActivity, state.language)
            val isDark = when (state.themeMode) {
                AppThemeMode.SYSTEM -> isSystemInDarkTheme()
                AppThemeMode.LIGHT -> false
                AppThemeMode.DARK -> true
            }

            LaunchedEffect(isDark) {
                applySystemBars(isDark)
            }

            LaunchedEffect(Unit) {
                coveApp.store.bootstrap()
                intent?.dataString?.let { coveApp.store.handleDeepLink(it) }
            }

            CoveTheme(themeMode = state.themeMode, l10n = l10n) {
                RootScreen(store = coveApp.store)
            }
        }
    }

    override fun onResume() {
        super.onResume()
        coveApp.store.inForeground = true
        coveApp.biometricAuth.attach(this)
        lifecycleScope.launch {
            coveApp.store.onForegroundResume()
        }
    }

    override fun onPause() {
        coveApp.store.inForeground = false
        super.onPause()
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        intent.dataString?.let { coveApp.store.handleDeepLink(it) }
    }
}
