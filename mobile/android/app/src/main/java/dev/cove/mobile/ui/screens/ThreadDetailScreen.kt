package dev.cove.mobile.ui.screens

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Image
import androidx.compose.animation.AnimatedVisibility
import android.content.ContentResolver
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import android.os.Build
import android.net.Uri
import android.provider.OpenableColumns
import android.webkit.MimeTypeMap
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.PickVisualMediaRequest
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.selection.selectable
import androidx.compose.ui.semantics.Role
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.relocation.BringIntoViewRequester
import androidx.compose.foundation.relocation.bringIntoViewRequester
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.ArrowBack
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.*
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.store.closeThreadFileEditor
import dev.cove.mobile.store.openTerminals
import dev.cove.mobile.ui.components.*
import dev.cove.mobile.ui.sheets.GitCreatePRSheet
import dev.cove.mobile.ui.sheets.ThreadFilesSheet
import dev.cove.mobile.ui.sheets.ThreadPRSheet
import dev.cove.mobile.ui.sheets.ThreadReviewNotesSheet
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream
import java.io.IOException
import java.nio.ByteBuffer

@Composable
fun ThreadDetailScreen(
    store: CoveStore,
    state: CoveUiState,
    threadId: String
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val focusManager = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val thread = state.thread(threadId)
    val expandedActivities = remember(threadId) { mutableStateMapOf<Pair<String, String>, Boolean>() }
    var showPRSheet by remember(threadId) { mutableStateOf(false) }
    var showCreatePRSheet by remember(threadId) { mutableStateOf(false) }
    var showFilesSheet by remember(threadId) { mutableStateOf(false) }
    var showNotesSheet by remember(threadId) { mutableStateOf(false) }
    val supportsPR = state.isLiveMode && (state.host?.supportsPR != false)
    val supportsFiles = state.isLiveMode && (state.host?.supportsFiles != false)
    val supportsReviewNotes = state.isLiveMode && (state.host?.supportsReviewNotes != false)
    val supportsTerminals = state.isLiveMode && state.host?.supportsTerminals == true

    BackHandler { store.closeThread() }

    if (thread == null) {
        Box(
            modifier = Modifier.fillMaxSize().background(pal.background),
            contentAlignment = Alignment.Center
        ) {
            Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(l10n.t("detail.notFound"), color = pal.textSecondary, fontSize = 14.sp)
                CoveSecondaryButton(l10n.t("detail.back")) { store.closeThread() }
            }
        }
        return
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(pal.background)
            .imePadding()
    ) {
        // Header Bar
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.background)
                .statusBarsPadding()
                .pointerInput(Unit) {
                    detectTapGestures {
                        focusManager.clearFocus()
                        keyboard?.hide()
                    }
                }
                .padding(horizontal = 12.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                IconButton(
                    onClick = { store.closeThread() },
                    modifier = Modifier.size(36.dp)
                ) {
                    Icon(Icons.AutoMirrored.Rounded.ArrowBack, contentDescription = l10n.t("detail.back"), tint = pal.text)
                }

                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(1.dp)) {
                    Text(
                        text = thread.title,
                        fontSize = 15.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        val dotCol = when (state.connectionState) {
                            HostConnectionState.LIVE -> pal.success
                            HostConnectionState.RECONNECTING -> pal.warning
                            HostConnectionState.OFFLINE -> pal.danger
                            HostConnectionState.DISCONNECTED -> pal.borderStrong
                        }
                        Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(dotCol))
                        Text(
                            text = "${thread.repoName} · ${thread.branch} · ${thread.provider.displayName} ${thread.model}",
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.textMuted,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }

                if (supportsTerminals) {
                    IconButton(
                        onClick = { store.openTerminals(thread.id) },
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            Icons.Rounded.Terminal,
                            contentDescription = l10n.t("terminal.title"),
                            tint = pal.textSecondary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }
                if (supportsFiles) {
                    IconButton(
                        onClick = { showFilesSheet = true },
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            Icons.Rounded.FolderOpen,
                            contentDescription = l10n.t("files.title"),
                            tint = pal.textSecondary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }
                if (supportsReviewNotes) {
                    IconButton(
                        onClick = { showNotesSheet = true },
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            Icons.Rounded.Comment,
                            contentDescription = l10n.t("notes.title"),
                            tint = pal.textSecondary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }

                Box(
                    modifier = if (supportsPR) {
                        Modifier.clickable { showPRSheet = true }
                    } else Modifier
                ) {
                    CoveStatusPill(thread.status, thread.prNumber)
                }
                if (supportsPR && thread.prNumber == null) {
                    IconButton(
                        onClick = { showPRSheet = true },
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            Icons.Rounded.MergeType,
                            contentDescription = l10n.t("pr.sheetTitle"),
                            tint = pal.textSecondary,
                            modifier = Modifier.size(18.dp)
                        )
                    }
                }
            }

            val contextUsageText = formatContextUsage(thread.contextUsage, l10n)
            if (contextUsageText.isNotEmpty()) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.Start
                ) {
                    Text(
                        text = contextUsageText,
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        color = pal.textMuted,
                        modifier = Modifier
                            .clip(RoundedCornerShape(999.dp))
                            .background(pal.surfaceMuted)
                            .padding(horizontal = 9.dp, vertical = 4.dp)
                    )
                }
            }

            if (showPRSheet) {
                ThreadPRSheet(
                    store = store,
                    state = state,
                    thread = thread,
                    onOpenCreatePR = { showCreatePRSheet = true },
                    onDismiss = { showPRSheet = false }
                )
            }
            if (showCreatePRSheet) {
                GitCreatePRSheet(
                    store = store,
                    thread = thread,
                    onDismiss = { showCreatePRSheet = false }
                )
            }

            CoveSegmented(
                options = DetailTab.entries,
                selected = state.detailTab,
                onSelect = {
                    focusManager.clearFocus()
                    keyboard?.hide()
                    store.setDetailTab(it)
                },
                labelOf = { tab ->
                    when (tab) {
                        DetailTab.CHAT -> l10n.t("detail.tabChat")
                        DetailTab.DIFF -> l10n.tf("detail.tabDiff", mapOf("count" to "${thread.diffs.size}"))
                    }
                }
            )
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)

        CoveConnectionBanner(state = state.connectionState) {
            scope.launch { store.reconnectNow() }
        }

        if (state.detailTab == DetailTab.CHAT) {
            ChatBody(
                store = store,
                state = state,
                thread = thread,
                expandedActivities = expandedActivities,
                modifier = Modifier.weight(1f)
            )
        } else {
            Box(modifier = Modifier.weight(1f)) {
                DiffReviewView(store = store, state = state, thread = thread)
            }
        }
    }

    if (showFilesSheet) {
        ThreadFilesSheet(
            store = store,
            state = state,
            thread = thread,
            onDismiss = {
                showFilesSheet = false
                store.closeThreadFileEditor(thread.id)
            }
        )
    }
    if (showNotesSheet) {
        ThreadReviewNotesSheet(
            store = store,
            state = state,
            thread = thread,
            initialPath = state.selectedDiffFile(thread)?.path.orEmpty(),
            onDismiss = { showNotesSheet = false }
        )
    }
}

@Composable
private fun ChatBody(
    store: CoveStore,
    state: CoveUiState,
    thread: AgentThread,
    expandedActivities: MutableMap<Pair<String, String>, Boolean>,
    modifier: Modifier = Modifier
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val context = LocalContext.current
    val uriHandler = LocalUriHandler.current
    val scope = rememberCoroutineScope()
    val focusManager = LocalFocusManager.current
    val keyboard = LocalSoftwareKeyboardController.current
    val listState = rememberLazyListState()

    val expandedReasoning = remember { mutableStateMapOf<String, Boolean>() }
    val expandedPlan = remember { mutableStateMapOf<String, Boolean>() }
    val expandedTools = remember(thread.id) { mutableStateMapOf<Triple<String, String?, String>, Boolean>() }
    val downloadingFiles = remember(thread.id) { mutableStateMapOf<String, Boolean>() }
    var previewedPdf by remember(thread.id) { mutableStateOf<PreviewedPdfFile?>(null) }

    fun handleFileAction(messageID: String, file: ChatFile, saveOnly: Boolean) {
        if (downloadingFiles[file.id] == true) return
        downloadingFiles[file.id] = true
        scope.launch {
            try {
                val localFile = store.downloadMessageFile(thread.id, messageID, file, context.cacheDir)
                if (saveOnly) {
                    val saved = saveFileToDownloads(context, localFile, file.name, file.mimeType)
                    if (saved) {
                        store.showToast(l10n.t("file.download"), l10n.tf("file.saved", mapOf("name" to file.name)))
                    } else {
                        shareDownloadedFile(context, localFile, file.mimeType)
                    }
                } else if (file.isPdf) {
                    previewedPdf = PreviewedPdfFile(localFile, file.name, file.mimeType)
                } else {
                    openDownloadedFileExternal(context, localFile, file.mimeType)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                store.showToast(l10n.t("file.download"), l10n.tf("file.downloadFailed", mapOf("name" to file.name)))
            } finally {
                downloadingFiles.remove(file.id)
            }
        }
    }

    fun handleLinkClick(turn: ChatTurn, dest: String) {
        val matched = turn.matchFile(dest)
        if (matched != null) {
            handleFileAction(turn.id, matched, saveOnly = false)
            return
        }
        val lower = dest.trim().lowercase()
        if (lower.startsWith("http://") || lower.startsWith("https://") || lower.startsWith("mailto:")) {
            runCatching { uriHandler.openUri(dest.trim()) }
        }
    }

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

    val lastAssistantId = thread.messages.lastOrNull { it.role == ChatTurn.Role.ASSISTANT }?.id
    val lastTurn = thread.messages.lastOrNull()
    val approvals = state.approvalsFor(thread.id)

    val isAtBottom by remember {
        derivedStateOf {
            val total = listState.layoutInfo.totalItemsCount
            if (total == 0) true
            else (listState.layoutInfo.visibleItemsInfo.lastOrNull()?.index ?: 0) >= total - 2
        }
    }

    val questionIds = thread.messages.flatMap { turn -> turn.questions.map { it.id } }
    val unplacedQuestions = thread.messages.flatMap { it.unplacedQuestions }
    val anchoredQuestionId = lastTurn?.pendingTimelineQuestionId
    val questionRequester = remember(anchoredQuestionId) { BringIntoViewRequester() }
    LaunchedEffect(questionIds, anchoredQuestionId) {
        if (anchoredQuestionId != null) {
            // Mount the lazy turn before asking its question card to scroll into view.
            listState.scrollToItem(thread.messages.lastIndex)
            withFrameNanos { }
            questionRequester.bringIntoView()
        } else if (questionIds.isNotEmpty() && listState.layoutInfo.totalItemsCount > 0) {
            listState.scrollToItem(listState.layoutInfo.totalItemsCount - 1)
        }
    }

    LaunchedEffect(thread.messages.size, approvals.size) {
        val total = listState.layoutInfo.totalItemsCount
        if (anchoredQuestionId == null && total > 0) {
            listState.animateScrollToItem(total - 1)
        }
    }

    LaunchedEffect(lastTurn?.text?.length, lastTurn?.timeline) {
        if (anchoredQuestionId == null && isAtBottom) {
            val total = listState.layoutInfo.totalItemsCount
            if (total > 0) listState.scrollToItem(total - 1)
        }
    }

    Column(modifier = modifier.fillMaxWidth()) {
        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            LazyColumn(
                state = listState,
                modifier = Modifier
                    .fillMaxSize()
                    .pointerInput(Unit) {
                        detectTapGestures {
                            focusManager.clearFocus()
                            keyboard?.hide()
                        }
                    },
                contentPadding = PaddingValues(horizontal = 15.dp, vertical = 16.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp)
            ) {
                items(thread.messages, key = { it.id }) { turn ->
                    if (turn.role == ChatTurn.Role.USER) {
                        UserBubble(
                            turn = turn,
                            threadID = thread.id,
                            store = store,
                            downloadingFiles = downloadingFiles,
                            onLinkClick = { dest -> handleLinkClick(turn, dest) },
                            onPreviewFile = { file -> handleFileAction(turn.id, file, saveOnly = false) },
                            onDownloadFile = { file -> handleFileAction(turn.id, file, saveOnly = true) }
                        )
                    } else {
                        AssistantTurnCard(
                            turn = turn,
                            thread = thread,
                            store = store,
                            isLastAssistant = turn.id == lastAssistantId,
                            expandedReasoning = expandedReasoning[turn.id] == true,
                            onToggleReasoning = { expandedReasoning[turn.id] = !(expandedReasoning[turn.id] ?: false) },
                            expandedPlan = expandedPlan[turn.id] == true,
                            onTogglePlan = { expandedPlan[turn.id] = !(expandedPlan[turn.id] ?: false) },
                            expandedActivities = expandedActivities,
                            expandedTools = expandedTools,
                            downloadingFiles = downloadingFiles,
                            onLinkClick = { dest -> handleLinkClick(turn, dest) },
                            onPreviewFile = { file -> handleFileAction(turn.id, file, saveOnly = false) },
                            onDownloadFile = { file -> handleFileAction(turn.id, file, saveOnly = true) },
                            questionModifier = { questionId ->
                                if (turn.id == lastTurn?.id && questionId == anchoredQuestionId) {
                                    Modifier.bringIntoViewRequester(questionRequester)
                                } else Modifier
                            },
                            onAnswer = { questionId, answers -> store.answerQuestion(thread.id, questionId, answers) },
                            onReviewDiff = { store.setDetailTab(DetailTab.DIFF) }
                        )
                    }
                }

                items(unplacedQuestions, key = { "question-${it.id}" }) { question ->
                    Column(verticalArrangement = Arrangement.spacedBy(16.dp)) {
                        AgentQuestionCard(question) { answers ->
                            store.answerQuestion(thread.id, question.id, answers)
                        }
                        question.afterText?.let { CoveMarkdownView(it, baseFontSize = 14.5.sp) }
                    }
                }

                items(approvals, key = { "ap-${it.id}" }) { gate ->
                    if (gate.isPending) {
                        ApprovalGateHeroCard(gate) { dec ->
                            scope.launch { store.resolveApprovalWithAuth(gate.id, dec) }
                        }
                    } else {
                        ResolvedApprovalBar(gate)
                    }
                }

                item(key = "bottom-spacer") {
                    Spacer(Modifier.height(8.dp))
                }
            }

            // Floating Scroll-to-Bottom Pill
            androidx.compose.animation.AnimatedVisibility(
                visible = !isAtBottom,
                modifier = Modifier.align(Alignment.BottomCenter).padding(bottom = 12.dp)
            ) {
                Row(
                    modifier = Modifier
                        .shadow(8.dp, CircleShape)
                        .clip(CircleShape)
                        .background(pal.surface)
                        .border(1.dp, pal.border, CircleShape)
                        .clickable {
                            scope.launch {
                                val total = listState.layoutInfo.totalItemsCount
                                if (total > 0) listState.animateScrollToItem(total - 1)
                            }
                        }
                        .padding(horizontal = 13.dp, vertical = 7.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(5.dp)
                ) {
                    Icon(Icons.Rounded.ArrowDownward, null, tint = pal.text, modifier = Modifier.size(13.dp))
                    Text(l10n.t("detail.scrollBottom"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                }
            }
        }

        ComposerDock(
            store = store,
            state = state,
            thread = thread,
            onDismissKeyboard = {
                focusManager.clearFocus()
                keyboard?.hide()
            }
        )
    }
}

@Composable
private fun MessageImage(image: ChatImage, turn: ChatTurn, threadID: String, store: CoveStore) {
    val pal = LocalCovePalette.current
    key(image.id) {
        val initial = remember(threadID, turn.id, image) {
            store.cachedMessageImage(threadID, turn.id, image)
        }
        var bitmap by remember(threadID, turn.id, image) { mutableStateOf(initial) }
        var failed by remember(threadID, turn.id, image) { mutableStateOf(false) }

        LaunchedEffect(threadID, turn.id, image) {
            if (bitmap != null) return@LaunchedEffect
            val loaded = store.loadMessageImage(threadID, turn.id, image)
            if (loaded != null) {
                bitmap = loaded
            } else {
                failed = true
            }
        }

        val ratio = image.clampedAspectRatio
        val slotModifier = if (ratio != null) {
            Modifier.widthIn(max = 480.dp).heightIn(max = 280.dp).aspectRatio(ratio)
        } else {
            Modifier.widthIn(max = 480.dp).height(180.dp)
        }

        val resolved = bitmap
        if (resolved != null) {
            Box(
                modifier = slotModifier,
                contentAlignment = Alignment.CenterStart
            ) {
                Image(
                    bitmap = resolved,
                    contentDescription = image.alt.takeIf { it.isNotEmpty() },
                    contentScale = ContentScale.Fit,
                    modifier = Modifier
                        .fillMaxSize()
                        .clip(RoundedCornerShape(10.dp))
                )
            }
        } else if (!failed) {
            // Reserve the same vertical height/aspect ratio while loading so LazyColumn never jumps mid-scroll.
            Box(
                modifier = slotModifier,
                contentAlignment = Alignment.CenterStart
            ) {
                if (image.alt.isNotEmpty()) {
                    Text(image.alt, fontSize = 12.sp, color = pal.textMuted)
                }
            }
        } else if (image.alt.isNotEmpty()) {
            Text(image.alt, fontSize = 12.sp, color = pal.textMuted)
        }
    }
}

@Composable
private fun RemainingImages(turn: ChatTurn, threadID: String, store: CoveStore, blocks: List<CoveMarkdownBlock>) {
    val remaining = remember(turn.images, blocks) {
        val placed = blocks.filterIsInstance<CoveMarkdownBlock.Image>().map { it.image.id }.toSet()
        turn.images.filterNot { it.id in placed }
    }
    remaining.forEach { MessageImage(it, turn, threadID, store) }
}

@Composable
private fun UserBubble(
    turn: ChatTurn,
    threadID: String,
    store: CoveStore,
    downloadingFiles: Map<String, Boolean>,
    onLinkClick: (String) -> Unit,
    onPreviewFile: (ChatFile) -> Unit,
    onDownloadFile: (ChatFile) -> Unit
) {
    val pal = LocalCovePalette.current
    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
        Spacer(Modifier.width(44.dp))
        Column(
            modifier = Modifier
                .clip(RoundedCornerShape(topStart = 18.dp, topEnd = 18.dp, bottomStart = 18.dp, bottomEnd = 5.dp))
                .background(pal.surfaceMuted)
                .padding(horizontal = 14.dp, vertical = 11.dp),
            verticalArrangement = Arrangement.spacedBy(5.dp)
        ) {
            if (!turn.attachedSummary.isNullOrBlank()) {
                Text(turn.attachedSummary, fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
            }
            val blocks = remember(turn.text, turn.images) { CoveMarkdownParser.parse(turn.text, turn.images) }
            if (blocks.isNotEmpty()) {
                CoveMarkdownView(blocks, baseFontSize = 14.sp, compact = true, onLinkClick = onLinkClick) {
                    MessageImage(it, turn, threadID, store)
                }
            }
            RemainingImages(turn, threadID, store, blocks)
            turn.cardFiles.forEach { file ->
                key(file.id) {
                    CoveChatFileCard(
                        file = file,
                        isDownloading = downloadingFiles[file.id] == true,
                        onPreview = { onPreviewFile(file) },
                        onDownload = { onDownloadFile(file) }
                    )
                }
            }
        }
    }
}

@Composable
private fun AssistantTurnCard(
    turn: ChatTurn,
    thread: AgentThread,
    store: CoveStore,
    isLastAssistant: Boolean,
    expandedReasoning: Boolean,
    onToggleReasoning: () -> Unit,
    expandedPlan: Boolean,
    onTogglePlan: () -> Unit,
    expandedActivities: MutableMap<Pair<String, String>, Boolean>,
    expandedTools: MutableMap<Triple<String, String?, String>, Boolean>,
    downloadingFiles: Map<String, Boolean>,
    onLinkClick: (String) -> Unit,
    onPreviewFile: (ChatFile) -> Unit,
    onDownloadFile: (ChatFile) -> Unit,
    questionModifier: (String) -> Modifier,
    onAnswer: suspend (String, List<AgentQuestionAnswer>?) -> Unit,
    onReviewDiff: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val usageSummary = formatUsageSummary(turn.usage, l10n)

    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        // Provider byline
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(7.dp)) {
            ProviderBrandIcon(thread.provider, size = 14.dp)
            Text(thread.provider.displayName, fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.textSecondary)
            if (turn.isStreaming) {
                CircularProgressIndicator(modifier = Modifier.size(11.dp), strokeWidth = 1.5.dp, color = pal.textMuted)
                Text(l10n.t("detail.working"), fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.textMuted)
            } else {
                Text(thread.model, fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
            }
        }

        // Collapsible Reasoning
        if (turn.timeline.isEmpty() && turn.reasoningDuration != null && turn.reasoningSteps.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(
                    modifier = Modifier.clickable { onToggleReasoning() }.padding(vertical = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp)
                ) {
                    Icon(
                        if (expandedReasoning) Icons.Rounded.ExpandMore else Icons.Rounded.ChevronRight,
                        null,
                        tint = pal.textMuted,
                        modifier = Modifier.size(16.dp)
                    )
                    Text(
                        l10n.tf("detail.thoughtFor", mapOf("duration" to turn.reasoningDuration)),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Medium,
                        color = pal.textMuted
                    )
                }
                AnimatedVisibility(visible = expandedReasoning) {
                    Column(
                        modifier = Modifier
                            .padding(start = 8.dp)
                            .border(width = 0.dp, color = Color.Transparent)
                            .padding(start = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        turn.reasoningSteps.forEachIndexed { idx, step ->
                            Text("${idx + 1}. $step", fontSize = 12.sp, color = pal.textSecondary, lineHeight = 17.sp)
                        }
                    }
                }
            }
        }

        // Collapsible Plan Checklist
        if (turn.planSteps.isNotEmpty()) {
            val doneCount = turn.planSteps.count { it.status == PlanStep.Status.DONE }
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(14.dp))
            ) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onTogglePlan() }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(7.dp)
                ) {
                    Icon(Icons.Rounded.Checklist, null, tint = pal.textSecondary, modifier = Modifier.size(15.dp))
                    Text(l10n.t("detail.plan"), fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Text("$doneCount/${turn.planSteps.size}", fontSize = 11.sp, fontFamily = FontFamily.Monospace, color = pal.textMuted)
                    Spacer(Modifier.weight(1f))
                    Icon(if (expandedPlan) Icons.Rounded.ExpandMore else Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(16.dp))
                }
                AnimatedVisibility(visible = expandedPlan) {
                    Column {
                        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                        Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                            turn.planSteps.forEach { step ->
                                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                                    when (step.status) {
                                        PlanStep.Status.DONE -> Icon(Icons.Rounded.Check, null, tint = pal.success, modifier = Modifier.size(13.dp))
                                        PlanStep.Status.IN_PROGRESS -> CircularProgressIndicator(modifier = Modifier.size(11.dp), strokeWidth = 1.5.dp, color = pal.text)
                                        PlanStep.Status.PENDING -> Box(modifier = Modifier.size(10.dp).border(1.5.dp, pal.borderStrong, CircleShape))
                                    }
                                    Text(
                                        text = step.title,
                                        fontSize = 12.sp,
                                        color = if (step.status == PlanStep.Status.DONE) pal.textMuted else pal.textSecondary,
                                        textDecoration = if (step.status == PlanStep.Status.DONE) TextDecoration.LineThrough else null
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }

        val sections = remember(turn.timeline, turn.images) {
            turn.timeline.filterIsInstance<ChatTimelineEntry.Text>().associate {
                it.id to CoveMarkdownParser.parse(it.text, turn.images)
            }
        }
        if (turn.timeline.isEmpty()) {
            if (turn.tools.isNotEmpty()) {
                ChatActivity(turn.id, turn.tools, expandedTools)
            }
        } else {
            val questionsById = turn.questions.associateBy { it.id }
            turn.timeline.forEach { entry ->
                key(entry.id) {
                    when (entry) {
                        is ChatTimelineEntry.Text -> if (entry.text.isNotBlank()) {
                            CoveMarkdownView(sections.getValue(entry.id), onLinkClick = onLinkClick) {
                                MessageImage(it, turn, thread.id, store)
                            }
                        }
                        is ChatTimelineEntry.Activity -> if (entry.tools.isNotEmpty()) {
                            ChatActivity(
                                turnId = turn.id,
                                tools = entry.tools,
                                expandedTools = expandedTools,
                                activityId = entry.id,
                                expanded = turn.isActivityExpanded(entry.id, expandedActivities),
                                onExpandedChange = { expandedActivities[turn.id to entry.id] = it }
                            )
                        }
                        is ChatTimelineEntry.Question -> questionsById[entry.questionId]?.let { question ->
                            // Surrounding prose is already present in the neighboring timeline entries.
                            AgentQuestionCard(question, questionModifier(question.id)) { answers ->
                                onAnswer(question.id, answers)
                            }
                        }
                    }
                }
            }
        }

        // Full Block + Inline Markdown Prose
        val blocks = remember(turn.assistantProse, turn.images) {
            CoveMarkdownParser.parse(turn.assistantProse, turn.images)
        }
        if (blocks.isNotEmpty()) {
            CoveMarkdownView(blocks, onLinkClick = onLinkClick) { MessageImage(it, turn, thread.id, store) }
        }

        RemainingImages(turn, thread.id, store, blocks + sections.values.flatten())

        if (turn.cardFiles.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                turn.cardFiles.forEach { file ->
                    key(file.id) {
                        CoveChatFileCard(
                            file = file,
                            isDownloading = downloadingFiles[file.id] == true,
                            onPreview = { onPreviewFile(file) },
                            onDownload = { onDownloadFile(file) }
                        )
                    }
                }
            }
        }

        if (turn.changedFiles.isNotEmpty()) {
            Column(
                modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(15.dp))
                    .background(pal.surface).padding(12.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                Text(
                    l10n.tf("detail.filesChanged", mapOf("count" to "${turn.changedFiles.size}")),
                    fontSize = 13.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = pal.text
                )
                for (file in turn.changedFiles) key(file.id) {
                    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                        Text(file.changeKind, color = pal.textSecondary, fontSize = 11.sp)
                        Text(file.path, Modifier.weight(1f), color = pal.text, fontSize = 11.sp, fontFamily = FontFamily.Monospace)
                        Text("+${file.added}", color = pal.success, fontSize = 11.sp)
                        Text("-${file.deleted}", color = pal.danger, fontSize = 11.sp)
                    }
                }
            }
        } else if (isLastAssistant && thread.diffs.isNotEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(15.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(15.dp))
                    .clickable { onReviewDiff() }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                CoveDiffSquares(thread.added, thread.deleted)
                Column(modifier = Modifier.weight(1f)) {
                    Text(l10n.tf("detail.filesChanged", mapOf("count" to "${thread.diffs.size}")), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text("+${thread.added}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.success)
                        Text("-${thread.deleted}", fontSize = 11.sp, fontWeight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace, color = pal.danger)
                    }
                }
                Text(l10n.t("detail.reviewDiff"), fontSize = 12.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary)
            }
        }

        if (usageSummary.isNotEmpty()) {
            Text(
                text = usageSummary,
                fontSize = 11.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
        }
    }
}

@Composable
private fun ComposerDock(
    store: CoveStore,
    state: CoveUiState,
    thread: AgentThread,
    onDismissKeyboard: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val resolver = LocalContext.current.contentResolver
    val chips = state.chipsFor(thread.id)
    val sendingAttachment = thread.id in state.sendingAttachmentThreadIds
    var attachmentMenuOpen by remember { mutableStateOf(false) }
    var loadingAttachment by remember(thread.id) { mutableStateOf(false) }
    fun importAttachment(uri: Uri?, photo: Boolean) {
        if (uri == null) return
        loadingAttachment = true
        scope.launch {
            try {
                val item = withContext(Dispatchers.IO) { readAttachment(resolver, uri, photo) }
                store.addAttachment(thread.id, item.name, item.bytes, item.isImage)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                val key = if (e is AttachmentTooLarge) "detail.attachmentLimit" else "detail.attachmentReadFailed"
                store.showToast(l10n.t("detail.attach"), l10n.t(key))
            } finally {
                loadingAttachment = false
            }
        }
    }
    val photoPicker = rememberLauncherForActivityResult(ActivityResultContracts.PickVisualMedia()) {
        importAttachment(it, photo = true)
    }
    val filePicker = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) {
        importAttachment(it, photo = false)
    }
    var modelMenuOpen by remember { mutableStateOf(false) }
    var tierMenuOpen by remember { mutableStateOf(false) }
    var permMenuOpen by remember { mutableStateOf(false) }
    val draftText = state.composerTextFor(thread.id)
    val commandQuery = remember(draftText) { commandQueryFor(draftText) }
    val slashMatches = remember(thread.availableCommands, draftText) {
        filterSlashCommands(thread.availableCommands, draftText)
    }
    val permissions = state.composerChoices(thread)
    val selectedPermission = state.composerPermission(thread)
    val activePermission = if (selectedPermission == PermissionMode.HOST) {
        permissions.firstOrNull { it.wireValue == thread.hostPermissionMode } ?: selectedPermission
    } else selectedPermission

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(pal.background)
            .navigationBarsPadding()
            .padding(horizontal = 12.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp)
    ) {
        AnimatedVisibility(visible = slashMatches.isNotEmpty()) {
            LazyColumn(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = 180.dp)
                    .shadow(6.dp, RoundedCornerShape(16.dp))
                    .clip(RoundedCornerShape(16.dp))
                    .background(pal.surface)
                    .border(1.dp, pal.border, RoundedCornerShape(16.dp)),
                contentPadding = PaddingValues(vertical = 4.dp)
            ) {
                items(slashMatches, key = { it.effectiveTrigger + it.name }) { cmd ->
                    val description = slashCommandDescription(cmd, l10n)
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable {
                                val trigger = cmd.effectiveTrigger
                                val next = if (trigger == "@" && commandQuery != null && commandQuery.trigger == "@") {
                                    draftText.substring(0, commandQuery.start) + trigger + cmd.name + " "
                                } else {
                                    trigger + cmd.name + " "
                                }
                                store.setComposerText(thread.id, next)
                            }
                            .padding(horizontal = 14.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Text(
                            text = cmd.label,
                            fontSize = 12.5.sp,
                            fontWeight = FontWeight.SemiBold,
                            fontFamily = FontFamily.Monospace,
                            color = pal.text
                        )
                        if (cmd.inputHint.isNotBlank()) {
                            Text(
                                text = cmd.inputHint,
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                color = pal.textMuted,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                        }
                        if (description.isNotBlank()) {
                            Text(
                                text = description,
                                fontSize = 11.5.sp,
                                color = pal.textSecondary,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f)
                            )
                        }
                    }
                }
            }
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .shadow(8.dp, RoundedCornerShape(22.dp))
                .clip(RoundedCornerShape(22.dp))
                .background(pal.surface)
                .border(1.dp, pal.border, RoundedCornerShape(22.dp))
                .padding(horizontal = 14.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            val queued = thread.queuedMessages.orEmpty()
            if (queued.isNotEmpty()) {
                var expanded by remember(thread.id) { mutableStateOf(false) }
                Row(
                    modifier = Modifier.fillMaxWidth()
                        .clickable(role = Role.Button) { expanded = !expanded }
                        .heightIn(min = 44.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        l10n.tf("chat.queueHeader", mapOf("count" to queued.size.toString())),
                        fontWeight = FontWeight.Medium,
                        fontSize = 13.sp,
                        color = pal.textSecondary
                    )
                    Icon(
                        if (expanded) Icons.Rounded.ExpandLess else Icons.Rounded.ExpandMore,
                        contentDescription = null,
                        tint = pal.textSecondary
                    )
                }
                if (expanded) {
                    LazyColumn(
                        modifier = Modifier.fillMaxWidth().heightIn(max = 132.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        items(queued, key = { it.id }) { message ->
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Text(
                                    message.text.ifBlank { message.attachedSummary.orEmpty() },
                                    modifier = Modifier.weight(1f),
                                    fontSize = 13.sp,
                                    color = pal.text,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis
                                )
                                if (thread.canManageQueue) {
                                    var menuOpen by remember { mutableStateOf(false) }
                                    Box {
                                        IconButton(onClick = { menuOpen = true }) {
                                            Icon(Icons.Rounded.MoreHoriz, l10n.t("chat.queue"), tint = pal.textSecondary)
                                        }
                                        DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                                            QueueAction.entries.forEach { action ->
                                                DropdownMenuItem(
                                                    text = {
                                                        Text(
                                                            l10n.t(action.label(thread.status != ThreadStatus.READY)),
                                                            color = if (action == QueueAction.REMOVE) pal.danger else Color.Unspecified
                                                        )
                                                    },
                                                    enabled = action != QueueAction.SEND || !thread.hasPendingQuestion,
                                                    onClick = {
                                                        menuOpen = false
                                                        scope.launch { store.updateQueue(thread.id, message.id, action) }
                                                    }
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

            if (chips.isNotEmpty()) {
                LazyRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    items(chips, key = { it.id }) { chip ->
                        CoveRemovableChip(chip) { store.removeChip(chip.id, thread.id) }
                    }
                }
            }

            Box(modifier = Modifier.fillMaxWidth().padding(vertical = 2.dp)) {
                if (draftText.isEmpty()) {
                    Text(l10n.t("detail.composerPlaceholder"), fontSize = 14.5.sp, color = pal.textMuted)
                }
                BasicTextField(
                    value = draftText,
                    onValueChange = { store.setComposerText(thread.id, it) },
                    textStyle = TextStyle(fontSize = 14.5.sp, color = pal.text, lineHeight = 20.sp),
                    cursorBrush = SolidColor(pal.text),
                    maxLines = 4,
                    modifier = Modifier.fillMaxWidth()
                )
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                Box {
                    IconButton(
                        enabled = !loadingAttachment && !sendingAttachment,
                        onClick = { attachmentMenuOpen = true },
                        modifier = Modifier.size(38.dp)
                    ) {
                        if (loadingAttachment) {
                            CircularProgressIndicator(Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textSecondary)
                        } else {
                            Icon(Icons.Rounded.AttachFile, l10n.t("detail.attach"), tint = pal.textSecondary, modifier = Modifier.size(19.dp))
                        }
                    }
                    DropdownMenu(
                        expanded = attachmentMenuOpen,
                        onDismissRequest = { attachmentMenuOpen = false },
                        containerColor = pal.surface
                    ) {
                        DropdownMenuItem(text = { Text(l10n.t("detail.attachPhotos")) }, onClick = {
                            attachmentMenuOpen = false
                            photoPicker.launch(PickVisualMediaRequest(ActivityResultContracts.PickVisualMedia.ImageOnly))
                        })
                        DropdownMenuItem(text = { Text(l10n.t("detail.attachFiles")) }, onClick = {
                            attachmentMenuOpen = false
                            filePicker.launch(arrayOf("*/*"))
                        })
                    }
                }
                // Scrollable chip row so model, speed tier, and permission pickers never crowd the send button.
                Row(
                    modifier = Modifier
                        .weight(1f)
                        .horizontalScroll(rememberScrollState()),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    // Model & Effort Picker
                    Box {
                        val options = state.modelsFor(thread.provider)
                        val activeLabel = buildString {
                            append(thread.model.ifEmpty { thread.provider.displayName })
                            if (thread.effort.isNotEmpty()) append(" · ${thread.effort}")
                        }
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(pal.surfaceMuted)
                                .border(1.dp, pal.border, CircleShape)
                                .clickable { modelMenuOpen = true }
                                .padding(horizontal = 9.dp, vertical = 5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp)
                        ) {
                            ProviderBrandIcon(thread.provider, size = 12.dp)
                            Text(activeLabel, fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Icon(Icons.Rounded.UnfoldMore, null, tint = pal.textMuted, modifier = Modifier.size(12.dp))
                        }
                        DropdownMenu(
                            expanded = modelMenuOpen,
                            onDismissRequest = { modelMenuOpen = false },
                            containerColor = pal.surface
                        ) {
                            options.forEach { opt ->
                                if (opt.efforts.isEmpty()) {
                                    val sel = thread.modelID == opt.id
                                    DropdownMenuItem(
                                        text = { Text(opt.label, color = pal.text, fontWeight = if (sel) FontWeight.SemiBold else FontWeight.Normal) },
                                        trailingIcon = if (sel) { { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) } } else null,
                                        onClick = {
                                            modelMenuOpen = false
                                            scope.launch { store.updateThreadModel(thread.id, opt.id, opt.label, opt.defaultEffort) }
                                        }
                                    )
                                } else {
                                    opt.efforts.forEach { level ->
                                        val sel = thread.modelID == opt.id && thread.effort.equals(level, ignoreCase = true)
                                        DropdownMenuItem(
                                            text = { Text("${opt.label} · $level", color = pal.text, fontWeight = if (sel) FontWeight.SemiBold else FontWeight.Normal) },
                                            trailingIcon = if (sel) { { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) } } else null,
                                            onClick = {
                                                modelMenuOpen = false
                                                scope.launch { store.updateThreadModel(thread.id, opt.id, opt.label, level) }
                                            }
                                        )
                                    }
                                }
                            }
                        }
                    }

                    // Speed / Fast Mode (service_tier) Picker
                    if (thread.serviceTiers.isNotEmpty()) {
                        val activeTier = thread.effectiveServiceTier
                        val activeTierLabel = thread.serviceTiers.firstOrNull { it.id == activeTier }?.name
                            ?: l10n.t("tier.default")
                        Box {
                            Row(
                                modifier = Modifier
                                    .clip(CircleShape)
                                    .background(pal.surfaceMuted)
                                    .border(1.dp, pal.border, CircleShape)
                                    .clickable { tierMenuOpen = true }
                                    .padding(horizontal = 9.dp, vertical = 5.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(3.dp)
                            ) {
                                Icon(Icons.Rounded.Bolt, null, tint = pal.textSecondary, modifier = Modifier.size(12.dp))
                                Text(activeTierLabel, fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Icon(Icons.Rounded.KeyboardArrowUp, null, tint = pal.textMuted, modifier = Modifier.size(13.dp))
                            }
                            DropdownMenu(
                                expanded = tierMenuOpen,
                                onDismissRequest = { tierMenuOpen = false },
                                containerColor = pal.surface
                            ) {
                                val defaultSelected = activeTier.isEmpty()
                                DropdownMenuItem(
                                    text = {
                                        Text(
                                            l10n.t("tier.default"),
                                            color = pal.text,
                                            fontWeight = if (defaultSelected) FontWeight.SemiBold else FontWeight.Normal
                                        )
                                    },
                                    trailingIcon = if (defaultSelected) {
                                        { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) }
                                    } else null,
                                    onClick = {
                                        tierMenuOpen = false
                                        scope.launch { store.updateThreadServiceTier(thread.id, "") }
                                    }
                                )
                                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                                thread.serviceTiers.forEach { tier ->
                                    val sel = activeTier == tier.id
                                    DropdownMenuItem(
                                        text = { Text(tier.name, color = pal.text, fontWeight = if (sel) FontWeight.SemiBold else FontWeight.Normal) },
                                        trailingIcon = if (sel) { { Icon(Icons.Rounded.Check, null, tint = pal.text, modifier = Modifier.size(16.dp)) } } else null,
                                        onClick = {
                                            tierMenuOpen = false
                                            scope.launch { store.updateThreadServiceTier(thread.id, tier.id) }
                                        }
                                    )
                                }
                            }
                        }
                    }

                    // Permission Mode Picker
                    Box {
                        Row(
                            modifier = Modifier
                                .clip(CircleShape)
                                .background(pal.surfaceMuted)
                                .border(1.dp, pal.border, CircleShape)
                                .clickable { permMenuOpen = true }
                                .padding(horizontal = 9.dp, vertical = 5.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(3.dp)
                        ) {
                            Text(l10n.permissionTitle(activePermission), fontSize = 11.5.sp, fontWeight = FontWeight.Medium, color = pal.textSecondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Icon(Icons.Rounded.KeyboardArrowUp, null, tint = pal.textMuted, modifier = Modifier.size(13.dp))
                        }
                        DropdownMenu(
                            expanded = permMenuOpen,
                            onDismissRequest = { permMenuOpen = false },
                            containerColor = pal.surface
                        ) {
                            permissions.forEach { mode ->
                                val sel = selectedPermission == mode
                                DropdownMenuItem(
                                    text = {
                                        Text(l10n.permissionTitle(mode), color = pal.text, fontWeight = if (sel) FontWeight.SemiBold else FontWeight.Normal)
                                    },
                                    onClick = {
                                        store.selectComposerPermission(mode, thread)
                                        permMenuOpen = false
                                    }
                                )
                            }
                        }
                    }
                }

                val queueDraft = state.isLiveMode && thread.status != ThreadStatus.READY
                val hasDraft = state.composerTextFor(thread.id).isNotBlank() || chips.any { it.attachmentData != null }
                if (sendingAttachment) {
                    CircularProgressIndicator(Modifier.size(22.dp), strokeWidth = 2.dp, color = pal.textSecondary)
                } else if (thread.hasPendingQuestion || (thread.status == ThreadStatus.RUNNING && !hasDraft)) {
                    Box(
                        modifier = Modifier
                            .size(34.dp)
                            .clip(CircleShape)
                            .background(pal.danger)
                            .clickable {
                                scope.launch { store.cancelThread(thread.id) }
                            },
                        contentAlignment = Alignment.Center
                    ) {
                        Icon(Icons.Rounded.Stop, contentDescription = l10n.t("detail.stop"), tint = Color.White, modifier = Modifier.size(16.dp))
                    }
                } else {
                    Box(
                        modifier = Modifier
                            .height(34.dp)
                            .widthIn(min = 34.dp)
                            .clip(CircleShape)
                            .background(pal.primaryBg.copy(alpha = if (hasDraft) 1f else 0.36f))
                            .clickable(enabled = hasDraft && !loadingAttachment) {
                                onDismissKeyboard()
                                store.submitComposerMessage(thread.id)
                            },
                        contentAlignment = Alignment.Center
                    ) {
                        if (queueDraft && hasDraft) {
                            Text(l10n.t("chat.queue"), color = pal.primaryText, fontSize = 12.sp,
                                maxLines = 1, modifier = Modifier.padding(horizontal = 10.dp))
                        } else {
                            Icon(Icons.Rounded.ArrowUpward, contentDescription = l10n.t("detail.send"), tint = pal.primaryText, modifier = Modifier.size(17.dp))
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun AgentQuestionCard(
    question: AgentQuestionnaire,
    modifier: Modifier = Modifier,
    onAnswer: suspend (List<AgentQuestionAnswer>?) -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val answers = remember(question.id) {
        mutableStateListOf<AgentQuestionAnswer>().apply {
            repeat(question.items.size) { add(AgentQuestionAnswer()) }
        }
    }
    var sending by remember(question.id) { mutableStateOf(false) }

    fun submit(values: List<AgentQuestionAnswer>?) {
        if (sending) return
        sending = true
        scope.launch {
            try {
                onAnswer(values)
            } finally {
                sending = false
            }
        }
    }

    val shape = RoundedCornerShape(16.dp)
    Column(
        modifier = modifier.fillMaxWidth().background(pal.surface, shape)
            .border(1.dp, pal.borderSubtle, shape).padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp)
    ) {
        question.items.forEachIndexed { index, item ->
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(item.prompt, color = pal.text, fontSize = 14.sp, fontWeight = FontWeight.Medium)
                item.options.orEmpty().forEachIndexed { choice, option ->
                    val answer = answers[index]
                    val selected = choice in answer.selected
                    val toggle = {
                        answers[index] = when {
                            selected -> answer.copy(selected = answer.selected - choice)
                            item.multiSelect -> answer.copy(selected = answer.selected + choice)
                            else -> AgentQuestionAnswer(selected = listOf(choice))
                        }
                    }
                    val optionShape = RoundedCornerShape(10.dp)
                    val action = if (item.multiSelect) {
                        Modifier.toggleable(selected, enabled = !sending, role = Role.Checkbox) { toggle() }
                    } else {
                        Modifier.selectable(selected, enabled = !sending, role = Role.RadioButton, onClick = toggle)
                    }
                    Row(
                        modifier = Modifier.fillMaxWidth().clip(optionShape)
                            .background(if (selected) pal.surfaceMuted else pal.surface)
                            .then(action).heightIn(min = 48.dp).padding(10.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        if (item.multiSelect) Checkbox(selected, onCheckedChange = null)
                        else RadioButton(selected, onClick = null)
                        Column {
                            Text(option.label, color = pal.text, fontSize = 14.sp)
                            if (option.recommended) {
                                Text(l10n.t("chat.questionRecommended"), color = pal.textSecondary, fontSize = 12.sp)
                            }
                            if (option.description.isNotBlank()) {
                                Text(option.description, color = pal.textSecondary, fontSize = 12.sp)
                            }
                        }
                    }
                }
                if (!item.hasOther) {
                    OutlinedTextField(
                        value = answers[index].other,
                        onValueChange = { text ->
                            val previous = answers[index]
                            answers[index] = if (item.multiSelect || text.isBlank()) previous.copy(other = text)
                            else AgentQuestionAnswer(other = text)
                        },
                        modifier = Modifier.fillMaxWidth(),
                        enabled = !sending,
                        singleLine = item.isSecret,
                        visualTransformation = if (item.isSecret) PasswordVisualTransformation() else VisualTransformation.None,
                        keyboardOptions = if (item.isSecret) KeyboardOptions(keyboardType = KeyboardType.Password) else KeyboardOptions.Default,
                        label = { Text(l10n.t("chat.questionOtherPlaceholder")) }
                    )
                }
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
            if (question.canCancel) {
                TextButton(onClick = { submit(null) }, enabled = !sending) { Text(l10n.t("common.cancel")) }
            }
            CovePrimaryButton(l10n.t("chat.questionSubmit"), enabled = !sending && question.canSubmit(answers)) {
                submit(answers.toList())
            }
        }
    }
}

internal data class PickedAttachment(val name: String, val bytes: ByteArray, val isImage: Boolean)

internal class AttachmentTooLarge : IOException()

internal fun readAttachment(resolver: ContentResolver, uri: Uri, photo: Boolean): PickedAttachment {
    val mime = resolver.getType(uri)
    val name = resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use {
        if (it.moveToFirst()) it.getString(0) else null
    }
    val extension = MimeTypeMap.getSingleton().getExtensionFromMimeType(mime) ?: "bin"
    val bytes = resolver.openInputStream(uri)?.use { input ->
        val output = ByteArrayOutputStream()
        val buffer = ByteArray(8192)
        while (true) {
            val count = input.read(buffer)
            if (count == -1) break
            if (output.size() + count > ComposerChip.MAX_ATTACHMENT_BYTES) throw AttachmentTooLarge()
            output.write(buffer, 0, count)
        }
        output.toByteArray()
    } ?: throw IOException()
    val filename = name ?: "attachment.$extension"
    if (!photo && mime?.startsWith("image/") != true) return PickedAttachment(filename, bytes, false)
    val options = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options)
    if (options.outMimeType == "image/gif") {
        return PickedAttachment(filename, bytes, true)
    }
    val maxUploadDim = 2048
    val compressThresholdBytes = 1536 * 1024
    val isWebCompatible = options.outMimeType in setOf("image/jpeg", "image/png", "image/webp")
    val longestSide = maxOf(options.outWidth, options.outHeight)
    val needsResize = longestSide > maxUploadDim
    if (isWebCompatible && !needsResize && bytes.size <= compressThresholdBytes) {
        return PickedAttachment(filename, bytes, true)
    }

    // Downsample and compress oversized photos or HEIC inputs into an orientation-correct JPEG.
    val bitmap = if (Build.VERSION.SDK_INT >= 28) {
        ImageDecoder.decodeBitmap(ImageDecoder.createSource(ByteBuffer.wrap(bytes))) { decoder, info, _ ->
            decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
            val srcMax = maxOf(info.size.width, info.size.height)
            if (srcMax > maxUploadDim) {
                val scale = maxUploadDim.toFloat() / srcMax.toFloat()
                decoder.setTargetSize(
                    maxOf(1, (info.size.width * scale).toInt()),
                    maxOf(1, (info.size.height * scale).toInt())
                )
            }
        }
    } else {
        options.inJustDecodeBounds = false
        var sample = 1
        while (maxOf(options.outWidth, options.outHeight) / sample > maxUploadDim) sample *= 2
        options.inSampleSize = sample
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, options) ?: throw IOException()
    }
    val output = ByteArrayOutputStream()
    try {
        if (!bitmap.compress(Bitmap.CompressFormat.JPEG, 85, output)) throw IOException()
    } finally {
        bitmap.recycle()
    }
    val compressed = output.toByteArray()
    if (isWebCompatible && !needsResize && compressed.size >= bytes.size) {
        return PickedAttachment(filename, bytes, true)
    }
    return PickedAttachment(filename.substringBeforeLast('.') + ".jpg", compressed, true)
}
