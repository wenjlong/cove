package dev.cove.mobile.ui.sheets

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.*
import dev.cove.mobile.store.*
import dev.cove.mobile.ui.components.*
import dev.cove.mobile.ui.screens.BotLaneChip
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.launch

/** Monochrome Switch colors aligned with DESIGN.md (zero Material3 purple accents). */
@Composable
internal fun coveSwitchColors(): SwitchColors {
    val pal = LocalCovePalette.current
    return SwitchDefaults.colors(
        checkedThumbColor = pal.primaryText,
        checkedTrackColor = pal.primaryBg,
        uncheckedThumbColor = pal.surface,
        uncheckedTrackColor = pal.borderStrong,
        uncheckedBorderColor = Color.Transparent
    )
}

/** Monochrome single-line or multi-line input surface matching Cove DESIGN.md. */
@Composable
internal fun CoveTextField(
    value: String,
    onValueChange: (String) -> Unit,
    modifier: Modifier = Modifier,
    label: String? = null,
    placeholder: String = "",
    singleLine: Boolean = true,
    minHeight: Dp = 44.dp,
    monospace: Boolean = false,
    isSecret: Boolean = false
) {
    val pal = LocalCovePalette.current
    val shape = RoundedCornerShape(11.dp)
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(5.dp)) {
        if (!label.isNullOrEmpty()) {
            Text(label, fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = minHeight)
                .clip(shape)
                .background(if (monospace && !singleLine) pal.codeBg else pal.surface)
                .border(1.dp, pal.border, shape)
                .padding(horizontal = 12.dp, vertical = 11.dp),
            contentAlignment = if (singleLine) Alignment.CenterStart else Alignment.TopStart
        ) {
            if (value.isEmpty() && placeholder.isNotEmpty()) {
                Text(
                    text = placeholder,
                    fontSize = if (monospace) 13.sp else 14.sp,
                    fontFamily = if (monospace) FontFamily.Monospace else FontFamily.Default,
                    color = pal.textMuted
                )
            }
            BasicTextField(
                value = value,
                onValueChange = onValueChange,
                singleLine = singleLine,
                visualTransformation = if (isSecret && singleLine) PasswordVisualTransformation() else VisualTransformation.None,
                textStyle = TextStyle(
                    fontSize = if (monospace) 13.sp else 14.sp,
                    fontFamily = if (monospace) FontFamily.Monospace else FontFamily.Default,
                    color = pal.text
                ),
                cursorBrush = SolidColor(pal.text),
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

/** Monochrome secondary button matching Cove DESIGN.md. */
@Composable
internal fun CoveSecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    textColor: Color? = null,
    height: Dp = 38.dp
) {
    val pal = LocalCovePalette.current
    val shape = RoundedCornerShape(10.dp)
    Box(
        modifier = modifier
            .height(height)
            .clip(shape)
            .background(pal.surface)
            .border(1.dp, pal.border, shape)
            .clickable(onClick = onClick)
            .padding(horizontal = 12.dp),
        contentAlignment = Alignment.Center
    ) {
        Text(
            text = text,
            fontSize = 12.5.sp,
            fontWeight = FontWeight.SemiBold,
            color = textColor ?: pal.text,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
    }
}

private val SheetTopShape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun QuickCreateActionSheet(
    store: CoveStore,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .padding(horizontal = 18.dp)
                .padding(bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Text(l10n.t("bots.quickCreateTitle"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            QuickActionTile(Icons.Rounded.SmartToy, l10n.t("bots.newBot"), l10n.t("bots.newBotDesc")) {
                onDismiss()
                store.setShowCreateBotSheet(true)
            }
            QuickActionTile(Icons.Rounded.Groups, l10n.t("bots.newGroup"), l10n.t("bots.newGroupDesc")) {
                onDismiss()
                store.setShowCreateGroupSheet(true)
            }
            QuickActionTile(Icons.Rounded.AddComment, l10n.t("tab.quickTask"), l10n.t("bots.quickTaskDesc")) {
                onDismiss()
                store.setShowNewTaskSheet(true)
            }
        }
    }
}

@Composable
private fun QuickActionTile(icon: ImageVector, title: String, subtitle: String, onClick: () -> Unit) {
    val pal = LocalCovePalette.current
    val shape = RoundedCornerShape(15.dp)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(pal.stage)
            .border(1.dp, pal.border, shape)
            .clickable(onClick = onClick)
            .padding(13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp)
    ) {
        Box(
            modifier = Modifier.size(40.dp).clip(RoundedCornerShape(11.dp)).background(pal.surfaceMuted),
            contentAlignment = Alignment.Center
        ) {
            Icon(icon, null, tint = pal.text, modifier = Modifier.size(20.dp))
        }
        Column(modifier = Modifier.weight(1f)) {
            Text(title, fontSize = 14.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            Text(subtitle, fontSize = 12.sp, color = pal.textMuted)
        }
        Icon(Icons.Rounded.ChevronRight, null, tint = pal.textMuted, modifier = Modifier.size(18.dp))
    }
}

@OptIn(ExperimentalMaterial3Api::class, ExperimentalLayoutApi::class)
@Composable
fun CreateBotSheet(
    store: CoveStore,
    state: CoveUiState,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    val providers = remember(state.enabledAgents) {
        state.enabledAgents.map { it.provider }.ifEmpty {
            listOf(AgentProvider.CLAUDE, AgentProvider.CODEX, AgentProvider.ANTIGRAVITY)
        }
    }

    var selectedTemplate by remember { mutableStateOf("custom") }
    var mascotId by remember { mutableStateOf("otter") }
    var bgHex by remember { mutableStateOf("#FEF3C7") }
    var name by remember { mutableStateOf("") }
    var purpose by remember { mutableStateOf("") }
    var provider by remember { mutableStateOf(providers.first()) }
    var selectedRepos by remember { mutableStateOf(state.availableBotRepos.take(1).toSet()) }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp)
        ) {
            Text(l10n.t("bots.newBot"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)

            // Templates 2x2
            Text(l10n.t("bots.templatesLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            BotTemplatePreset.all.chunked(2).forEach { pair ->
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    pair.forEach { tpl ->
                        val selected = selectedTemplate == tpl.id
                        val shape = RoundedCornerShape(13.dp)
                        Row(
                            modifier = Modifier
                                .weight(1f)
                                .clip(shape)
                                .background(if (selected) pal.surfaceMuted else pal.stage)
                                .border(1.dp, if (selected) pal.text else pal.border, shape)
                                .clickable {
                                    selectedTemplate = tpl.id
                                    mascotId = tpl.avatar
                                    bgHex = tpl.bgHex
                                    if (tpl.id != "custom") {
                                        name = l10n.t(tpl.titleKey)
                                        purpose = l10n.t(tpl.purposeKey)
                                    }
                                }
                                .padding(10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            BotMascotAvatar(BotAvatarSpec.encodeMascot(tpl.avatar, tpl.bgHex), size = 30.dp)
                            Column(modifier = Modifier.weight(1f)) {
                                Text(l10n.t(tpl.titleKey), fontSize = 12.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Text(l10n.t(tpl.purposeKey), fontSize = 10.5.sp, color = pal.textMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            }
                        }
                    }
                }
            }

            // Avatar & Swatches
            BotAvatarPicker(
                mascotId = mascotId,
                bgHex = bgHex,
                onMascotChange = { mascotId = it },
                onBgHexChange = { bgHex = it }
            )

            CoveTextField(
                value = name,
                onValueChange = { name = it },
                label = l10n.t("bots.nameLabel"),
                placeholder = l10n.t("bots.namePlaceholder")
            )
            CoveTextField(
                value = purpose,
                onValueChange = { purpose = it },
                label = l10n.t("bots.purposeLabel"),
                placeholder = l10n.t("bots.purposePlaceholder")
            )

            // Horizontal pill selector avoids squeezing long provider names into a 4-way segmented bar.
            Text(l10n.t("bots.providerLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                providers.forEach { choice ->
                    BotLaneChip(choice.displayName, provider == choice) { provider = choice }
                }
            }

            if (state.availableBotRepos.isNotEmpty()) {
                Text(l10n.t("bots.allowedReposTitle"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    state.availableBotRepos.forEach { repo ->
                        val on = repo in selectedRepos
                        BotLaneChip("${if (on) "✓" else "+"} $repo", on) {
                            selectedRepos = if (on) selectedRepos - repo else selectedRepos + repo
                        }
                    }
                }
            }

            CovePrimaryButton(
                text = l10n.t("bots.createSubmit"),
                enabled = name.isNotBlank(),
                onClick = {
                    val draft = BotCreateDraft(
                        name = name,
                        purpose = purpose,
                        avatar = BotAvatarSpec.encodeMascot(mascotId, bgHex),
                        templateId = if (selectedTemplate == "custom") "" else selectedTemplate,
                        provider = provider,
                        allowedRepos = selectedRepos.toList()
                    )
                    scope.launch { store.createBot(draft) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun CreateBotGroupSheet(
    store: CoveStore,
    state: CoveUiState,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    var name by remember { mutableStateOf("") }
    var selectedIds by remember { mutableStateOf(state.bots.take(2).map { it.id }) }
    var coordinatorMode by remember { mutableStateOf(false) }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("bots.newGroup"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            CoveTextField(
                value = name,
                onValueChange = { name = it },
                label = l10n.t("bots.groupNameLabel"),
                placeholder = l10n.t("bots.groupNamePlaceholder")
            )

            Text(l10n.t("bots.selectMembersLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            val cardShape = RoundedCornerShape(15.dp)
            Column(
                modifier = Modifier.fillMaxWidth().clip(cardShape).background(pal.stage).border(1.dp, pal.border, cardShape)
            ) {
                state.bots.forEachIndexed { idx, bot ->
                    val on = bot.id in selectedIds
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { selectedIds = if (on) selectedIds - bot.id else selectedIds + bot.id }
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp)
                    ) {
                        BotMascotAvatar(bot.avatar, size = 32.dp)
                        Column(Modifier.weight(1f)) {
                            Text(bot.name, fontSize = 13.5.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                            Text(bot.purpose, fontSize = 11.5.sp, color = pal.textMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        }
                        Icon(
                            if (on) Icons.Rounded.CheckCircle else Icons.Rounded.RadioButtonUnchecked,
                            null,
                            tint = if (on) pal.primaryBg else pal.borderStrong
                        )
                    }
                    if (idx < state.bots.lastIndex) {
                        HorizontalDivider(Modifier.padding(horizontal = 12.dp), thickness = 1.dp, color = pal.borderSubtle)
                    }
                }
            }

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(pal.stage)
                    .border(1.dp, pal.border, RoundedCornerShape(14.dp))
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(l10n.t("bots.groupCoordinatorToggle"), fontSize = 13.5.sp, color = pal.text, modifier = Modifier.weight(1f))
                Switch(checked = coordinatorMode, onCheckedChange = { coordinatorMode = it }, colors = coveSwitchColors())
            }

            CovePrimaryButton(
                text = l10n.t("bots.createGroupSubmit"),
                enabled = name.isNotBlank() && selectedIds.size >= 2,
                onClick = {
                    val mode = if (coordinatorMode) (selectedIds.firstOrNull() ?: "mention") else "mention"
                    scope.launch { store.createBotGroup(name, selectedIds, mode) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun DispatchWorkerSheet(
    store: CoveStore,
    state: CoveUiState,
    bot: BotModel,
    chatId: String,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val repos = bot.allowedRepos.ifEmpty { state.availableBotRepos }
    var selectedRepo by remember { mutableStateOf(repos.firstOrNull().orEmpty()) }
    var prompt by remember { mutableStateOf("") }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("bots.dispatchWorkerTitle"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            if (repos.isNotEmpty()) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), modifier = Modifier.horizontalScroll(rememberScrollState())) {
                    repos.forEach { repo ->
                        BotLaneChip(repo, selectedRepo == repo) { selectedRepo = repo }
                    }
                }
            }
            CoveTextField(
                value = prompt,
                onValueChange = { prompt = it },
                placeholder = l10n.t("bots.workerComposerPlaceholder"),
                singleLine = false,
                minHeight = 104.dp
            )
            CovePrimaryButton(
                text = l10n.t("bots.dispatchWorkerSubmit"),
                enabled = prompt.isNotBlank(),
                onClick = {
                    val p = prompt
                    val r = selectedRepo
                    onDismiss()
                    scope.launch { store.dispatchBotWorker(bot.id, chatId, r, p) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun NewBotGoalSheet(store: CoveStore, bot: BotModel, onDismiss: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    var objective by remember { mutableStateOf("") }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("bots.newGoal"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            CoveTextField(
                value = objective,
                onValueChange = { objective = it },
                placeholder = l10n.t("bots.goalPlaceholder"),
                singleLine = false,
                minHeight = 104.dp
            )
            CovePrimaryButton(
                text = l10n.t("bots.addGoalSubmit"),
                enabled = objective.isNotBlank(),
                onClick = {
                    val obj = objective
                    onDismiss()
                    scope.launch {
                        store.changeBotGoal(bot.id, BotGoalChange(action = "create", objective = obj), l10n.t("bots.toastGoalCreated"))
                    }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AddBotMemorySheet(store: CoveStore, bot: BotModel, onDismiss: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    var fact by remember { mutableStateOf("") }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("bots.addMemory"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            CoveTextField(
                value = fact,
                onValueChange = { fact = it },
                placeholder = l10n.t("bots.memoryPlaceholder"),
                singleLine = false,
                minHeight = 104.dp
            )
            CovePrimaryButton(
                text = l10n.t("bots.addMemorySubmit"),
                enabled = fact.isNotBlank(),
                onClick = {
                    val f = fact
                    onDismiss()
                    scope.launch { store.addBotMemory(bot.id, f) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun EditBotMemorySheet(store: CoveStore, bot: BotModel, entry: BotMemoryEntry, onDismiss: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    var fact by remember(entry.id) { mutableStateOf(entry.fact) }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("bots.editMemory"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            CoveTextField(
                value = fact,
                onValueChange = { fact = it },
                placeholder = l10n.t("bots.memoryPlaceholder"),
                singleLine = false,
                minHeight = 104.dp
            )
            CovePrimaryButton(
                text = l10n.t("bots.saveToHost"),
                enabled = fact.isNotBlank(),
                onClick = {
                    val f = fact
                    onDismiss()
                    scope.launch { store.updateBotMemory(bot.id, entry.id, f) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun NewBotAutomationSheet(store: CoveStore, bot: BotModel, onDismiss: () -> Unit) {
    BotAutomationSheet(store = store, bot = bot, existing = null, onDismiss = onDismiss)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BotAutomationSheet(
    store: CoveStore,
    bot: BotModel,
    existing: BotAutomation? = null,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val isEditing = existing != null
    val triggers = remember { listOf("Schedule", "Once", "Event", "Webhook", "GitHub", "Linear") }
    val eventPresets = remember { listOf("github.review_requested", "github.ci_failed", "linear.assigned") }

    var trigger by remember(existing?.id) { mutableStateOf(existing?.trigger?.ifBlank { "Schedule" } ?: "Schedule") }
    var title by remember(existing?.id) { mutableStateOf(existing?.title.orEmpty()) }
    var schedule by remember(existing?.id) { mutableStateOf(existing?.schedule ?: "0 9 * * 1-5") }
    var cronExpr by remember(existing?.id) { mutableStateOf(existing?.cronExpr ?: if (existing == null) "0 9 * * 1-5" else "") }
    var runAt by remember(existing?.id) { mutableStateOf(existing?.runAt.orEmpty()) }
    var eventSource by remember(existing?.id) { mutableStateOf(existing?.eventSource.orEmpty()) }
    var eventFilter by remember(existing?.id) { mutableStateOf(existing?.eventFilter.orEmpty()) }
    var precheck by remember(existing?.id) { mutableStateOf(existing?.precheck.orEmpty()) }
    var prompt by remember(existing?.id) { mutableStateOf(existing?.prompt.orEmpty()) }
    var silentWhenOK by remember(existing?.id) { mutableStateOf(existing?.silentWhenOK ?: true) }

    val isOnce = trigger.equals("Once", ignoreCase = true)
    val isEvent = trigger.equals("Event", ignoreCase = true) ||
        trigger.equals("GitHub", ignoreCase = true) ||
        trigger.equals("Linear", ignoreCase = true)

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(
                l10n.t(if (isEditing) "bots.editAutomation" else "bots.newAutomation"),
                fontSize = 17.sp,
                fontWeight = FontWeight.SemiBold,
                color = pal.text
            )

            Text(l10n.t("bots.autoTriggerLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                triggers.forEach { t ->
                    BotLaneChip(t, trigger.equals(t, ignoreCase = true)) { trigger = t }
                }
            }

            CoveTextField(
                value = title,
                onValueChange = { title = it },
                placeholder = l10n.t("bots.autoTitlePlaceholder")
            )

            if (isOnce) {
                CoveTextField(
                    value = runAt,
                    onValueChange = { runAt = it },
                    placeholder = l10n.t("bots.autoRunAtPlaceholder"),
                    monospace = true
                )
            } else if (isEvent) {
                Text(l10n.t("bots.autoEventSourceLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
                Row(
                    modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    eventPresets.forEach { preset ->
                        BotLaneChip(preset, eventSource == preset) { eventSource = preset }
                    }
                }
                CoveTextField(
                    value = eventSource,
                    onValueChange = { eventSource = it },
                    placeholder = l10n.t("bots.autoEventSourcePlaceholder"),
                    monospace = true
                )
                CoveTextField(
                    value = eventFilter,
                    onValueChange = { eventFilter = it },
                    placeholder = l10n.t("bots.autoEventFilterPlaceholder"),
                    monospace = true
                )
            } else if (trigger.equals("Schedule", ignoreCase = true)) {
                CoveTextField(
                    value = schedule,
                    onValueChange = {
                        if (cronExpr == schedule) cronExpr = it
                        schedule = it
                    },
                    placeholder = l10n.t("bots.autoSchedulePlaceholder"),
                    monospace = true
                )
                CoveTextField(
                    value = cronExpr,
                    onValueChange = { cronExpr = it },
                    placeholder = l10n.t("bots.autoCronPlaceholder"),
                    monospace = true
                )
            } else {
                CoveTextField(
                    value = schedule,
                    onValueChange = { schedule = it },
                    placeholder = l10n.t("bots.autoSchedulePlaceholder"),
                    monospace = true
                )
            }

            CoveTextField(
                value = precheck,
                onValueChange = { precheck = it },
                placeholder = l10n.t("bots.autoPrecheckPlaceholder"),
                monospace = true
            )

            CoveTextField(
                value = prompt,
                onValueChange = { prompt = it },
                placeholder = l10n.t("bots.autoPromptPlaceholder"),
                singleLine = false,
                minHeight = 90.dp
            )

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(pal.stage)
                    .border(1.dp, pal.border, RoundedCornerShape(12.dp))
                    .padding(horizontal = 12.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(l10n.t("bots.silentWhenOKTitle"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
                    Text(l10n.t("bots.silentWhenOKDesc"), fontSize = 11.5.sp, color = pal.textMuted)
                }
                Switch(checked = silentWhenOK, onCheckedChange = { silentWhenOK = it }, colors = coveSwitchColors())
            }

            CovePrimaryButton(
                text = l10n.t(if (isEditing) "bots.autoSaveSubmit" else "bots.createSubmit"),
                enabled = title.isNotBlank() && (prompt.isNotBlank() || isEditing),
                onClick = {
                    val draft = BotAutomationDraft(
                        title = title,
                        prompt = prompt,
                        trigger = trigger,
                        schedule = schedule.trim(),
                        cronExpr = if (trigger.equals("Schedule", ignoreCase = true)) cronExpr.trim() else "",
                        precheck = precheck.trim(),
                        silentWhenOK = silentWhenOK,
                        once = isOnce,
                        runAt = if (isOnce) runAt.trim() else "",
                        eventSource = if (isEvent) eventSource.trim() else "",
                        eventFilter = if (isEvent) eventFilter.trim() else ""
                    )
                    onDismiss()
                    scope.launch {
                        if (existing != null) {
                            store.updateBotAutomation(bot.id, existing.id, draft)
                        } else {
                            store.addBotAutomation(bot.id, draft)
                        }
                    }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun BotAvatarPicker(
    mascotId: String,
    bgHex: String,
    onMascotChange: (String) -> Unit,
    onBgHexChange: (String) -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Text(l10n.t("bots.avatarLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            BotMascotAvatar(BotAvatarSpec.encodeMascot(mascotId, bgHex), size = 50.dp)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(7.dp), verticalArrangement = Arrangement.spacedBy(7.dp)) {
                BotAvatarSpec.swatches.forEach { hex ->
                    val selected = bgHex.equals(hex, ignoreCase = true)
                    Box(
                        modifier = Modifier
                            .size(24.dp)
                            .clip(CircleShape)
                            .background(parseHexColor(hex))
                            .border(if (selected) 2.5.dp else 1.dp, if (selected) pal.text else pal.borderStrong, CircleShape)
                            .clickable { onBgHexChange(hex) }
                    )
                }
            }
        }
        BotAvatarSpec.mascotIds.chunked(6).forEach { rowIds ->
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                rowIds.forEach { mId ->
                    val selected = mascotId == mId
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(13.dp))
                            .border(if (selected) 2.dp else 0.dp, if (selected) pal.text else Color.Transparent, RoundedCornerShape(13.dp))
                            .clickable { onMascotChange(mId) }
                            .padding(3.dp)
                    ) {
                        BotMascotAvatar(BotAvatarSpec.encodeMascot(mId, bgHex), size = 40.dp)
                    }
                }
            }
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun EditBotProfileSheet(
    store: CoveStore,
    state: CoveUiState,
    bot: BotModel,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()

    val parsed = remember(bot.avatar) { BotAvatarSpec.parse(bot.avatar) }
    val providers = remember(state.enabledAgents, bot.providerEnum) {
        val list = state.enabledAgents.map { it.provider }.ifEmpty {
            listOf(AgentProvider.CLAUDE, AgentProvider.CODEX, AgentProvider.ANTIGRAVITY)
        }
        if (bot.providerEnum in list) list else listOf(bot.providerEnum) + list
    }

    var mascotId by remember(bot.id) { mutableStateOf(parsed.mascotId) }
    var bgHex by remember(bot.id) { mutableStateOf(parsed.bgHex) }
    var provider by remember(bot.id) { mutableStateOf(bot.providerEnum) }
    var model by remember(bot.id) { mutableStateOf(bot.model) }

    val availableModels = state.modelsFor(provider)
    val encodedAvatar = BotAvatarSpec.encodeMascot(mascotId, bgHex)
    val isDirty = encodedAvatar != bot.avatar || provider.apiId != bot.provider || model.trim() != bot.model

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp)
        ) {
            Text(l10n.t("bots.editProfileTitle"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)

            BotAvatarPicker(
                mascotId = mascotId,
                bgHex = bgHex,
                onMascotChange = { mascotId = it },
                onBgHexChange = { bgHex = it }
            )

            Text(l10n.t("bots.providerLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                providers.forEach { choice ->
                    BotLaneChip(choice.displayName, provider == choice) {
                        if (provider != choice) {
                            provider = choice
                            model = ""
                        }
                    }
                }
            }

            Text(l10n.t("bots.modelLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            if (availableModels.isNotEmpty()) {
                Row(
                    modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    availableModels.forEach { opt ->
                        val label = if (opt.id.isEmpty()) l10n.t("model.default") else opt.label.ifBlank { opt.id }
                        BotLaneChip(label, model == opt.id) { model = opt.id }
                    }
                }
            }
            CoveTextField(
                value = model,
                onValueChange = { model = it },
                placeholder = l10n.t("bots.modelCustomPlaceholder"),
                monospace = true
            )

            CovePrimaryButton(
                text = l10n.t("bots.saveToHost"),
                enabled = isDirty,
                onClick = {
                    val patch = BotPatchDraft(
                        provider = provider.apiId,
                        model = model.trim(),
                        avatar = encodedAvatar
                    )
                    onDismiss()
                    scope.launch { store.patchBot(bot.id, patch, l10n.t("bots.toastSaved")) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ConfigureBotConnectorSheet(
    store: CoveStore,
    state: CoveUiState,
    bot: BotModel,
    existing: BotConnector? = null,
    onDismiss: () -> Unit
) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    val isEditing = existing != null

    var kind by remember(existing?.id) { mutableStateOf(existing?.kind?.ifBlank { "feishu" } ?: "feishu") }
    var enabled by remember(existing?.id) { mutableStateOf(existing?.enabled ?: true) }
    var target by remember(existing?.id) { mutableStateOf(existing?.target.orEmpty()) }
    var workspace by remember(existing?.id) { mutableStateOf(existing?.workspace.orEmpty()) }
    var secret by remember(existing?.id) { mutableStateOf("") }
    var settingsRows by remember(existing?.id) {
        mutableStateOf<List<Pair<String, String>>>(
            existing?.settings?.entries?.map { it.key to it.value }.orEmpty()
        )
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(
                l10n.t(if (isEditing) "bots.editConnector" else "bots.addConnector"),
                fontSize = 17.sp,
                fontWeight = FontWeight.SemiBold,
                color = pal.text
            )

            if (state.isConnectedOverPlainHttp) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(pal.warningBg)
                        .border(1.dp, pal.warning.copy(alpha = 0.28f), RoundedCornerShape(11.dp))
                        .padding(horizontal = 11.dp, vertical = 9.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Icon(
                        imageVector = Icons.Rounded.LockOpen,
                        contentDescription = null,
                        tint = pal.warning,
                        modifier = Modifier.size(16.dp)
                    )
                    Text(
                        text = l10n.t("security.plainHttpWarning"),
                        fontSize = 11.5.sp,
                        color = pal.textSecondary,
                        lineHeight = 16.sp
                    )
                }
            }

            Text(l10n.t("bots.connectorKindLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted)
            if (isEditing) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(pal.stage)
                        .border(1.dp, pal.borderSubtle, RoundedCornerShape(11.dp))
                        .padding(horizontal = 12.dp, vertical = 9.dp)
                ) {
                    BotConnectorIcon(kind = kind, size = 26.dp)
                    Text(
                        text = BotConnector(kind = kind, enabled = enabled, settings = existing?.settings.orEmpty()).displayName,
                        fontSize = 13.5.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = pal.text
                    )
                    val instId = existing?.instanceId.orEmpty()
                    if (instId.isNotEmpty()) {
                        Text(
                            text = instId,
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            color = pal.textMuted
                        )
                    }
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                ) {
                    BotConnector.knownKinds.forEach { k ->
                        val display = BotConnector(kind = k, enabled = true).displayName
                        BotLaneChip(display, kind == k) { kind = k }
                    }
                }
            }

            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(pal.stage)
                    .border(1.dp, pal.border, RoundedCornerShape(12.dp))
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text(l10n.t("bots.connectorEnabledLabel"), fontSize = 13.sp, fontWeight = FontWeight.SemiBold, color = pal.text, modifier = Modifier.weight(1f))
                Switch(checked = enabled, onCheckedChange = { enabled = it }, colors = coveSwitchColors())
            }

            CoveTextField(
                value = target,
                onValueChange = { target = it },
                label = l10n.t("bots.connectorTargetLabel"),
                placeholder = l10n.t("bots.connectorTargetPlaceholder"),
                monospace = true
            )

            CoveTextField(
                value = workspace,
                onValueChange = { workspace = it },
                label = l10n.t("bots.connectorWorkspaceLabel"),
                placeholder = l10n.t("bots.connectorWorkspacePlaceholder"),
                monospace = true
            )

            CoveTextField(
                value = secret,
                onValueChange = { secret = it },
                label = l10n.t("bots.connectorSecretLabel"),
                placeholder = if (isEditing) l10n.t("bots.connectorSecretKeepHint") else l10n.t("bots.connectorSecretPlaceholder"),
                monospace = true,
                isSecret = true
            )

            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(l10n.t("bots.connectorSettingsLabel"), fontSize = 11.5.sp, fontWeight = FontWeight.SemiBold, color = pal.textMuted, modifier = Modifier.weight(1f))
                Text(
                    text = "+ ${l10n.t("bots.connectorSettingAdd")}",
                    fontSize = 11.5.sp,
                    fontWeight = FontWeight.Medium,
                    color = pal.textSecondary,
                    modifier = Modifier.clickable { settingsRows = settingsRows + ("" to "") }
                )
            }
            settingsRows.forEachIndexed { idx, (k, v) ->
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    CoveTextField(
                        value = k,
                        onValueChange = { nk -> settingsRows = settingsRows.mapIndexed { i, p -> if (i == idx) nk to p.second else p } },
                        placeholder = l10n.t("bots.connectorSettingKeyPlaceholder"),
                        monospace = true,
                        modifier = Modifier.weight(0.42f)
                    )
                    CoveTextField(
                        value = v,
                        onValueChange = { nv -> settingsRows = settingsRows.mapIndexed { i, p -> if (i == idx) p.first to nv else p } },
                        placeholder = l10n.t("bots.connectorSettingValuePlaceholder"),
                        monospace = true,
                        modifier = Modifier.weight(0.58f)
                    )
                    Icon(
                        Icons.Rounded.Close,
                        contentDescription = l10n.t("inbox.delete"),
                        tint = pal.textMuted,
                        modifier = Modifier
                            .size(20.dp)
                            .clickable { settingsRows = settingsRows.filterIndexed { i, _ -> i != idx } }
                    )
                }
            }

            CovePrimaryButton(
                text = l10n.t("bots.connectorSaveSubmit"),
                enabled = kind.isNotBlank(),
                onClick = {
                    val cleanSettings = settingsRows
                        .filter { it.first.isNotBlank() }
                        .associate { it.first.trim() to it.second.trim() }
                    val connector = BotConnector(
                        kind = kind.trim().lowercase(),
                        enabled = enabled,
                        target = target.trim(),
                        workspace = workspace.trim(),
                        hookId = existing?.hookId.orEmpty(),
                        secretRef = existing?.secretRef.orEmpty(),
                        settings = cleanSettings,
                        instanceId = existing?.instanceId.orEmpty()
                    )
                    val sec = secret
                    onDismiss()
                    scope.launch { store.configureBotConnector(bot.id, connector, sec) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun AddBotAllowedUserSheet(store: CoveStore, bot: BotModel, onDismiss: () -> Unit) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val scope = rememberCoroutineScope()
    var name by remember { mutableStateOf("") }
    var userId by remember { mutableStateOf("") }
    var channel by remember { mutableStateOf("") }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        containerColor = pal.surface,
        contentColor = pal.text,
        shape = SheetTopShape
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .navigationBarsPadding()
                .imePadding()
                .padding(horizontal = 18.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            Text(l10n.t("bots.addCallerTitle"), fontSize = 17.sp, fontWeight = FontWeight.SemiBold, color = pal.text)
            CoveTextField(value = name, onValueChange = { name = it }, placeholder = l10n.t("bots.callerNamePlaceholder"))
            CoveTextField(value = userId, onValueChange = { userId = it }, placeholder = l10n.t("bots.callerIDPlaceholder"), monospace = true)
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                listOf("", "telegram", "feishu", "slack", "discord").forEach { ch ->
                    val label = if (ch.isEmpty()) l10n.t("bots.allChannels") else ch.replaceFirstChar { it.uppercase() }
                    BotLaneChip(label, channel == ch) { channel = ch }
                }
            }
            CovePrimaryButton(
                text = l10n.t("bots.addCallerSubmit"),
                enabled = name.isNotBlank() || userId.isNotBlank(),
                onClick = {
                    val n = name
                    val uid = userId
                    val ch = channel
                    onDismiss()
                    scope.launch { store.addBotAllowedUser(bot.id, n, uid, ch) }
                },
                modifier = Modifier.fillMaxWidth()
            )
        }
    }
}
