package dev.cove.mobile

import android.content.Intent
import android.os.Bundle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.lifecycleScope
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.ui.screens.RootScreen
import dev.cove.mobile.ui.theme.CoveTheme
import kotlinx.coroutines.launch

class MainActivity : FragmentActivity() {
    private val coveApp: CoveApp get() = application as CoveApp

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        coveApp.biometricAuth.attach(this)

        setContent {
            val state by coveApp.store.state.collectAsState()
            val l10n = CoveL10n.fromContext(this@MainActivity, state.language)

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
