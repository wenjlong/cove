package dev.cove.mobile.data

import android.content.Context
import android.content.SharedPreferences
import android.provider.Settings
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import android.util.Log
import dev.cove.mobile.model.AgentProvider
import dev.cove.mobile.model.AppLanguage
import dev.cove.mobile.model.AppThemeMode
import dev.cove.mobile.model.PairedHostCredentials
import dev.cove.mobile.model.PermissionMode
import dev.cove.mobile.model.SavedHost
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.Json
import java.security.KeyStore
import java.security.MessageDigest
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

internal fun pairingClientId(stored: String?, androidId: String?): String {
    // Keep existing installations paired under their original UUID.
    if (!stored.isNullOrBlank()) return stored
    if (androidId.isNullOrBlank()) return UUID.randomUUID().toString()
    val digest = MessageDigest.getInstance("SHA-256")
        .digest("dev.cove.mobile:pairing:$androidId".toByteArray(Charsets.UTF_8))
    return digest.joinToString("") { "%02x".format(it) }
}

internal fun hostIdForBaseUrl(raw: String): String {
    val normalized = LiveCoveServeClient.normalizeBaseUrl(raw)?.toString()?.trimEnd('/')
    if (!normalized.isNullOrEmpty()) return normalized
    return raw.trim().trimEnd('/').ifEmpty { raw.trim() }
}

internal fun savedHostId(creds: PairedHostCredentials): String = hostIdForBaseUrl(creds.baseURL)

internal fun sameHostBaseUrl(a: String, b: String): Boolean =
    hostIdForBaseUrl(a).equals(hostIdForBaseUrl(b), ignoreCase = true)

interface CovePrefsStore {
    fun loadCredentials(): PairedHostCredentials?
    fun saveCredentials(creds: PairedHostCredentials)
    fun clearCredentials()

    // Multi-host credential list (defaults preserve single-host implementations).
    fun loadSavedHosts(): List<SavedHost> =
        loadCredentials()?.let { listOf(SavedHost(savedHostId(it), it)) }.orEmpty()

    fun loadActiveHostId(): String? = loadCredentials()?.let(::savedHostId)

    /** Saves or updates a host and makes it the active host. */
    fun saveHost(hostId: String, creds: PairedHostCredentials): SavedHost {
        saveCredentials(creds)
        return SavedHost(hostId.ifBlank { savedHostId(creds) }, creds)
    }

    /** Activates a saved host and returns its credentials, or null when missing. */
    fun setActiveHost(hostId: String): PairedHostCredentials? =
        loadCredentials()?.takeIf { savedHostId(it) == hostId }

    /** Removes a saved host. Removing the active host clears the active selection. */
    fun removeHost(hostId: String): Boolean {
        val current = loadCredentials() ?: return false
        if (savedHostId(current) != hostId) return false
        clearCredentials()
        return true
    }

    fun getOrCreateClientId(): String

    var themeMode: AppThemeMode
    var language: AppLanguage
    var notifyApprovals: Boolean
    var backgroundKeepAlive: Boolean
    var requireBiometrics: Boolean
    var permissionMode: PermissionMode
    var lastTaskRepoPath: String?
    var lastTaskAgent: String?
    fun taskPermission(provider: AgentProvider): String?
    fun saveTaskPermission(provider: AgentProvider, value: String)
}

/** Pure in-memory store for deterministic JVM unit tests. */
class InMemoryPrefsStore : CovePrefsStore {
    private val hosts = mutableListOf<SavedHost>()
    private var activeId: String? = null
    private var clientId: String = "test-client-" + UUID.randomUUID().toString()

    override fun loadCredentials(): PairedHostCredentials? =
        activeId?.let { id -> hosts.firstOrNull { it.id == id }?.credentials }

    override fun saveCredentials(creds: PairedHostCredentials) {
        saveHost(savedHostId(creds), creds)
    }

    override fun clearCredentials() {
        hosts.clear()
        activeId = null
    }

    override fun loadSavedHosts(): List<SavedHost> = hosts.toList()

    override fun loadActiveHostId(): String? = activeId

    override fun saveHost(hostId: String, creds: PairedHostCredentials): SavedHost {
        val resolvedId = hostId.ifBlank { savedHostId(creds) }
        val saved = SavedHost(resolvedId, creds)
        val existing = hosts.indexOfFirst { it.id == resolvedId || sameHostBaseUrl(it.credentials.baseURL, creds.baseURL) }
        if (existing >= 0) hosts[existing] = saved else hosts.add(saved)
        activeId = resolvedId
        return saved
    }

    override fun setActiveHost(hostId: String): PairedHostCredentials? {
        val host = hosts.firstOrNull { it.id == hostId } ?: return null
        activeId = hostId
        return host.credentials
    }

    override fun removeHost(hostId: String): Boolean {
        val index = hosts.indexOfFirst { it.id == hostId }
        if (index < 0) return false
        hosts.removeAt(index)
        if (activeId == hostId) activeId = null
        return true
    }

    override fun getOrCreateClientId(): String = clientId

    override var themeMode: AppThemeMode = AppThemeMode.SYSTEM
    override var language: AppLanguage = AppLanguage.SYSTEM
    override var notifyApprovals: Boolean = true
    override var backgroundKeepAlive: Boolean = false
    override var requireBiometrics: Boolean = true
    override var permissionMode: PermissionMode = PermissionMode.HOST
    override var lastTaskRepoPath: String? = null
    override var lastTaskAgent: String? = null
    private val taskPermissions = mutableMapOf<AgentProvider, String>()
    override fun taskPermission(provider: AgentProvider): String? = taskPermissions[provider]
    override fun saveTaskPermission(provider: AgentProvider, value: String) { taskPermissions[provider] = value }
}

@Serializable
internal data class StoredCredsDTO(
    val baseURL: String,
    val token: String,
    val deviceID: String,
    val hostName: String
) {
    fun toCredentials() = PairedHostCredentials(baseURL, token, deviceID, hostName)
}

@Serializable
internal data class StoredHostDTO(
    val id: String,
    val baseURL: String,
    val token: String,
    val deviceID: String,
    val hostName: String
) {
    fun toCredentials() = PairedHostCredentials(baseURL, token, deviceID, hostName)

    companion object {
        fun from(id: String, creds: PairedHostCredentials) = StoredHostDTO(
            id = id,
            baseURL = creds.baseURL,
            token = creds.token,
            deviceID = creds.deviceID,
            hostName = creds.hostName
        )
    }
}

@Serializable
internal data class StoredHostsEnvelope(
    val version: Int = 2,
    val hosts: List<StoredHostDTO> = emptyList()
)

/** Minimal key/value seam over SharedPreferences so credential migration is unit-testable. */
internal interface PrefsKeyValue {
    fun getString(key: String): String?
    fun putString(key: String, value: String): Boolean
    fun remove(key: String): Boolean
}

internal interface PrefsBlobCipher {
    /** Returns Base64(encrypted), Base64(iv). */
    fun encrypt(plain: ByteArray): Pair<String, String>
    fun decrypt(encryptedBase64: String, ivBase64: String): ByteArray
}

/**
 * Encrypted multi-host credential storage with lazy migration from the legacy
 * single-host `creds_enc`/`creds_iv` format. `client_id` and user preferences
 * live outside this class and are never rewritten during migration.
 */
internal class HostCredentialStore(
    private val kv: PrefsKeyValue,
    private val cipher: PrefsBlobCipher,
    private val json: Json = Json { ignoreUnknownKeys = true }
) {
    companion object {
        private const val TAG = "CoveSecureStore"
        const val PREF_CREDS_ENC = "creds_enc"
        const val PREF_CREDS_IV = "creds_iv"
        const val PREF_HOSTS_ENC = "hosts_enc"
        const val PREF_HOSTS_IV = "hosts_iv"
        const val PREF_ACTIVE_HOST_ID = "active_host_id"
    }

    private fun <T> guardedRead(block: () -> T): T = try {
        block()
    } catch (e: IllegalStateException) {
        throw e
    } catch (e: Exception) {
        Log.e(TAG, "Failed to decrypt stored host credentials", e)
        throw IllegalStateException("Failed to decrypt stored host credentials", e)
    }

    private fun <T> guardedWrite(block: () -> T): T = try {
        block()
    } catch (e: IllegalStateException) {
        throw e
    } catch (e: Exception) {
        Log.e(TAG, "Failed to save host credentials", e)
        throw IllegalStateException("Failed to save host credentials", e)
    }

    private fun readEnvelopeRaw(): StoredHostsEnvelope? {
        val enc = kv.getString(PREF_HOSTS_ENC) ?: return null
        val iv = kv.getString(PREF_HOSTS_IV) ?: return null
        val plain = cipher.decrypt(enc, iv)
        return json.decodeFromString(StoredHostsEnvelope.serializer(), String(plain, Charsets.UTF_8))
    }

    private fun readLegacyRaw(): PairedHostCredentials? {
        val enc = kv.getString(PREF_CREDS_ENC) ?: return null
        val iv = kv.getString(PREF_CREDS_IV) ?: return null
        val plain = cipher.decrypt(enc, iv)
        val dto = json.decodeFromString(StoredCredsDTO.serializer(), String(plain, Charsets.UTF_8))
        return dto.toCredentials()
    }

    private fun writeEnvelope(envelope: StoredHostsEnvelope) {
        val plain = json.encodeToString(StoredHostsEnvelope.serializer(), envelope).toByteArray(Charsets.UTF_8)
        val (enc, iv) = cipher.encrypt(plain)
        val prevEnc = kv.getString(PREF_HOSTS_ENC)
        val prevIv = kv.getString(PREF_HOSTS_IV)
        val encOk = kv.putString(PREF_HOSTS_ENC, enc)
        val ivOk = encOk && kv.putString(PREF_HOSTS_IV, iv)
        if (!encOk || !ivOk) {
            if (prevEnc != null && prevIv != null) {
                kv.putString(PREF_HOSTS_ENC, prevEnc)
                kv.putString(PREF_HOSTS_IV, prevIv)
            } else {
                kv.remove(PREF_HOSTS_ENC)
                kv.remove(PREF_HOSTS_IV)
            }
            throw IllegalStateException("Failed to commit encrypted host credentials")
        }
        // Legacy keys are only removed after the new encrypted envelope is durable.
        kv.remove(PREF_CREDS_ENC)
        kv.remove(PREF_CREDS_IV)
    }

    private fun writeActiveId(id: String) {
        if (!kv.putString(PREF_ACTIVE_HOST_ID, id)) {
            throw IllegalStateException("Failed to commit encrypted host credentials")
        }
    }

    /** Loads the encrypted envelope, performing one-time legacy migration and active-id repair. */
    private fun ensureEnvelope(): StoredHostsEnvelope? {
        val existing = readEnvelopeRaw()
        val envelope = if (existing != null) {
            existing
        } else {
            val legacy = readLegacyRaw() ?: return null
            val id = savedHostId(legacy)
            val migrated = StoredHostsEnvelope(hosts = listOf(StoredHostDTO.from(id, legacy)))
            writeEnvelope(migrated)
            writeActiveId(id)
            return migrated
        }
        if (envelope.hosts.isEmpty()) {
            if (kv.getString(PREF_ACTIVE_HOST_ID) != null) kv.remove(PREF_ACTIVE_HOST_ID)
            return envelope
        }
        val active = kv.getString(PREF_ACTIVE_HOST_ID)
        if (active == null) {
            writeActiveId(envelope.hosts.first().id)
        } else if (active.isNotEmpty() && envelope.hosts.none { it.id == active }) {
            writeActiveId(envelope.hosts.first().id)
        }
        return envelope
    }

    private fun resolveActiveId(envelope: StoredHostsEnvelope): String? {
        if (envelope.hosts.isEmpty()) return null
        val active = kv.getString(PREF_ACTIVE_HOST_ID)
        if (active.isNullOrEmpty()) return if (active == "") null else envelope.hosts.first().id
        return active.takeIf { id -> envelope.hosts.any { it.id == id } }
            ?: envelope.hosts.first().id
    }

    fun loadCredentials(): PairedHostCredentials? = guardedRead {
        val envelope = ensureEnvelope() ?: return@guardedRead null
        val activeId = resolveActiveId(envelope) ?: return@guardedRead null
        envelope.hosts.firstOrNull { it.id == activeId }?.toCredentials()
    }

    fun loadSavedHosts(): List<SavedHost> = guardedRead {
        val envelope = ensureEnvelope() ?: return@guardedRead emptyList()
        envelope.hosts.map { SavedHost(it.id, it.toCredentials()) }
    }

    fun loadActiveHostId(): String? = guardedRead {
        val envelope = ensureEnvelope() ?: return@guardedRead null
        resolveActiveId(envelope)
    }

    fun saveHost(hostId: String, creds: PairedHostCredentials): SavedHost = guardedWrite {
        val envelope = ensureEnvelope() ?: StoredHostsEnvelope()
        val resolvedId = hostId.ifBlank { savedHostId(creds) }
        val dto = StoredHostDTO.from(resolvedId, creds)
        val hosts = envelope.hosts.toMutableList()
        val existing = hosts.indexOfFirst { it.id == resolvedId || sameHostBaseUrl(it.baseURL, creds.baseURL) }
        if (existing >= 0) hosts.set(existing, dto) else hosts.add(dto)
        writeEnvelope(envelope.copy(hosts = hosts))
        writeActiveId(resolvedId)
        SavedHost(resolvedId, creds)
    }

    fun saveCredentials(creds: PairedHostCredentials): SavedHost = saveHost(savedHostId(creds), creds)

    fun setActiveHost(hostId: String): PairedHostCredentials? = guardedWrite {
        val envelope = ensureEnvelope() ?: return@guardedWrite null
        val host = envelope.hosts.firstOrNull { it.id == hostId } ?: return@guardedWrite null
        writeActiveId(host.id)
        host.toCredentials()
    }

    fun removeHost(hostId: String): Boolean = guardedWrite {
        val envelope = ensureEnvelope() ?: return@guardedWrite false
        if (envelope.hosts.none { it.id == hostId }) return@guardedWrite false
        val wasActive = resolveActiveId(envelope) == hostId
        val remaining = envelope.hosts.filterNot { it.id == hostId }
        val next = envelope.copy(hosts = remaining)
        if (remaining.isEmpty()) {
            writeEnvelope(next)
            writeActiveId("")
        } else {
            writeEnvelope(next)
            if (wasActive) writeActiveId("")
        }
        true
    }

    fun clearCredentials() {
        runCatching {
            kv.remove(PREF_HOSTS_ENC)
            kv.remove(PREF_HOSTS_IV)
            kv.remove(PREF_ACTIVE_HOST_ID)
            kv.remove(PREF_CREDS_ENC)
            kv.remove(PREF_CREDS_IV)
        }
    }
}

private class SharedPreferencesKeyValue(private val prefs: SharedPreferences) : PrefsKeyValue {
    override fun getString(key: String): String? = prefs.getString(key, null)
    override fun putString(key: String, value: String): Boolean = prefs.edit().putString(key, value).commit()
    override fun remove(key: String): Boolean = prefs.edit().remove(key).commit()
}

private class AndroidKeystoreBlobCipher : PrefsBlobCipher {
    companion object {
        private const val KEY_ALIAS = "cove_mobile_creds_aes_v1"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"

        private fun getOrCreateKey(): SecretKey {
            val ks = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
            (ks.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
            val gen = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
            gen.init(
                KeyGenParameterSpec.Builder(
                    KEY_ALIAS,
                    KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
                )
                    .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                    .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                    .setKeySize(256)
                    .build()
            )
            return gen.generateKey()
        }
    }

    override fun encrypt(plain: ByteArray): Pair<String, String> {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
        val encrypted = cipher.doFinal(plain)
        return Base64.encodeToString(encrypted, Base64.NO_WRAP) to Base64.encodeToString(cipher.iv, Base64.NO_WRAP)
    }

    override fun decrypt(encryptedBase64: String, ivBase64: String): ByteArray {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        val iv = Base64.decode(ivBase64, Base64.NO_WRAP)
        cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(128, iv))
        return cipher.doFinal(Base64.decode(encryptedBase64, Base64.NO_WRAP))
    }
}

/**
 * Persists host credentials encrypted with an Android Keystore AES-256-GCM key,
 * alongside user preferences in private SharedPreferences.
 */
class AndroidCovePrefsStore(context: Context) : CovePrefsStore {
    private val resolver = context.applicationContext.contentResolver
    private val prefs = context.applicationContext.getSharedPreferences("cove_mobile_prefs", Context.MODE_PRIVATE)
    private val credentials = HostCredentialStore(
        kv = SharedPreferencesKeyValue(prefs),
        cipher = AndroidKeystoreBlobCipher()
    )

    companion object {
        private const val PREF_CLIENT_ID = "client_id"
        private const val PREF_THEME = "theme_mode"
        private const val PREF_LANG = "language"
        private const val PREF_NOTIFY = "notify_approvals"
        private const val PREF_KEEP_ALIVE = "background_keep_alive"
        private const val PREF_BIOMETRIC = "require_biometrics"
        private const val PREF_PERM_MODE = "permission_mode"
    }

    override fun loadCredentials(): PairedHostCredentials? = credentials.loadCredentials()

    override fun saveCredentials(creds: PairedHostCredentials) {
        credentials.saveCredentials(creds)
    }

    override fun clearCredentials() {
        credentials.clearCredentials()
    }

    override fun loadSavedHosts(): List<SavedHost> = credentials.loadSavedHosts()

    override fun loadActiveHostId(): String? = credentials.loadActiveHostId()

    override fun saveHost(hostId: String, creds: PairedHostCredentials): SavedHost =
        credentials.saveHost(hostId, creds)

    override fun setActiveHost(hostId: String): PairedHostCredentials? =
        credentials.setActiveHost(hostId)

    override fun removeHost(hostId: String): Boolean = credentials.removeHost(hostId)

    override fun getOrCreateClientId(): String {
        val stored = prefs.getString(PREF_CLIENT_ID, null)
        val id = pairingClientId(stored, Settings.Secure.getString(resolver, Settings.Secure.ANDROID_ID))
        if (id != stored) prefs.edit().putString(PREF_CLIENT_ID, id).apply()
        return id
    }

    override var themeMode: AppThemeMode
        get() = AppThemeMode.fromKey(prefs.getString(PREF_THEME, null))
        set(value) { prefs.edit().putString(PREF_THEME, value.key).apply() }

    override var language: AppLanguage
        get() = AppLanguage.fromTag(prefs.getString(PREF_LANG, null))
        set(value) { prefs.edit().putString(PREF_LANG, value.tag).apply() }

    override var notifyApprovals: Boolean
        get() = prefs.getBoolean(PREF_NOTIFY, true)
        set(value) { prefs.edit().putBoolean(PREF_NOTIFY, value).apply() }

    override var backgroundKeepAlive: Boolean
        get() = prefs.getBoolean(PREF_KEEP_ALIVE, false)
        set(value) { prefs.edit().putBoolean(PREF_KEEP_ALIVE, value).apply() }

    override var requireBiometrics: Boolean
        get() = prefs.getBoolean(PREF_BIOMETRIC, true)
        set(value) { prefs.edit().putBoolean(PREF_BIOMETRIC, value).apply() }

    override fun taskPermission(provider: AgentProvider): String? =
        prefs.getString("task_permission_${provider.apiId}", null)

    override fun saveTaskPermission(provider: AgentProvider, value: String) {
        prefs.edit().putString("task_permission_${provider.apiId}", value).apply()
    }

    override var lastTaskRepoPath: String?
        get() = prefs.getString("last_task_repo_path", null)
        set(value) { prefs.edit().putString("last_task_repo_path", value).apply() }

    override var lastTaskAgent: String?
        get() = prefs.getString("last_task_agent", null)
        set(value) { prefs.edit().putString("last_task_agent", value).apply() }

    override var permissionMode: PermissionMode
        get() = PermissionMode.fromKey(prefs.getString(PREF_PERM_MODE, null))
        set(value) { prefs.edit().putString(PREF_PERM_MODE, value.key).apply() }
}
