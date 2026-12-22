package dev.cove.mobile.ui.screens

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.AttachFile
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.BotAttachment
import dev.cove.mobile.model.BotMessage
import dev.cove.mobile.model.ComposerChip
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.ui.components.CoveChatFileCard
import dev.cove.mobile.ui.components.CovePdfPreviewDialog
import dev.cove.mobile.ui.components.CoveRemovableChip
import dev.cove.mobile.ui.components.PreviewedPdfFile
import dev.cove.mobile.ui.components.openDownloadedFileExternal
import dev.cove.mobile.ui.components.saveFileToDownloads
import dev.cove.mobile.ui.components.shareDownloadedFile
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun BotAttachmentImage(
    store: CoveStore,
    attachment: BotAttachment,
    modifier: Modifier = Modifier
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    key(attachment.url) {
        val initial = remember(attachment.url) { store.cachedBotAttachmentImage(attachment.url) }
        var bitmap by remember(attachment.url) { mutableStateOf(initial) }
        var failed by remember(attachment.url) { mutableStateOf(false) }

        LaunchedEffect(attachment.url) {
            if (bitmap != null) return@LaunchedEffect
            val loaded = store.loadBotAttachmentImage(attachment.url)
            if (loaded != null) bitmap = loaded else failed = true
        }

        val resolved = bitmap
        if (resolved != null) {
            Image(
                bitmap = resolved,
                contentDescription = attachment.name.takeIf { it.isNotBlank() },
                contentScale = ContentScale.Fit,
                modifier = modifier
                    .widthIn(max = 280.dp)
                    .heightIn(max = 260.dp)
                    .clip(RoundedCornerShape(10.dp))
            )
        } else if (!failed) {
            Box(
                modifier = modifier
                    .width(180.dp)
                    .height(120.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(pal.surface),
                contentAlignment = Alignment.Center
            ) {
                CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textMuted)
            }
        } else {
            Text(
                text = attachment.name.ifBlank { l10n.t("file.preview") },
                fontSize = 11.5.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
        }
    }
}

@Composable
internal fun BotMessageAttachmentList(
    store: CoveStore,
    message: BotMessage,
    modifier: Modifier = Modifier
) {
    if (message.attachmentMeta.isEmpty()) return
    val l10n = LocalCoveL10n.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val downloading = remember(message.id) { mutableStateMapOf<String, Boolean>() }
    var previewedPdf by remember(message.id) { mutableStateOf<PreviewedPdfFile?>(null) }

    previewedPdf?.let { pdf ->
        CovePdfPreviewDialog(
            pdf = pdf,
            onDismiss = { previewedPdf = null },
            onSave = {
                scope.launch {
                    val saved = saveFileToDownloads(context, pdf.file, pdf.displayName, pdf.mimeType)
                    if (saved) {
                        store.showToast(l10n.t("file.download"), l10n.tf("file.saved", mapOf("name" to pdf.displayName)))
                    } else {
                        shareDownloadedFile(context, pdf.file, pdf.mimeType)
                    }
                }
            },
            onOpenExternal = { openDownloadedFileExternal(context, pdf.file, pdf.mimeType) },
            onShare = { shareDownloadedFile(context, pdf.file, pdf.mimeType) }
        )
    }

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        message.imageAttachments.forEach { attachment ->
            key("${message.id}-image-${attachment.index}-${attachment.url}") {
                BotAttachmentImage(store = store, attachment = attachment)
            }
        }
        message.fileAttachments.forEach { attachment ->
            key("${message.id}-file-${attachment.index}-${attachment.url}") {
                val chatFile = remember(attachment) { attachment.asChatFile() }
                val fileKey = "${message.id}:${attachment.index}:${attachment.url}"
                val mime = attachment.mimeType.ifBlank { null }
                CoveChatFileCard(
                    file = chatFile,
                    isDownloading = downloading[fileKey] == true,
                    onPreview = {
                        if (downloading[fileKey] != true) {
                            downloading[fileKey] = true
                            scope.launch {
                                try {
                                    val localFile = store.downloadBotAttachment(attachment, context.cacheDir)
                                    if (attachment.isPdf) {
                                        previewedPdf = PreviewedPdfFile(localFile, chatFile.name, mime)
                                    } else {
                                        openDownloadedFileExternal(context, localFile, mime)
                                    }
                                } catch (e: CancellationException) {
                                    throw e
                                } catch (_: Exception) {
                                    store.showToast(
                                        l10n.t("file.download"),
                                        l10n.tf("file.downloadFailed", mapOf("name" to chatFile.name))
                                    )
                                } finally {
                                    downloading.remove(fileKey)
                                }
                            }
                        }
                    },
                    onDownload = {
                        if (downloading[fileKey] != true) {
                            downloading[fileKey] = true
                            scope.launch {
                                try {
                                    val localFile = store.downloadBotAttachment(attachment, context.cacheDir)
                                    val saved = saveFileToDownloads(context, localFile, chatFile.name, mime)
                                    if (saved) {
                                        store.showToast(
                                            l10n.t("file.download"),
                                            l10n.tf("file.saved", mapOf("name" to chatFile.name))
                                        )
                                    } else {
                                        shareDownloadedFile(context, localFile, mime)
                                    }
                                } catch (e: CancellationException) {
                                    throw e
                                } catch (_: Exception) {
                                    store.showToast(
                                        l10n.t("file.download"),
                                        l10n.tf("file.downloadFailed", mapOf("name" to chatFile.name))
                                    )
                                } finally {
                                    downloading.remove(fileKey)
                                }
                            }
                        }
                    }
                )
            }
        }
    }
}

@Composable
internal fun BotAttachmentPickerButton(
    store: CoveStore,
    enabled: Boolean,
    onPicked: (name: String, data: ByteArray, isImage: Boolean) -> Unit,
    modifier: Modifier = Modifier
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val resolver = LocalContext.current.contentResolver
    var menuOpen by remember { mutableStateOf(false) }
    var loading by remember { mutableStateOf(false) }

    fun importAttachment(uri: Uri?, photo: Boolean) {
        if (uri == null) return
        loading = true
        scope.launch {
            try {
                val item = withContext(Dispatchers.IO) { readAttachment(resolver, uri, photo) }
                onPicked(item.name, item.bytes, item.isImage)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val key = if (e is AttachmentTooLarge) "detail.attachmentLimit" else "detail.attachmentReadFailed"
                store.showToast(l10n.t("detail.attach"), l10n.t(key))
            } finally {
                loading = false
            }
        }
    }

    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) {
        importAttachment(it, photo = true)
    }
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) {
        importAttachment(it, photo = false)
    }

    Box(modifier = modifier) {
        IconButton(
            enabled = enabled && !loading,
            onClick = { menuOpen = true },
            modifier = Modifier.size(30.dp)
        ) {
            if (loading) {
                CircularProgressIndicator(modifier = Modifier.size(15.dp), strokeWidth = 2.dp, color = pal.textSecondary)
            } else {
                Icon(
                    Icons.Rounded.AttachFile,
                    contentDescription = l10n.t("detail.attach"),
                    tint = pal.textSecondary,
                    modifier = Modifier.size(18.dp)
                )
            }
        }
        DropdownMenu(
            expanded = menuOpen,
            onDismissRequest = { menuOpen = false },
            containerColor = pal.surface
        ) {
            DropdownMenuItem(
                text = { Text(l10n.t("detail.attachPhotos")) },
                onClick = {
                    menuOpen = false
                    photoPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                }
            )
            DropdownMenuItem(
                text = { Text(l10n.t("detail.attachFiles")) },
                onClick = {
                    menuOpen = false
                    filePicker.launch(arrayOf("*/*"))
                }
            )
        }
    }
}

@Composable
internal fun BotAttachmentChipStrip(
    chips: List<ComposerChip>,
    onRemove: (String) -> Unit,
    modifier: Modifier = Modifier
) {
    if (chips.isEmpty()) return
    LazyRow(modifier = modifier, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        items(chips, key = { it.id }) { chip ->
            CoveRemovableChip(chip) { onRemove(chip.id) }
        }
    }
}
