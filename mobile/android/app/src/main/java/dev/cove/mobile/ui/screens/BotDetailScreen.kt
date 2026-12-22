package dev.cove.mobile.ui.screens

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.*
import dev.cove.mobile.store.*
import dev.cove.mobile.ui.components.*
import dev.cove.mobile.ui.sheets.*
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalLayoutApi::class, ExperimentalFoundationApi::class)
@Composable
fun BotDetailScreen(
    store: CoveStore,
    state: CoveUiState,
    botId: String,
    initialTab: BotDetailTab = BotDetailTab.CHAT,
    initialChatId: String? = null
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    val bot = state.bot(botId)

    var activeTab by remember(botId) { mutableStateOf(initialTab) }
    var activeChatId by remember(botId) { mutableStateOf(initialChatId ?: bot?.chats?.firstOrNull()?.id.orEmpty()) }
    var configSection by remember(botId) { mutableStateOf(BotConfigSection.CONNECTORS) }
    var memFileTab by remember(botId) { mutableStateOf(BotMemoryFileTab.MEMORY) }
    var expandedWorklogs by remember(botId) { mutableStateOf(setOf<String>()) }
    var soulDraft by remember(botId) { mutableStateOf(bot?.soul.orEmpty()) }
    var lastSyncedSoul by remember(botId) { mutableStateOf(bot?.soul.orEmpty()) }
    var heartbeatDraft by remember(botId) { mutableStateOf(bot?.heartbeat.orEmpty()) }
    var lastSyncedHeartbeat by remember(botId) { mutableStateOf(bot?.heartbeat.orEmpty()) }
    var showDispatchWorker by remember { mutableStateOf(false) }
    var showNewGoal by remember { mutableStateOf(false) }
    var showNewAutomation by remember { mutableStateOf(false) }
    var editingAutomation by remember { mutableStateOf<BotAutomation?>(null) }
    var showEditProfile by remember { mutableStateOf(false) }
    var showConfigureConnector by remember { mutableStateOf(false) }
    var editingConnector by remember { mutableStateOf<BotConnector?>(null) }
    var showAddMemory by remember { mutableStateOf(false) }
    var editingMemory by remember { mutableStateOf<BotMemoryEntry?>(null) }
    var showAddCaller by remember { mutableStateOf(false) }
    var showChatMenu by remember { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }
    var pendingDeleteAutomation by remember { mutableStateOf<BotAutomation?>(null) }
    var pendingRemoveConnector by remember { mutableStateOf<BotConnector?>(null) }
    var pendingForgetMemory by remember { mutableStateOf<BotMemoryEntry?>(null) }
    var pendingResetChat by remember { mutableStateOf<BotChat?>(null) }
    var pendingDeleteChat by remember { mutableStateOf<BotChat?>(null) }
    var goalAnswerDrafts by remember(botId) { mutableStateOf(mapOf<String, String>()) }

    LaunchedEffect(bot?.chats?.size) {
        if (activeChatId.isEmpty() && bot != null) {
            activeChatId = bot.chats.firstOrNull()?.id.orEmpty()
        }
    }
    LaunchedEffect(bot?.soul) {
        val remote = bot?.soul ?: return@LaunchedEffect
        if (soulDraft == lastSyncedSoul) soulDraft = remote
        lastSyncedSoul = remote
    }
    LaunchedEffect(bot?.heartbeat) {
        val remote = bot?.heartbeat ?: return@LaunchedEffect
        if (heartbeatDraft == lastSyncedHeartbeat) heartbeatDraft = remote
        lastSyncedHeartbeat = remote
    }

    if (bot == null) {
        Box(Modifier.fillMaxSize().background(pal.background), contentAlignment = Alignment.Center) {
            Text(l10n.t("bots.notFound"), color = pal.textMuted)
        }
        return
    }

    val running = state.isBotRunning(bot)
    val workCount = bot.pendingItems.size + bot.workers.size
    val isOffline = state.connectionState != HostConnectionState.LIVE
    val statusDot = when {
        bot.paused || isOffline -> pal.borderStrong
        bot.pendingItems.isNotEmpty() -> pal.warning
        else -> pal.success
    }
    val statusText = when {
        bot.paused -> l10n.t("bots.statusPaused")
        running -> l10n.t("bots.statusRunning")
        else -> l10n.t("bots.statusIdle")
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(if (activeTab == BotDetailTab.CHAT) pal.background else pal.stage)
    ) {
        // Header + 3-segment switcher
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.background)
                .statusBarsPadding()
                .padding(horizontal = 14.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                IconButton(onClick = { store.closeBotRoute() }, modifier = Modifier.size(34.dp)) {
                    Icon(Icons.AutoMirrored.Rounded.ArrowBack, l10n.t("detail.back"), tint = pal.text)
                }
                BotMascotAvatar(avatarSpec = bot.avatar, size = 34.dp, paused = bot.paused)
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = bot.name,
                        fontSize = 15.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        Box(Modifier.size(6.dp).clip(CircleShape).background(statusDot))
                        val modelSuffix = if (bot.model.isEmpty()) "" else " ${bot.model}"
                        Text(
                            text = "${bot.providerEnum.displayName}$modelSuffix · $statusText",
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.textMuted,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
                Box(
                    modifier = Modifier
                        .size(34.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(pal.surface)
                        .border(1.dp, pal.border, RoundedCornerShape(10.dp))
                        .clickable { scope.launch { store.toggleBotPause(bot.id) } },
                    contentAlignment = Alignment.Center
                ) {
                    Icon(
                        imageVector = if (bot.paused) Icons.Rounded.PlayArrow else Icons.Rounded.Pause,
                        contentDescription = l10n.t(if (bot.paused) "bots.resume" else "bots.pause"),
                        tint = pal.text,
                        modifier = Modifier.size(18.dp)
                    )
                }
            }

            CoveSegmented(
                options = BotDetailTab.entries,
                selected = activeTab,
                onSelect = { activeTab = it },
                labelOf = { tab ->
                    when (tab) {
                        BotDetailTab.CHAT -> l10n.t("bots.tabChat")
                        BotDetailTab.WORK -> if (workCount > 0) l10n.tf("bots.tabWorkCount", mapOf("count" to "$workCount")) else l10n.t("bots.tabWork")
                        BotDetailTab.CONFIG -> l10n.t("bots.tabConfig")
                    }
                }
            )
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        CoveConnectionBanner(state = state.connectionState) {
            scope.launch { store.reconnectNow() }
        }

        when (activeTab) {
            BotDetailTab.CHAT -> {
                val chat = bot.chats.firstOrNull { it.id == activeChatId } ?: bot.chats.firstOrNull()
                val chatId = chat?.id.orEmpty()
                val draftText = state.botChatDraft(bot.id, chatId)
                val chatChips = state.botChatAttachments[BotLaneKey(bot.id, chatId)].orEmpty()
                val sendingAttachments = "chat:${bot.id}:$chatId" in state.sendingBotAttachmentKeys
                val isStreaming = state.isBotChatStreaming(bot.id, chatId)
                val listState = rememberLazyListState()
                val msgs = chat?.messages.orEmpty()

                LaunchedEffect(chatId, msgs.size) {
                    if (msgs.isNotEmpty()) {
                        val headerOffset = if (chat != null && chat.channelLabel.isNotEmpty()) 1 else 0
                        listState.animateScrollToItem(msgs.lastIndex + headerOffset)
                    }
                }

                // Horizontal channel lane strip + active chat menu
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(pal.stage)
                        .padding(vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Row(
                        modifier = Modifier
                            .weight(1f)
                            .horizontalScroll(rememberScrollState())
                            .padding(start = 14.dp, end = 6.dp),
                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        bot.chats.forEach { lane ->
                            val selected = lane.id == chatId
                            BotLaneChip(
                                label = lane.title,
                                selected = selected,
                                onClick = { activeChatId = lane.id }
                            )
                        }
                        BotLaneChip(
                            label = "+ ${l10n.t("bots.newChat")}",
                            selected = false,
                            onClick = {
                                scope.launch {
                                    store.createBotChat(bot.id)?.let { activeChatId = it.id }
                                }
                            }
                        )
                    }
                    if (chat != null) {
                        val isHome = chat.origin.equals("Home", ignoreCase = true) && bot.chats.firstOrNull()?.id == chat.id
                        Box(modifier = Modifier.padding(end = 8.dp)) {
                            IconButton(onClick = { showChatMenu = true }, modifier = Modifier.size(30.dp)) {
                                Icon(Icons.Rounded.MoreHoriz, null, tint = pal.textSecondary, modifier = Modifier.size(18.dp))
                            }
                            DropdownMenu(
                                expanded = showChatMenu,
                                onDismissRequest = { showChatMenu = false },
                                containerColor = pal.surface
                            ) {
                                DropdownMenuItem(
                                    text = { Text(l10n.t("bots.resetChat"), color = pal.text) },
                                    onClick = {
                                        showChatMenu = false
                                        pendingResetChat = chat
                                    }
                                )
                                if (!isHome) {
                                    DropdownMenuItem(
                                        text = { Text(l10n.t("bots.deleteChat"), color = pal.danger) },
                                        onClick = {
                                            showChatMenu = false
                                            pendingDeleteChat = chat
                                        }
                                    )
                                }
                            }
                        }
                    }
                }
                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

                LazyColumn(
                    state = listState,
                    modifier = Modifier.weight(1f).fillMaxWidth().background(pal.background),
                    contentPadding = PaddingValues(14.dp),
                    verticalArrangement = Arrangement.spacedBy(14.dp)
                ) {
                    if (chat != null && chat.channelLabel.isNotEmpty()) {
                        item(key = "origin-banner") {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(11.dp))
                                    .background(pal.surfaceMuted)
                                    .border(1.dp, pal.borderSubtle, RoundedCornerShape(11.dp))
                                    .padding(horizontal = 11.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = chat.channelLabel,
                                    fontSize = 11.5.sp,
                                    color = pal.textSecondary,
                                    modifier = Modifier.weight(1f)
                                )
                                Box(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(pal.successBg)
                                        .padding(horizontal = 7.dp, vertical = 3.dp)
                                ) {
                                    Text(l10n.t("bots.authorized"), fontSize = 10.sp, fontWeight = FontWeight.SemiBold, color = pal.success)
                                }
                            }
                        }
                    }

                    if (msgs.isEmpty()) {
                        item(key = "empty-chat") {
                            Column(
                                modifier = Modifier.fillMaxWidth().padding(vertical = 40.dp, horizontal = 20.dp),
                                horizontalAlignment = Alignment.CenterHorizontally,
                                verticalArrangement = Arrangement.spacedBy(8.dp)
                            ) {
                                BotMascotAvatar(avatarSpec = bot.avatar, size = 52.dp, paused = bot.paused)
                                Text(bot.name, fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                if (bot.purpose.isNotEmpty()) {
                                    Text(bot.purpose, fontSize = 13.sp, color = pal.textSecondary)
                                }
                            }
                        }
                    } else {
                        items(msgs, key = { it.id }) { msg ->
                            BotChatMessageRow(
                                store = store,
                                bot = bot,
                                msg = msg,
                                expanded = msg.id in expandedWorklogs,
                                onToggleWorklog = {
                                    expandedWorklogs = if (msg.id in expandedWorklogs) expandedWorklogs - msg.id else expandedWorklogs + msg.id
                                },
                                onOpenWorker = { wId -> store.openBotWorker(bot.id, wId, BotWorkerTab.DIFF) },
                                onResolveItem = { itemId, choice ->
                                    scope.launch { store.resolveBotItem(bot.id, itemId, choice) }
                                },
                                onAllowBlocked = { msgId ->
                                    scope.launch { store.allowBlockedBotSender(bot.id, msgId) }
                                },
                                onOpenConnectors = {
                                    activeTab = BotDetailTab.CONFIG
                                    configSection = BotConfigSection.CONNECTORS
                                },
                                onAcceptCreateBot = { offer ->
                                    scope.launch { store.acceptCreateBotOffer(offer) }
                                },
                                onOpenCreatedBot = { createdId ->
                                    if (state.bot(createdId) != null) store.openBot(createdId)
                                },
                                onCopyText = { text ->
                                    clipboard.setText(AnnotatedString(text))
                                    store.showToast(l10n.t("bots.copied"), "")
                                }
                            )
                        }
                    }
                }

                // Composer
                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(pal.background)
                        .navigationBarsPadding()
                        .imePadding()
                        .padding(horizontal = 12.dp, vertical = 9.dp)
                ) {
                    val surfaceShape = RoundedCornerShape(20.dp)
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(surfaceShape)
                            .background(pal.surface)
                            .border(1.dp, pal.border, surfaceShape)
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Box {
                            if (draftText.isEmpty()) {
                                Text(
                                    text = l10n.tf("bots.composerPlaceholder", mapOf("name" to bot.name)),
                                    fontSize = 14.sp,
                                    color = pal.textMuted
                                )
                            }
                            BasicTextField(
                                value = draftText,
                                onValueChange = { store.setBotChatDraft(bot.id, chatId, it) },
                                textStyle = TextStyle(fontSize = 14.sp, color = pal.text),
                                cursorBrush = SolidColor(pal.text),
                                maxLines = 4,
                                modifier = Modifier.fillMaxWidth()
                            )
                        }

                        BotAttachmentChipStrip(
                            chips = chatChips,
                            onRemove = { chipId -> store.removeBotChatAttachment(bot.id, chatId, chipId) }
                        )

                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            BotComposerChip(
                                label = l10n.t("bots.dispatchWorker"),
                                onClick = { showDispatchWorker = true }
                            )
                            BotComposerChip(
                                label = state.permissionDisplayLabel(BotPermissionOption(bot.permissionMode), l10n),
                                onClick = {
                                    activeTab = BotDetailTab.CONFIG
                                    configSection = BotConfigSection.SECURITY
                                }
                            )
                            if (state.supportsBotAttachments) {
                                BotAttachmentPickerButton(
                                    store = store,
                                    enabled = !isStreaming && chatId.isNotEmpty(),
                                    onPicked = { name, data, isImage ->
                                        store.addBotChatAttachment(bot.id, chatId, name, data, isImage)
                                    }
                                )
                            }
                            Spacer(Modifier.weight(1f))
                            if (isStreaming) {
                                Box(
                                    modifier = Modifier
                                        .size(30.dp)
                                        .clip(CircleShape)
                                        .background(pal.danger)
                                        .clickable { scope.launch { store.cancelBotChat(bot.id, chatId) } },
                                    contentAlignment = Alignment.Center
                                ) {
                                    Icon(Icons.Rounded.Stop, l10n.t("detail.stop"), tint = pal.primaryText, modifier = Modifier.size(16.dp))
                                }
                            } else {
                                val hasUploads = chatChips.any { it.attachmentData != null }
                                val canSend = (draftText.isNotBlank() || hasUploads) && chatId.isNotEmpty() && !sendingAttachments
                                Box(
                                    modifier = Modifier
                                        .size(30.dp)
                                        .clip(CircleShape)
                                        .background(pal.primaryBg.copy(alpha = if (canSend) 1f else 0.35f))
                                        .clickable(enabled = canSend) {
                                            val text = draftText
                                            store.setBotChatDraft(bot.id, chatId, "")
                                            scope.launch { store.sendBotChatMessage(bot.id, chatId, text) }
                                        },
                                    contentAlignment = Alignment.Center
                                ) {
                                    if (sendingAttachments) {
                                        CircularProgressIndicator(modifier = Modifier.size(14.dp), strokeWidth = 2.dp, color = pal.primaryText)
                                    } else {
                                        Icon(Icons.Rounded.ArrowUpward, l10n.t("detail.send"), tint = pal.primaryText, modifier = Modifier.size(16.dp))
                                    }
                                }
                            }
                        }
                    }
                }
            }

            BotDetailTab.WORK -> {
                val board = state.goalBoard(bot.id)
                val pct = (board.used.toFloat() / maxOf(board.limit, 1).toFloat()).coerceIn(0f, 1f)

                LazyColumn(
                    modifier = Modifier.weight(1f).fillMaxWidth().navigationBarsPadding().imePadding(),
                    contentPadding = PaddingValues(start = 16.dp, top = 16.dp, end = 16.dp, bottom = 32.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    item { SectionTitleText(l10n.tf("bots.needsYouCount", mapOf("count" to "${bot.pendingItems.size}"))) }
                    if (bot.pendingItems.isEmpty()) {
                        item { BotInsetEmpty(l10n.t("bots.noNeedsYou")) }
                    } else {
                        items(bot.pendingItems, key = { it.id }) { item ->
                            BotNeedsYouCard(
                                bot = bot,
                                item = item,
                                showBotHeader = false,
                                onResolve = { choice -> scope.launch { store.resolveBotItem(bot.id, item.id, choice) } }
                            )
                        }
                    }

                    item {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            SectionTitleText(l10n.tf("bots.workersCount", mapOf("count" to "${bot.workers.size}")))
                            Spacer(Modifier.weight(1f))
                            Text(
                                "+ ${l10n.t("bots.dispatchWorker")}",
                                fontSize = 12.sp,
                                color = pal.textSecondary,
                                modifier = Modifier.clickable { showDispatchWorker = true }
                            )
                        }
                    }
                    if (bot.workers.isEmpty()) {
                        item { BotInsetEmpty(l10n.t("bots.noWorkers")) }
                    } else {
                        items(bot.workers, key = { it.id }) { wk ->
                            BotWorkerInlineCard(worker = wk, onClick = { store.openBotWorker(bot.id, wk.id, BotWorkerTab.DIFF) })
                        }
                    }

                    // Autonomous Goals Board
                    item {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            SectionTitleText(l10n.t("bots.goalsTitle"))
                            Spacer(Modifier.weight(1f))
                            Text(
                                "+ ${l10n.t("bots.newGoal")}",
                                fontSize = 12.sp,
                                color = pal.textSecondary,
                                modifier = Modifier.clickable { showNewGoal = true }
                            )
                        }
                    }
                    item {
                        val cardShape = RoundedCornerShape(16.dp)
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(cardShape)
                                .background(pal.surface)
                                .border(1.dp, pal.border, cardShape)
                                .padding(13.dp),
                            verticalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(goalModeLabel(board.mode, l10n), fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                Spacer(Modifier.weight(1f))
                                Text(
                                    l10n.tf("bots.goalsBudget", mapOf("used" to "${board.used}", "limit" to "${board.limit}")),
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = pal.textMuted
                                )
                            }
                            Box(Modifier.fillMaxWidth().height(5.dp).clip(CircleShape).background(pal.surfaceMuted)) {
                                Box(Modifier.fillMaxWidth(pct).fillMaxHeight().clip(CircleShape).background(pal.primaryBg))
                            }
                            Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                listOf("passive", "suggest", "auto").forEach { mode ->
                                    val selected = board.mode == mode
                                    Box(
                                        modifier = Modifier
                                            .weight(1f)
                                            .height(30.dp)
                                            .clip(CircleShape)
                                            .background(if (selected) pal.primaryBg else pal.surfaceMuted)
                                            .clickable {
                                                scope.launch {
                                                    store.changeBotGoal(bot.id, BotGoalChange(action = "settings", mode = mode, limit = maxOf(1, board.limit)))
                                                }
                                            },
                                        contentAlignment = Alignment.Center
                                    ) {
                                        Text(
                                            text = goalModeLabel(mode, l10n),
                                            fontSize = 11.5.sp,
                                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                            color = if (selected) pal.primaryText else pal.textSecondary
                                        )
                                    }
                                }
                            }
                        }
                    }

                    items(board.goals, key = { it.id }) { goal ->
                        val cardShape = RoundedCornerShape(16.dp)
                        val isClosed = goal.status == "stopped" || goal.status == "done"
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(cardShape)
                                .background(pal.surface)
                                .border(1.dp, pal.border, cardShape)
                                .padding(13.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                Text(goal.objective, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text, modifier = Modifier.weight(1f))
                                val mutedStatus = goal.status == "paused" || goal.status == "stopped"
                                val statusLabel = when {
                                    goal.runId.isNotEmpty() -> l10n.t("status.running")
                                    goal.status == "paused" -> l10n.t("bots.statusPaused")
                                    goal.status == "stopped" -> l10n.t("bots.goalStopped")
                                    goal.status == "done" -> l10n.t("status.ready")
                                    else -> l10n.t("bots.goalActive")
                                }
                                Box(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(if (mutedStatus) pal.surfaceMuted else pal.successBg)
                                        .padding(horizontal = 8.dp, vertical = 3.dp)
                                ) {
                                    Text(
                                        text = statusLabel,
                                        fontSize = 10.5.sp,
                                        fontWeight = FontWeight.SemiBold,
                                        color = if (mutedStatus) pal.textMuted else pal.success
                                    )
                                }
                            }
                            if (goal.helper.isNotEmpty()) {
                                val helperName = state.bot(goal.helper)?.name ?: goal.helper
                                Text("${l10n.t("bots.goalHelper")}: @$helperName", fontSize = 11.sp, color = pal.textSecondary)
                            }
                            if (goal.error.isNotEmpty()) {
                                Box(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(9.dp))
                                        .background(pal.dangerBg)
                                        .padding(8.dp)
                                ) {
                                    Text(goal.error, fontSize = 11.5.sp, color = pal.danger)
                                }
                            }
                            goal.journal.lastOrNull()?.progress?.takeIf { it.isNotEmpty() }?.let { prog ->
                                BotInsetEmpty(prog)
                            }
                            if (goal.ask.isNotEmpty() || goal.answer.isNotEmpty()) {
                                val answerDraft = goalAnswerDrafts[goal.id].orEmpty()
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(if (goal.ask.isNotEmpty() && goal.answer.isEmpty()) pal.warningBg else pal.surfaceMuted)
                                        .border(
                                            1.dp,
                                            if (goal.ask.isNotEmpty() && goal.answer.isEmpty()) pal.warningBorder else pal.borderSubtle,
                                            RoundedCornerShape(10.dp)
                                        )
                                        .padding(10.dp),
                                    verticalArrangement = Arrangement.spacedBy(7.dp)
                                ) {
                                    if (goal.ask.isNotEmpty()) {
                                        Text(
                                            l10n.t("bots.goalAskTitle"),
                                            fontSize = 11.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = if (goal.answer.isEmpty()) pal.warning else pal.text
                                        )
                                        Text(goal.ask, fontSize = 12.sp, color = pal.text)
                                    }
                                    if (goal.answer.isNotEmpty()) {
                                        Text(
                                            l10n.t("bots.goalAnswerTitle"),
                                            fontSize = 10.5.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = pal.textMuted
                                        )
                                        Text(goal.answer, fontSize = 12.sp, color = pal.textSecondary)
                                    }
                                    if (goal.ask.isNotEmpty()) {
                                        Row(
                                            verticalAlignment = Alignment.CenterVertically,
                                            horizontalArrangement = Arrangement.spacedBy(8.dp)
                                        ) {
                                            CoveTextField(
                                                value = answerDraft,
                                                onValueChange = { txt ->
                                                    goalAnswerDrafts = goalAnswerDrafts + (goal.id to txt)
                                                },
                                                placeholder = l10n.t("bots.goalAnswerPlaceholder"),
                                                modifier = Modifier.weight(1f),
                                                minHeight = 36.dp
                                            )
                                            Box(
                                                modifier = Modifier
                                                    .height(36.dp)
                                                    .clip(RoundedCornerShape(9.dp))
                                                    .background(pal.primaryBg.copy(alpha = if (answerDraft.isNotBlank()) 1f else 0.35f))
                                                    .clickable(enabled = answerDraft.isNotBlank()) {
                                                        val text = answerDraft.trim()
                                                        goalAnswerDrafts = goalAnswerDrafts - goal.id
                                                        scope.launch {
                                                            store.changeBotGoal(
                                                                bot.id,
                                                                BotGoalChange(action = "answer", id = goal.id, text = text),
                                                                l10n.t("bots.toastGoalAnswered")
                                                            )
                                                        }
                                                    }
                                                    .padding(horizontal = 12.dp),
                                                contentAlignment = Alignment.Center
                                            ) {
                                                Text(
                                                    l10n.t("bots.goalAnswerSubmit"),
                                                    fontSize = 11.5.sp,
                                                    fontWeight = FontWeight.SemiBold,
                                                    color = pal.primaryText
                                                )
                                            }
                                        }
                                    }
                                }
                            }
                            if (goal.skill.isNotEmpty()) {
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(RoundedCornerShape(10.dp))
                                        .background(pal.surfaceMuted)
                                        .padding(10.dp),
                                    verticalArrangement = Arrangement.spacedBy(6.dp)
                                ) {
                                    Text(l10n.t("bots.skillProposalTitle"), fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                    Text(goal.skill, fontSize = 11.5.sp, color = pal.textSecondary, maxLines = 3, overflow = TextOverflow.Ellipsis)
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                        Box(
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(pal.primaryBg)
                                                .clickable {
                                                    scope.launch { store.changeBotGoal(bot.id, BotGoalChange(action = "accept", id = goal.id, text = goal.skill)) }
                                                }
                                                .padding(horizontal = 10.dp, vertical = 5.dp)
                                        ) {
                                            Text(l10n.t("bots.acceptSkill"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.primaryText)
                                        }
                                        Box(
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .background(pal.surface)
                                                .border(1.dp, pal.border, RoundedCornerShape(8.dp))
                                                .clickable {
                                                    scope.launch { store.changeBotGoal(bot.id, BotGoalChange(action = "dismiss", id = goal.id, text = goal.skill)) }
                                                }
                                                .padding(horizontal = 10.dp, vertical = 5.dp)
                                        ) {
                                            Text(l10n.t("bots.dismissSkill"), fontSize = 11.5.sp, color = pal.textSecondary)
                                        }
                                    }
                                }
                            }
                            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End)) {
                                if (isClosed) {
                                    Box(
                                        modifier = Modifier
                                            .height(32.dp)
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(pal.dangerBg)
                                            .clickable {
                                                scope.launch { store.changeBotGoal(bot.id, BotGoalChange(action = "remove", id = goal.id)) }
                                            }
                                            .padding(horizontal = 10.dp),
                                        contentAlignment = Alignment.Center
                                    ) {
                                        Text(l10n.t("inbox.delete"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.danger)
                                    }
                                } else {
                                    val nextAction = if (goal.status == "paused") "resume" else "pause"
                                    CoveSecondaryButton(
                                        text = l10n.t(if (goal.status == "paused") "bots.resume" else "bots.pause"),
                                        height = 32.dp,
                                        onClick = { scope.launch { store.changeBotGoal(bot.id, BotGoalChange(action = nextAction, id = goal.id)) } }
                                    )
                                    Box(
                                        modifier = Modifier
                                            .height(32.dp)
                                            .clip(RoundedCornerShape(8.dp))
                                            .background(pal.surfaceMuted)
                                            .clickable {
                                                scope.launch { store.changeBotGoal(bot.id, BotGoalChange(action = "stop", id = goal.id)) }
                                            }
                                            .padding(horizontal = 10.dp),
                                        contentAlignment = Alignment.Center
                                    ) {
                                        Text(l10n.t("bots.stopGoal"), fontSize = 11.5.sp, color = pal.textSecondary)
                                    }
                                }
                            }
                        }
                    }

                    // Automations
                    item {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            SectionTitleText(l10n.tf("bots.automationsCount", mapOf("count" to "${bot.automations.size}")))
                            Spacer(Modifier.weight(1f))
                            Text(
                                "+ ${l10n.t("bots.newAutomation")}",
                                fontSize = 12.sp,
                                color = pal.textSecondary,
                                modifier = Modifier.clickable { showNewAutomation = true }
                            )
                        }
                    }
                    if (bot.automations.isEmpty()) {
                        item { BotInsetEmpty(l10n.t("bots.noAutomations")) }
                    } else {
                        item {
                            val cardShape = RoundedCornerShape(16.dp)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(cardShape)
                                    .background(pal.surface)
                                    .border(1.dp, pal.border, cardShape)
                            ) {
                                bot.automations.forEachIndexed { idx, auto ->
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clickable { editingAutomation = auto }
                                            .padding(horizontal = 14.dp, vertical = 10.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                                    ) {
                                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                                BotMicroTag(auto.trigger)
                                                if (auto.silentWhenOK) {
                                                    BotMicroTag(l10n.t("bots.silentWhenOKBadge"))
                                                }
                                                Text(auto.title, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                            }
                                            val scheduleSummary = when {
                                                auto.once && auto.runAt.isNotEmpty() -> auto.runAt
                                                auto.eventSource.isNotEmpty() -> listOf(auto.eventSource, auto.eventFilter).filter { it.isNotEmpty() }.joinToString(" · ")
                                                else -> auto.schedule.ifEmpty { auto.cronExpr }
                                            }
                                            Text(
                                                text = if (auto.lastRun.isEmpty()) scheduleSummary else "$scheduleSummary · ${auto.lastRun}",
                                                fontSize = 11.sp,
                                                fontFamily = FontFamily.Monospace,
                                                color = pal.textMuted,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis
                                            )
                                        }
                                        Text(
                                            text = l10n.t("bots.runNow"),
                                            fontSize = 11.sp,
                                            fontWeight = FontWeight.SemiBold,
                                            color = pal.text,
                                            modifier = Modifier
                                                .clip(RoundedCornerShape(8.dp))
                                                .border(1.dp, pal.border, RoundedCornerShape(8.dp))
                                                .clickable { scope.launch { store.runBotAutomation(bot.id, auto.id, auto.title) } }
                                                .padding(horizontal = 8.dp, vertical = 5.dp)
                                        )
                                        Switch(
                                            checked = auto.enabled,
                                            onCheckedChange = { scope.launch { store.toggleBotAutomation(bot.id, auto.id) } },
                                            colors = coveSwitchColors()
                                        )
                                        Icon(
                                            Icons.Rounded.Edit,
                                            contentDescription = l10n.t("bots.editAutomation"),
                                            tint = pal.textMuted,
                                            modifier = Modifier
                                                .size(17.dp)
                                                .clickable { editingAutomation = auto }
                                        )
                                        Icon(
                                            Icons.Rounded.DeleteOutline,
                                            contentDescription = l10n.t("inbox.delete"),
                                            tint = pal.textMuted,
                                            modifier = Modifier
                                                .size(18.dp)
                                                .clickable { pendingDeleteAutomation = auto }
                                        )
                                    }
                                    if (idx < bot.automations.lastIndex) {
                                        HorizontalDivider(Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                                    }
                                }
                            }
                        }
                    }

                    // Activity Log
                    if (bot.activity.isNotEmpty()) {
                        item { SectionTitleText(l10n.t("bots.activityTitle")) }
                        item {
                            val cardShape = RoundedCornerShape(16.dp)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(cardShape)
                                    .background(pal.surface)
                                    .border(1.dp, pal.border, cardShape)
                                    .padding(13.dp),
                                verticalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                bot.activity.take(8).forEach { act ->
                                    Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                            val dot = when (act.status) {
                                                "warn" -> pal.warning
                                                "error" -> pal.danger
                                                else -> pal.success
                                            }
                                            Box(Modifier.size(6.dp).clip(CircleShape).background(dot))
                                            Text(act.trigger, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.text, modifier = Modifier.weight(1f))
                                            Text(act.timeText, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
                                        }
                                        Text(act.summary, fontSize = 11.5.sp, color = pal.textSecondary, modifier = Modifier.padding(start = 12.dp))
                                    }
                                }
                            }
                        }
                    }
                }
            }

            BotDetailTab.CONFIG -> {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(pal.background)
                        .padding(horizontal = 16.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp)
                ) {
                    BotMascotAvatar(avatarSpec = bot.avatar, size = 38.dp, paused = bot.paused)
                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(bot.name, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(
                            text = "${bot.providerEnum.displayName} · ${bot.model.ifBlank { l10n.t("model.default") }}",
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.textMuted,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                    CoveSecondaryButton(
                        text = l10n.t("bots.editProfile"),
                        height = 32.dp,
                        onClick = { showEditProfile = true }
                    )
                }
                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(pal.stage)
                        .horizontalScroll(rememberScrollState())
                        .padding(horizontal = 14.dp, vertical = 8.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    BotLaneChip(l10n.tf("bots.cfgConnectors", mapOf("count" to "${bot.connectors.size}")), configSection == BotConfigSection.CONNECTORS) { configSection = BotConfigSection.CONNECTORS }
                    BotLaneChip(l10n.t("bots.cfgMemory"), configSection == BotConfigSection.MEMORY) { configSection = BotConfigSection.MEMORY }
                    BotLaneChip(l10n.t("bots.cfgSecurity"), configSection == BotConfigSection.SECURITY) { configSection = BotConfigSection.SECURITY }
                }
                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

                LazyColumn(
                    modifier = Modifier.weight(1f).fillMaxWidth().navigationBarsPadding().imePadding(),
                    contentPadding = PaddingValues(start = 16.dp, top = 16.dp, end = 16.dp, bottom = 32.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    when (configSection) {
                        BotConfigSection.CONNECTORS -> {
                            item {
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    SectionTitleText(l10n.tf("bots.connectorsCount", mapOf("count" to "${bot.connectors.size}")))
                                    Spacer(Modifier.weight(1f))
                                    Text(
                                        "+ ${l10n.t("bots.addConnector")}",
                                        fontSize = 12.sp,
                                        color = pal.textSecondary,
                                        modifier = Modifier.clickable {
                                            editingConnector = null
                                            showConfigureConnector = true
                                        }
                                    )
                                }
                            }
                            if (bot.connectors.isEmpty()) {
                                item { BotInsetEmpty(l10n.t("bots.noConnectors")) }
                            } else {
                                item {
                                    val cardShape = RoundedCornerShape(16.dp)
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(cardShape)
                                            .background(pal.surface)
                                            .border(1.dp, pal.border, cardShape)
                                    ) {
                                        bot.connectors.forEachIndexed { idx, conn ->
                                            val statusMsg = state.connectorStatusMessage(bot.id, conn.kind, conn.instanceId)
                                            val isStatusErr = statusMsg?.lowercase()?.let {
                                                "err" in it || "fail" in it || "disconnect" in it || "denied" in it || "invalid" in it
                                            } == true
                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .clickable {
                                                        editingConnector = conn
                                                        showConfigureConnector = true
                                                    }
                                                    .padding(horizontal = 14.dp, vertical = 10.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(10.dp)
                                            ) {
                                                BotConnectorIcon(kind = conn.kind, size = 36.dp)
                                                Column(modifier = Modifier.weight(1f)) {
                                                    Text(conn.displayName, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                                    if (conn.target.isNotEmpty()) {
                                                        Text(conn.target, fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                                    }
                                                    if (statusMsg != null) {
                                                        Text(statusMsg, fontSize = 11.sp, color = if (isStatusErr) pal.danger else pal.textSecondary, maxLines = 2, overflow = TextOverflow.Ellipsis)
                                                    }
                                                }
                                                Switch(
                                                    checked = conn.enabled,
                                                    onCheckedChange = { scope.launch { store.toggleBotConnector(bot.id, conn) } },
                                                    colors = coveSwitchColors()
                                                )
                                                Icon(
                                                    Icons.Rounded.Edit,
                                                    contentDescription = l10n.t("bots.editConnector"),
                                                    tint = pal.textMuted,
                                                    modifier = Modifier
                                                        .size(17.dp)
                                                        .clickable {
                                                            editingConnector = conn
                                                            showConfigureConnector = true
                                                        }
                                                )
                                                Icon(
                                                    Icons.Rounded.DeleteOutline,
                                                    contentDescription = l10n.t("inbox.delete"),
                                                    tint = pal.textMuted,
                                                    modifier = Modifier
                                                        .size(18.dp)
                                                        .clickable { pendingRemoveConnector = conn }
                                                )
                                            }
                                            if (idx < bot.connectors.lastIndex) {
                                                HorizontalDivider(Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                                            }
                                        }
                                    }
                                }
                            }
                            item { BotInsetEmpty(l10n.t("bots.keychainHint")) }
                        }

                        BotConfigSection.MEMORY -> {
                            item {
                                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                                    BotMemoryFileTab.entries.forEach { tab ->
                                        val label = if (tab == BotMemoryFileTab.MEMORY) "MEMORY.md (${bot.memories.size})" else tab.fileName
                                        BotLaneChip(label, memFileTab == tab) { memFileTab = tab }
                                    }
                                }
                            }
                            if (memFileTab == BotMemoryFileTab.MEMORY) {
                                if (bot.memories.isEmpty()) {
                                    item { BotInsetEmpty(l10n.t("bots.noMemories")) }
                                } else {
                                    item {
                                        val cardShape = RoundedCornerShape(16.dp)
                                        Column(
                                            modifier = Modifier
                                                .fillMaxWidth()
                                                .clip(cardShape)
                                                .background(pal.surface)
                                                .border(1.dp, pal.border, cardShape)
                                        ) {
                                            bot.memories.forEachIndexed { idx, entry ->
                                                Row(
                                                    modifier = Modifier.fillMaxWidth().padding(12.dp),
                                                    horizontalArrangement = Arrangement.spacedBy(10.dp)
                                                ) {
                                                    Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                                        Text(entry.date, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
                                                        Text(entry.fact, fontSize = 12.5.sp, color = pal.text)
                                                    }
                                                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                                        Text(
                                                            text = l10n.t("bots.edit"),
                                                            fontSize = 11.5.sp,
                                                            color = pal.textSecondary,
                                                            modifier = Modifier.clickable { editingMemory = entry }
                                                        )
                                                        Text(
                                                            text = l10n.t("bots.forget"),
                                                            fontSize = 11.5.sp,
                                                            color = pal.danger,
                                                            modifier = Modifier.clickable { pendingForgetMemory = entry }
                                                        )
                                                    }
                                                }
                                                if (idx < bot.memories.lastIndex) {
                                                    HorizontalDivider(Modifier.padding(horizontal = 12.dp), thickness = 1.dp, color = pal.borderSubtle)
                                                }
                                            }
                                        }
                                    }
                                }
                                item {
                                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                                        CovePrimaryButton(
                                            text = "+ ${l10n.t("bots.addMemory")}",
                                            onClick = { showAddMemory = true },
                                            modifier = Modifier.weight(1f)
                                        )
                                        CoveSecondaryButton(
                                            text = l10n.t("bots.tidyMemory"),
                                            onClick = { scope.launch { store.tidyBotMemory(bot.id) } }
                                        )
                                        CoveSecondaryButton(
                                            text = l10n.t("bots.undoTidy"),
                                            textColor = pal.textSecondary,
                                            onClick = { scope.launch { store.undoBotMemoryTidy(bot.id) } }
                                        )
                                    }
                                }
                            } else {
                                item {
                                    val value = if (memFileTab == BotMemoryFileTab.SOUL) soulDraft else heartbeatDraft
                                    CoveTextField(
                                        value = value,
                                        onValueChange = { if (memFileTab == BotMemoryFileTab.SOUL) soulDraft = it else heartbeatDraft = it },
                                        singleLine = false,
                                        minHeight = 148.dp,
                                        monospace = true
                                    )
                                }
                                item {
                                    val isDirty = if (memFileTab == BotMemoryFileTab.SOUL) soulDraft != bot.soul else heartbeatDraft != bot.heartbeat
                                    Row(
                                        Modifier.fillMaxWidth(),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.End
                                    ) {
                                        if (isDirty) {
                                            Text(l10n.t("bots.unsavedChanges"), fontSize = 11.5.sp, color = pal.warning, modifier = Modifier.weight(1f))
                                        }
                                        CovePrimaryButton(
                                            text = l10n.t("bots.saveToHost"),
                                            enabled = isDirty,
                                            onClick = {
                                                val patch = if (memFileTab == BotMemoryFileTab.SOUL) BotPatchDraft(soul = soulDraft) else BotPatchDraft(heartbeat = heartbeatDraft)
                                                scope.launch { store.patchBot(bot.id, patch, l10n.t("bots.toastSaved")) }
                                            }
                                        )
                                    }
                                }
                            }

                            item { SectionTitleText(l10n.t("bots.memoryUpkeep")) }
                            item {
                                val cardShape = RoundedCornerShape(16.dp)
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(cardShape)
                                        .background(pal.surface)
                                        .border(1.dp, pal.border, cardShape)
                                ) {
                                    BotUpkeepRow(l10n.t("bots.autoMemoryTitle"), l10n.t("bots.autoMemoryDesc"), bot.autoMemory) {
                                        scope.launch { store.patchBot(bot.id, BotPatchDraft(toggleUpkeep = "auto_memory")) }
                                    }
                                    HorizontalDivider(Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                                    BotUpkeepRow(l10n.t("bots.tidyUpTitle"), l10n.t("bots.tidyUpDesc"), bot.tidyUp) {
                                        scope.launch { store.patchBot(bot.id, BotPatchDraft(toggleUpkeep = "tidy_up")) }
                                    }
                                    HorizontalDivider(Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                                    BotUpkeepRow(l10n.t("bots.lookAroundTitle"), l10n.t("bots.lookAroundDesc"), bot.lookAround) {
                                        scope.launch { store.patchBot(bot.id, BotPatchDraft(toggleUpkeep = "look_around")) }
                                    }
                                }
                            }
                        }

                        BotConfigSection.SECURITY -> {
                            val permOptions = state.permissionOptions(bot, l10n)
                            item { SectionTitleText(l10n.t("bots.allowedReposTitle")) }
                            item {
                                val cardShape = RoundedCornerShape(16.dp)
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(cardShape)
                                        .background(pal.surface)
                                        .border(1.dp, pal.border, cardShape)
                                        .padding(13.dp),
                                    verticalArrangement = Arrangement.spacedBy(10.dp)
                                ) {
                                    Text(l10n.t("bots.allowedReposDesc"), fontSize = 12.sp, color = pal.textSecondary)
                                    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                                        state.availableBotRepos.forEach { repo ->
                                            val on = repo in bot.allowedRepos
                                            BotLaneChip(
                                                label = "${if (on) "✓" else "+"} $repo",
                                                selected = on,
                                                onClick = {
                                                    val next = if (on) bot.allowedRepos - repo else bot.allowedRepos + repo
                                                    scope.launch { store.patchBot(bot.id, BotPatchDraft(allowedRepos = next)) }
                                                }
                                            )
                                        }
                                    }
                                }
                            }

                            item { SectionTitleText(l10n.t("bots.permissionModeTitle")) }
                            item {
                                val cardShape = RoundedCornerShape(16.dp)
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(cardShape)
                                        .background(pal.surface)
                                        .border(1.dp, pal.border, cardShape)
                                        .padding(13.dp),
                                    verticalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    permOptions.chunked(2).forEach { rowModes ->
                                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                            rowModes.forEach { opt ->
                                                val selected = bot.permissionMode.equals(opt.id, ignoreCase = true)
                                                val btnShape = RoundedCornerShape(10.dp)
                                                Box(
                                                    modifier = Modifier
                                                        .weight(1f)
                                                        .height(36.dp)
                                                        .clip(btnShape)
                                                        .background(if (selected) pal.primaryBg else pal.surface)
                                                        .then(if (selected) Modifier else Modifier.border(1.dp, pal.border, btnShape))
                                                        .clickable {
                                                            scope.launch { store.patchBot(bot.id, BotPatchDraft(permissionMode = opt.id), l10n.t("bots.toastPermUpdated")) }
                                                        }
                                                        .padding(horizontal = 8.dp),
                                                    contentAlignment = Alignment.Center
                                                ) {
                                                    Text(
                                                        text = state.permissionDisplayLabel(opt, l10n),
                                                        fontSize = 12.sp,
                                                        fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                                        color = if (selected) pal.primaryText else if (opt.danger) pal.danger else pal.text,
                                                        maxLines = 1,
                                                        overflow = TextOverflow.Ellipsis
                                                    )
                                                }
                                            }
                                            if (rowModes.size == 1) Spacer(Modifier.weight(1f))
                                        }
                                    }
                                }
                            }

                            item {
                                Row(verticalAlignment = Alignment.CenterVertically) {
                                    SectionTitleText(l10n.t("bots.whoCanAskTitle"))
                                    Spacer(Modifier.weight(1f))
                                    Text(
                                        "+ ${l10n.t("bots.addCaller")}",
                                        fontSize = 12.sp,
                                        color = pal.textSecondary,
                                        modifier = Modifier.clickable { showAddCaller = true }
                                    )
                                }
                            }
                            item {
                                val cardShape = RoundedCornerShape(16.dp)
                                Column(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clip(cardShape)
                                        .background(pal.surface)
                                        .border(1.dp, pal.border, cardShape)
                                ) {
                                    if (bot.whoCanAsk.isEmpty()) {
                                        Text(
                                            text = l10n.t("bots.onlyOwnerAllowed"),
                                            fontSize = 12.sp,
                                            color = pal.textMuted,
                                            modifier = Modifier.padding(14.dp)
                                        )
                                    } else {
                                        bot.whoCanAsk.forEachIndexed { idx, user ->
                                            val isOwner = user.role.equals("owner", ignoreCase = true)
                                            Row(
                                                modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp),
                                                verticalAlignment = Alignment.CenterVertically
                                            ) {
                                                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                                                    Text(user.name, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                                    val meta = listOf(user.source, user.channel).filter { it.isNotEmpty() }.joinToString(" · ")
                                                    if (meta.isNotEmpty()) {
                                                        Text(meta, fontSize = 11.sp, color = pal.textMuted)
                                                    }
                                                }
                                                Box(
                                                    modifier = Modifier
                                                        .clip(CircleShape)
                                                        .background(if (isOwner) pal.successBg else pal.surfaceMuted)
                                                        .padding(horizontal = 8.dp, vertical = 3.dp)
                                                ) {
                                                    Text(
                                                        text = l10n.t(if (isOwner) "bots.roleOwner" else "bots.roleMember"),
                                                        fontSize = 10.5.sp,
                                                        fontWeight = FontWeight.SemiBold,
                                                        color = if (isOwner) pal.success else pal.textSecondary
                                                    )
                                                }
                                            }
                                            if (idx < bot.whoCanAsk.lastIndex) {
                                                HorizontalDivider(Modifier.padding(horizontal = 14.dp), thickness = 1.dp, color = pal.borderSubtle)
                                            }
                                        }
                                    }
                                }
                            }
                            if (bot.whoCanAsk.any { !it.role.equals("owner", ignoreCase = true) }) {
                                item {
                                    CoveSecondaryButton(
                                        text = l10n.t("bots.keepOnlyOwner"),
                                        textColor = pal.danger,
                                        modifier = Modifier.fillMaxWidth(),
                                        onClick = { scope.launch { store.keepOnlyBotOwner(bot.id) } }
                                    )
                                }
                            }

                            item {
                                Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                    CoveSecondaryButton(
                                        text = l10n.t(if (bot.paused) "bots.resume" else "bots.pause"),
                                        height = 40.dp,
                                        modifier = Modifier.weight(1f),
                                        onClick = { scope.launch { store.toggleBotPause(bot.id) } }
                                    )
                                    Box(
                                        modifier = Modifier
                                            .height(40.dp)
                                            .clip(RoundedCornerShape(11.dp))
                                            .background(pal.dangerBg)
                                            .clickable { confirmDelete = true }
                                            .padding(horizontal = 16.dp),
                                        contentAlignment = Alignment.Center
                                    ) {
                                        Text(l10n.t("bots.deleteBot"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.danger)
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    if (showDispatchWorker) {
        DispatchWorkerSheet(
            store = store,
            state = state,
            bot = bot,
            chatId = activeChatId,
            onDismiss = { showDispatchWorker = false }
        )
    }
    if (showNewGoal) {
        NewBotGoalSheet(store = store, bot = bot, onDismiss = { showNewGoal = false })
    }
    if (showNewAutomation) {
        NewBotAutomationSheet(store = store, bot = bot, onDismiss = { showNewAutomation = false })
    }
    editingAutomation?.let { au ->
        BotAutomationSheet(store = store, bot = bot, existing = au, onDismiss = { editingAutomation = null })
    }
    if (showEditProfile) {
        EditBotProfileSheet(store = store, state = state, bot = bot, onDismiss = { showEditProfile = false })
    }
    if (showConfigureConnector) {
        ConfigureBotConnectorSheet(
            store = store,
            state = state,
            bot = bot,
            existing = editingConnector,
            onDismiss = {
                showConfigureConnector = false
                editingConnector = null
            }
        )
    }
    if (showAddMemory) {
        AddBotMemorySheet(store = store, bot = bot, onDismiss = { showAddMemory = false })
    }
    editingMemory?.let { mem ->
        EditBotMemorySheet(store = store, bot = bot, entry = mem, onDismiss = { editingMemory = null })
    }
    if (showAddCaller) {
        AddBotAllowedUserSheet(store = store, bot = bot, onDismiss = { showAddCaller = false })
    }
    pendingDeleteAutomation?.let { auto ->
        AlertDialog(
            onDismissRequest = { pendingDeleteAutomation = null },
            containerColor = pal.surface,
            title = { Text(l10n.tf("bots.deleteAutoConfirmTitle", mapOf("name" to auto.title)), color = pal.text) },
            text = { Text(l10n.t("bots.deleteAutoConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    val id = auto.id
                    pendingDeleteAutomation = null
                    scope.launch { store.deleteBotAutomation(bot.id, id) }
                }) { Text(l10n.t("inbox.delete"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { pendingDeleteAutomation = null }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
    pendingRemoveConnector?.let { conn ->
        AlertDialog(
            onDismissRequest = { pendingRemoveConnector = null },
            containerColor = pal.surface,
            title = { Text(l10n.tf("bots.removeConnectorConfirmTitle", mapOf("name" to conn.displayName)), color = pal.text) },
            text = { Text(l10n.t("bots.removeConnectorConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    val kind = conn.kind
                    val instId = conn.instanceId
                    pendingRemoveConnector = null
                    scope.launch { store.removeBotConnector(bot.id, kind, instId) }
                }) { Text(l10n.t("inbox.delete"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { pendingRemoveConnector = null }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
    pendingForgetMemory?.let { mem ->
        AlertDialog(
            onDismissRequest = { pendingForgetMemory = null },
            containerColor = pal.surface,
            title = { Text(l10n.t("bots.forgetMemoryConfirmTitle"), color = pal.text) },
            text = { Text(l10n.t("bots.forgetMemoryConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    val id = mem.id
                    pendingForgetMemory = null
                    scope.launch { store.forgetBotMemory(bot.id, id) }
                }) { Text(l10n.t("bots.forget"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { pendingForgetMemory = null }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
    pendingResetChat?.let { ch ->
        AlertDialog(
            onDismissRequest = { pendingResetChat = null },
            containerColor = pal.surface,
            title = { Text(l10n.tf("bots.resetChatConfirmTitle", mapOf("name" to ch.title)), color = pal.text) },
            text = { Text(l10n.t("bots.resetChatConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    val id = ch.id
                    pendingResetChat = null
                    scope.launch { store.resetBotChat(bot.id, id) }
                }) { Text(l10n.t("bots.resetChat"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { pendingResetChat = null }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
    pendingDeleteChat?.let { ch ->
        AlertDialog(
            onDismissRequest = { pendingDeleteChat = null },
            containerColor = pal.surface,
            title = { Text(l10n.tf("bots.deleteChatConfirmTitle", mapOf("name" to ch.title)), color = pal.text) },
            text = { Text(l10n.t("bots.deleteChatConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    val id = ch.id
                    pendingDeleteChat = null
                    scope.launch {
                        store.deleteBotChat(bot.id, id)
                        activeChatId = bot.chats.firstOrNull { it.id != id }?.id.orEmpty()
                    }
                }) { Text(l10n.t("bots.deleteChat"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { pendingDeleteChat = null }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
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
                    scope.launch { store.deleteBot(bot.id) }
                }) { Text(l10n.t("bots.deleteBot"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { confirmDelete = false }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun BotChatMessageRow(
    store: CoveStore,
    bot: BotModel,
    msg: BotMessage,
    expanded: Boolean,
    onToggleWorklog: () -> Unit,
    onOpenWorker: (String) -> Unit,
    onResolveItem: (String, String) -> Unit,
    onAllowBlocked: (String) -> Unit,
    onOpenConnectors: () -> Unit,
    onAcceptCreateBot: (BotCreateOffer) -> Unit,
    onOpenCreatedBot: (String) -> Unit,
    onCopyText: (String) -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current

    when (msg.kind) {
        "origin" -> {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(11.dp))
                    .background(pal.surfaceMuted)
                    .border(1.dp, pal.borderSubtle, RoundedCornerShape(11.dp))
                    .padding(horizontal = 11.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                if (msg.channel.isNotEmpty()) {
                    Box(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.surface)
                            .padding(horizontal = 7.dp, vertical = 3.dp)
                    ) {
                        Text(msg.channel, fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    }
                }
                Text(
                    listOf(msg.sender, msg.authStatus).filter { it.isNotEmpty() }.joinToString(" · "),
                    fontSize = 11.5.sp,
                    color = pal.textSecondary
                )
            }
        }

        "blocked" -> {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(pal.dangerBg)
                    .border(1.dp, pal.danger.copy(alpha = 0.6f), RoundedCornerShape(14.dp))
                    .padding(12.dp),
                horizontalArrangement = Arrangement.spacedBy(9.dp)
            ) {
                Icon(Icons.Rounded.GppBad, null, tint = pal.danger, modifier = Modifier.size(18.dp).padding(top = 2.dp))
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    Text(l10n.t("bots.blockedTitle"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.danger)
                    if (msg.canApproveSender) {
                        val connName = BotConnector(kind = msg.connectorKind, enabled = true).displayName
                        Text("$connName · ${msg.senderId}", fontSize = 12.sp, fontFamily = FontFamily.Monospace, color = pal.text)
                        if (bot.isSenderAllowed(msg.connectorKind, msg.senderId, msg.sender)) {
                            Text(l10n.t("bots.senderAllowed"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.success)
                        } else {
                            CoveSecondaryButton(
                                text = l10n.t("bots.allowSender"),
                                height = 32.dp,
                                onClick = { onAllowBlocked(msg.id) }
                            )
                        }
                    } else {
                        Text(msg.text, fontSize = 12.5.sp, color = pal.text)
                    }
                }
            }
        }

        "offer_connect" -> {
            val kind = msg.resolvedOfferKind
            val conn = BotConnector(kind = kind.ifEmpty { "mcp" }, enabled = false)
            val isConnected = kind.isNotEmpty() && bot.connectors.any { it.kind.equals(kind, ignoreCase = true) && it.enabled }
            if (msg.offerStatus == "dismissed" && !isConnected) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(pal.surfaceMuted)
                        .padding(horizontal = 11.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    BotConnectorIcon(kind = conn.kind, size = 24.dp)
                    Text(l10n.tf("bots.offerDismissed", mapOf("name" to conn.displayName)), fontSize = 12.sp, color = pal.textMuted)
                }
            } else {
                val shape = RoundedCornerShape(15.dp)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(shape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, shape)
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(9.dp)
                ) {
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        BotConnectorIcon(kind = conn.kind, size = 36.dp)
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(l10n.t("bots.offerConnectHeader"), fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                            Text(conn.displayName, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            if (msg.text.isNotEmpty()) {
                                Text(msg.text, fontSize = 12.sp, color = pal.textSecondary)
                            }
                        }
                    }
                    if (isConnected) {
                        Text("✓ ${l10n.t("bots.connectedBadge")}", fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.success)
                    } else {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(8.dp))
                                .background(pal.primaryBg)
                                .clickable(onClick = onOpenConnectors)
                                .padding(horizontal = 12.dp, vertical = 6.dp)
                        ) {
                            Text(l10n.t("bots.openConnectors"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.primaryText)
                        }
                    }
                }
            }
        }

        "offer_create_bot" -> {
            val offer = msg.createBotOffer
            if (offer != null) {
                val alreadyCreated = offer.createdBotId.isNotEmpty() || msg.offerStatus == "created"
                val shape = RoundedCornerShape(15.dp)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(shape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, shape)
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(9.dp)
                ) {
                    Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                        BotMascotAvatar(offer.avatar.ifEmpty { "otter" }, size = 36.dp)
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            Text(l10n.t("bots.offerCreateBotHeader"), fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                            Text(offer.name, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            if (offer.purpose.isNotEmpty()) {
                                Text(offer.purpose, fontSize = 12.sp, color = pal.textSecondary)
                            }
                        }
                    }
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        if (alreadyCreated) {
                            Text("✓ ${l10n.t("bots.botCreatedBadge")}", fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.success)
                            if (offer.createdBotId.isNotEmpty()) {
                                Text(
                                    l10n.t("bots.openBot"),
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.text,
                                    modifier = Modifier.clickable { onOpenCreatedBot(offer.createdBotId) }
                                )
                            }
                        } else {
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(pal.primaryBg)
                                    .clickable { onAcceptCreateBot(offer) }
                                    .padding(horizontal = 12.dp, vertical = 6.dp)
                            ) {
                                Text(l10n.t("bots.createSubmit"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.primaryText)
                            }
                        }
                    }
                }
            } else if (msg.text.isNotEmpty()) {
                CoveMarkdownView(markdown = msg.text)
            }
        }

        "user" -> {
            Column(modifier = Modifier.fillMaxWidth(), horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(3.dp)) {
                if (msg.sender.isNotEmpty() && msg.sender != "Owner") {
                    Text("${msg.sender}${if (msg.timeText.isEmpty()) "" else " · ${msg.timeText}"}", fontSize = 10.5.sp, color = pal.textMuted)
                }
                Column(
                    modifier = Modifier
                        .widthIn(max = 310.dp)
                        .clip(RoundedCornerShape(18.dp, 18.dp, 6.dp, 18.dp))
                        .background(pal.surfaceMuted)
                        .border(1.dp, pal.borderSubtle, RoundedCornerShape(18.dp, 18.dp, 6.dp, 18.dp))
                        .combinedClickable(
                            onClick = {},
                            onLongClick = { if (msg.text.isNotEmpty()) onCopyText(msg.text) }
                        )
                        .padding(horizontal = 13.dp, vertical = 10.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    if (msg.text.isNotEmpty()) {
                        Text(msg.text, fontSize = 14.sp, color = pal.text)
                    }
                    BotMessageAttachmentList(store = store, message = msg)
                }
            }
        }

        else -> {
            val trigger = msg.resolvedTrigger()
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .combinedClickable(
                        onClick = {},
                        onLongClick = { if (trigger.body.isNotEmpty()) onCopyText(trigger.body) }
                    ),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                if (trigger.kind.isNotEmpty()) {
                    val isLook = trigger.kind == "look_around"
                    val headerText = trigger.label.ifEmpty {
                        l10n.t(if (isLook) "bots.lookAroundTitle" else "bots.automationTrigger")
                    }
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.surfaceMuted)
                            .padding(horizontal = 8.dp, vertical = 3.5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp)
                    ) {
                        Icon(
                            if (isLook) Icons.Rounded.Visibility else Icons.Rounded.Schedule,
                            null,
                            tint = pal.textSecondary,
                            modifier = Modifier.size(12.dp)
                        )
                        Text(headerText, fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = pal.textSecondary)
                    }
                }

                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                    BotMascotAvatar(avatarSpec = bot.avatar, size = 22.dp)
                    Text(bot.name, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    if (msg.timeText.isNotEmpty()) {
                        Text(msg.timeText, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
                    }
                }

                if (msg.thinking.isNotEmpty() || msg.toolCalls.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(9.dp))
                            .background(pal.surfaceMuted)
                            .clickable(onClick = onToggleWorklog)
                            .padding(horizontal = 9.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        Icon(
                            if (expanded) Icons.Rounded.ExpandMore else Icons.Rounded.ChevronRight,
                            null,
                            tint = pal.textSecondary,
                            modifier = Modifier.size(14.dp)
                        )
                        val dur = if (msg.durationLabel.isEmpty()) "" else "${msg.durationLabel} · "
                        Text("$dur${l10n.tf("bots.toolSteps", mapOf("count" to "${msg.toolCalls.size}"))}", fontSize = 11.5.sp, color = pal.textSecondary)
                    }

                    if (expanded) {
                        Row(modifier = Modifier.fillMaxWidth().height(IntrinsicSize.Min).padding(start = 6.dp)) {
                            Box(modifier = Modifier.width(2.dp).fillMaxHeight().background(pal.borderStrong))
                            Column(
                                modifier = Modifier.weight(1f).padding(start = 10.dp),
                                verticalArrangement = Arrangement.spacedBy(6.dp)
                            ) {
                                if (msg.thinking.isNotEmpty()) {
                                    Text(msg.thinking, fontSize = 12.sp, color = pal.textMuted)
                                }
                                msg.toolCalls.forEach { tc ->
                                    val glyph = when {
                                        !tc.done -> "…"
                                        tc.failed -> "✕"
                                        else -> "✓"
                                    }
                                    val glyphColor = when {
                                        !tc.done -> pal.textMuted
                                        tc.failed -> pal.danger
                                        else -> pal.success
                                    }
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .clip(RoundedCornerShape(9.dp))
                                            .background(if (tc.failed) pal.dangerBg.copy(alpha = 0.6f) else pal.surface)
                                            .border(1.dp, if (tc.failed) pal.danger.copy(alpha = 0.4f) else pal.borderSubtle, RoundedCornerShape(9.dp))
                                            .padding(horizontal = 9.dp, vertical = 6.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(7.dp)
                                    ) {
                                        Text(glyph, color = glyphColor, fontWeight = FontWeight.Bold)
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(tc.label, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = if (tc.failed) pal.danger else pal.text)
                                            if (tc.command.isNotEmpty()) {
                                                Text(tc.command, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                            }
                                        }
                                    }
                                }
                            }
                        }
                    }
                }

                if (msg.streaming && trigger.body.isEmpty()) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        CircularProgressIndicator(modifier = Modifier.size(13.dp), strokeWidth = 1.6.dp, color = pal.textMuted)
                        Text(l10n.t("detail.working"), fontSize = 12.5.sp, color = pal.textMuted)
                    }
                } else if (trigger.body.isNotEmpty()) {
                    if (msg.failed) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(12.dp))
                                .background(pal.dangerBg)
                                .border(1.dp, pal.danger.copy(alpha = 0.45f), RoundedCornerShape(12.dp))
                                .padding(10.dp)
                        ) {
                            Text(trigger.body, fontSize = 13.5.sp, color = pal.danger)
                        }
                    } else {
                        CoveMarkdownView(markdown = trigger.body)
                    }
                }

                if (msg.attachmentMeta.isNotEmpty()) {
                    BotMessageAttachmentList(store = store, message = msg)
                }

                if (msg.workerRef.isNotEmpty()) {
                    bot.workers.firstOrNull { it.id == msg.workerRef }?.let { wk ->
                        BotWorkerInlineCard(worker = wk, onClick = { onOpenWorker(wk.id) })
                    }
                }

                if (msg.itemRef.isNotEmpty()) {
                    bot.items.firstOrNull { it.id == msg.itemRef }?.let { item ->
                        if (item.isPendingNeedsYou) {
                            BotNeedsYouCard(bot = bot, item = item, showBotHeader = false, onResolve = { onResolveItem(item.id, it) })
                        } else if (item.resolved.isNotEmpty()) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(pal.surfaceMuted)
                                    .padding(horizontal = 11.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp)
                            ) {
                                Text("✓ #${item.num}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = pal.success)
                                Text(item.resolved, fontSize = 12.sp, color = pal.textSecondary)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun BotWorkerInlineCard(worker: BotWorker, onClick: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val shape = RoundedCornerShape(15.dp)
    val isReady = worker.status == "ready"
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(pal.surface)
            .border(1.dp, pal.border, shape)
            .clickable(onClick = onClick)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(7.dp)
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(
                text = "${worker.repoName} · ${worker.branch}",
                fontSize = 11.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f)
            )
            Box(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(if (isReady) pal.successBg else pal.surfaceMuted)
                    .padding(horizontal = 8.dp, vertical = 3.dp)
            ) {
                Text(
                    text = if (isReady) l10n.t("status.ready") else l10n.t("status.running"),
                    fontSize = 10.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = if (isReady) pal.success else pal.textSecondary
                )
            }
        }
        Text(worker.title, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
        if (worker.summary.isNotEmpty()) {
            Text(worker.summary, fontSize = 12.sp, color = pal.textSecondary, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            CoveDiffSquares(added = worker.added, deleted = worker.removed)
            Text("+${worker.added}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
            Text("-${worker.removed}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
            Spacer(Modifier.weight(1f))
            Text(l10n.t("detail.reviewDiff"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
        }
    }
}

@Composable
internal fun BotLaneChip(label: String, selected: Boolean, onClick: () -> Unit) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .height(29.dp)
            .clip(CircleShape)
            .background(if (selected) pal.primaryBg else pal.surface)
            .then(if (selected) Modifier else Modifier.border(1.dp, pal.border, CircleShape))
            .clickable(onClick = onClick)
            .padding(horizontal = 11.dp),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = label,
            fontSize = 11.5.sp,
            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            color = if (selected) pal.primaryText else pal.textSecondary
        )
    }
}

@Composable
private fun BotComposerChip(label: String, onClick: () -> Unit) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .height(26.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(pal.surfaceMuted)
            .clickable(onClick = onClick)
            .padding(horizontal = 8.5.dp),
        contentAlignment = Alignment.Center
    ) {
        Text(label, fontSize = 11.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary, maxLines = 1)
    }
}

@Composable
private fun BotUpkeepRow(title: String, desc: String, checked: Boolean, onToggle: () -> Unit) {
    val pal = LocalCovePalette.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(title, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            Text(desc, fontSize = 11.5.sp, color = pal.textMuted)
        }
        Switch(checked = checked, onCheckedChange = { onToggle() }, colors = coveSwitchColors())
    }
}

@Composable
private fun SectionTitleText(text: String) {
    val pal = LocalCovePalette.current
    Text(text, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted, modifier = Modifier.padding(horizontal = 4.dp))
}

@Composable
private fun BotInsetEmpty(text: String) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.surfaceMuted)
            .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
            .padding(12.dp)
    ) {
        Text(text, fontSize = 12.sp, color = pal.textMuted)
    }
}

private fun goalModeLabel(mode: String, l10n: dev.cove.mobile.i18n.CoveL10n): String = when (mode) {
    "passive" -> l10n.t("bots.goalPassive")
    "auto" -> l10n.t("bots.goalAuto")
    else -> l10n.t("bots.goalSuggest")
}
