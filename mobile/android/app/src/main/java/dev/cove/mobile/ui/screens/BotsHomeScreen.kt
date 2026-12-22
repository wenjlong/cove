package dev.cove.mobile.ui.screens

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.*
import dev.cove.mobile.store.*
import dev.cove.mobile.ui.components.*
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BotsHomeScreen(
    store: CoveStore,
    state: CoveUiState
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.stage)
    ) {
        // Large Title + Host Status Pill
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .statusBarsPadding()
                .padding(horizontal = 18.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = l10n.t("bots.title"),
                fontSize = 28.sp,
                fontWeight = FontWeight.Bold,
                letterSpacing = (-0.6).sp,
                color = pal.text
            )
            Spacer(Modifier.weight(1f))
            HostStatusPill(
                state = state,
                onClick = {
                    when (state.connectionState) {
                        HostConnectionState.DISCONNECTED -> store.setShowQRPairingSheet(true)
                        HostConnectionState.RECONNECTING, HostConnectionState.OFFLINE ->
                            scope.launch { store.reconnectNow() }
                        HostConnectionState.LIVE -> store.setActiveTab(RootTab.HOST)
                    }
                }
            )
        }

        if (state.isLiveMode && state.botsSupported) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(pal.stage)
                    .padding(horizontal = 16.dp)
                    .padding(bottom = 10.dp)
            ) {
                CoveSegmented(
                    options = BotsFilter.entries,
                    selected = state.botsFilter,
                    onSelect = { store.setBotsFilter(it) },
                    labelOf = { filter ->
                        when (filter) {
                            BotsFilter.ALL -> l10n.tf("bots.filterAll", mapOf("count" to "${state.bots.size}"))
                            BotsFilter.NEEDS_YOU -> l10n.tf("bots.filterNeeds", mapOf("count" to "${state.botsWithNeedsYouCount}"))
                            BotsFilter.RUNNING -> l10n.tf("bots.filterRunning", mapOf("count" to "${state.runningBotCount}"))
                        }
                    }
                )
            }
            HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
        }

        CoveConnectionBanner(state = state.connectionState) {
            scope.launch { store.reconnectNow() }
        }

        PullToRefreshBox(
            isRefreshing = state.isBotsSyncing,
            onRefresh = { scope.launch { store.refreshBotsSnapshot(silent = true) } },
            modifier = Modifier.weight(1f)
        ) {
            LazyColumn(
                modifier = Modifier.fillMaxSize(),
                contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 112.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                if (!state.isLiveMode) {
                    item(key = "bots-unpaired") {
                        BotsInfoCard(
                            icon = Icons.Rounded.SmartToy,
                            title = l10n.t("bots.unpairedTitle"),
                            desc = l10n.t("bots.unpairedDesc"),
                            actionLabel = l10n.t("inbox.connectCTA"),
                            onAction = { store.setShowQRPairingSheet(true) }
                        )
                    }
                } else if (!state.botsSupported) {
                    item(key = "bots-unsupported") {
                        BotsInfoCard(
                            icon = Icons.Rounded.SyncProblem,
                            title = l10n.t("bots.unsupportedTitle"),
                            desc = l10n.t("bots.unsupportedDesc")
                        )
                    }
                } else {
                    val pending = state.allPendingBotItems
                    if (pending.isNotEmpty()) {
                        item(key = "needs-hdr") {
                            Row(
                                modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = l10n.t("bots.needsYouTitle"),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.textMuted
                                )
                                Spacer(Modifier.weight(1f))
                                Box(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(pal.warningBg)
                                        .padding(horizontal = 8.dp, vertical = 3.dp)
                                ) {
                                    Text(
                                        text = l10n.tf("bots.pendingCount", mapOf("count" to "${pending.size}")),
                                        fontSize = 11.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = pal.warning
                                    )
                                }
                            }
                        }
                        items(pending, key = { it.id }) { entry ->
                            BotNeedsYouCard(
                                bot = entry.bot,
                                item = entry.item,
                                showBotHeader = true,
                                onTapHeader = { store.openBot(entry.bot.id, BotDetailTab.CHAT) },
                                onResolve = { choice ->
                                    scope.launch { store.resolveBotItem(entry.bot.id, entry.item.id, choice) }
                                }
                            )
                        }
                    }

                    // My Bots section
                    item(key = "my-bots-hdr") {
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 2.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(
                                text = l10n.t("bots.myBots"),
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = pal.textMuted
                            )
                            Spacer(Modifier.weight(1f))
                            Text(
                                text = "+ ${l10n.t("bots.newBot")}",
                                fontSize = 12.sp,
                                fontWeight = FontWeight.Medium,
                                color = pal.textSecondary,
                                modifier = Modifier.clickable { store.setShowCreateBotSheet(true) }
                            )
                        }
                    }

                    val filtered = state.filteredBots
                    if (filtered.isEmpty()) {
                        item(key = "bots-empty") {
                            BotsInfoCard(
                                icon = Icons.Rounded.SmartToy,
                                title = if (state.bots.isEmpty()) l10n.t("bots.emptyTitle") else l10n.t("bots.emptyFilterTitle"),
                                desc = if (state.bots.isEmpty()) l10n.t("bots.emptyDesc") else l10n.t("bots.emptyFilterDesc"),
                                actionLabel = if (state.bots.isEmpty()) l10n.t("bots.newBot") else null,
                                onAction = if (state.bots.isEmpty()) { { store.setShowCreateBotSheet(true) } } else null
                            )
                        }
                    } else {
                        item(key = "bots-group-card") {
                            val cardShape = RoundedCornerShape(18.dp)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(cardShape)
                                    .background(pal.surface)
                                    .border(1.dp, pal.border, cardShape)
                            ) {
                                filtered.forEachIndexed { idx, bot ->
                                    BotListRow(
                                        bot = bot,
                                        state = state,
                                        onClick = { store.openBot(bot.id, BotDetailTab.CHAT) },
                                        onTogglePause = { scope.launch { store.toggleBotPause(bot.id) } },
                                        onDelete = { scope.launch { store.deleteBot(bot.id) } }
                                    )
                                    if (idx < filtered.lastIndex) {
                                        HorizontalDivider(
                                            modifier = Modifier.padding(start = 66.dp, end = 14.dp),
                                            thickness = 1.dp,
                                            color = pal.borderSubtle
                                        )
                                    }
                                }
                            }
                        }
                    }

                    // Multi-bot Groups section
                    if (state.botsFilter == BotsFilter.ALL) {
                        item(key = "groups-hdr") {
                            Row(
                                modifier = Modifier.fillMaxWidth().padding(start = 4.dp, end = 4.dp, top = 6.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = l10n.t("bots.groupsTitle"),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.textMuted
                                )
                                Spacer(Modifier.weight(1f))
                                Text(
                                    text = "+ ${l10n.t("bots.newGroup")}",
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = pal.textSecondary,
                                    modifier = Modifier.clickable { store.setShowCreateGroupSheet(true) }
                                )
                            }
                        }

                        item(key = "groups-card") {
                            val cardShape = RoundedCornerShape(18.dp)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(cardShape)
                                    .background(pal.surface)
                                    .border(1.dp, pal.border, cardShape)
                            ) {
                                if (state.botGroups.isEmpty()) {
                                    Text(
                                        text = l10n.t("bots.groupsEmpty"),
                                        fontSize = 12.5.sp,
                                        color = pal.textMuted,
                                        modifier = Modifier.padding(14.dp)
                                    )
                                } else {
                                    state.botGroups.forEachIndexed { idx, grp ->
                                        val memberAvatars = grp.memberBotIds.mapNotNull { state.bot(it)?.avatar }
                                        val modeLabel = if (grp.replyMode == "mention") {
                                            l10n.t("bots.groupModeMention")
                                        } else {
                                            l10n.tf("bots.groupModeCoordinator", mapOf("name" to (state.bot(grp.replyMode)?.name.orEmpty())))
                                        }
                                        Row(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clickable { store.openBotGroup(grp.id) }
                                                .padding(horizontal = 14.dp, vertical = 13.dp),
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(12.dp)
                                        ) {
                                            BotGroupAvatarStack(avatars = memberAvatars, size = 42.dp)
                                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                                                Row(verticalAlignment = Alignment.CenterVertically) {
                                                    Text(
                                                        text = grp.name,
                                                        fontSize = 14.5.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = pal.text,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis,
                                                        modifier = Modifier.weight(1f)
                                                    )
                                                    Text(
                                                        text = grp.updatedAtText,
                                                        fontSize = 10.5.sp,
                                                        fontFamily = FontFamily.Monospace,
                                                        color = pal.textMuted
                                                    )
                                                }
                                                val preview = grp.messages.lastOrNull()?.text.orEmpty()
                                                if (preview.isNotEmpty()) {
                                                    Text(
                                                        text = preview,
                                                        fontSize = 12.5.sp,
                                                        color = pal.textSecondary,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis
                                                    )
                                                }
                                                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                                    BotMicroTag(l10n.tf("bots.groupMembersCount", mapOf("count" to "${grp.memberBotIds.size}")))
                                                    BotMicroTag(modeLabel)
                                                }
                                            }
                                            Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(18.dp))
                                        }
                                        if (idx < state.botGroups.lastIndex) {
                                            HorizontalDivider(
                                                modifier = Modifier.padding(start = 66.dp, end = 14.dp),
                                                thickness = 1.dp,
                                                color = pal.borderSubtle
                                            )
                                        }
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun BotListRow(
    bot: BotModel,
    state: CoveUiState,
    onClick: () -> Unit,
    onTogglePause: () -> Unit,
    onDelete: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val running = state.isBotRunning(bot)
    val pendingCount = bot.pendingItems.size
    val board = state.goalBoard(bot.id)
    var showMenu by remember { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }
    // Match desktop presence semantics (`internal/ui/bots.go`): green = online/ready,
    // amber = needs attention, grey = paused or host offline.
    val isOffline = state.connectionState != HostConnectionState.LIVE
    val dotColor = when {
        bot.paused || isOffline -> pal.borderStrong
        pendingCount > 0 -> pal.warning
        else -> pal.success
    }

    Box {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .combinedClickable(
                    onClick = onClick,
                    onLongClick = { showMenu = true }
                )
                .padding(horizontal = 14.dp, vertical = 13.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp)
        ) {
        BotMascotAvatar(
            avatarSpec = bot.avatar,
            size = 44.dp,
            statusColor = dotColor,
            paused = bot.paused
        )

        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(
                    text = bot.name,
                    fontSize = 14.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.text,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
                Box(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(pal.surfaceMuted)
                        .padding(horizontal = 6.dp, vertical = 2.dp)
                ) {
                    Text(
                        text = bot.providerEnum.displayName,
                        fontSize = 10.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.textSecondary
                    )
                }
                Spacer(Modifier.weight(1f))
                if (bot.latestTimeText.isNotEmpty()) {
                    Text(
                        text = bot.latestTimeText,
                        fontSize = 10.5.sp,
                        fontFamily = FontFamily.Monospace,
                        color = pal.textMuted
                    )
                }
            }

            Text(
                text = if (bot.paused) l10n.t("bots.pausedHint") else bot.latestPreviewText,
                fontSize = 12.5.sp,
                color = pal.textSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )

            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                when {
                    bot.paused -> BotMicroTag(l10n.t("bots.statusPaused"))
                    running -> BotMicroTag(l10n.t("bots.statusRunning"), positive = true)
                    else -> BotMicroTag(l10n.t("bots.statusIdle"))
                }
                if (bot.enabledChannelCount > 0) {
                    BotMicroTag(l10n.tf("bots.channelsCount", mapOf("count" to "${bot.enabledChannelCount}")))
                }
                if (bot.workers.isNotEmpty()) {
                    BotMicroTag(l10n.tf("bots.workersBadge", mapOf("count" to "${bot.workers.size}")))
                }
                if (board.goals.isNotEmpty()) {
                    BotMicroTag(l10n.tf("bots.goalsBudgetShort", mapOf("used" to "${board.used}", "limit" to "${board.limit}")))
                }
            }
        }

        if (pendingCount > 0) {
            Box(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(pal.warningBg)
                    .padding(horizontal = 8.dp, vertical = 4.dp)
            ) {
                Text(
                    text = l10n.tf("bots.pendingShort", mapOf("count" to "$pendingCount")),
                    fontSize = 10.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.warning
                )
            }
        } else {
            Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(18.dp))
        }
        }
        DropdownMenu(
            expanded = showMenu,
            onDismissRequest = { showMenu = false },
            containerColor = pal.surface
        ) {
            DropdownMenuItem(
                text = { Text(l10n.t(if (bot.paused) "bots.resume" else "bots.pause"), color = pal.text) },
                onClick = {
                    showMenu = false
                    onTogglePause()
                }
            )
            DropdownMenuItem(
                text = { Text(l10n.t("bots.deleteBot"), color = pal.danger) },
                onClick = {
                    showMenu = false
                    confirmDelete = true
                }
            )
        }
    }
    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            containerColor = pal.surface,
            title = { Text(l10n.tf("bots.deleteConfirmTitle", mapOf("name" to bot.name)), color = pal.text) },
            text = { Text(l10n.t("bots.deleteConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    confirmDelete = false
                    onDelete()
                }) { Text(l10n.t("bots.deleteBot"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { confirmDelete = false }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
}

@Composable
internal fun BotMicroTag(text: String, positive: Boolean = false) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(6.dp))
            .background(if (positive) pal.successBg else pal.surfaceMuted)
            .padding(horizontal = 6.dp, vertical = 2.dp)
    ) {
        Text(
            text = text,
            fontSize = 10.5.sp,
            fontWeight = FontWeight.Medium,
            fontFamily = FontFamily.Monospace,
            color = if (positive) pal.success else pal.textMuted
        )
    }
}

@Composable
private fun BotsInfoCard(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    title: String,
    desc: String,
    actionLabel: String? = null,
    onAction: (() -> Unit)? = null
) {
    val pal = LocalCovePalette.current
    val shape = RoundedCornerShape(18.dp)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(pal.surface)
            .border(1.dp, pal.border, shape)
            .padding(horizontal = 22.dp, vertical = 28.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Icon(icon, null, tint = pal.textMuted, modifier = Modifier.size(28.dp))
        Text(title, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
        Text(desc, fontSize = 12.5.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
        if (actionLabel != null && onAction != null) {
            CovePrimaryButton(text = actionLabel, onClick = onAction)
        }
    }
}
