package dev.cove.mobile.ui.components

import android.content.ActivityNotFoundException
import android.content.ContentValues
import android.content.Context
import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Color as AndroidColor
import android.graphics.pdf.PdfRenderer
import android.os.Build
import android.os.Environment
import android.os.ParcelFileDescriptor
import android.provider.MediaStore
import android.webkit.MimeTypeMap
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.aspectRatio
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.OpenInNew
import androidx.compose.material.icons.rounded.AudioFile
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.Description
import androidx.compose.material.icons.rounded.Download
import androidx.compose.material.icons.rounded.FolderZip
import androidx.compose.material.icons.rounded.Image
import androidx.compose.material.icons.rounded.InsertDriveFile
import androidx.compose.material.icons.rounded.PictureAsPdf
import androidx.compose.material.icons.rounded.Share
import androidx.compose.material.icons.rounded.TableChart
import androidx.compose.material.icons.rounded.VideoFile
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.derivedStateOf
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.core.content.FileProvider
import dev.cove.mobile.model.ChatFile
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File

internal data class PreviewedPdfFile(
    val file: File,
    val displayName: String,
    val mimeType: String?
)

@Composable
internal fun CoveChatFileCard(
    file: ChatFile,
    isDownloading: Boolean,
    onPreview: () -> Unit,
    onDownload: () -> Unit,
    modifier: Modifier = Modifier
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val subtitle = remember(file, isDownloading, l10n) {
        if (isDownloading) {
            l10n.t("file.downloading")
        } else {
            buildList {
                file.formattedSize()?.let { add(it) }
                if (!file.path.isNullOrBlank() && file.path != file.name) {
                    add(file.path)
                }
            }.joinToString(" · ")
        }
    }

    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(12.dp))
            .clickable(enabled = !isDownloading, onClick = onPreview)
            .padding(horizontal = 11.dp, vertical = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Box(
            modifier = Modifier
                .size(34.dp)
                .clip(RoundedCornerShape(8.dp))
                .background(pal.surfaceMuted),
            contentAlignment = Alignment.Center
        ) {
            if (isDownloading) {
                CircularProgressIndicator(
                    modifier = Modifier.size(15.dp),
                    strokeWidth = 1.6.dp,
                    color = pal.textSecondary
                )
            } else {
                Icon(
                    imageVector = fileIconFor(file),
                    contentDescription = null,
                    tint = pal.textSecondary,
                    modifier = Modifier.size(18.dp)
                )
            }
        }

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp)
        ) {
            Text(
                text = file.name,
                fontSize = 13.5.sp,
                fontWeight = FontWeight.Medium,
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

        IconButton(
            onClick = onDownload,
            enabled = !isDownloading,
            modifier = Modifier.size(34.dp)
        ) {
            Icon(
                imageVector = Icons.Rounded.Download,
                contentDescription = "${l10n.t("file.download")} ${file.name}",
                tint = pal.textSecondary,
                modifier = Modifier.size(19.dp)
            )
        }
    }
}

private fun fileIconFor(file: ChatFile): ImageVector = when (file.fileExtension) {
    "pdf" -> Icons.Rounded.PictureAsPdf
    "xls", "xlsx", "csv", "tsv", "ods", "numbers" -> Icons.Rounded.TableChart
    "zip", "tar", "gz", "tgz", "7z", "rar" -> Icons.Rounded.FolderZip
    "png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "heic" -> Icons.Rounded.Image
    "mp4", "mov", "webm", "mkv" -> Icons.Rounded.VideoFile
    "mp3", "wav", "m4a", "flac", "ogg" -> Icons.Rounded.AudioFile
    "doc", "docx", "txt", "md", "rtf", "epub", "html", "htm" -> Icons.Rounded.Description
    else -> Icons.Rounded.InsertDriveFile
}

/**
 * Built-in native PDF preview dialog powered by Android's PdfRenderer so users can
 * inspect generated PDFs (e.g. quotations) even without a third-party PDF viewer app.
 */
@Composable
internal fun CovePdfPreviewDialog(
    pdf: PreviewedPdfFile,
    onDismiss: () -> Unit,
    onSave: () -> Unit,
    onOpenExternal: () -> Unit,
    onShare: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current

    val holder = remember(pdf.file.absolutePath) {
        runCatching {
            val fd = ParcelFileDescriptor.open(pdf.file, ParcelFileDescriptor.MODE_READ_ONLY)
            val renderer = PdfRenderer(fd)
            PdfRendererHolder(fd, renderer)
        }.getOrNull()
    }
    val listState = rememberLazyListState()

    DisposableEffect(holder) {
        onDispose { holder?.requestClose() }
    }

    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(usePlatformDefaultWidth = false)
    ) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .background(pal.background)
                .statusBarsPadding()
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 8.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                IconButton(onClick = onDismiss) {
                    Icon(Icons.Rounded.Close, contentDescription = l10n.t("common.close"), tint = pal.text)
                }
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = pdf.displayName,
                        fontSize = 14.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                    if (holder != null && holder.pageCount > 0) {
                        val currentPage by remember(holder) {
                            derivedStateOf { (listState.firstVisibleItemIndex + 1).coerceIn(1, holder.pageCount) }
                        }
                        Text(
                            text = l10n.tf("file.pageOf", mapOf("page" to "$currentPage", "total" to "${holder.pageCount}")),
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.textMuted
                        )
                    }
                }
                IconButton(onClick = onSave) {
                    Icon(Icons.Rounded.Download, contentDescription = l10n.t("file.download"), tint = pal.textSecondary)
                }
                IconButton(onClick = onOpenExternal) {
                    Icon(Icons.AutoMirrored.Rounded.OpenInNew, contentDescription = l10n.t("file.openExternal"), tint = pal.textSecondary)
                }
                IconButton(onClick = onShare) {
                    Icon(Icons.Rounded.Share, contentDescription = l10n.t("file.share"), tint = pal.textSecondary)
                }
            }
            HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

            if (holder == null || holder.pageCount == 0) {
                Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(12.dp)
                    ) {
                        Text(l10n.t("file.unavailable"), color = pal.textSecondary, fontSize = 13.5.sp)
                        CoveSecondaryButton(l10n.t("file.openExternal"), onClick = onOpenExternal)
                    }
                }
            } else {
                LazyColumn(
                    state = listState,
                    modifier = Modifier.fillMaxSize().background(pal.stage),
                    contentPadding = PaddingValues(12.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    items(holder.pageCount, key = { it }) { pageIndex ->
                        PdfPageCard(holder = holder, pageIndex = pageIndex, totalPages = holder.pageCount)
                    }
                }
            }
        }
    }
}

private class PdfRendererHolder(
    private val fd: ParcelFileDescriptor,
    private val renderer: PdfRenderer
) {
    private val mutex = Mutex()
    private val closeScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    @Volatile private var closed = false
    private var released = false
    val pageCount: Int = renderer.pageCount

    suspend fun renderPage(index: Int, targetWidthPx: Int = 1440): ImageBitmap? = withContext(Dispatchers.IO) {
        mutex.withLock {
            if (closed || released || index < 0 || index >= pageCount) return@withContext null
            renderer.openPage(index).use { page ->
                val scale = targetWidthPx.toFloat() / page.width.coerceAtLeast(1)
                val width = targetWidthPx.coerceAtLeast(1)
                val height = (page.height * scale).toInt().coerceIn(1, 4096)
                val bitmap = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888)
                Canvas(bitmap).drawColor(AndroidColor.WHITE)
                page.render(bitmap, null, null, PdfRenderer.Page.RENDER_MODE_FOR_DISPLAY)
                bitmap.asImageBitmap()
            }
        }
    }

    // Wait for any in-flight page render under mutex on IO before closing PdfRenderer,
    // preventing IllegalStateException / native PDFium crashes if dismissed mid-render.
    fun requestClose() {
        closed = true
        closeScope.launch {
            mutex.withLock {
                if (!released) {
                    released = true
                    runCatching { renderer.close() }
                    runCatching { fd.close() }
                }
            }
        }
    }
}

@Composable
private fun PdfPageCard(holder: PdfRendererHolder, pageIndex: Int, totalPages: Int) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    var bitmap by remember(holder, pageIndex) { mutableStateOf<ImageBitmap?>(null) }

    LaunchedEffect(holder, pageIndex) {
        bitmap = holder.renderPage(pageIndex)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(pal.surface)
            .border(1.dp, pal.border, RoundedCornerShape(10.dp)),
        verticalArrangement = Arrangement.spacedBy(4.dp)
    ) {
        val rendered = bitmap
        if (rendered != null) {
            Image(
                bitmap = rendered,
                contentDescription = l10n.tf("file.pageOf", mapOf("page" to "${pageIndex + 1}", "total" to "$totalPages")),
                contentScale = ContentScale.FillWidth,
                modifier = Modifier
                    .fillMaxWidth()
                    .aspectRatio(rendered.width.toFloat() / rendered.height.coerceAtLeast(1).toFloat())
            )
        } else {
            Box(
                modifier = Modifier.fillMaxWidth().aspectRatio(0.75f),
                contentAlignment = Alignment.Center
            ) {
                CircularProgressIndicator(modifier = Modifier.size(22.dp), strokeWidth = 2.dp, color = pal.textMuted)
            }
        }
        if (totalPages > 1) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 10.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.End
            ) {
                Text(
                    text = l10n.tf("file.pageOf", mapOf("page" to "${pageIndex + 1}", "total" to "$totalPages")),
                    fontSize = 10.5.sp,
                    fontFamily = FontFamily.Monospace,
                    color = pal.textMuted
                )
            }
        }
    }
}

internal fun resolveMimeType(file: File, hintedMime: String?): String {
    if (!hintedMime.isNullOrBlank()) {
        return hintedMime.substringBefore(';').trim()
    }
    val ext = file.extension.lowercase()
    if (ext.isNotEmpty()) {
        MimeTypeMap.getSingleton().getMimeTypeFromExtension(ext)?.let { return it }
    }
    return "*/*"
}

internal fun openDownloadedFileExternal(context: Context, file: File, mimeType: String?) {
    val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
    val resolvedMime = resolveMimeType(file, mimeType)
    val intent = Intent(Intent.ACTION_VIEW).apply {
        setDataAndType(uri, resolvedMime)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }
    try {
        context.startActivity(Intent.createChooser(intent, file.name).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
    } catch (_: ActivityNotFoundException) {
        shareDownloadedFile(context, file, mimeType)
    }
}

internal fun shareDownloadedFile(context: Context, file: File, mimeType: String?) {
    val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", file)
    val resolvedMime = resolveMimeType(file, mimeType)
    val intent = Intent(Intent.ACTION_SEND).apply {
        type = resolvedMime
        putExtra(Intent.EXTRA_STREAM, uri)
        putExtra(Intent.EXTRA_TITLE, file.name)
        addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION)
    }
    context.startActivity(Intent.createChooser(intent, file.name).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
}

/**
 * Copies a cached file into the device's public Downloads collection on Android 10+ (API 29+)
 * without requiring legacy storage permissions. Falls back to the system share sheet on API 26–28.
 */
internal suspend fun saveFileToDownloads(
    context: Context,
    source: File,
    displayName: String,
    mimeType: String?
): Boolean = withContext(Dispatchers.IO) {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
        val resolver = context.contentResolver
        val values = ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, displayName)
            put(MediaStore.Downloads.MIME_TYPE, resolveMimeType(source, mimeType))
            put(MediaStore.Downloads.RELATIVE_PATH, Environment.DIRECTORY_DOWNLOADS)
            put(MediaStore.Downloads.IS_PENDING, 1)
        }
        val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values) ?: return@withContext false
        try {
            val out = resolver.openOutputStream(uri)
            if (out == null) {
                runCatching { resolver.delete(uri, null, null) }
                return@withContext false
            }
            out.use { stream ->
                source.inputStream().use { input -> input.copyTo(stream) }
            }
            val done = ContentValues().apply { put(MediaStore.Downloads.IS_PENDING, 0) }
            resolver.update(uri, done, null, null)
            true
        } catch (_: Exception) {
            runCatching { resolver.delete(uri, null, null) }
            false
        }
    } else {
        withContext(Dispatchers.Main) {
            shareDownloadedFile(context, source, mimeType)
        }
        true
    }
}
