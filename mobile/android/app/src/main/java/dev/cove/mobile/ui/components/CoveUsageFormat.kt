package dev.cove.mobile.ui.components

import dev.cove.mobile.i18n.CoveL10n
import dev.cove.mobile.model.MessageUsage
import dev.cove.mobile.model.SlashCommand
import java.util.Locale

fun formatCompactTokens(n: Int): String = when {
    n >= 1_000_000 -> String.format(Locale.US, "%.1fM", n / 1_000_000.0)
    n >= 1_000 -> String.format(Locale.US, "%.1fk", n / 1_000.0)
    else -> "$n"
}

fun formatUsageSummary(usage: MessageUsage?, l10n: CoveL10n): String {
    if (usage == null || (usage.totalTokens <= 0 && usage.costUsd <= 0.0 && usage.contextWindow <= 0)) return ""
    val parts = mutableListOf<String>()
    if (usage.totalTokens > 0) {
        parts += l10n.tf("chat.tokensUsed", mapOf("count" to formatCompactTokens(usage.totalTokens)))
    }
    if (usage.thinkingTokens > 0) {
        parts += l10n.tf("chat.thinkingTokensUsed", mapOf("count" to usage.thinkingTokens.toString()))
    }
    if (usage.contextWindow > 0 && usage.contextUsed > 0) {
        val pct = minOf(100, usage.contextUsed * 100 / usage.contextWindow)
        parts += "${formatCompactTokens(usage.contextUsed)}/${formatCompactTokens(usage.contextWindow)} ($pct%)"
    }
    val cost = usage.costUsd
    if (cost >= 0.005) {
        parts += String.format(Locale.US, "\$%.2f", cost)
    } else if (cost > 0) {
        parts += String.format(Locale.US, "\$%.4f", cost)
    }
    return parts.joinToString(" · ")
}

fun formatContextUsage(context: Pair<Int, Int>?, l10n: CoveL10n): String {
    val (used, window) = context ?: return ""
    if (used <= 0 || window <= 0) return ""
    val pct = minOf(100, used * 100 / window)
    return l10n.tf(
        "chat.contextUsage",
        mapOf(
            "used" to formatCompactTokens(used),
            "window" to formatCompactTokens(window),
            "percent" to pct.toString()
        )
    )
}

fun slashCommandDescription(cmd: SlashCommand, l10n: CoveL10n): String = when (cmd.builtin) {
    "goal" -> if (cmd.name == "missions" || cmd.name == "mission" || cmd.name == "enter-mission") {
        l10n.t("goal.missions")
    } else {
        l10n.t("goal.description")
    }
    "compact" -> l10n.t("chat.slashCompactDesc")
    "review" -> l10n.t("chat.slashReviewDesc")
    else -> cmd.description
}
