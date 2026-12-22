package dev.cove.mobile.ui.sheets

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.data.formatRemoteError
import dev.cove.mobile.model.AgentThread
import dev.cove.mobile.model.PRCheck
import dev.cove.mobile.model.PRComment
import dev.cove.mobile.model.PRDetails
import dev.cove.mobile.store.CoveStore
import dev.cove.mobile.store.CoveUiState
import dev.cove.mobile.ui.components.CovePrimaryButton
import dev.cove.mobile.ui.components.CoveSecondaryButton
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ThreadPRSheet(
    store: CoveStore,
    state: CoveUiState,
    thread: AgentThread,
    onOpenCreatePR: () -> Unit,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val uriHandler = LocalUriHandler.current

    val details: PRDetails? = state.prDetailsByThread[thread.id]
    val isLoading = thread.id in state.loadingPRThreadIds
    val errorMsg: String? = state.prErrorByThread[thread.id]

    var logDialogTitle by remember { mutableStateOf<String?>(null) }
    var logDialogBody by remember { mutableStateOf<String>("") }
    var loadingLogRunId by remember { mutableStateOf<String?>(null) }
    var rerunningRunId by remember { mutableStateOf<String?>(null) }

    LaunchedEffect(thread.id) {
        if (state.isLiveMode && details == null && !isLoading) {
            store.loadThreadPR(thread.id, refresh = false)
        }
    }

    fun openSafeUrl(raw: String) {
        val trimmed = raw.trim()
        val lower = trimmed.lowercase()
        if (lower.startsWith("http://") || lower.startsWith("https://")) {
            runCatching { uriHandler.openUri(trimmed) }
        }
    }

    logDialogTitle?.let { title ->
        AlertDialog(
            onDismissRequest = { logDialogTitle = null },
            containerColor = pal.surface,
            titleContentColor = pal.text,
            textContentColor = pal.textSecondary,
            title = {
                Text(
                    text = title,
                    fontSize = 15.sp,
                    fontWeight = FontWeight.SemiBold,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis
                )
            },
            text = {
                val vScroll = rememberScrollState()
                val hScroll = rememberScrollState()
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 120.dp, max = 380.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(pal.codeBg)
                        .border(1.dp, pal.borderSubtle, RoundedCornerShape(10.dp))
                        .padding(10.dp)
                ) {
                    SelectionContainer {
                        Text(
                            text = logDialogBody.ifBlank { l10n.t("pr.logsEmpty") },
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.text,
                            lineHeight = 16.sp,
                            modifier = Modifier
                                .verticalScroll(vScroll)
                                .horizontalScroll(hScroll)
                        )
                    }
                }
            },
            confirmButton = {
                TextButton(onClick = { logDialogTitle = null }) {
                    Text(l10n.t("common.close"), color = pal.text)
                }
            }
        )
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
                .padding(horizontal = 18.dp)
                .padding(bottom = 22.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Icon(Icons.Rounded.MergeType, contentDescription = null, tint = pal.text, modifier = Modifier.size(20.dp))
                Text(
                    text = if (details?.found == true && details.number.isNotBlank()) {
                        l10n.tf("pr.sheetTitleNumber", mapOf("number" to details.number))
                    } else {
                        l10n.t("pr.sheetTitle")
                    },
                    fontSize = 17.sp,
                    fontWeight = FontWeight.Bold,
                    color = pal.text,
                    modifier = Modifier.weight(1f)
                )
                IconButton(
                    enabled = !isLoading && state.isLiveMode,
                    onClick = { scope.launch { store.loadThreadPR(thread.id, refresh = true) } },
                    modifier = Modifier.size(34.dp)
                ) {
                    if (isLoading) {
                        CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = pal.textSecondary)
                    } else {
                        Icon(Icons.Rounded.Refresh, contentDescription = l10n.t("pr.refresh"), tint = pal.textSecondary, modifier = Modifier.size(19.dp))
                    }
                }
            }

            when {
                isLoading && details == null -> {
                    Box(modifier = Modifier.fillMaxWidth().height(160.dp), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(color = pal.text, strokeWidth = 2.dp)
                    }
                }
                errorMsg != null && details == null -> {
                    Column(
                        modifier = Modifier.fillMaxWidth().padding(vertical = 20.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(10.dp)
                    ) {
                        Text(errorMsg, fontSize = 13.sp, color = pal.danger)
                        CoveSecondaryButton(l10n.t("pr.refresh"), icon = Icons.Rounded.Refresh) {
                            scope.launch { store.loadThreadPR(thread.id, refresh = true) }
                        }
                    }
                }
                details == null || !details.found -> {
                    Column(
                        modifier = Modifier.fillMaxWidth().padding(vertical = 20.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Icon(Icons.Rounded.MergeType, contentDescription = null, tint = pal.textMuted, modifier = Modifier.size(30.dp))
                        Text(l10n.t("pr.noPRTitle"), fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                        Text(l10n.t("pr.noPRDesc"), fontSize = 12.5.sp, color = pal.textSecondary)
                        if (state.isLiveMode) {
                            Spacer(Modifier.height(6.dp))
                            CovePrimaryButton(l10n.t("git.createPR"), icon = Icons.Rounded.Add) {
                                onDismiss()
                                onOpenCreatePR()
                            }
                        }
                    }
                }
                else -> {
                    Column(
                        modifier = Modifier
                            .weight(1f, fill = false)
                            .verticalScroll(rememberScrollState()),
                        verticalArrangement = Arrangement.spacedBy(14.dp)
                    ) {
                        // Summary card
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(14.dp))
                                .background(pal.background)
                                .border(1.dp, pal.border, RoundedCornerShape(14.dp))
                                .padding(13.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                                modifier = Modifier.horizontalScroll(rememberScrollState())
                            ) {
                                if (details.state.isNotBlank()) {
                                    val (fg, bg) = when (details.state.lowercase()) {
                                        "open" -> pal.success to pal.successBg
                                        "merged" -> pal.syntaxKeyword to pal.surfaceMuted
                                        "closed" -> pal.danger to pal.dangerBg
                                        else -> pal.textSecondary to pal.surfaceMuted
                                    }
                                    PRTagPill(details.state.uppercase(), fg, bg)
                                }
                                if (details.isDraft) {
                                    PRTagPill(l10n.t("pr.draft"), pal.textMuted, pal.surfaceMuted)
                                }
                                if (details.ci.isNotBlank()) {
                                    val (ciLabel, ciFg, ciBg) = prCheckVisuals(details.ci, pal, l10n)
                                    PRTagPill(l10n.tf("pr.ciBadge", mapOf("state" to ciLabel)), ciFg, ciBg)
                                }
                                if (details.reviewDecision.isNotBlank()) {
                                    val rev = details.reviewDecision.lowercase()
                                    val (fg, bg) = when (rev) {
                                        "approved" -> pal.success to pal.successBg
                                        "changes_requested" -> pal.danger to pal.dangerBg
                                        else -> pal.warning to pal.warningBg
                                    }
                                    PRTagPill(details.reviewDecision.replace('_', ' '), fg, bg)
                                }
                            }

                            if (details.title.isNotBlank()) {
                                Text(details.title, fontSize = 14.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            }
                            if (details.headRefName.isNotBlank()) {
                                Text(
                                    text = buildString {
                                        append(details.headRefName)
                                        if (details.headRefOid.isNotBlank()) {
                                            append(" · ")
                                            append(details.headRefOid.take(7))
                                        }
                                    },
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    color = pal.textMuted,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                            if (details.partial) {
                                Text(l10n.t("pr.partialHint"), fontSize = 11.5.sp, color = pal.warning)
                            }
                            if (details.url.isNotBlank()) {
                                CoveSecondaryButton(
                                    text = l10n.t("pr.openOnGitHub"),
                                    icon = Icons.Rounded.OpenInNew,
                                    minHeight = 36.dp
                                ) { openSafeUrl(details.url) }
                            }
                        }

                        if (!errorMsg.isNullOrBlank()) {
                            Text(errorMsg, fontSize = 12.sp, color = pal.danger)
                        }

                        // CI Checks
                        if (details.checks.isNotEmpty()) {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Text(
                                    text = l10n.tf("pr.checksCount", mapOf("count" to "${details.checks.size}")),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.textMuted
                                )
                                details.checks.forEachIndexed { idx, check ->
                                    key("${check.name}-${check.runId}-$idx") {
                                        PRCheckRow(
                                            check = check,
                                            isLoadingLogs = loadingLogRunId == check.runId && check.runId.isNotBlank(),
                                            isRerunning = rerunningRunId == check.runId && check.runId.isNotBlank(),
                                            onViewLogs = {
                                                if (check.runId.isBlank() || loadingLogRunId != null) return@PRCheckRow
                                                loadingLogRunId = check.runId
                                                scope.launch {
                                                    val res = store.fetchPRRunLogs(thread.id, check.runId)
                                                    res.onSuccess { logs ->
                                                        logDialogTitle = l10n.tf("pr.logsTitle", mapOf("name" to check.name))
                                                        logDialogBody = logs
                                                    }.onFailure { err ->
                                                        store.showToast(l10n.t("pr.logsFailed"), formatRemoteError(err, l10n))
                                                    }
                                                    loadingLogRunId = null
                                                }
                                            },
                                            onRerun = {
                                                if (!check.canRerun || rerunningRunId != null) return@PRCheckRow
                                                rerunningRunId = check.runId
                                                scope.launch {
                                                    store.rerunPRRun(thread.id, check.runId)
                                                    rerunningRunId = null
                                                }
                                            },
                                            onOpenUrl = { openSafeUrl(check.url) }
                                        )
                                    }
                                }
                            }
                        }

                        // Review Comments
                        if (details.comments.isNotEmpty()) {
                            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                                Text(
                                    text = l10n.tf("pr.commentsCount", mapOf("count" to "${details.comments.size}")),
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = pal.textMuted
                                )
                                details.comments.forEachIndexed { idx, comment ->
                                    key("${comment.path}-${comment.line}-$idx") {
                                        PRCommentRow(comment = comment, onOpenUrl = { openSafeUrl(comment.url) })
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun PRTagPill(text: String, fg: Color, bg: Color) {
    Text(
        text = text,
        fontSize = 10.5.sp,
        fontWeight = FontWeight.SemiBold,
        color = fg,
        maxLines = 1,
        modifier = Modifier
            .clip(CircleShape)
            .background(bg)
            .padding(horizontal = 8.dp, vertical = 3.dp)
    )
}

@Composable
private fun prCheckVisuals(state: String, pal: dev.cove.mobile.ui.theme.CovePalette, l10n: dev.cove.mobile.i18n.CoveL10n): Triple<String, Color, Color> =
    when (state.lowercase()) {
        "passed" -> Triple(l10n.t("pr.statePassed"), pal.success, pal.successBg)
        "failed" -> Triple(l10n.t("pr.stateFailed"), pal.danger, pal.dangerBg)
        "pending" -> Triple(l10n.t("pr.statePending"), pal.warning, pal.warningBg)
        "skipped" -> Triple(l10n.t("pr.stateSkipped"), pal.textMuted, pal.surfaceMuted)
        else -> Triple(state, pal.textSecondary, pal.surfaceMuted)
    }

@Composable
private fun PRCheckRow(
    check: PRCheck,
    isLoadingLogs: Boolean,
    isRerunning: Boolean,
    onViewLogs: () -> Unit,
    onRerun: () -> Unit,
    onOpenUrl: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val (label, fg, bg) = prCheckVisuals(check.state, pal, l10n)
    val icon = when (check.state.lowercase()) {
        "passed" -> Icons.Rounded.CheckCircle
        "failed" -> Icons.Rounded.Cancel
        "pending" -> Icons.Rounded.Schedule
        else -> Icons.Rounded.RemoveCircleOutline
    }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.background)
            .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp)
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            Icon(icon, contentDescription = label, tint = fg, modifier = Modifier.size(16.dp))
            Text(
                text = check.name,
                fontSize = 13.sp,
                fontWeight = FontWeight.Medium,
                color = pal.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f)
            )
            PRTagPill(label, fg, bg)
        }
        if (check.runId.isNotBlank() || check.url.isNotBlank()) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                if (check.runId.isNotBlank()) {
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.surfaceMuted)
                            .border(1.dp, pal.border, CircleShape)
                            .clickable(enabled = !isLoadingLogs) { onViewLogs() }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        if (isLoadingLogs) {
                            CircularProgressIndicator(modifier = Modifier.size(11.dp), strokeWidth = 1.5.dp, color = pal.textSecondary)
                        } else {
                            Icon(Icons.Rounded.Description, contentDescription = null, tint = pal.textSecondary, modifier = Modifier.size(13.dp))
                        }
                        Text(l10n.t("pr.logs"), fontSize = 11.sp, fontWeight = FontWeight.Medium, color = pal.text)
                    }
                }
                if (check.canRerun) {
                    Row(
                        modifier = Modifier
                            .clip(CircleShape)
                            .background(pal.surfaceMuted)
                            .border(1.dp, pal.border, CircleShape)
                            .clickable(enabled = !isRerunning) { onRerun() }
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(4.dp)
                    ) {
                        if (isRerunning) {
                            CircularProgressIndicator(modifier = Modifier.size(11.dp), strokeWidth = 1.5.dp, color = pal.textSecondary)
                        } else {
                            Icon(Icons.Rounded.Replay, contentDescription = null, tint = pal.textSecondary, modifier = Modifier.size(13.dp))
                        }
                        Text(l10n.t("pr.rerun"), fontSize = 11.sp, fontWeight = FontWeight.Medium, color = pal.text)
                    }
                }
                Spacer(Modifier.weight(1f))
                if (check.url.isNotBlank()) {
                    IconButton(onClick = onOpenUrl, modifier = Modifier.size(28.dp)) {
                        Icon(Icons.Rounded.OpenInNew, contentDescription = l10n.t("pr.openOnGitHub"), tint = pal.textMuted, modifier = Modifier.size(15.dp))
                    }
                }
            }
        }
    }
}

@Composable
private fun PRCommentRow(comment: PRComment, onOpenUrl: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.background)
            .border(1.dp, pal.borderSubtle, RoundedCornerShape(12.dp))
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp)
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp)
        ) {
            Text(
                text = if (comment.line > 0) "${comment.path}:${comment.line}" else comment.path,
                fontSize = 11.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f)
            )
            if (comment.outdated) {
                PRTagPill(l10n.t("pr.outdated"), pal.textMuted, pal.surfaceMuted)
            }
            if (comment.url.isNotBlank()) {
                IconButton(onClick = onOpenUrl, modifier = Modifier.size(24.dp)) {
                    Icon(Icons.Rounded.OpenInNew, contentDescription = l10n.t("pr.openOnGitHub"), tint = pal.textMuted, modifier = Modifier.size(14.dp))
                }
            }
        }
        Text(
            text = comment.body,
            fontSize = 12.5.sp,
            color = pal.textSecondary,
            lineHeight = 18.sp
        )
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GitCommitSheet(
    store: CoveStore,
    thread: AgentThread,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    var message by remember(thread.id) { mutableStateOf<String>("") }
    var submitting by remember { mutableStateOf(false) }
    var errorMsg by remember { mutableStateOf<String?>(null) }

    ModalBottomSheet(
        onDismissRequest = { if (!submitting) onDismiss() },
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
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("git.commitTitle"), fontSize = 17.sp, fontWeight = FontWeight.Bold, color = pal.text)
            Text(
                text = "${thread.repoName} · ${thread.branch}",
                fontSize = 11.5.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
            OutlinedTextField(
                value = message,
                onValueChange = {
                    message = it
                    if (errorMsg != null) errorMsg = null
                },
                enabled = !submitting,
                label = { Text(l10n.t("git.commitMessageLabel")) },
                placeholder = { Text(l10n.t("git.commitMessagePlaceholder"), fontSize = 13.sp, color = pal.textMuted) },
                minLines = 2,
                maxLines = 5,
                shape = RoundedCornerShape(13.dp),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedContainerColor = pal.background,
                    unfocusedContainerColor = pal.background,
                    focusedBorderColor = pal.borderStrong,
                    unfocusedBorderColor = pal.border,
                    focusedTextColor = pal.text,
                    unfocusedTextColor = pal.text
                ),
                modifier = Modifier.fillMaxWidth()
            )
            errorMsg?.let { err ->
                Text(err, fontSize = 12.sp, color = pal.danger)
            }
            CovePrimaryButton(
                text = if (submitting) l10n.t("git.committing") else l10n.t("git.commitSubmit"),
                icon = Icons.Rounded.Commit,
                enabled = !submitting && message.trim().isNotEmpty(),
                minHeight = 46.dp,
                modifier = Modifier.fillMaxWidth()
            ) {
                submitting = true
                errorMsg = null
                scope.launch {
                    val result = store.commitThreadChanges(thread.id, message)
                    submitting = false
                    result.onSuccess { res ->
                        if (res.ok) {
                            onDismiss()
                        } else {
                            errorMsg = res.output.ifBlank { l10n.t("git.commitFailed") }
                        }
                    }.onFailure { err ->
                        errorMsg = formatRemoteError(err, l10n)
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun GitCreatePRSheet(
    store: CoveStore,
    thread: AgentThread,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    var title by remember(thread.id) { mutableStateOf<String>(thread.title) }
    var body by remember(thread.id) { mutableStateOf<String>("") }
    var submitting by remember { mutableStateOf(false) }
    var errorMsg by remember { mutableStateOf<String?>(null) }

    ModalBottomSheet(
        onDismissRequest = { if (!submitting) onDismiss() },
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
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("git.createPRTitle"), fontSize = 17.sp, fontWeight = FontWeight.Bold, color = pal.text)
            Text(
                text = "${thread.branch} → ${thread.baseBranch}",
                fontSize = 11.5.sp,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
            OutlinedTextField(
                value = title,
                onValueChange = {
                    title = it
                    if (errorMsg != null) errorMsg = null
                },
                enabled = !submitting,
                singleLine = true,
                label = { Text(l10n.t("git.prTitleLabel")) },
                placeholder = { Text(l10n.t("git.prTitlePlaceholder"), fontSize = 13.sp, color = pal.textMuted) },
                shape = RoundedCornerShape(13.dp),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedContainerColor = pal.background,
                    unfocusedContainerColor = pal.background,
                    focusedBorderColor = pal.borderStrong,
                    unfocusedBorderColor = pal.border,
                    focusedTextColor = pal.text,
                    unfocusedTextColor = pal.text
                ),
                modifier = Modifier.fillMaxWidth()
            )
            OutlinedTextField(
                value = body,
                onValueChange = { body = it },
                enabled = !submitting,
                label = { Text(l10n.t("git.prBodyLabel")) },
                placeholder = { Text(l10n.t("git.prBodyPlaceholder"), fontSize = 13.sp, color = pal.textMuted) },
                minLines = 3,
                maxLines = 6,
                shape = RoundedCornerShape(13.dp),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedContainerColor = pal.background,
                    unfocusedContainerColor = pal.background,
                    focusedBorderColor = pal.borderStrong,
                    unfocusedBorderColor = pal.border,
                    focusedTextColor = pal.text,
                    unfocusedTextColor = pal.text
                ),
                modifier = Modifier.fillMaxWidth()
            )
            errorMsg?.let { err ->
                Text(err, fontSize = 12.sp, color = pal.danger)
            }
            CovePrimaryButton(
                text = if (submitting) l10n.t("git.creatingPR") else l10n.t("git.createPRSubmit"),
                icon = Icons.Rounded.MergeType,
                enabled = !submitting && title.trim().isNotEmpty(),
                minHeight = 46.dp,
                modifier = Modifier.fillMaxWidth()
            ) {
                submitting = true
                errorMsg = null
                scope.launch {
                    val result = store.createThreadPR(thread.id, title, body)
                    submitting = false
                    result.onSuccess {
                        onDismiss()
                    }.onFailure { err ->
                        errorMsg = formatRemoteError(err, l10n)
                    }
                }
            }
        }
    }
}
