package dev.cove.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.ArrowUpward
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material.icons.rounded.Stop
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.TextStyle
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

@Composable
fun BotWorkerDetailScreen(
    store: CoveStore,
    state: CoveUiState,
    botId: String,
    workerId: String,
    initialTab: BotWorkerTab = BotWorkerTab.DIFF
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val bot = state.bot(botId)
    val worker = bot?.workers?.firstOrNull { it.id == workerId }
    val diffFiles = state.workerDiffsById[workerId].orEmpty()

    var activeTab by remember(workerId) { mutableStateOf(initialTab) }
    var selectedFileId by remember(workerId) { mutableStateOf("") }
    val draftText = state.botWorkerDraft(botId, workerId)
    val workerChips = state.botWorkerAttachments[BotLaneKey(botId, workerId)].orEmpty()
    val sendingAttachments = "worker:$botId:$workerId" in state.sendingBotAttachmentKeys

    LaunchedEffect(workerId) {
        if (state.workerDiffsById[workerId] == null) {
            store.loadBotWorkerDiff(botId, workerId)
        }
    }

    if (bot == null || worker == null) {
        Box(Modifier.fillMaxSize().background(pal.background), contentAlignment = Alignment.Center) {
            Text(l10n.t("bots.notFound"), color = pal.textMuted)
        }
        return
    }

    val isReady = worker.status == "ready"
    Column(modifier = Modifier.fillMaxSize().background(pal.background)) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.background)
                .statusBarsPadding()
                .padding(horizontal = 14.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                IconButton(onClick = { store.closeBotRoute() }, modifier = Modifier.size(34.dp)) {
                    Icon(Icons.AutoMirrored.Rounded.ArrowBack, l10n.t("detail.back"), tint = pal.text)
                }
                BotMascotAvatar(avatarSpec = bot.avatar, size = 30.dp)
                Column(modifier = Modifier.weight(1f)) {
                    Text(worker.title, fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = pal.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    Text("${worker.repoName} · ${worker.branch}", fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                Box(
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(if (isReady) pal.successBg else pal.surfaceMuted)
                        .padding(horizontal = 8.dp, vertical = 3.5.dp)
                ) {
                    Text(
                        text = if (isReady) l10n.t("status.ready") else l10n.t("status.running"),
                        fontSize = 10.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = if (isReady) pal.success else pal.textSecondary
                    )
                }
            }

            CoveSegmented(
                options = BotWorkerTab.entries,
                selected = activeTab,
                onSelect = { activeTab = it },
                labelOf = { tab ->
                    when (tab) {
                        BotWorkerTab.DIFF -> l10n.tf("detail.tabDiff", mapOf("count" to "${maxOf(diffFiles.size, worker.filesCount)}"))
                        BotWorkerTab.CHAT -> l10n.t("bots.workerChat")
                    }
                }
            )
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        CoveConnectionBanner(state = state.connectionState) {
            scope.launch { store.reconnectNow() }
        }

        if (activeTab == BotWorkerTab.DIFF) {
            val activeFile = diffFiles.firstOrNull { it.id == selectedFileId } ?: diffFiles.firstOrNull()
            val totalAdded = if (diffFiles.isEmpty()) worker.added else diffFiles.sumOf { it.added }
            val totalDeleted = if (diffFiles.isEmpty()) worker.removed else diffFiles.sumOf { it.deleted }

            LazyColumn(
                modifier = Modifier.weight(1f).fillMaxWidth().navigationBarsPadding().imePadding(),
                contentPadding = PaddingValues(14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp)
            ) {
                item {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(11.dp))
                            .background(pal.surfaceMuted)
                            .border(1.dp, pal.borderSubtle, RoundedCornerShape(11.dp))
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        CoveDiffSquares(added = totalAdded, deleted = totalDeleted)
                        Text("+$totalAdded", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
                        Text("-$totalDeleted", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
                        Spacer(Modifier.weight(1f))
                        if (activeFile != null) {
                            Text(
                                text = if (state.diffWrapLines) l10n.t("diff.wrapOn") else l10n.t("diff.wrapOff"),
                                fontSize = 11.sp,
                                fontWeight = FontWeight.Medium,
                                color = pal.textSecondary,
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(pal.surface)
                                    .border(1.dp, pal.border, CircleShape)
                                    .clickable { store.toggleDiffWrapLines() }
                                    .padding(horizontal = 10.dp, vertical = 4.dp)
                            )
                        }
                        Icon(
                            Icons.Rounded.Refresh,
                            l10n.t("diff.refreshStatus"),
                            tint = pal.textSecondary,
                            modifier = Modifier
                                .size(18.dp)
                                .clickable { scope.launch { store.loadBotWorkerDiff(botId, workerId) } }
                        )
                    }
                }

                if (workerId in state.loadingWorkerDiffIds && diffFiles.isEmpty()) {
                    item {
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(vertical = 36.dp),
                            horizontalArrangement = Arrangement.Center,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textMuted)
                            Spacer(Modifier.width(8.dp))
                            Text(l10n.t("dirPicker.loading"), fontSize = 12.5.sp, color = pal.textMuted)
                        }
                    }
                } else if (diffFiles.isEmpty()) {
                    item {
                        Column(
                            modifier = Modifier.fillMaxWidth().padding(vertical = 36.dp, horizontal = 18.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                            verticalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            Text(l10n.t("diff.emptyTitle"), fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            Text(l10n.t("diff.emptyDesc"), fontSize = 12.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
                        }
                    }
                } else {
                    item {
                        Row(
                            modifier = Modifier.horizontalScroll(rememberScrollState()),
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            diffFiles.forEach { file ->
                                val selected = file.id == activeFile?.id
                                val kindBg = when {
                                    selected -> Color.White.copy(alpha = 0.18f)
                                    file.changeKind == "A" -> pal.successBg
                                    else -> pal.warningBg
                                }
                                val kindFg = when {
                                    selected -> pal.primaryText
                                    file.changeKind == "A" -> pal.success
                                    else -> pal.warning
                                }
                                Row(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(if (selected) pal.primaryBg else pal.surface)
                                        .border(1.dp, if (selected) Color.Transparent else pal.border, CircleShape)
                                        .clickable { selectedFileId = file.id }
                                        .padding(horizontal = 11.dp, vertical = 6.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                                ) {
                                    Box(
                                        modifier = Modifier
                                            .size(16.dp)
                                            .clip(RoundedCornerShape(4.dp))
                                            .background(kindBg),
                                        contentAlignment = Alignment.Center
                                    ) {
                                        Text(file.changeKind, fontSize = 10.sp, fontWeight = FontWeight.Bold, fontFamily = FontFamily.Monospace, color = kindFg)
                                    }
                                    Text(file.name, fontSize = 11.5.sp, fontWeight = FontWeight.Medium, fontFamily = FontFamily.Monospace, color = if (selected) pal.primaryText else pal.textSecondary)
                                    Text("+${file.added} -${file.deleted}", fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = (if (selected) pal.primaryText else pal.textSecondary).copy(alpha = 0.72f))
                                }
                            }
                        }
                    }

                    if (activeFile != null) {
                        item(key = "diff-${activeFile.id}") {
                            val ext = activeFile.name.substringAfterLast('.', "go")
                            val hScroll = rememberScrollState()
                            val shape = RoundedCornerShape(14.dp)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(shape)
                                    .background(pal.codeBg)
                                    .border(1.dp, pal.border, shape)
                            ) {
                                Text(
                                    text = "${activeFile.path} · ${activeFile.hunkHeader}",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = pal.textMuted,
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .background(pal.diffHunkBg)
                                        .padding(horizontal = 12.dp, vertical = 7.dp)
                                )
                                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                                SelectionContainer {
                                    Column(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .then(if (!state.diffWrapLines) Modifier.horizontalScroll(hScroll) else Modifier)
                                            .padding(bottom = 6.dp)
                                    ) {
                                        activeFile.lines.forEach { line ->
                                            val (sign, bg, signColor) = when (line.kind) {
                                                DiffLine.Kind.ADDITION -> Triple("+", pal.diffAddBg, pal.success)
                                                DiffLine.Kind.DELETION -> Triple("-", pal.diffDelBg, pal.danger)
                                                DiffLine.Kind.CONTEXT -> Triple(" ", Color.Transparent, pal.textMuted)
                                            }
                                            Row(
                                                modifier = Modifier
                                                    .fillMaxWidth()
                                                    .background(bg)
                                                    .padding(horizontal = 8.dp, vertical = 2.dp),
                                                verticalAlignment = Alignment.Top
                                            ) {
                                                Text(
                                                    text = "${line.lineNumber}",
                                                    fontSize = 11.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    color = pal.textMuted.copy(alpha = 0.65f),
                                                    textAlign = TextAlign.End,
                                                    modifier = Modifier.width(34.dp).padding(end = 8.dp)
                                                )
                                                Text(
                                                    text = sign,
                                                    fontSize = 11.5.sp,
                                                    fontWeight = FontWeight.Bold,
                                                    fontFamily = FontFamily.Monospace,
                                                    color = signColor,
                                                    modifier = Modifier.width(14.dp)
                                                )
                                                Text(
                                                    text = CoveSyntaxHighlighter.highlightLine(line.text, ext, pal),
                                                    fontSize = 11.5.sp,
                                                    fontFamily = FontFamily.Monospace,
                                                    softWrap = state.diffWrapLines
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
        } else {
            val isStreaming = state.isBotWorkerStreaming(bot.id, worker.id)
            LazyColumn(
                modifier = Modifier.weight(1f).fillMaxWidth(),
                contentPadding = PaddingValues(14.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp)
            ) {
                if (worker.summary.isNotEmpty() && worker.messages.isEmpty()) {
                    item { CoveMarkdownView(markdown = worker.summary) }
                }
                items(worker.messages, key = { it.id }) { msg ->
                    if (msg.kind == "user") {
                        Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                            Column(
                                modifier = Modifier
                                    .widthIn(max = 310.dp)
                                    .clip(RoundedCornerShape(18.dp))
                                    .background(pal.surfaceMuted)
                                    .padding(horizontal = 13.dp, vertical = 10.dp),
                                verticalArrangement = Arrangement.spacedBy(6.dp)
                            ) {
                                if (msg.text.isNotEmpty()) {
                                    Text(msg.text, fontSize = 14.sp, color = pal.text)
                                }
                                if (msg.attachmentMeta.isNotEmpty()) {
                                    BotMessageAttachmentList(store = store, message = msg)
                                }
                            }
                        }
                    } else {
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                BotMascotAvatar(avatarSpec = bot.avatar, size = 22.dp)
                                Text("${bot.name} · Worker", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            }
                            if (msg.streaming && msg.text.isEmpty()) {
                                CircularProgressIndicator(modifier = Modifier.size(13.dp), strokeWidth = 1.6.dp, color = pal.textMuted)
                            } else {
                                CoveMarkdownView(markdown = msg.text)
                            }
                            if (msg.attachmentMeta.isNotEmpty()) {
                                BotMessageAttachmentList(store = store, message = msg)
                            }
                        }
                    }
                }
            }

            HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(pal.background)
                    .navigationBarsPadding()
                    .imePadding()
                    .padding(horizontal = 12.dp, vertical = 9.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                BotAttachmentChipStrip(
                    chips = workerChips,
                    onRemove = { chipId -> store.removeBotWorkerAttachment(botId, workerId, chipId) }
                )
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(20.dp))
                        .background(pal.surface)
                        .border(1.dp, pal.border, RoundedCornerShape(20.dp))
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Box(Modifier.weight(1f)) {
                        if (draftText.isEmpty()) {
                            Text(l10n.t("bots.workerComposerPlaceholder"), fontSize = 14.sp, color = pal.textMuted)
                        }
                        BasicTextField(
                            value = draftText,
                            onValueChange = { store.setBotWorkerDraft(botId, workerId, it) },
                            textStyle = TextStyle(fontSize = 14.sp, color = pal.text),
                            cursorBrush = SolidColor(pal.text),
                            maxLines = 3,
                            modifier = Modifier.fillMaxWidth()
                        )
                    }
                    if (state.supportsBotAttachments) {
                        BotAttachmentPickerButton(
                            store = store,
                            enabled = !isStreaming,
                            onPicked = { name, data, isImage ->
                                store.addBotWorkerAttachment(botId, workerId, name, data, isImage)
                            }
                        )
                    }
                    if (isStreaming) {
                        Box(
                            modifier = Modifier
                                .size(30.dp)
                                .clip(CircleShape)
                                .background(pal.danger)
                                .clickable { scope.launch { store.cancelBotWorker(bot.id, worker.id) } },
                            contentAlignment = Alignment.Center
                        ) {
                            Icon(Icons.Rounded.Stop, l10n.t("detail.stop"), tint = pal.primaryText, modifier = Modifier.size(16.dp))
                        }
                    } else {
                        val hasUploads = workerChips.any { it.attachmentData != null }
                        val canSend = (draftText.isNotBlank() || hasUploads) && !sendingAttachments
                        Box(
                            modifier = Modifier
                                .size(30.dp)
                                .clip(CircleShape)
                                .background(pal.primaryBg.copy(alpha = if (canSend) 1f else 0.35f))
                                .clickable(enabled = canSend) {
                                    val text = draftText
                                    store.setBotWorkerDraft(botId, workerId, "")
                                    scope.launch { store.sendBotWorkerMessage(bot.id, worker.id, text) }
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
}
