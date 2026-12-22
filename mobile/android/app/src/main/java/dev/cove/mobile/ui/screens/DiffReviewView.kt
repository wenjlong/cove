package dev.cove.mobile.ui.screens

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.CheckCircleOutline
import androidx.compose.material.icons.rounded.Commit
import androidx.compose.material.icons.rounded.MergeType
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.DiffLine
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.ui.components.*
import dev.cove.mobile.ui.sheets.GitCommitSheet
import dev.cove.mobile.ui.sheets.GitCreatePRSheet
import dev.cove.mobile.ui.sheets.ThreadPRSheet
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@Composable
fun DiffReviewView(
    store: CoveStore,
    state: CoveUiState,
    thread: AgentThread
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val activeFile = state.selectedDiffFile(thread)
    val supportsPR = state.isLiveMode && (state.host?.supportsPR != false)
    var showPRSheet by remember(thread.id) { mutableStateOf(false) }
    var showCommitSheet by remember(thread.id) { mutableStateOf(false) }
    var showCreatePRSheet by remember(thread.id) { mutableStateOf(false) }

    if (showPRSheet) {
        ThreadPRSheet(
            store = store,
            state = state,
            thread = thread,
            onOpenCreatePR = { showCreatePRSheet = true },
            onDismiss = { showPRSheet = false }
        )
    }
    if (showCommitSheet) {
        GitCommitSheet(
            store = store,
            thread = thread,
            onDismiss = { showCommitSheet = false }
        )
    }
    if (showCreatePRSheet) {
        GitCreatePRSheet(
            store = store,
            thread = thread,
            onDismiss = { showCreatePRSheet = false }
        )
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.background)
            .navigationBarsPadding()
    ) {
        // Toolbar: stats + quote in chat + wrap lines
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 14.dp, vertical = 9.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Text(l10n.tf("diff.filesCount", mapOf("count" to "${thread.diffs.size}")), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
                Text("+${thread.added}", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
                Text("-${thread.deleted}", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
                CoveDiffSquares(thread.added, thread.deleted)
            }
            Spacer(Modifier.weight(1f))
            if (activeFile != null) {
                Text(
                    text = l10n.t("diff.quoteInChat"),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Medium,
                    color = pal.text,
                    modifier = Modifier
                        .clip(CircleShape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, CircleShape)
                        .clickable { store.quoteFileInChat(activeFile, thread.id) }
                        .padding(horizontal = 10.dp, vertical = 5.dp)
                )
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
                        .padding(horizontal = 10.dp, vertical = 5.dp)
                )
            }
        }

        if (state.isLiveMode && (supportsPR || thread.diffs.isNotEmpty())) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 14.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                if (supportsPR) {
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.surface)
                            .border(1.dp, pal.border, CircleShape)
                            .clickable { showPRSheet = true }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        Icon(Icons.Rounded.MergeType, contentDescription = null, tint = pal.textSecondary, modifier = Modifier.size(13.dp))
                        val prNum = thread.prNumber
                        Text(
                            text = if (prNum != null) l10n.tf("status.pr", mapOf("number" to prNum)) else l10n.t("pr.actionLabel"),
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Medium,
                            color = pal.text
                        )
                    }
                }
                if (thread.diffs.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.surface)
                            .border(1.dp, pal.border, CircleShape)
                            .clickable { showCommitSheet = true }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        Icon(Icons.Rounded.Commit, contentDescription = null, tint = pal.textSecondary, modifier = Modifier.size(13.dp))
                        Text(l10n.t("git.commitAction"), fontSize = 11.sp, fontWeight = FontWeight.Medium, color = pal.text)
                    }
                }
                if (supportsPR && thread.prNumber == null) {
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.primaryBg)
                            .clickable { showCreatePRSheet = true }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        Icon(Icons.Rounded.MergeType, contentDescription = null, tint = pal.primaryText, modifier = Modifier.size(13.dp))
                        Text(l10n.t("git.createPR"), fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = pal.primaryText)
                    }
                }
            }
        }

        if (thread.diffs.isNotEmpty()) {
            LazyRow(
                contentPadding = PaddingValues(horizontal = 14.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                items(thread.diffs, key = { it.id }) { file ->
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
                            .clickable { store.selectDiffFile(thread.id, file.id) }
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
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        // Diff viewport or full-height empty state
        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            if (activeFile != null) {
                val ext = activeFile.name.substringAfterLast('.', "go")
                val hScroll = rememberScrollState()
                SelectionContainer {
                    LazyColumn(
                        modifier = Modifier
                            .fillMaxSize()
                            .then(if (!state.diffWrapLines) Modifier.horizontalScroll(hScroll) else Modifier),
                        contentPadding = PaddingValues(bottom = 16.dp)
                    ) {
                        item(key = "hunk-${activeFile.id}") {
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
                        }
                        items(activeFile.lines, key = { it.id }) { line ->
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
            } else {
                Column(
                    modifier = Modifier.fillMaxSize().padding(28.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center
                ) {
                    Icon(Icons.Rounded.CheckCircleOutline, null, tint = pal.textMuted, modifier = Modifier.size(34.dp))
                    Spacer(Modifier.height(10.dp))
                    Text(l10n.t("diff.emptyTitle"), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Spacer(Modifier.height(4.dp))
                    Text(l10n.t("diff.emptyDesc"), fontSize = 12.5.sp, color = pal.textSecondary, textAlign = TextAlign.Center)
                    Spacer(Modifier.height(14.dp))
                    CoveSecondaryButton(l10n.t("diff.refreshStatus"), icon = Icons.Rounded.Refresh) {
                        scope.launch { store.loadThreadDetailIfLive(thread.id) }
                    }
                }
            }
        }
    }
}
