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
import androidx.compose.material.icons.rounded.ArrowUpward
import androidx.compose.material.icons.rounded.DeleteOutline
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
import dev.cove.mobile.store.*
import dev.cove.mobile.ui.components.BotMascotAvatar
import dev.cove.mobile.ui.components.CoveConnectionBanner
import dev.cove.mobile.ui.components.CoveMarkdownView
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalFoundationApi::class)
@Composable
fun BotGroupDetailScreen(
    store: CoveStore,
    state: CoveUiState,
    groupId: String
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    val group = state.botGroup(groupId)
    val listState = rememberLazyListState()

    val draftText = state.botGroupDraft(groupId)
    val groupChips = state.botGroupAttachments[groupId].orEmpty()
    val sendingAttachments = "group:$groupId" in state.sendingBotAttachmentKeys
    var showMentionPicker by remember(groupId) { mutableStateOf(false) }
    var confirmDelete by remember { mutableStateOf(false) }

    LaunchedEffect(groupId, group?.messages?.size) {
        val count = group?.messages?.size ?: 0
        if (count > 0) {
            listState.animateScrollToItem(count - 1)
        }
    }

    if (group == null) {
        Box(Modifier.fillMaxSize().background(pal.background), contentAlignment = Alignment.Center) {
            Text(l10n.t("bots.notFound"), color = pal.textMuted)
        }
        return
    }

    val members = group.memberBotIds.mapNotNull { state.bot(it) }
    val modeLabel = if (group.replyMode == "mention") {
        l10n.t("bots.groupModeMention")
    } else {
        l10n.tf("bots.groupModeCoordinator", mapOf("name" to (state.bot(group.replyMode)?.name.orEmpty())))
    }

    fun insertMention(botName: String) {
        val next = if (draftText.endsWith("@")) {
            "$draftText$botName "
        } else {
            val prefix = if (draftText.isEmpty() || draftText.endsWith(" ")) "" else " "
            "$draftText$prefix@$botName "
        }
        store.setBotGroupDraft(groupId, next)
        showMentionPicker = false
    }

    Column(modifier = Modifier.fillMaxSize().background(pal.background)) {
        // Header
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.background)
                .statusBarsPadding()
                .padding(horizontal = 14.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            IconButton(onClick = { store.closeBotRoute() }, modifier = Modifier.size(34.dp)) {
                Icon(Icons.AutoMirrored.Rounded.ArrowBack, l10n.t("detail.back"), tint = pal.text)
            }
            Column(modifier = Modifier.weight(1f)) {
                Text(group.name, fontSize = 15.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(
                    "${l10n.tf("bots.groupMembersCount", mapOf("count" to "${members.size}"))} · $modeLabel",
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = pal.textMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
            Box(
                modifier = Modifier
                    .size(34.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(10.dp))
                    .clickable { confirmDelete = true },
                contentAlignment = Alignment.Center
            ) {
                Icon(Icons.Rounded.DeleteOutline, l10n.t("inbox.delete"), tint = pal.textSecondary, modifier = Modifier.size(18.dp))
            }
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        CoveConnectionBanner(state = state.connectionState) {
            scope.launch { store.reconnectNow() }
        }

        // Member @mention quick strip
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.stage)
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 14.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp)
        ) {
            members.forEach { member ->
                Row(
                    modifier = Modifier
                        .height(28.dp)
                        .clip(CircleShape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, CircleShape)
                        .clickable { insertMention(member.name) }
                        .padding(start = 4.dp, end = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp)
                ) {
                    BotMascotAvatar(avatarSpec = member.avatar, size = 20.dp)
                    Text("@${member.name}", fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.text)
                }
            }
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        // Messages
        LazyColumn(
            state = listState,
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentPadding = PaddingValues(14.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp)
        ) {
            items(group.messages, key = { it.id }) { msg ->
                if (msg.kind == "user") {
                    Box(modifier = Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                        Column(
                            modifier = Modifier
                                .widthIn(max = 310.dp)
                                .clip(RoundedCornerShape(18.dp, 18.dp, 6.dp, 18.dp))
                                .background(pal.surfaceMuted)
                                .border(1.dp, pal.borderSubtle, RoundedCornerShape(18.dp, 18.dp, 6.dp, 18.dp))
                                .combinedClickable(
                                    onClick = {},
                                    onLongClick = {
                                        if (msg.text.isNotEmpty()) {
                                            clipboard.setText(AnnotatedString(msg.text))
                                            store.showToast(l10n.t("bots.copied"), "")
                                        }
                                    }
                                )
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
                    val senderBot = state.bot(msg.botId) ?: members.firstOrNull()
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .combinedClickable(
                                onClick = {},
                                onLongClick = {
                                    if (msg.text.isNotEmpty()) {
                                        clipboard.setText(AnnotatedString(msg.text))
                                        store.showToast(l10n.t("bots.copied"), "")
                                    }
                                }
                            ),
                        verticalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
                            if (senderBot != null) {
                                BotMascotAvatar(avatarSpec = senderBot.avatar, size = 24.dp)
                                Text(senderBot.name, fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                Box(
                                    modifier = Modifier
                                        .clip(CircleShape)
                                        .background(pal.surfaceMuted)
                                        .padding(horizontal = 6.dp, vertical = 2.dp)
                                ) {
                                    Text(senderBot.providerEnum.displayName, fontSize = 10.sp, fontWeight = FontWeight.SemiBold, color = pal.textSecondary)
                                }
                            }
                            if (msg.timeText.isNotEmpty()) {
                                Text(msg.timeText, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
                            }
                        }
                        if (msg.streaming && msg.text.isEmpty()) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                                CircularProgressIndicator(modifier = Modifier.size(13.dp), strokeWidth = 1.6.dp, color = pal.textMuted)
                                Text(l10n.t("detail.working"), fontSize = 12.5.sp, color = pal.textMuted)
                            }
                        } else if (msg.failed) {
                            Box(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(RoundedCornerShape(12.dp))
                                    .background(pal.dangerBg)
                                    .border(1.dp, pal.danger.copy(alpha = 0.45f), RoundedCornerShape(12.dp))
                                    .padding(10.dp)
                            ) {
                                Text(msg.text, fontSize = 13.5.sp, color = pal.danger)
                            }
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

        // Mention picker + composer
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
            if (showMentionPicker && members.isNotEmpty()) {
                val popShape = RoundedCornerShape(14.dp)
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(popShape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, popShape)
                        .padding(6.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp)
                ) {
                    Text(l10n.t("bots.pickMention"), fontSize = 10.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted, modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp))
                    members.forEach { member ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(9.dp))
                                .clickable { insertMention(member.name) }
                                .padding(horizontal = 8.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(9.dp)
                        ) {
                            BotMascotAvatar(avatarSpec = member.avatar, size = 26.dp)
                            Column(modifier = Modifier.weight(1f)) {
                                Text(member.name, fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                                if (member.purpose.isNotEmpty()) {
                                    Text(member.purpose, fontSize = 11.sp, color = pal.textMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                }
                            }
                        }
                    }
                }
            }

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
                        Text(l10n.t("bots.groupComposerPlaceholder"), fontSize = 14.sp, color = pal.textMuted)
                    }
                    BasicTextField(
                        value = draftText,
                        onValueChange = {
                            store.setBotGroupDraft(groupId, it)
                            showMentionPicker = it.endsWith("@")
                        },
                        textStyle = TextStyle(fontSize = 14.sp, color = pal.text),
                        cursorBrush = SolidColor(pal.text),
                        maxLines = 4,
                        modifier = Modifier.fillMaxWidth()
                    )
                }

                BotAttachmentChipStrip(
                    chips = groupChips,
                    onRemove = { chipId -> store.removeBotGroupAttachment(groupId, chipId) }
                )

                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(
                        modifier = Modifier
                            .height(26.dp)
                            .clip(RoundedCornerShape(8.dp))
                            .background(pal.surfaceMuted)
                            .clickable { showMentionPicker = !showMentionPicker }
                            .padding(horizontal = 9.dp),
                        contentAlignment = Alignment.Center
                    ) {
                        Text("@ ${l10n.t("bots.mentionBtn")}", fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
                    }
                    if (state.supportsBotAttachments) {
                        BotAttachmentPickerButton(
                            store = store,
                            enabled = !sendingAttachments,
                            onPicked = { name, data, isImage ->
                                store.addBotGroupAttachment(group.id, name, data, isImage)
                            }
                        )
                    }
                    Spacer(Modifier.weight(1f))
                    val hasUploads = groupChips.any { it.attachmentData != null }
                    val canSend = (draftText.isNotBlank() || hasUploads) && !sendingAttachments
                    Box(
                        modifier = Modifier
                            .size(30.dp)
                            .clip(CircleShape)
                            .background(pal.primaryBg.copy(alpha = if (canSend) 1f else 0.35f))
                            .clickable(enabled = canSend) {
                                val text = draftText
                                store.setBotGroupDraft(groupId, "")
                                showMentionPicker = false
                                scope.launch { store.sendBotGroupMessage(group.id, text) }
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

    if (confirmDelete) {
        AlertDialog(
            onDismissRequest = { confirmDelete = false },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = { Text(l10n.tf("bots.deleteGroupConfirmTitle", mapOf("name" to group.name)), color = pal.text) },
            confirmButton = {
                TextButton(onClick = {
                    confirmDelete = false
                    scope.launch { store.deleteBotGroup(group.id) }
                }) { Text(l10n.t("inbox.delete"), color = pal.danger) }
            },
            dismissButton = {
                TextButton(onClick = { confirmDelete = false }) { Text(l10n.t("common.cancel"), color = pal.textSecondary) }
            }
        )
    }
}
