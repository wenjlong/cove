package dev.cove.mobile.ui.screens

import android.Manifest
import android.content.pm.PackageManager
import android.os.Build
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.core.content.ContextCompat
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.data.AppUpdateState
import dev.cove.mobile.data.CoveAppUpdater
import dev.cove.mobile.model.*
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.store.openTerminals
import dev.cove.mobile.ui.components.*
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@Composable
fun HostSettingsScreen(
    store: CoveStore,
    state: CoveUiState
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var pendingRevoke by remember { mutableStateOf<PairedDeviceInfo?>(null) }
    var pendingRemoveHost by remember { mutableStateOf<SavedHost?>(null) }
    var confirmDisconnect by remember { mutableStateOf(false) }
    var langMenuOpen by remember { mutableStateOf(false) }
    var pendingTestNotification by remember { mutableStateOf(false) }

    val notifPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        val runTest = pendingTestNotification
        pendingTestNotification = false
        if (granted) {
            if (runTest) store.triggerTestNotification()
        } else {
            store.showToast(l10n.t("toast.notifDeniedTitle"), l10n.t("toast.notifDeniedDesc"))
        }
    }

    LaunchedEffect(state.isLiveMode) {
        if (state.isLiveMode) {
            store.refreshDevices()
            store.refreshHostQuota()
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.stage)
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 18.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = l10n.t("host.title"),
                fontSize = 28.sp,
                fontWeight = FontWeight.Bold,
                letterSpacing = (-0.6).sp,
                color = pal.text
            )
            Spacer(Modifier.weight(1f))
            Box(
                modifier = Modifier
                    .size(36.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(10.dp))
                    .clickable { store.setShowQRPairingSheet(true) },
                contentAlignment = Alignment.Center
            ) {
                Icon(Icons.Rounded.QrCodeScanner, contentDescription = l10n.t("host.scanPair"), tint = pal.text, modifier = Modifier.size(18.dp))
            }
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 16.dp)
                .padding(bottom = 112.dp)
        ) {
            HostHeroCard(store = store, state = state, onRequestDisconnect = { confirmDisconnect = true })

            if (state.savedHosts.isNotEmpty() || state.isLiveMode) {
                SettingsSectionTitle(l10n.t("host.savedHostsTitle"))
                SettingsGroupCard {
                    state.savedHosts.forEach { host ->
                        val isActive = host.id == state.activeHostId
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 14.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            Icon(
                                imageVector = Icons.Rounded.Computer,
                                contentDescription = null,
                                tint = if (isActive) pal.text else pal.textSecondary,
                                modifier = Modifier.size(18.dp)
                            )
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                    Text(
                                        text = host.hostName.ifBlank { host.baseURL },
                                        fontSize = 13.5.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = pal.text,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f, fill = false)
                                    )
                                    if (isActive) {
                                        Text(
                                            text = l10n.t("host.currentHost"),
                                            fontSize = 10.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = pal.success,
                                            modifier = Modifier
                                                .clip(CircleShape)
                                                .background(pal.successBg)
                                                .padding(horizontal = 6.dp, vertical = 2.dp)
                                        )
                                    }
                                }
                                Text(
                                    text = host.baseURL,
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = pal.textMuted,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                            if (!isActive) {
                                Text(
                                    text = l10n.t("host.connectHost"),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.text,
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(pal.surfaceMuted)
                                        .clickable { scope.launch { store.switchHost(host.id) } }
                                        .padding(horizontal = 10.dp, vertical = 5.dp)
                                )
                            }
                            Box(
                                modifier = Modifier
                                    .size(28.dp)
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(pal.dangerBg)
                                    .clickable { pendingRemoveHost = host },
                                contentAlignment = Alignment.Center
                            ) {
                                Icon(
                                    imageVector = Icons.Rounded.DeleteOutline,
                                    contentDescription = l10n.t("host.removeHost"),
                                    tint = pal.danger,
                                    modifier = Modifier.size(16.dp)
                                )
                            }
                        }
                        HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                    }
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { store.setShowQRPairingSheet(true) }
                            .padding(horizontal = 14.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp)
                    ) {
                        Icon(Icons.Rounded.Add, null, tint = pal.textSecondary, modifier = Modifier.size(18.dp))
                        Text(
                            text = l10n.t("host.addHost"),
                            fontSize = 13.5.sp,
                            fontWeight = FontWeight.Medium,
                            color = pal.text,
                            modifier = Modifier.weight(1f)
                        )
                        Icon(Icons.Rounded.QrCodeScanner, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                    }
                }
            }

            if (state.isLiveMode && state.hostQuotaSupported) {
                val quotaError = state.hostQuotaError
                SettingsSectionTitle(l10n.t("quota.title"))
                SettingsGroupCard {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 14.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp)
                    ) {
                        Text(
                            text = when {
                                state.hostQuotaLoading -> l10n.t("quota.loading")
                                quotaError != null -> quotaError
                                state.hostQuota.isEmpty() -> l10n.t("quota.empty")
                                else -> l10n.t("quota.title")
                            },
                            fontSize = 12.sp,
                            color = if (quotaError != null) pal.danger else pal.textMuted,
                            modifier = Modifier.weight(1f)
                        )
                        Text(
                            text = l10n.t("quota.refresh"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Medium,
                            color = pal.textSecondary,
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .clickable(enabled = !state.hostQuotaLoading) {
                                    scope.launch { store.refreshHostQuota() }
                                }
                                .padding(horizontal = 8.dp, vertical = 4.dp)
                        )
                    }
                    state.hostQuota.forEach { entry ->
                        HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 14.dp, vertical = 11.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Text(
                                    text = entry.label,
                                    fontSize = 13.5.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = pal.text
                                )
                                val detail = when {
                                    entry.status == "ok" && entry.summary.isNotBlank() -> entry.summary
                                    entry.error.isNotBlank() -> entry.error
                                    else -> entry.status
                                }
                                if (detail.isNotBlank()) {
                                    Text(detail, fontSize = 11.5.sp, color = pal.textMuted, lineHeight = 16.sp)
                                }
                                if (entry.resetText.isNotBlank()) {
                                    Text(
                                        text = l10n.tf("quota.reset", mapOf("time" to entry.resetText)),
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = pal.textMuted
                                    )
                                }
                            }
                        }
                    }
                }
            }

            if (state.supportsTerminals) {
                SettingsSectionTitle(l10n.t("terminal.sessionsTitle"))
                SettingsGroupCard {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { store.openTerminals(null) }
                            .padding(horizontal = 14.dp, vertical = 12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp)
                    ) {
                        Icon(Icons.Rounded.Terminal, null, tint = pal.textSecondary, modifier = Modifier.size(18.dp))
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(l10n.t("terminal.title"), fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
                            Text(l10n.t("terminal.openHostDesc"), fontSize = 11.5.sp, color = pal.textMuted, lineHeight = 16.sp)
                        }
                        Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(18.dp))
                    }
                }
            }

            SettingsSectionTitle(l10n.t("host.secPush"))
            SettingsGroupCard {
                SettingsToggleRow(
                    title = l10n.t("host.notifyApprovals"),
                    subtitle = l10n.t("host.notifyApprovalsDesc"),
                    checked = state.notifyApprovals,
                    onCheckedChange = { on ->
                        store.setNotifyApprovals(on)
                        if (on && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                            pendingTestNotification = false
                            notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                        }
                    }
                )
                HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                SettingsToggleRow(
                    title = l10n.t("host.backgroundKeepAlive"),
                    subtitle = l10n.t("host.backgroundKeepAliveDesc"),
                    checked = state.backgroundKeepAlive,
                    onCheckedChange = { on ->
                        store.setBackgroundKeepAlive(on)
                        if (on && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                            pendingTestNotification = false
                            notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                        }
                    }
                )
                HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable {
                            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                                val granted = ContextCompat.checkSelfPermission(
                                    context,
                                    Manifest.permission.POST_NOTIFICATIONS
                                ) == PackageManager.PERMISSION_GRANTED
                                if (granted) {
                                    store.triggerTestNotification()
                                } else {
                                    pendingTestNotification = true
                                    notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                                }
                            } else {
                                store.triggerTestNotification()
                            }
                        }
                        .padding(14.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(l10n.t("host.testPush"), fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
                        Text(l10n.t("host.testPushDesc"), fontSize = 11.5.sp, color = pal.textMuted)
                    }
                    Icon(Icons.Rounded.NotificationsActive, null, tint = pal.textSecondary, modifier = Modifier.size(18.dp))
                }
            }

            if (state.isLiveMode && state.pairedDevices.isNotEmpty()) {
                SettingsSectionTitle(l10n.t("host.secDevices"))
                SettingsGroupCard {
                    state.pairedDevices.forEachIndexed { idx, dev ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 14.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            Icon(
                                imageVector = Icons.Rounded.Smartphone,
                                contentDescription = null,
                                tint = if (dev.isCurrentDevice) pal.text else pal.textSecondary,
                                modifier = Modifier.size(18.dp)
                            )
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                    Text(
                                        text = dev.name,
                                        fontSize = 13.5.sp,
                                        fontWeight = FontWeight.Medium,
                                        color = pal.text,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis
                                    )
                                    if (dev.isCurrentDevice) {
                                        Text(
                                            text = l10n.t("host.thisDevice"),
                                            fontSize = 10.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = pal.success,
                                            modifier = Modifier
                                                .clip(CircleShape)
                                                .background(pal.successBg)
                                                .padding(horizontal = 6.dp, vertical = 2.dp)
                                        )
                                    }
                                }
                                if (dev.lastSeenText.isNotEmpty()) {
                                    Text(
                                        text = l10n.tf("host.lastSeen", mapOf("time" to dev.lastSeenText)),
                                        fontSize = 11.sp,
                                        color = pal.textMuted
                                    )
                                }
                            }
                            if (!dev.isCurrentDevice) {
                                Text(
                                    text = l10n.t("host.revokeDevice"),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.danger,
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(pal.dangerBg)
                                        .clickable { pendingRevoke = dev }
                                        .padding(horizontal = 10.dp, vertical = 5.dp)
                                )
                            }
                        }
                        if (idx < state.pairedDevices.lastIndex) {
                            HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                        }
                    }
                }
            }

            SettingsSectionTitle(l10n.t("host.secSecurityAppearance"))
            SettingsGroupCard {
                SettingsToggleRow(
                    title = l10n.t("host.faceID"),
                    subtitle = l10n.t("host.faceIDDesc"),
                    checked = state.requireBiometrics,
                    onCheckedChange = { store.setRequireBiometrics(it) }
                )
                HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                Column(
                    modifier = Modifier.padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(9.dp)
                ) {
                    Text(l10n.t("host.appearance"), fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
                    CoveSegmented(
                        options = AppThemeMode.entries,
                        selected = state.themeMode,
                        onSelect = { store.setThemeMode(it) },
                        labelOf = { l10n.t(it.i18nKey) }
                    )
                }
                HorizontalDivider(modifier = Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { langMenuOpen = true }
                        .padding(horizontal = 14.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text(l10n.t("host.language"), fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
                    Spacer(Modifier.weight(1f))
                    Box {
                        val curLabel = if (state.language == AppLanguage.SYSTEM) {
                            l10n.tf("host.langSystem", mapOf("lang" to l10n.resolvedLocale.nativeName))
                        } else state.language.nativeName

                        Row(
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .background(pal.surfaceMuted)
                                .border(1.dp, pal.borderSubtle, RoundedCornerShape(8.dp))
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(4.dp)
                        ) {
                            Text(curLabel, fontSize = 12.5.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
                            Icon(Icons.Rounded.UnfoldMore, null, tint = pal.textMuted, modifier = Modifier.size(14.dp))
                        }
                        DropdownMenu(
                            expanded = langMenuOpen,
                            onDismissRequest = { langMenuOpen = false },
                            containerColor = pal.surface
                        ) {
                            DropdownMenuItem(
                                text = {
                                    Text(
                                        l10n.tf("host.langSystem", mapOf("lang" to l10n.resolvedLocale.nativeName)),
                                        color = pal.text,
                                        fontWeight = if (state.language == AppLanguage.SYSTEM) FontWeight.SemiBold else FontWeight.Normal
                                    )
                                },
                                trailingIcon = if (state.language == AppLanguage.SYSTEM) {
                                    { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) }
                                } else null,
                                onClick = {
                                    store.setLanguage(AppLanguage.SYSTEM)
                                    langMenuOpen = false
                                }
                            )
                            HorizontalDivider(color = pal.borderSubtle)
                            AppLanguage.bundledLocales.forEach { lang ->
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            lang.nativeName,
                                            color = pal.text,
                                            fontWeight = if (state.language == lang) FontWeight.SemiBold else FontWeight.Normal
                                        )
                                    },
                                    trailingIcon = if (state.language == lang) {
                                        { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) }
                                    } else null,
                                    onClick = {
                                        store.setLanguage(lang)
                                        langMenuOpen = false
                                    }
                                )
                            }
                        }
                    }
                }
            }

            SettingsSectionTitle(l10n.t("update.sectionTitle"))
            AppUpdateCard(store = store, state = state)
        }
    }

    if (confirmDisconnect) {
        AlertDialog(
            onDismissRequest = { confirmDisconnect = false },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = {
                Text(
                    l10n.tf("host.disconnectConfirmTitle", mapOf("name" to (state.host?.name ?: "Host"))),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.text
                )
            },
            text = { Text(l10n.t("host.disconnectConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    confirmDisconnect = false
                    store.disconnectHost()
                }) {
                    Text(l10n.t("host.disconnect"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { confirmDisconnect = false }) {
                    Text(l10n.t("common.cancel"), color = pal.textSecondary)
                }
            }
        )
    }

    pendingRemoveHost?.let { host ->
        AlertDialog(
            onDismissRequest = { pendingRemoveHost = null },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = {
                Text(
                    l10n.tf("host.removeHostConfirmTitle", mapOf("name" to host.hostName.ifBlank { host.baseURL })),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.text
                )
            },
            text = { Text(l10n.t("host.removeHostConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    val target = host
                    pendingRemoveHost = null
                    if (target.id == state.activeHostId) {
                        store.disconnectHost()
                    } else {
                        scope.launch { store.removeSavedHost(target.id) }
                    }
                }) {
                    Text(l10n.t("host.removeHost"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingRemoveHost = null }) {
                    Text(l10n.t("common.cancel"), color = pal.textSecondary)
                }
            }
        )
    }

    pendingRevoke?.let { dev ->
        AlertDialog(
            onDismissRequest = { pendingRevoke = null },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            title = {
                Text(
                    l10n.tf("host.revokeConfirmTitle", mapOf("name" to dev.name)),
                    fontSize = 16.sp,
                    fontWeight = FontWeight.SemiBold
                )
            },
            confirmButton = {
                TextButton(onClick = {
                    val id = dev.id
                    pendingRevoke = null
                    scope.launch { store.revokeDevice(id) }
                }) {
                    Text(l10n.t("host.revokeDevice"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingRevoke = null }) {
                    Text(l10n.t("common.cancel"), color = pal.textSecondary)
                }
            }
        )
    }
}

@Composable
private fun HostHeroCard(store: CoveStore, state: CoveUiState, onRequestDisconnect: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val host = state.host

    if (host != null) {
        val conn = state.connectionState
        val badgeColor = when (conn) {
            HostConnectionState.LIVE -> pal.success
            HostConnectionState.RECONNECTING -> pal.warning
            else -> pal.danger
        }
        val badgeBg = when (conn) {
            HostConnectionState.LIVE -> pal.successBg
            HostConnectionState.RECONNECTING -> pal.warningBg
            else -> pal.dangerBg
        }
        val badgeText = when (conn) {
            HostConnectionState.LIVE -> l10n.t("host.statusLive")
            HostConnectionState.RECONNECTING -> l10n.t("host.statusReconnecting")
            else -> l10n.t("host.statusOffline")
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(18.dp))
                .background(pal.surface)
                .border(1.dp, pal.border, RoundedCornerShape(18.dp))
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Row(verticalAlignment = Alignment.Top) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(host.name, fontSize = 16.5.sp, fontWeight = FontWeight.Bold, color = pal.text)
                    Text(
                        text = host.tailscaleHost,
                        fontSize = 11.5.sp,
                        fontFamily = FontFamily.Monospace,
                        color = pal.textMuted,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                }
                Row(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(badgeBg)
                        .padding(horizontal = 9.dp, vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp)
                ) {
                    Box(modifier = Modifier.size(7.dp).clip(CircleShape).background(badgeColor))
                    Text(badgeText, fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = badgeColor)
                }
            }

            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                MetricBox(l10n.t("host.metricLatency"), "${host.latencyMs}ms", pal.text, mono = true, modifier = Modifier.weight(1f))
                MetricBox(
                    l10n.t("host.metricChannel"),
                    if (host.sseConnected) l10n.t("host.channelOnline") else l10n.t("host.channelReconnecting"),
                    if (host.sseConnected) pal.success else pal.warning,
                    mono = false,
                    modifier = Modifier.weight(1f)
                )
                MetricBox("cove serve", host.version.ifEmpty { "dev" }, pal.text, mono = true, modifier = Modifier.weight(1f))
            }

            // Latency sparkline
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(11.dp))
                    .background(pal.surfaceMuted)
                    .border(1.dp, pal.borderSubtle, RoundedCornerShape(11.dp))
                    .padding(horizontal = 11.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                val sparkText = when (conn) {
                    HostConnectionState.LIVE -> l10n.t("host.sparkLive")
                    HostConnectionState.RECONNECTING -> l10n.t("host.sparkReconnecting")
                    else -> l10n.t("host.sparkOffline")
                }
                Text(sparkText, fontSize = 11.sp, color = pal.textMuted, modifier = Modifier.weight(1f))
                Canvas(modifier = Modifier.size(width = 96.dp, height = 18.dp)) {
                    val pts = host.latencyHistory
                    if (pts.size >= 2) {
                        val minV = (pts.minOrNull() ?: 10.0) - 2.0
                        val maxV = (pts.maxOrNull() ?: 24.0) + 2.0
                        val span = maxOf(maxV - minV, 1.0)
                        val p = Path()
                        pts.forEachIndexed { idx, v ->
                            val x = size.width * idx / (pts.size - 1)
                            val y = size.height * (1.0 - (v - minV) / span).toFloat()
                            if (idx == 0) p.moveTo(x, y) else p.lineTo(x, y)
                        }
                        drawPath(p, color = badgeColor, style = Stroke(width = 4f, cap = StrokeCap.Round, join = StrokeJoin.Round))
                    }
                }
            }

            if (state.isConnectedOverPlainHttp) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(pal.warningBg)
                        .border(1.dp, pal.warning.copy(alpha = 0.28f), RoundedCornerShape(11.dp))
                        .padding(horizontal = 11.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Icon(
                        imageVector = Icons.Rounded.LockOpen,
                        contentDescription = null,
                        tint = pal.warning,
                        modifier = Modifier.size(15.dp)
                    )
                    Text(
                        text = l10n.t("security.plainHttpWarning"),
                        fontSize = 11.5.sp,
                        color = pal.textSecondary,
                        lineHeight = 16.sp
                    )
                }
            }

            if (state.authExpired) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(pal.dangerBg)
                        .border(1.dp, pal.danger.copy(alpha = 0.28f), RoundedCornerShape(11.dp))
                        .padding(horizontal = 11.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Icon(
                        imageVector = Icons.Rounded.ErrorOutline,
                        contentDescription = null,
                        tint = pal.danger,
                        modifier = Modifier.size(16.dp)
                    )
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                        Text(
                            text = l10n.t("toast.authExpiredTitle"),
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = pal.danger
                        )
                        Text(
                            text = l10n.t("toast.authExpiredDesc"),
                            fontSize = 11.sp,
                            color = pal.textSecondary
                        )
                    }
                }
            }

            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                if (state.authExpired) {
                    CovePrimaryButton(
                        l10n.t("host.scanPair"),
                        icon = Icons.Rounded.QrCodeScanner,
                        modifier = Modifier.weight(1f)
                    ) {
                        store.setShowQRPairingSheet(true)
                    }
                } else if (conn != HostConnectionState.LIVE) {
                    CovePrimaryButton(l10n.t("host.reconnectNow"), modifier = Modifier.weight(1f)) {
                        scope.launch { store.reconnectNow() }
                    }
                } else {
                    CovePrimaryButton(l10n.t("host.addHost"), modifier = Modifier.weight(1f)) {
                        store.setShowQRPairingSheet(true)
                    }
                }
                CoveSecondaryButton(l10n.t("host.disconnect"), modifier = Modifier.weight(1f)) {
                    onRequestDisconnect()
                }
            }
        }
    } else {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(18.dp))
                .background(pal.surface)
                .border(1.dp, pal.border, RoundedCornerShape(18.dp))
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                CoveLogoMark(size = 34.dp)
                Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Text(l10n.t("host.unpairedTitle"), fontSize = 16.sp, fontWeight = FontWeight.Bold, color = pal.text)
                    Text(l10n.t("host.unpairedDesc"), fontSize = 12.sp, color = pal.textSecondary)
                }
            }
            CovePrimaryButton(l10n.t("inbox.connectCTA"), icon = Icons.Rounded.QrCodeScanner, modifier = Modifier.fillMaxWidth()) {
                store.setShowQRPairingSheet(true)
            }
        }
    }
}

@Composable
private fun MetricBox(label: String, value: String, accent: Color, mono: Boolean, modifier: Modifier = Modifier) {
    val pal = LocalCovePalette.current
    Column(
        modifier = modifier
            .clip(RoundedCornerShape(12.dp))
            .background(pal.surfaceMuted)
            .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
            .padding(horizontal = 10.dp, vertical = 9.dp),
        verticalArrangement = Arrangement.spacedBy(2.dp)
    ) {
        Text(label, fontSize = 10.5.sp, color = pal.textMuted, maxLines = 1)
        Text(
            text = value,
            fontSize = 13.sp,
            fontWeight = FontWeight.Bold,
            fontFamily = if (mono) FontFamily.Monospace else FontFamily.Default,
            color = accent,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
    }
}

@Composable
private fun SettingsSectionTitle(text: String) {
    val pal = LocalCovePalette.current
    Text(
        text = text,
        fontSize = 12.sp,
        fontWeight = FontWeight.SemiBold,
        color = pal.textMuted,
        modifier = Modifier.padding(start = 4.dp, top = 16.dp, bottom = 8.dp)
    )
}

@Composable
private fun SettingsGroupCard(content: @Composable ColumnScope.() -> Unit) {
    val pal = LocalCovePalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(18.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(18.dp)),
        content = content
    )
}

@Composable
private fun SettingsToggleRow(
    title: String,
    subtitle: String,
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit
) {
    val pal = LocalCovePalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Text(title, fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
            Text(subtitle, fontSize = 11.5.sp, color = pal.textMuted, lineHeight = 16.sp)
        }
        Switch(
            checked = checked,
            onCheckedChange = onCheckedChange,
            colors = SwitchDefaults.colors(
                checkedThumbColor = pal.primaryText,
                checkedTrackColor = pal.primaryBg,
                uncheckedThumbColor = pal.surface,
                uncheckedTrackColor = pal.borderStrong,
                uncheckedBorderColor = Color.Transparent
            )
        )
    }
}

@Composable
private fun AppUpdateCard(store: CoveStore, state: CoveUiState) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()

    SettingsGroupCard {
        Column(
            modifier = Modifier.fillMaxWidth().padding(14.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    val title = when (val u = state.updateState) {
                        is AppUpdateState.Available -> l10n.tf("update.availableTitle", mapOf("version" to u.release.version))
                        is AppUpdateState.Downloading -> l10n.tf("update.downloading", mapOf("pct" to "${(u.progress * 100).toInt()}"))
                        is AppUpdateState.ReadyToInstall -> l10n.tf("update.availableTitle", mapOf("version" to u.release.version))
                        is AppUpdateState.UpToDate -> l10n.t("update.upToDate")
                        else -> l10n.t("update.sectionTitle")
                    }
                    val subtitle = when (val u = state.updateState) {
                        is AppUpdateState.Error -> u.message
                        else -> l10n.tf("update.currentVersion", mapOf("version" to state.appVersion))
                    }
                    Text(title, fontSize = 13.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
                    Text(
                        text = subtitle,
                        fontSize = 11.5.sp,
                        fontFamily = FontFamily.Monospace,
                        color = if (state.updateState is AppUpdateState.Error) pal.danger else pal.textMuted,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis
                    )
                }

                when (val u = state.updateState) {
                    is AppUpdateState.Checking -> {
                        CircularProgressIndicator(modifier = Modifier.size(18.dp), strokeWidth = 2.dp, color = pal.text)
                    }
                    is AppUpdateState.Available -> {
                        CovePrimaryButton(l10n.t("update.downloadInstall"), minHeight = 36.dp) {
                            scope.launch {
                                val file = store.downloadAppUpdate(u.release)
                                if (file != null) {
                                    val launched = CoveAppUpdater.launchApkInstaller(context, file)
                                    if (!launched) {
                                        store.showToast(l10n.t("update.permRequiredTitle"), l10n.t("update.permRequiredDesc"))
                                    }
                                }
                            }
                        }
                    }
                    is AppUpdateState.Downloading -> {
                        Text(
                            text = "${(u.progress * 100).toInt()}%",
                            fontSize = 12.sp,
                            fontWeight = FontWeight.SemiBold,
                            fontFamily = FontFamily.Monospace,
                            color = pal.text
                        )
                    }
                    is AppUpdateState.ReadyToInstall -> {
                        CovePrimaryButton(l10n.t("update.installNow"), minHeight = 36.dp) {
                            val launched = CoveAppUpdater.launchApkInstaller(context, u.apkFile)
                            if (!launched) {
                                store.showToast(l10n.t("update.permRequiredTitle"), l10n.t("update.permRequiredDesc"))
                            }
                        }
                    }
                    else -> {
                        CoveSecondaryButton(l10n.t("update.checkNow"), icon = Icons.Rounded.Refresh, minHeight = 36.dp) {
                            scope.launch { store.checkForAppUpdate(manual = true) }
                        }
                    }
                }
            }

            if (state.updateState is AppUpdateState.Downloading) {
                LinearProgressIndicator(
                    progress = { (state.updateState as AppUpdateState.Downloading).progress },
                    modifier = Modifier.fillMaxWidth().height(5.dp).clip(CircleShape),
                    color = pal.primaryBg,
                    trackColor = pal.surfaceMuted
                )
            }
        }
    }
}
