package dev.cove.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.ArrowUpward
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.KeyboardArrowLeft
import androidx.compose.material.icons.rounded.KeyboardArrowRight
import androidx.compose.material.icons.rounded.KeyboardArrowUp
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material.icons.rounded.Terminal
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.TerminalInfo
import dev.cove.mobile.model.TerminalKeys
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.store.attachTerminal
import dev.cove.mobile.store.closeTerminals
import dev.cove.mobile.store.closeTerminalSession
import dev.cove.mobile.store.createTerminal
import dev.cove.mobile.store.deleteTerminal
import dev.cove.mobile.store.reconnectTerminal
import dev.cove.mobile.store.refreshTerminals
import dev.cove.mobile.store.sendTerminalLine
import dev.cove.mobile.store.sendTerminalSpecialKey
import dev.cove.mobile.store.takeTerminalControl
import dev.cove.mobile.ui.components.CovePrimaryButton
import dev.cove.mobile.ui.components.CoveSecondaryButton
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@Composable
fun TerminalScreen(
    store: CoveStore,
    state: CoveUiState
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val terminal = state.terminal
    val activeSession = terminal.activeSessionId?.let { id -> terminal.sessions.firstOrNull { it.id == id } }
    var pendingDelete by remember { mutableStateOf<TerminalInfo?>(null) }

    pendingDelete?.let { session ->
        AlertDialog(
            onDismissRequest = { pendingDelete = null },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = { Text(l10n.t("terminal.deleteConfirmTitle"), fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = pal.text) },
            text = { Text(l10n.t("terminal.deleteConfirmDesc"), color = pal.textSecondary) },
            confirmButton = {
                TextButton(onClick = {
                    pendingDelete = null
                    scope.launch { store.deleteTerminal(session.id) }
                }) {
                    Text(l10n.t("terminal.delete"), color = pal.danger, fontWeight = FontWeight.SemiBold)
                }
            },
            dismissButton = {
                TextButton(onClick = { pendingDelete = null }) {
                    Text(l10n.t("common.cancel"), color = pal.textSecondary)
                }
            }
        )
    }

    Column(modifier = Modifier.fillMaxSize().background(pal.background)) {
        if (!state.supportsTerminals) {
            TerminalHeader(
                title = l10n.t("terminal.title"),
                onBack = { store.closeTerminals() }
            )
            HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
            Column(
                modifier = Modifier.fillMaxWidth().padding(24.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Icon(Icons.Rounded.Terminal, null, tint = pal.textMuted, modifier = Modifier.size(32.dp))
                Text(l10n.t("terminal.unsupportedTitle"), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                Text(
                    l10n.t("terminal.unsupportedDesc"),
                    fontSize = 12.5.sp,
                    color = pal.textSecondary,
                    textAlign = TextAlign.Center,
                    lineHeight = 18.sp
                )
            }
        } else if (terminal.activeSessionId == null) {
            TerminalSessionList(
                store = store,
                state = state,
                onBack = { store.closeTerminals() },
                onRequestDelete = { pendingDelete = it }
            )
        } else {
            TerminalSessionView(
                store = store,
                state = state,
                session = activeSession,
                onBack = { store.closeTerminalSession() },
                onRequestDelete = { id ->
                    val info = terminal.sessions.firstOrNull { it.id == id }
                        ?: TerminalInfo(id = id)
                    pendingDelete = info
                }
            )
        }
    }
}

@Composable
private fun TerminalHeader(
    title: String,
    subtitle: String = "",
    onBack: () -> Unit,
    actions: @Composable () -> Unit = {}
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(pal.background)
            .statusBarsPadding()
            .padding(horizontal = 10.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp)
    ) {
        IconButton(onClick = onBack, modifier = Modifier.size(36.dp)) {
            Icon(Icons.AutoMirrored.Rounded.ArrowBack, l10n.t("detail.back"), tint = pal.text)
        }
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
            Text(
                text = title,
                fontSize = 15.5.sp,
                fontWeight = FontWeight.SemiBold,
                color = pal.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            if (subtitle.isNotEmpty()) {
                Text(
                    text = subtitle,
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = pal.textMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
        }
        actions()
    }
}

@Composable
private fun TerminalFeedback(
    requiredScope: String?,
    error: String?
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    if (requiredScope == null && error.isNullOrBlank()) return
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (requiredScope != null) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(pal.warningBg)
                    .border(1.dp, pal.warningBorder, RoundedCornerShape(14.dp))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                Text(l10n.t("terminal.scopeRequiredTitle"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.warning)
                Text(
                    l10n.tf("terminal.scopeRequiredDesc", mapOf("scope" to requiredScope)),
                    fontSize = 12.sp,
                    color = pal.textSecondary,
                    lineHeight = 17.sp
                )
            }
        }
        if (!error.isNullOrBlank() && requiredScope == null) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(pal.dangerBg)
                    .border(1.dp, pal.danger.copy(alpha = 0.35f), RoundedCornerShape(12.dp))
                    .padding(horizontal = 12.dp, vertical = 9.dp)
            ) {
                Text(error, fontSize = 12.sp, color = pal.danger, lineHeight = 17.sp)
            }
        }
    }
}

@Composable
private fun ColumnScope.TerminalSessionList(
    store: CoveStore,
    state: CoveUiState,
    onBack: () -> Unit,
    onRequestDelete: (TerminalInfo) -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val terminal = state.terminal

    TerminalHeader(
        title = l10n.t("terminal.title"),
        subtitle = l10n.t("terminal.sessionsTitle"),
        onBack = onBack
    ) {
        IconButton(
            enabled = !terminal.loading,
            onClick = { scope.launch { store.refreshTerminals() } },
            modifier = Modifier.size(34.dp)
        ) {
            if (terminal.loading) {
                CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textSecondary)
            } else {
                Icon(Icons.Rounded.Refresh, l10n.t("terminal.refresh"), tint = pal.textSecondary, modifier = Modifier.size(19.dp))
            }
        }
    }
    HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

    LazyColumn(
        modifier = Modifier.weight(1f).fillMaxWidth(),
        contentPadding = PaddingValues(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        item(key = "feedback") {
            TerminalFeedback(requiredScope = terminal.requiredScope, error = terminal.error)
        }
        item(key = "actions") {
            Row(
                modifier = Modifier.fillMaxWidth().padding(top = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                CovePrimaryButton(
                    text = l10n.t("terminal.newShell"),
                    icon = Icons.Rounded.Add,
                    modifier = Modifier.weight(1f),
                    enabled = !terminal.loading && terminal.requiredScope == null
                ) {
                    scope.launch { store.createTerminal(kind = "shell") }
                }
                if (terminal.originThreadId.isNotBlank()) {
                    CoveSecondaryButton(
                        text = l10n.t("terminal.newTui"),
                        modifier = Modifier.weight(1f),
                        enabled = !terminal.loading && terminal.requiredScope == null
                    ) {
                        scope.launch { store.createTerminal(kind = "tui", threadId = terminal.originThreadId) }
                    }
                }
            }
        }
        if (terminal.loading && terminal.sessions.isEmpty()) {
            item(key = "loading") {
                Row(
                    modifier = Modifier.fillMaxWidth().padding(vertical = 30.dp),
                    horizontalArrangement = Arrangement.Center,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textMuted)
                    Spacer(Modifier.width(8.dp))
                    Text(l10n.t("terminal.loading"), fontSize = 12.5.sp, color = pal.textMuted)
                }
            }
        } else if (terminal.sessions.isEmpty()) {
            item(key = "empty") {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(14.dp))
                        .background(pal.surfaceMuted)
                        .border(1.dp, pal.borderSubtle, RoundedCornerShape(14.dp))
                        .padding(16.dp),
                    verticalArrangement = Arrangement.spacedBy(5.dp)
                ) {
                    Text(l10n.t("terminal.emptyTitle"), fontSize = 14.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Text(l10n.t("terminal.emptyDesc"), fontSize = 12.5.sp, color = pal.textSecondary, lineHeight = 18.sp)
                }
            }
        } else {
            items(terminal.sessions, key = { it.id }) { session ->
                TerminalSessionCard(
                    session = session,
                    onOpen = { scope.launch { store.attachTerminal(session) } },
                    onDelete = { onRequestDelete(session) }
                )
            }
        }
    }
}

@Composable
private fun TerminalSessionCard(
    session: TerminalInfo,
    onOpen: () -> Unit,
    onDelete: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val kindLabel = if (session.isTui) l10n.t("terminal.kindTui") else l10n.t("terminal.kindShell")
    val statusColor = if (session.running) pal.success else pal.textMuted
    val statusBg = if (session.running) pal.successBg else pal.surfaceMuted
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(15.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(15.dp))
            .clickable(onClick = onOpen)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(7.dp)
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Box(
                modifier = Modifier.size(32.dp).clip(RoundedCornerShape(9.dp)).background(pal.surfaceMuted),
                contentAlignment = Alignment.Center
            ) {
                Icon(Icons.Rounded.Terminal, null, tint = pal.textSecondary, modifier = Modifier.size(17.dp))
            }
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                Text(kindLabel, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(session.id, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Box(
                modifier = Modifier.clip(CircleShape).background(statusBg).padding(horizontal = 8.dp, vertical = 3.dp)
            ) {
                Text(
                    text = if (session.running) l10n.t("status.running") else l10n.tf("terminal.exited", mapOf("code" to "${session.exitCode}")),
                    fontSize = 10.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = statusColor
                )
            }
            IconButton(onClick = onDelete, modifier = Modifier.size(30.dp)) {
                Icon(Icons.Rounded.DeleteOutline, l10n.t("terminal.delete"), tint = pal.danger, modifier = Modifier.size(17.dp))
            }
        }
        if (session.cwd.isNotBlank()) {
            Text(
                text = session.cwd,
                fontSize = 11.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textSecondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                text = "${session.cols}×${session.rows}",
                fontSize = 10.5.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
            if (session.controllerName.isNotBlank()) {
                Text(
                    text = session.controllerName,
                    fontSize = 10.5.sp,
                    color = pal.textMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
            Spacer(Modifier.weight(1f))
            Text(l10n.t("terminal.open"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
        }
    }
}

@Composable
private fun ColumnScope.TerminalSessionView(
    store: CoveStore,
    state: CoveUiState,
    session: TerminalInfo?,
    onBack: () -> Unit,
    onRequestDelete: (String) -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val terminal = state.terminal
    val sessionId = terminal.activeSessionId ?: return
    val kindLabel = if (session?.isTui == true) l10n.t("terminal.kindTui") else l10n.t("terminal.kindShell")
    val shortId = sessionId.takeLast(10)
    var input by remember(sessionId) { mutableStateOf("") }
    val inputEnabled = terminal.connected && terminal.running && terminal.isController

    val statusLabel = when {
        !terminal.running -> l10n.tf("terminal.exited", mapOf("code" to "${terminal.exitCode}"))
        terminal.connected -> l10n.t("terminal.connected")
        terminal.connecting -> l10n.t("terminal.connecting")
        else -> l10n.t("terminal.disconnected")
    }
    val statusColor = when {
        !terminal.running -> pal.textMuted
        terminal.connected -> pal.success
        terminal.connecting -> pal.warning
        else -> pal.danger
    }
    val statusBg = when {
        !terminal.running -> pal.surfaceMuted
        terminal.connected -> pal.successBg
        terminal.connecting -> pal.warningBg
        else -> pal.dangerBg
    }

    TerminalHeader(
        title = l10n.t("terminal.title"),
        subtitle = "$kindLabel · $shortId",
        onBack = onBack
    ) {
        IconButton(onClick = { onRequestDelete(sessionId) }, modifier = Modifier.size(34.dp)) {
            Icon(Icons.Rounded.DeleteOutline, l10n.t("terminal.delete"), tint = pal.danger, modifier = Modifier.size(19.dp))
        }
    }
    HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

    Column(
        modifier = Modifier
            .weight(1f)
            .fillMaxWidth()
            .navigationBarsPadding()
            .imePadding()
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        TerminalFeedback(requiredScope = terminal.requiredScope, error = terminal.error)

        Row(
            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Box(modifier = Modifier.clip(CircleShape).background(statusBg).padding(horizontal = 9.dp, vertical = 4.dp)) {
                Text(statusLabel, fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = statusColor)
            }
            Text(
                text = "${terminal.cols}×${terminal.rows}",
                fontSize = 11.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
            if (terminal.viewers > 0) {
                Text(
                    text = l10n.tf("terminal.viewers", mapOf("count" to "${terminal.viewers}")),
                    fontSize = 11.sp,
                    color = pal.textMuted
                )
            }
            val controllerText = when {
                terminal.isController -> l10n.t("terminal.youControl")
                terminal.controllerName.isNotBlank() -> l10n.tf("terminal.controller", mapOf("name" to terminal.controllerName))
                else -> ""
            }
            if (controllerText.isNotEmpty()) {
                Text(controllerText, fontSize = 11.sp, color = pal.textSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (!terminal.isController && terminal.connected && terminal.running) {
                Text(
                    text = l10n.t("terminal.takeControl"),
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.primaryText,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(pal.primaryBg)
                        .clickable { scope.launch { store.takeTerminalControl(sessionId) } }
                        .padding(horizontal = 10.dp, vertical = 5.dp)
                )
            }
            if (!terminal.connected && !terminal.connecting) {
                Text(
                    text = l10n.t("terminal.reconnect"),
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.text,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(pal.surfaceMuted)
                        .border(1.dp, pal.border, CircleShape)
                        .clickable { store.reconnectTerminal() }
                        .padding(horizontal = 10.dp, vertical = 5.dp)
                )
            }
        }

        if (terminal.controlRejected) {
            Text(l10n.t("terminal.controlRejected"), fontSize = 11.5.sp, color = pal.danger)
        }
        if (terminal.connected && terminal.running && !terminal.isController) {
            Text(l10n.t("terminal.notController"), fontSize = 11.5.sp, color = pal.textMuted)
        }

        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .clip(RoundedCornerShape(14.dp))
                .background(pal.codeBg)
                .border(1.dp, pal.border, RoundedCornerShape(14.dp))
        ) {
            val outputLines = remember(terminal.output) { terminal.output.split('\n') }
            val listState = rememberLazyListState()
            val hScroll = rememberScrollState()
            LaunchedEffect(outputLines.size) {
                if (outputLines.isNotEmpty()) listState.scrollToItem(outputLines.lastIndex)
            }
            if (terminal.output.isEmpty()) {
                Text(
                    text = l10n.t("terminal.waitingOutput"),
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace,
                    color = pal.textMuted,
                    modifier = Modifier.align(Alignment.Center)
                )
            } else {
                SelectionContainer {
                    LazyColumn(
                        state = listState,
                        modifier = Modifier.fillMaxSize().horizontalScroll(hScroll),
                        contentPadding = PaddingValues(10.dp),
                        verticalArrangement = Arrangement.spacedBy(1.dp)
                    ) {
                        itemsIndexed(outputLines) { _, line ->
                            Text(
                                text = line.ifEmpty { " " },
                                fontSize = 12.sp,
                                fontFamily = FontFamily.Monospace,
                                color = pal.text,
                                lineHeight = 17.sp,
                                softWrap = false
                            )
                        }
                    }
                }
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp)
        ) {
            TerminalKeyChip(l10n.t("terminal.keyEsc"), enabled = inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.ESC) }
            TerminalKeyChip(l10n.t("terminal.keyTab"), enabled = inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.TAB) }
            TerminalKeyChip(l10n.t("terminal.keyCtrlC"), enabled = inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.CTRL_C) }
            TerminalKeyChip(l10n.t("terminal.keyCtrlD"), enabled = inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.CTRL_D) }
            TerminalKeyIconChip(Icons.Rounded.KeyboardArrowUp, l10n.t("terminal.keyUp"), inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.ARROW_UP) }
            TerminalKeyIconChip(Icons.Rounded.KeyboardArrowDown, l10n.t("terminal.keyDown"), inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.ARROW_DOWN) }
            TerminalKeyIconChip(Icons.Rounded.KeyboardArrowLeft, l10n.t("terminal.keyLeft"), inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.ARROW_LEFT) }
            TerminalKeyIconChip(Icons.Rounded.KeyboardArrowRight, l10n.t("terminal.keyRight"), inputEnabled) { store.sendTerminalSpecialKey(TerminalKeys.ARROW_RIGHT) }
        }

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
                if (input.isEmpty()) {
                    Text(l10n.t("terminal.inputPlaceholder"), fontSize = 13.5.sp, color = pal.textMuted)
                }
                BasicTextField(
                    value = input,
                    onValueChange = { input = it },
                    enabled = inputEnabled,
                    textStyle = TextStyle(fontSize = 13.5.sp, fontFamily = FontFamily.Monospace, color = pal.text),
                    cursorBrush = SolidColor(pal.text),
                    maxLines = 3,
                    modifier = Modifier.fillMaxWidth()
                )
            }
            val canSend = inputEnabled && input.isNotEmpty()
            Box(
                modifier = Modifier
                    .size(32.dp)
                    .clip(CircleShape)
                    .background(pal.primaryBg.copy(alpha = if (canSend) 1f else 0.35f))
                    .clickable(enabled = canSend) {
                        val line = input
                        input = ""
                        store.sendTerminalLine(line)
                    },
                contentAlignment = Alignment.Center
            ) {
                Icon(Icons.Rounded.ArrowUpward, l10n.t("terminal.send"), tint = pal.primaryText, modifier = Modifier.size(16.dp))
            }
        }
    }
}

@Composable
private fun TerminalKeyChip(
    label: String,
    enabled: Boolean,
    onClick: () -> Unit
) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .height(30.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(pal.surfaceMuted)
            .border(1.dp, pal.border, RoundedCornerShape(8.dp))
            .clickable(enabled = enabled, onClick = onClick)
            .padding(horizontal = 10.dp),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = label,
            fontSize = 11.5.sp,
            fontWeight = FontWeight.Medium,
            fontFamily = FontFamily.Monospace,
            color = if (enabled) pal.textSecondary else pal.textMuted.copy(alpha = 0.5f)
        )
    }
}

@Composable
private fun TerminalKeyIconChip(
    icon: ImageVector,
    contentDescription: String,
    enabled: Boolean,
    onClick: () -> Unit
) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .size(30.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(pal.surfaceMuted)
            .border(1.dp, pal.border, RoundedCornerShape(8.dp))
            .clickable(enabled = enabled, onClick = onClick),
        contentAlignment = Alignment.Center
    ) {
        Icon(
            imageVector = icon,
            contentDescription = contentDescription,
            tint = if (enabled) pal.textSecondary else pal.textMuted.copy(alpha = 0.5f),
            modifier = Modifier.size(17.dp)
        )
    }
}
