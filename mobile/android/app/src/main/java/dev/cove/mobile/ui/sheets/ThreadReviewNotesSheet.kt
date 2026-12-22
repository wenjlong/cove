package dev.cove.mobile.ui.sheets

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.Comment
import androidx.compose.material.icons.rounded.DeleteOutline
import androidx.compose.material.icons.rounded.Edit
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.ReviewNote
import dev.cove.mobile.model.ReviewNoteAnchor
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.store.deleteReviewNote
import dev.cove.mobile.store.upsertReviewNote
import dev.cove.mobile.ui.components.CovePrimaryButton
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ThreadReviewNotesSheet(
    store: CoveStore,
    state: CoveUiState,
    thread: AgentThread,
    initialPath: String = "",
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val notes = state.thread(thread.id)?.reviewNotes ?: thread.reviewNotes

    var editingId by remember(thread.id) { mutableStateOf("") }
    var pathDraft by remember(thread.id) { mutableStateOf(initialPath) }
    var lineDraft by remember(thread.id) { mutableStateOf("") }
    var originalEndLine by remember(thread.id) { mutableStateOf(0) }
    var textDraft by remember(thread.id) { mutableStateOf("") }
    var resolvedDraft by remember(thread.id) { mutableStateOf(false) }
    var saving by remember { mutableStateOf(false) }

    fun resetForm() {
        editingId = ""
        lineDraft = ""
        originalEndLine = 0
        textDraft = ""
        resolvedDraft = false
        pathDraft = initialPath
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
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
                Icon(Icons.Rounded.Comment, contentDescription = null, tint = pal.text, modifier = Modifier.size(20.dp))
                Text(
                    text = l10n.t("notes.title"),
                    fontSize = 17.sp,
                    fontWeight = FontWeight.Bold,
                    color = pal.text,
                    modifier = Modifier.weight(1f)
                )
                IconButton(onClick = onDismiss, modifier = Modifier.size(34.dp)) {
                    Icon(Icons.Rounded.Close, l10n.t("common.close"), tint = pal.textSecondary, modifier = Modifier.size(19.dp))
                }
            }

            Column(
                modifier = Modifier
                    .weight(1f, fill = false)
                    .verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(12.dp)
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(14.dp))
                        .background(pal.background)
                        .border(1.dp, pal.border, RoundedCornerShape(14.dp))
                        .padding(12.dp),
                    verticalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Text(
                        text = if (editingId.isEmpty()) l10n.t("notes.add") else l10n.t("notes.editTitle"),
                        fontSize = 13.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text
                    )
                    CoveTextField(
                        value = pathDraft,
                        onValueChange = { pathDraft = it },
                        label = l10n.t("notes.pathLabel"),
                        placeholder = l10n.t("notes.pathPlaceholder"),
                        singleLine = true,
                        monospace = true
                    )
                    CoveTextField(
                        value = lineDraft,
                        onValueChange = { raw -> lineDraft = raw.filter { it.isDigit() } },
                        label = l10n.t("notes.lineLabel"),
                        placeholder = l10n.t("notes.linePlaceholder"),
                        singleLine = true
                    )
                    CoveTextField(
                        value = textDraft,
                        onValueChange = { textDraft = it },
                        label = l10n.t("notes.textLabel"),
                        placeholder = l10n.t("notes.textPlaceholder"),
                        singleLine = false,
                        minHeight = 84.dp
                    )
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        if (editingId.isNotEmpty()) {
                            Text(
                                text = if (resolvedDraft) l10n.t("notes.markOpen") else l10n.t("notes.markResolved"),
                                fontSize = 11.5.sp,
                                fontWeight = FontWeight.Medium,
                                color = pal.textSecondary,
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(pal.surfaceMuted)
                                    .clickable { resolvedDraft = !resolvedDraft }
                                    .padding(horizontal = 10.dp, vertical = 5.dp)
                            )
                            TextButton(onClick = { resetForm() }) {
                                Text(l10n.t("common.cancel"), color = pal.textSecondary)
                            }
                        }
                        Spacer(Modifier.weight(1f))
                        CovePrimaryButton(
                            text = if (saving) l10n.t("notes.saving") else l10n.t("notes.save"),
                            enabled = !saving && pathDraft.isNotBlank() && textDraft.isNotBlank(),
                            minHeight = 38.dp
                        ) {
                            val noteId = editingId
                            val parsedLine = lineDraft.toIntOrNull()?.coerceAtLeast(0) ?: 0
                            val endLine = if (noteId.isNotEmpty() && originalEndLine > parsedLine) originalEndLine else parsedLine
                            val note = ReviewNote(
                                id = noteId,
                                anchor = ReviewNoteAnchor(
                                    path = pathDraft.trim(),
                                    start = parsedLine,
                                    end = endLine
                                ),
                                text = textDraft.trim(),
                                resolved = resolvedDraft
                            )
                            saving = true
                            scope.launch {
                                try {
                                    if (store.upsertReviewNote(thread.id, note)) {
                                        resetForm()
                                    }
                                } finally {
                                    saving = false
                                }
                            }
                        }
                    }
                }

                if (notes.isEmpty()) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(14.dp))
                            .background(pal.surfaceMuted)
                            .border(1.dp, pal.borderSubtle, RoundedCornerShape(14.dp))
                            .padding(14.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        Text(l10n.t("notes.emptyTitle"), fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                        Text(l10n.t("notes.emptyDesc"), fontSize = 12.sp, color = pal.textSecondary, lineHeight = 17.sp)
                    }
                } else {
                    notes.forEach { note ->
                        key(note.id) {
                            ReviewNoteCard(
                                note = note,
                                onEdit = {
                                    editingId = note.id
                                    pathDraft = note.anchor.path
                                    lineDraft = note.anchor.start.takeIf { it > 0 }?.toString().orEmpty()
                                    originalEndLine = note.anchor.end
                                    textDraft = note.text
                                    resolvedDraft = note.resolved
                                },
                                onToggleResolved = {
                                    scope.launch {
                                        store.upsertReviewNote(thread.id, note.copy(resolved = !note.resolved))
                                    }
                                },
                                onDelete = {
                                    scope.launch { store.deleteReviewNote(thread.id, note.id) }
                                }
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ReviewNoteCard(
    note: ReviewNote,
    onEdit: () -> Unit,
    onToggleResolved: () -> Unit,
    onDelete: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val lineLabel = when {
        note.anchor.start <= 0 -> ""
        note.anchor.end > note.anchor.start -> l10n.tf(
            "notes.lineRange",
            mapOf("start" to "${note.anchor.start}", "end" to "${note.anchor.end}")
        )
        else -> l10n.tf("notes.lineAt", mapOf("line" to "${note.anchor.start}"))
    }
    val shape = RoundedCornerShape(14.dp)
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(pal.surface)
            .border(1.dp, pal.border, shape)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(7.dp)
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                text = note.anchor.path.ifBlank { "/" },
                fontSize = 11.5.sp,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Medium,
                color = pal.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f)
            )
            Box(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(if (note.resolved) pal.successBg else pal.surfaceMuted)
                    .padding(horizontal = 7.dp, vertical = 2.5.dp)
            ) {
                Text(
                    text = if (note.resolved) l10n.t("notes.resolved") else l10n.t("notes.open"),
                    fontSize = 10.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = if (note.resolved) pal.success else pal.textSecondary
                )
            }
        }
        if (lineLabel.isNotEmpty()) {
            Text(lineLabel, fontSize = 10.5.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
        }
        Text(note.text, fontSize = 13.sp, color = pal.text, lineHeight = 18.sp)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Row(
                modifier = Modifier.clickable(onClick = onEdit).padding(vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                Icon(Icons.Rounded.Edit, null, tint = pal.textSecondary, modifier = Modifier.size(13.dp))
                Text(l10n.t("notes.edit"), fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
            }
            Text(
                text = if (note.resolved) l10n.t("notes.markOpen") else l10n.t("notes.markResolved"),
                fontSize = 11.5.sp,
                fontWeight = FontWeight.Medium,
                color = pal.textSecondary,
                modifier = Modifier.clickable(onClick = onToggleResolved).padding(vertical = 2.dp)
            )
            Spacer(Modifier.weight(1f))
            Row(
                modifier = Modifier.clickable(onClick = onDelete).padding(vertical = 2.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                Icon(Icons.Rounded.DeleteOutline, null, tint = pal.danger, modifier = Modifier.size(14.dp))
                Text(l10n.t("notes.delete"), fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.danger)
            }
        }
    }
}
