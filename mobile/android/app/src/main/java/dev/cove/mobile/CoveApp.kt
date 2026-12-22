package dev.cove.mobile

import android.app.Application
import dev.cove.mobile.data.AndroidBiometricAuthenticator
import dev.cove.mobile.data.AndroidCovePrefsStore
import dev.cove.mobile.data.AndroidNotificationHelper
import dev.cove.mobile.data.CoveAppUpdater
import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.service.CoveKeepAliveService
import dev.cove.mobile.store.CoveStore
import java.io.File

class CoveApp : Application() {
    lateinit var biometricAuth: AndroidBiometricAuthenticator
        private set
    lateinit var store: CoveStore
        private set

    override fun onCreate() {
        super.onCreate()
        biometricAuth = AndroidBiometricAuthenticator()
        val prefs = AndroidCovePrefsStore(this)
        val notifier = AndroidNotificationHelper(this)
        val updater = CoveAppUpdater(repoSlug = BuildConfig.GITHUB_REPO)
        store = CoveStore(
            client = null,
            prefs = prefs,
            authenticator = biometricAuth,
            notifier = notifier,
            updater = updater,
            appVersion = BuildConfig.VERSION_NAME,
            updatesDirProvider = { File(cacheDir, "updates") },
            imageCacheDirProvider = { File(cacheDir, "cove-chat-images") },
            l10nFactory = { lang -> CoveL10n.fromContext(this, lang) },
            onKeepAliveChanged = { snapshot -> CoveKeepAliveService.sync(this, snapshot) }
        )
    }
}
