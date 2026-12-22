package dev.cove.mobile.ui.sheets

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.ChevronRight
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.Description
import androidx.compose.material.icons.rounded.Folder
import androidx.compose.material.icons.rounded.FolderOpen
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.store.ThreadFileEditorState
import dev.cove.mobile.store.ThreadFilesState
import dev.cove.mobile.store.closeThreadFileEditor
import dev.cove.mobile.store.loadThreadFiles
import dev.cove.mobile.store.openThreadFile
import dev.cove.mobile.store.saveThreadFile
import dev.cove.mobile.store.setThreadFileDraft
import dev.cove.mobile.ui.components.CovePrimaryButton
import dev.cove.mobile.ui.components.CoveSecondaryButton
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ThreadFilesSheet(
    store: CoveStore,
    state: CoveUiState,
    thread: AgentThread,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val filesState = state.threadFilesByThread[thread.id]
    val editor = state.threadFileEditorsByThread[thread.id]

    LaunchedEffect(thread.id) {
        store.loadThreadFiles(thread.id, filesState?.path.orEmpty())
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
        if (editor != null) {
            ThreadFileEditorContent(store = store, threadId = thread.id, editor = editor)
        } else {
            ThreadFilesBrowserContent(
                store = store,
                threadId = thread.id,
                filesState = filesState ?: ThreadFilesState(),
                onDismiss = onDismiss
            )
        }
    }
}

@Composable
private fun ThreadFilesBrowserContent(
    store: CoveStore,
    threadId: String,
    filesState: ThreadFilesState,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .navigationBarsPadding()
            .padding(horizontal = 18.dp)
            .padding(bottom = 22.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Icon(Icons.Rounded.FolderOpen, contentDescription = null, tint = pal.text, modifier = Modifier.size(20.dp))
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = l10n.t("files.title"),
                    fontSize = 17.sp,
                    fontWeight = FontWeight.Bold,
                    color = pal.text
                )
                Text(
                    text = "/" + filesState.path,
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = pal.textMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
            IconButton(
                enabled = !filesState.loading,
                onClick = { scope.launch { store.loadThreadFiles(threadId, filesState.path) } },
                modifier = Modifier.size(34.dp)
            ) {
                if (filesState.loading) {
                    CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textSecondary)
                } else {
                    Icon(Icons.Rounded.Refresh, l10n.t("files.refresh"), tint = pal.textSecondary, modifier = Modifier.size(19.dp))
                }
            }
            IconButton(onClick = onDismiss, modifier = Modifier.size(34.dp)) {
                Icon(Icons.Rounded.Close, l10n.t("common.close"), tint = pal.textSecondary, modifier = Modifier.size(19.dp))
            }
        }

        filesState.error?.let { message ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(pal.dangerBg)
                    .border(1.dp, pal.danger.copy(alpha = 0.35f), RoundedCornerShape(12.dp))
                    .padding(11.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Text(message, fontSize = 12.sp, color = pal.danger)
                CoveSecondaryButton(l10n.t("common.retry"), minHeight = 34.dp) {
                    scope.launch { store.loadThreadFiles(threadId, filesState.path) }
                }
            }
        }

        if (filesState.path.isNotEmpty()) {
            val parentPath = filesState.path.substringBeforeLast('/', "")
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(11.dp))
                    .background(pal.surfaceMuted)
                    .clickable { scope.launch { store.loadThreadFiles(threadId, parentPath) } }
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Icon(Icons.AutoMirrored.Rounded.ArrowBack, null, tint = pal.textSecondary, modifier = Modifier.size(16.dp))
                Text(l10n.t("files.parent"), fontSize = 13.sp, fontWeight = FontWeight.Medium, color = pal.text)
            }
        }

        when {
            filesState.loading && filesState.entries.isEmpty() -> {
                Row(
                    modifier = Modifier.fillMaxWidth().padding(vertical = 28.dp),
                    horizontalArrangement = Arrangement.Center,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textMuted)
                    Spacer(Modifier.width(8.dp))
                    Text(l10n.t("files.loading"), fontSize = 12.5.sp, color = pal.textMuted)
                }
            }
            filesState.entries.isEmpty() -> {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(14.dp))
                        .background(pal.surfaceMuted)
                        .border(1.dp, pal.borderSubtle, RoundedCornerShape(14.dp))
                        .padding(14.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp)
                ) {
                    Text(l10n.t("files.emptyTitle"), fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Text(l10n.t("files.emptyDesc"), fontSize = 12.sp, color = pal.textSecondary, lineHeight = 17.sp)
                }
            }
            else -> {
                LazyColumn(
                    modifier = Modifier.fillMaxWidth().heightIn(max = 400.dp),
                    contentPadding = PaddingValues(vertical = 2.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp)
                ) {
                    items(filesState.entries, key = { it.path }) { entry ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .clickable {
                                    scope.launch {
                                        if (entry.isDir) {
                                            store.loadThreadFiles(threadId, entry.path)
                                        } else {
                                            store.openThreadFile(threadId, entry.path)
                                        }
                                    }
                                }
                                .padding(horizontal = 10.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp)
                        ) {
                            Icon(
                                imageVector = if (entry.isDir) Icons.Rounded.Folder else Icons.Rounded.Description,
                                contentDescription = null,
                                tint = pal.textSecondary,
                                modifier = Modifier.size(18.dp)
                            )
                            Text(
                                text = entry.name,
                                fontSize = 13.5.sp,
                                fontWeight = if (entry.isDir) FontWeight.SemiBold else FontWeight.Normal,
                                fontFamily = FontFamily.Monospace,
                                color = pal.text,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f)
                            )
                            entry.formattedSize()?.let { sizeLabel ->
                                Text(
                                    text = sizeLabel,
                                    fontSize = 10.5.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = pal.textMuted
                                )
                            }
                            if (entry.isDir) {
                                Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                            }
                        }
                        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                    }
                }
            }
        }
    }
}

@Composable
private fun ThreadFileEditorContent(
    store: CoveStore,
    threadId: String,
    editor: ThreadFileEditorState
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val readOnlyHScroll = rememberScrollState()
    val readOnlyVScroll = rememberScrollState()

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .navigationBarsPadding()
            .imePadding()
            .padding(horizontal = 18.dp)
            .padding(bottom = 22.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            IconButton(onClick = { store.closeThreadFileEditor(threadId) }, modifier = Modifier.size(34.dp)) {
                Icon(Icons.AutoMirrored.Rounded.ArrowBack, l10n.t("files.backToFiles"), tint = pal.text)
            }
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = editor.path.substringAfterLast('/').ifBlank { editor.path },
                    fontSize = 15.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.text,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
                Text(
                    text = editor.path,
                    fontSize = 10.5.sp,
                    fontFamily = FontFamily.Monospace,
                    color = pal.textMuted,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
            CovePrimaryButton(
                text = if (editor.saving) l10n.t("files.saving") else l10n.t("files.save"),
                minHeight = 36.dp,
                enabled = !editor.loading && !editor.saving && !editor.isReadOnly &&
                    editor.original != null && editor.isDirty
            ) {
                scope.launch { store.saveThreadFile(threadId) }
            }
        }

        editor.error?.let { message ->
            if (editor.conflictController == null) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(12.dp))
                        .background(pal.dangerBg)
                        .border(1.dp, pal.danger.copy(alpha = 0.35f), RoundedCornerShape(12.dp))
                        .padding(11.dp)
                ) {
                    Text(message, fontSize = 12.sp, color = pal.danger, lineHeight = 17.sp)
                }
            }
        }

        editor.conflictController?.let { controllerName ->
            val device = controllerName.ifBlank { l10n.t("files.controlConflictUnknown") }
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(pal.warningBg)
                    .border(1.dp, pal.warningBorder, RoundedCornerShape(12.dp))
                    .padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Text(l10n.t("files.controlConflictTitle"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.warning)
                Text(
                    l10n.tf("files.controlConflictDesc", mapOf("device" to device)),
                    fontSize = 12.sp,
                    color = pal.textSecondary,
                    lineHeight = 17.sp
                )
                CovePrimaryButton(
                    text = l10n.t("files.forceSave"),
                    enabled = !editor.saving,
                    minHeight = 36.dp
                ) {
                    scope.launch { store.saveThreadFile(threadId, force = true) }
                }
            }
        }

        editor.original?.let { original ->
            if (original.binary) {
                FileNoticeCard(l10n.t("files.binaryNotice"))
            } else if (original.truncated) {
                FileNoticeCard(l10n.t("files.truncatedNotice"))
            } else if (original.readOnly) {
                FileNoticeCard(l10n.t("files.readOnlyNotice"))
            }
        }

        when {
            editor.loading && editor.original == null -> {
                Box(modifier = Modifier.fillMaxWidth().heightIn(min = 220.dp), contentAlignment = Alignment.Center) {
                    CircularProgressIndicator(modifier = Modifier.size(20.dp), strokeWidth = 2.dp, color = pal.textMuted)
                }
            }
            editor.original == null -> {
                Column(
                    modifier = Modifier.fillMaxWidth().padding(vertical = 24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(10.dp)
                ) {
                    Text(
                        text = editor.error ?: l10n.t("files.loadFailed"),
                        fontSize = 13.sp,
                        color = pal.danger
                    )
                    CoveSecondaryButton(l10n.t("common.retry"), icon = Icons.Rounded.Refresh) {
                        scope.launch { store.openThreadFile(threadId, editor.path) }
                    }
                }
            }
            editor.isReadOnly -> {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 220.dp, max = 380.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(pal.codeBg)
                        .border(1.dp, pal.border, RoundedCornerShape(12.dp))
                        .padding(10.dp)
                ) {
                    SelectionContainer {
                        Text(
                            text = editor.original?.content.orEmpty(),
                            fontSize = 12.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.text,
                            lineHeight = 17.sp,
                            modifier = Modifier.verticalScroll(readOnlyVScroll).horizontalScroll(readOnlyHScroll)
                        )
                    }
                }
            }
            else -> {
                BasicTextField(
                    value = editor.draft,
                    onValueChange = { store.setThreadFileDraft(threadId, it) },
                    textStyle = TextStyle(
                        fontSize = 12.5.sp,
                        fontFamily = FontFamily.Monospace,
                        color = pal.text,
                        lineHeight = 18.sp
                    ),
                    cursorBrush = SolidColor(pal.text),
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 220.dp, max = 380.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(pal.codeBg)
                        .border(1.dp, pal.border, RoundedCornerShape(12.dp))
                        .padding(10.dp)
                )
            }
        }
    }
}

@Composable
private fun FileNoticeCard(text: String) {
    val pal = LocalCovePalette.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.warningBg)
            .border(1.dp, pal.warningBorder, RoundedCornerShape(12.dp))
            .padding(horizontal = 12.dp, vertical = 9.dp)
    ) {
        Text(text, fontSize = 12.sp, color = pal.textSecondary, lineHeight = 17.sp)
    }
}
