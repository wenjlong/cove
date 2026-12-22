package dev.cove.mobile.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.CheckBox
import androidx.compose.material.icons.rounded.CheckBoxOutlineBlank
import androidx.compose.material.icons.rounded.ContentCopy
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.cove.mobile.model.ChatImage
import dev.cove.mobile.ui.theme.CovePalette
import dev.cove.mobile.ui.theme.LocalCoveL10n
import dev.cove.mobile.ui.theme.LocalCovePalette
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

// MARK: - Block AST

sealed class CoveMarkdownBlock {
    data class Heading(val level: Int, val text: String) : CoveMarkdownBlock()
    data class Image(val image: ChatImage) : CoveMarkdownBlock()
    data class Paragraph(val text: String) : CoveMarkdownBlock()
    data class CodeBlock(val language: String, val code: String, val isClosed: Boolean) : CoveMarkdownBlock()
    data class Blockquote(val lines: List<String>) : CoveMarkdownBlock()
    data class UnorderedList(val items: List<ListItem>) : CoveMarkdownBlock()
    data class OrderedList(val items: List<OrderedItem>) : CoveMarkdownBlock()
    data class Table(
        val headers: List<String>,
        val alignments: List<TableAlignment>,
        val rows: List<List<String>>
    ) : CoveMarkdownBlock()

    data object ThematicBreak : CoveMarkdownBlock()

    data class ListItem(val indent: Int = 0, val checked: Boolean? = null, val text: String)
    data class OrderedItem(val indent: Int = 0, val number: String, val text: String)
    enum class TableAlignment { LEADING, CENTER, TRAILING }
}

// MARK: - Streaming-Safe Single-Pass Markdown Parser (Pure Kotlin, JVM-testable)

object CoveMarkdownParser {
    fun parse(raw: String, images: List<ChatImage> = emptyList()): List<CoveMarkdownBlock> {
        val lines = raw.replace("\r\n", "\n").replace("\r", "\n").split("\n")
        val blocks = mutableListOf<CoveMarkdownBlock>()
        var i = 0

        while (i < lines.size) {
            val line = lines[i]
            val trimmed = line.trim()
            if (trimmed.isEmpty()) {
                i++
                continue
            }

            // 1. Fenced code block (``` or ~~~)
            val fence = parseFenceStart(trimmed)
            if (fence != null) {
                val codeLines = mutableListOf<String>()
                i++
                var closed = false
                while (i < lines.size) {
                    val cand = lines[i].trim()
                    if (isFenceClose(cand, fence.first, fence.second)) {
                        closed = true
                        i++
                        break
                    }
                    codeLines.add(lines[i])
                    i++
                }
                blocks.add(CoveMarkdownBlock.CodeBlock(fence.third, codeLines.joinToString("\n"), closed))
                continue
            }

            // 2. ATX Heading
            val heading = parseHeading(trimmed)
            if (heading != null) {
                blocks.add(CoveMarkdownBlock.Heading(heading.first, heading.second))
                i++
                continue
            }

            // 3. Thematic break
            if (isThematicBreak(trimmed)) {
                blocks.add(CoveMarkdownBlock.ThematicBreak)
                i++
                continue
            }

            // 4. Pipe table
            if (i + 1 < lines.size && looksLikeTableRow(line)) {
                val aligns = parseTableSeparator(lines[i + 1])
                if (aligns != null) {
                    val headers = splitTableCells(line)
                    i += 2
                    val rows = mutableListOf<List<String>>()
                    while (i < lines.size) {
                        val rLine = lines[i]
                        val rTrim = rLine.trim()
                        if (rTrim.isEmpty() || !looksLikeTableRow(rLine) || isBlockStarter(rTrim)) break
                        rows.add(splitTableCells(rLine))
                        i++
                    }
                    blocks.add(CoveMarkdownBlock.Table(headers, aligns, rows))
                    continue
                }
            }

            // 5. Blockquote
            if (trimmed.startsWith(">")) {
                val qLines = mutableListOf<String>()
                while (i < lines.size) {
                    val qt = lines[i].trim()
                    if (!qt.startsWith(">")) break
                    var body = qt.drop(1)
                    if (body.startsWith(" ")) body = body.drop(1)
                    qLines.add(body)
                    i++
                }
                blocks.add(CoveMarkdownBlock.Blockquote(qLines))
                continue
            }

            // 6. Unordered / Task list
            if (parseUnorderedItem(line) != null) {
                val items = mutableListOf<CoveMarkdownBlock.ListItem>()
                while (i < lines.size) {
                    val item = parseUnorderedItem(lines[i])
                    if (item != null) {
                        items.add(item)
                        i++
                    } else if (lines[i].trim().isEmpty()) {
                        if (i + 1 < lines.size && parseUnorderedItem(lines[i + 1]) != null) i++ else break
                    } else if (items.isNotEmpty() && (lines[i].startsWith("  ") || lines[i].startsWith("\t")) && !isBlockStarter(lines[i].trim())) {
                        val last = items.last()
                        items[items.lastIndex] = last.copy(text = last.text + "\n" + lines[i].trim())
                        i++
                    } else break
                }
                blocks.add(CoveMarkdownBlock.UnorderedList(items))
                continue
            }

            // 7. Ordered list
            if (parseOrderedItem(line) != null) {
                val items = mutableListOf<CoveMarkdownBlock.OrderedItem>()
                while (i < lines.size) {
                    val item = parseOrderedItem(lines[i])
                    if (item != null) {
                        items.add(item)
                        i++
                    } else if (lines[i].trim().isEmpty()) {
                        if (i + 1 < lines.size && parseOrderedItem(lines[i + 1]) != null) i++ else break
                    } else if (items.isNotEmpty() && (lines[i].startsWith("  ") || lines[i].startsWith("\t")) && !isBlockStarter(lines[i].trim())) {
                        val last = items.last()
                        items[items.lastIndex] = last.copy(text = last.text + "\n" + lines[i].trim())
                        i++
                    } else break
                }
                blocks.add(CoveMarkdownBlock.OrderedList(items))
                continue
            }

            // 8. Paragraph
            val para = mutableListOf(line)
            i++
            while (i < lines.size) {
                val next = lines[i]
                val nt = next.trim()
                if (nt.isEmpty() || isBlockStarter(nt) || parseUnorderedItem(next) != null || parseOrderedItem(next) != null) break
                if (i + 1 < lines.size && looksLikeTableRow(next) && parseTableSeparator(lines[i + 1]) != null) break
                para.add(next)
                i++
            }
            blocks.addAll(splitImages(para.joinToString("\n"), images))
        }
        return blocks
    }

    // Match only host-provided image references, skipping literal examples in code spans.
    private val imageStart = Regex("""(`+).*?\1|\\.|!\[""", RegexOption.DOT_MATCHES_ALL)

    private fun splitImages(text: String, images: List<ChatImage>): List<CoveMarkdownBlock> {
        if (images.isEmpty() || "![" !in text) return listOf(CoveMarkdownBlock.Paragraph(text))
        val result = mutableListOf<CoveMarkdownBlock>()
        var cursor = 0
        fun appendText(end: Int) {
            val part = text.substring(cursor, end).trim('\n')
            if (part.isNotEmpty()) result.add(CoveMarkdownBlock.Paragraph(part))
        }
        for (match in imageStart.findAll(text)) {
            val start = match.range.first
            if (start < cursor || match.value != "![") continue
            val image = images.firstOrNull {
                val token = it.markdown
                token != null && token.startsWith("![") && text.startsWith(token, start)
            } ?: continue
            appendText(start)
            result.add(CoveMarkdownBlock.Image(image))
            cursor = start + image.markdown.orEmpty().length
        }
        appendText(text.length)
        return result
    }

    private fun isBlockStarter(trimmed: String): Boolean =
        parseFenceStart(trimmed) != null || parseHeading(trimmed) != null || isThematicBreak(trimmed) || trimmed.startsWith(">")

    private fun parseFenceStart(trimmed: String): Triple<Char, Int, String>? {
        val ch = trimmed.firstOrNull() ?: return null
        if (ch != '`' && ch != '~') return null
        val count = trimmed.takeWhile { it == ch }.length
        if (count < 3) return null
        val rest = trimmed.drop(count).trim()
        if (ch == '`' && rest.contains('`')) return null
        val lang = rest.split(" ").firstOrNull().orEmpty()
        return Triple(ch, count, lang)
    }

    private fun isFenceClose(trimmed: String, ch: Char, minLen: Int): Boolean {
        if (trimmed.firstOrNull() != ch) return false
        val count = trimmed.takeWhile { it == ch }.length
        return count >= minLen && trimmed.drop(count).trim().isEmpty()
    }

    private fun parseHeading(trimmed: String): Pair<Int, String>? {
        val hashes = trimmed.takeWhile { it == '#' }.length
        if (hashes !in 1..6) return null
        val after = trimmed.drop(hashes)
        if (!after.startsWith(" ") && !after.startsWith("\t")) return null
        var title = after.trim()
        while (title.endsWith("#")) {
            val without = title.dropLast(1)
            if (without.endsWith(" ") || without.endsWith("#")) title = without.trim() else break
        }
        return hashes to title
    }

    private fun isThematicBreak(trimmed: String): Boolean {
        val compact = trimmed.replace(" ", "")
        if (compact.length < 3) return false
        val ch = compact.first()
        return (ch == '-' || ch == '*' || ch == '_') && compact.all { it == ch }
    }

    private fun indentLevel(line: String): Int {
        var spaces = 0
        for (c in line) {
            when (c) {
                ' ' -> spaces++
                '\t' -> spaces += 2
                else -> break
            }
        }
        return (spaces / 2).coerceAtMost(3)
    }

    private fun parseUnorderedItem(line: String): CoveMarkdownBlock.ListItem? {
        val indent = indentLevel(line)
        val trimmed = line.dropWhile { it == ' ' || it == '\t' }
        val marker = trimmed.firstOrNull() ?: return null
        if (marker != '-' && marker != '*' && marker != '+') return null
        val after = trimmed.drop(1)
        if (!after.startsWith(" ") && !after.startsWith("\t")) return null
        val content = after.drop(1).trim()
        if (content.isEmpty()) return null
        return when {
            content.startsWith("[ ] ") -> CoveMarkdownBlock.ListItem(indent, false, content.drop(4))
            content.startsWith("[x] ") || content.startsWith("[X] ") -> CoveMarkdownBlock.ListItem(indent, true, content.drop(4))
            else -> CoveMarkdownBlock.ListItem(indent, null, content)
        }
    }

    private fun parseOrderedItem(line: String): CoveMarkdownBlock.OrderedItem? {
        val indent = indentLevel(line)
        val trimmed = line.dropWhile { it == ' ' || it == '\t' }
        val digits = trimmed.takeWhile { it.isDigit() }
        if (digits.isEmpty() || digits.length > 4) return null
        val rest = trimmed.drop(digits.length)
        val delim = rest.firstOrNull() ?: return null
        if (delim != '.' && delim != ')') return null
        val after = rest.drop(1)
        if (!after.startsWith(" ") && !after.startsWith("\t")) return null
        val content = after.drop(1).trim()
        if (content.isEmpty()) return null
        return CoveMarkdownBlock.OrderedItem(indent, digits, content)
    }

    private fun looksLikeTableRow(line: String): Boolean {
        val t = line.trim()
        return t.contains('|') && t.length >= 3
    }

    private fun splitTableCells(line: String): List<String> {
        var s = line.trim()
        if (s.startsWith("|")) s = s.drop(1)
        if (s.endsWith("|")) s = s.dropLast(1)
        return s.split("|").map { it.trim() }
    }

    private fun parseTableSeparator(line: String): List<CoveMarkdownBlock.TableAlignment>? {
        if (!looksLikeTableRow(line)) return null
        val cells = splitTableCells(line)
        if (cells.isEmpty()) return null
        val aligns = mutableListOf<CoveMarkdownBlock.TableAlignment>()
        for (cell in cells) {
            val c = cell.replace(" ", "")
            if (c.length < 2) return null
            val left = c.startsWith(":")
            val right = c.endsWith(":")
            val dashes = c.trim(':')
            if (dashes.isEmpty() || !dashes.all { it == '-' }) return null
            aligns.add(
                when {
                    left && right -> CoveMarkdownBlock.TableAlignment.CENTER
                    right -> CoveMarkdownBlock.TableAlignment.TRAILING
                    else -> CoveMarkdownBlock.TableAlignment.LEADING
                }
            )
        }
        return aligns
    }
}

// MARK: - Multi-Language Syntax Highlighter

object CoveSyntaxHighlighter {
    private val keywordsByLang = mapOf(
        "go" to setOf("package", "import", "func", "return", "defer", "go", "select", "case", "default", "switch", "if", "else", "for", "range", "var", "const", "type", "struct", "interface", "map", "chan", "make", "new", "nil", "true", "false", "error", "string", "int", "bool", "byte"),
        "kotlin" to setOf("package", "import", "class", "data", "sealed", "enum", "object", "interface", "fun", "val", "var", "return", "if", "else", "when", "for", "in", "while", "suspend", "private", "public", "internal", "override", "companion", "null", "true", "false", "this", "try", "catch"),
        "swift" to setOf("import", "public", "private", "struct", "class", "enum", "protocol", "extension", "func", "var", "let", "return", "if", "else", "guard", "switch", "case", "for", "in", "while", "async", "await", "throws", "try", "catch", "nil", "true", "false", "self", "init"),
        "ts" to setOf("import", "export", "from", "const", "let", "var", "function", "return", "async", "await", "if", "else", "for", "of", "in", "switch", "case", "type", "interface", "class", "extends", "new", "null", "undefined", "true", "false", "try", "catch", "throw"),
        "py" to setOf("import", "from", "as", "def", "class", "return", "if", "elif", "else", "for", "in", "while", "with", "try", "except", "finally", "raise", "async", "await", "None", "True", "False", "lambda", "pass", "yield"),
        "sh" to setOf("if", "then", "else", "fi", "for", "do", "done", "while", "case", "esac", "export", "local", "return", "echo", "cd", "git", "go", "curl", "npm", "gradle"),
        "json" to setOf("true", "false", "null")
    )

    private val stringRegex = Regex("\"([^\"\\\\]|\\\\.)*\"|'([^'\\\\]|\\\\.)*'")
    private val numberRegex = Regex("\\b[0-9]+(\\.[0-9]+)?\\b")
    private val wordRegex = Regex("\\b[A-Za-z_][A-Za-z0-9_]*\\b")

    private fun normalize(lang: String): String = when (lang.lowercase()) {
        "go", "golang" -> "go"
        "kt", "kts", "kotlin" -> "kotlin"
        "swift" -> "swift"
        "ts", "tsx", "typescript", "js", "jsx", "javascript" -> "ts"
        "py", "python" -> "py"
        "sh", "bash", "zsh", "shell" -> "sh"
        "json", "jsonc" -> "json"
        else -> "go"
    }

    fun highlight(code: String, language: String, pal: CovePalette): AnnotatedString {
        val norm = normalize(language)
        val lines = code.split("\n")
        return buildAnnotatedString {
            lines.forEachIndexed { idx, line ->
                append(highlightLine(line, norm, pal))
                if (idx < lines.lastIndex) append("\n")
            }
        }
    }

    fun highlightLine(line: String, language: String, pal: CovePalette): AnnotatedString {
        val norm = normalize(language)
        val commentToken = when (norm) {
            "py", "sh" -> "#"
            "json" -> null
            else -> "//"
        }
        val commentIdx = if (commentToken != null) findCommentIndex(line, commentToken) else -1
        val activePart = if (commentIdx >= 0) line.substring(0, commentIdx) else line
        val kws = keywordsByLang[norm].orEmpty()

        return buildAnnotatedString {
            append(line)
            addStyle(SpanStyle(color = pal.text), 0, line.length)
            if (commentIdx >= 0) {
                addStyle(SpanStyle(color = pal.syntaxComment), commentIdx, line.length)
            }
            for (m in wordRegex.findAll(activePart)) {
                if (m.value in kws) {
                    addStyle(SpanStyle(color = pal.syntaxKeyword, fontWeight = FontWeight.Medium), m.range.first, m.range.last + 1)
                }
            }
            for (m in numberRegex.findAll(activePart)) {
                addStyle(SpanStyle(color = pal.syntaxNumber), m.range.first, m.range.last + 1)
            }
            for (m in stringRegex.findAll(activePart)) {
                addStyle(SpanStyle(color = pal.syntaxString), m.range.first, m.range.last + 1)
            }
        }
    }

    private fun findCommentIndex(line: String, token: String): Int {
        var inDouble = false
        var inSingle = false
        var escaped = false
        for (i in line.indices) {
            val c = line[i]
            if (escaped) {
                escaped = false
            } else if (c == '\\') {
                escaped = true
            } else if (c == '"' && !inSingle) {
                inDouble = !inDouble
            } else if (c == '\'' && !inDouble) {
                inSingle = !inSingle
            } else if (!inDouble && !inSingle && line.startsWith(token, i)) {
                return i
            }
        }
        return -1
    }
}

// MARK: - Inline Markdown Builder

private val inlineTokenRegex = Regex(
    """(`[^`\n]+`)|(\*\*[^*\n]+\*\*)|(~~[^~\n]+~~)|(\[([^\]\n]+)\]\(([^)\n]+)\))|(\*[^*\n]+\*)"""
)

fun buildInlineMarkdown(
    text: String,
    pal: CovePalette,
    baseSize: TextUnit,
    baseWeight: FontWeight = FontWeight.Normal,
    baseColor: Color = pal.text,
    onLinkClick: ((String) -> Unit)? = null
): AnnotatedString = buildAnnotatedString {
    var cursor = 0
    for (m in inlineTokenRegex.findAll(text)) {
        if (m.range.first > cursor) {
            append(text.substring(cursor, m.range.first))
        }
        val full = m.value
        when {
            full.startsWith("`") -> {
                val inner = full.drop(1).dropLast(1)
                val start = length
                append(" $inner ")
                addStyle(
                    SpanStyle(
                        fontFamily = FontFamily.Monospace,
                        fontSize = (baseSize.value - 1.5f).coerceAtLeast(11f).sp,
                        fontWeight = FontWeight.Medium,
                        background = pal.codeBg,
                        color = pal.text
                    ),
                    start,
                    length
                )
            }
            full.startsWith("**") -> {
                val inner = full.drop(2).dropLast(2)
                val start = length
                append(inner)
                addStyle(SpanStyle(fontWeight = FontWeight.SemiBold, color = baseColor), start, length)
            }
            full.startsWith("~~") -> {
                val inner = full.drop(2).dropLast(2)
                val start = length
                append(inner)
                addStyle(SpanStyle(textDecoration = TextDecoration.LineThrough, color = pal.textMuted), start, length)
            }
            full.startsWith("[") -> {
                val label = m.groups[5]?.value ?: full
                val dest = m.groups[6]?.value?.trim().orEmpty()
                val linkStyle = SpanStyle(
                    color = pal.syntaxFunction,
                    textDecoration = TextDecoration.Underline,
                    fontWeight = FontWeight.Medium
                )
                if (dest.isNotEmpty() && onLinkClick != null) {
                    pushLink(
                        LinkAnnotation.Clickable(
                            tag = dest,
                            styles = TextLinkStyles(style = linkStyle),
                            linkInteractionListener = { onLinkClick(dest) }
                        )
                    )
                    append(label)
                    pop()
                } else {
                    val start = length
                    append(label)
                    addStyle(linkStyle, start, length)
                }
            }
            full.startsWith("*") -> {
                val inner = full.drop(1).dropLast(1)
                val start = length
                append(inner)
                addStyle(SpanStyle(fontStyle = FontStyle.Italic), start, length)
            }
            else -> append(full)
        }
        cursor = m.range.last + 1
    }
    if (cursor < text.length) {
        append(text.substring(cursor))
    }
    addStyle(SpanStyle(fontSize = baseSize, fontWeight = baseWeight, color = baseColor), 0, length)
}

// MARK: - Compose Markdown Renderer

@Composable
fun CoveMarkdownView(
    markdown: String,
    modifier: Modifier = Modifier,
    baseFontSize: TextUnit = 14.5.sp,
    compact: Boolean = false,
    onLinkClick: ((String) -> Unit)? = null
) {
    val uriHandler = LocalUriHandler.current
    val resolvedLinkClick = onLinkClick ?: { dest ->
        val lower = dest.trim().lowercase()
        if (lower.startsWith("http://") || lower.startsWith("https://") || lower.startsWith("mailto:")) {
            runCatching { uriHandler.openUri(dest.trim()) }
        }
    }
    val blocks = remember(markdown) { CoveMarkdownParser.parse(markdown) }
    CoveMarkdownView(blocks, modifier, baseFontSize, compact, onLinkClick = resolvedLinkClick) {}
}

@Composable
internal fun CoveMarkdownView(
    blocks: List<CoveMarkdownBlock>,
    modifier: Modifier = Modifier,
    baseFontSize: TextUnit = 14.5.sp,
    compact: Boolean = false,
    onLinkClick: ((String) -> Unit)? = null,
    preview: @Composable (ChatImage) -> Unit
) {
    val pal = LocalCovePalette.current
    val uriHandler = LocalUriHandler.current
    val resolvedLinkClick = onLinkClick ?: { dest ->
        val lower = dest.trim().lowercase()
        if (lower.startsWith("http://") || lower.startsWith("https://") || lower.startsWith("mailto:")) {
            runCatching { uriHandler.openUri(dest.trim()) }
        }
    }

    SelectionContainer {
        Column(
            modifier = modifier,
            verticalArrangement = Arrangement.spacedBy(if (compact) 6.dp else 10.dp)
        ) {
            blocks.forEach { block ->
                when (block) {
                    is CoveMarkdownBlock.Heading -> {
                        val size = when (block.level) {
                            1 -> (baseFontSize.value + 4f).sp
                            2 -> (baseFontSize.value + 2.5f).sp
                            3 -> (baseFontSize.value + 1f).sp
                            else -> baseFontSize
                        }
                        val weight = if (block.level <= 2) FontWeight.Bold else FontWeight.SemiBold
                        val styledHeading = remember(block.text, pal, size, weight, resolvedLinkClick) {
                            buildInlineMarkdown(block.text, pal, size, weight, onLinkClick = resolvedLinkClick)
                        }
                        Column(
                            modifier = Modifier.padding(top = if (block.level <= 2) 4.dp else 2.dp),
                            verticalArrangement = Arrangement.spacedBy(5.dp)
                        ) {
                            Text(
                                text = styledHeading,
                                lineHeight = (size.value + 6f).sp
                            )
                            if (block.level <= 2 && !compact) {
                                HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                            }
                        }
                    }

                    is CoveMarkdownBlock.Image -> preview(block.image)

                    is CoveMarkdownBlock.Paragraph -> {
                        val styledParagraph = remember(block.text, pal, baseFontSize, resolvedLinkClick) {
                            buildInlineMarkdown(block.text, pal, baseFontSize, onLinkClick = resolvedLinkClick)
                        }
                        Text(
                            text = styledParagraph,
                            lineHeight = (baseFontSize.value + 6.5f).sp
                        )
                    }

                    is CoveMarkdownBlock.CodeBlock -> {
                        CoveCodeBlockCard(language = block.language, code = block.code)
                    }

                    is CoveMarkdownBlock.Blockquote -> {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .height(IntrinsicSize.Min)
                                .clip(RoundedCornerShape(8.dp))
                                .background(pal.surfaceMuted.copy(alpha = 0.55f))
                        ) {
                            Box(
                                modifier = Modifier
                                    .width(3.dp)
                                    .fillMaxHeight()
                                    .background(pal.borderStrong)
                            )
                            Column(
                                modifier = Modifier.padding(horizontal = 11.dp, vertical = 7.dp),
                                verticalArrangement = Arrangement.spacedBy(4.dp)
                            ) {
                                block.lines.filter { it.isNotEmpty() }.forEach { qLine ->
                                    val quoteSize = (baseFontSize.value - 0.5f).sp
                                    val styledQuote = remember(qLine, pal, quoteSize, resolvedLinkClick) {
                                        buildInlineMarkdown(qLine, pal, quoteSize, baseColor = pal.textSecondary, onLinkClick = resolvedLinkClick)
                                    }
                                    Text(
                                        text = styledQuote,
                                        lineHeight = (baseFontSize.value + 5f).sp
                                    )
                                }
                            }
                        }
                    }

                    is CoveMarkdownBlock.UnorderedList -> {
                        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                            block.items.forEach { item ->
                                Row(
                                    modifier = Modifier.padding(start = (item.indent * 16).dp),
                                    verticalAlignment = Alignment.Top,
                                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                                ) {
                                    if (item.checked != null) {
                                        Icon(
                                            imageVector = if (item.checked) Icons.Rounded.CheckBox else Icons.Rounded.CheckBoxOutlineBlank,
                                            contentDescription = null,
                                            tint = if (item.checked) pal.success else pal.textMuted,
                                            modifier = Modifier.padding(top = 2.dp).size(15.dp)
                                        )
                                    } else {
                                        Box(
                                            modifier = Modifier
                                                .padding(top = 8.dp)
                                                .size(if (item.indent == 0) 5.dp else 4.dp)
                                                .clip(CircleShape)
                                                .background(if (item.indent == 0) pal.textSecondary else pal.textMuted)
                                        )
                                    }
                                    val itemColor = if (item.checked == true) pal.textMuted else pal.text
                                    val styledItem = remember(item.text, pal, baseFontSize, itemColor, resolvedLinkClick) {
                                        buildInlineMarkdown(item.text, pal, baseFontSize, baseColor = itemColor, onLinkClick = resolvedLinkClick)
                                    }
                                    Text(
                                        text = styledItem,
                                        textDecoration = if (item.checked == true) TextDecoration.LineThrough else null,
                                        lineHeight = (baseFontSize.value + 5.5f).sp,
                                        modifier = Modifier.weight(1f)
                                    )
                                }
                            }
                        }
                    }

                    is CoveMarkdownBlock.OrderedList -> {
                        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                            block.items.forEach { item ->
                                Row(
                                    modifier = Modifier.padding(start = (item.indent * 16).dp),
                                    verticalAlignment = Alignment.Top,
                                    horizontalArrangement = Arrangement.spacedBy(7.dp)
                                ) {
                                    Text(
                                        text = "${item.number}.",
                                        fontSize = (baseFontSize.value - 1f).sp,
                                        fontWeight = FontWeight.SemiBold,
                                        fontFamily = FontFamily.Monospace,
                                        color = pal.textMuted,
                                        modifier = Modifier.widthIn(min = 20.dp),
                                        textAlign = TextAlign.End
                                    )
                                    val styledOrdered = remember(item.text, pal, baseFontSize, resolvedLinkClick) {
                                        buildInlineMarkdown(item.text, pal, baseFontSize, onLinkClick = resolvedLinkClick)
                                    }
                                    Text(
                                        text = styledOrdered,
                                        lineHeight = (baseFontSize.value + 5.5f).sp,
                                        modifier = Modifier.weight(1f)
                                    )
                                }
                            }
                        }
                    }

                    is CoveMarkdownBlock.Table -> {
                        MarkdownTableCard(block, pal, resolvedLinkClick)
                    }

                    CoveMarkdownBlock.ThematicBreak -> {
                        HorizontalDivider(
                            modifier = Modifier.padding(vertical = 4.dp),
                            thickness = 1.dp,
                            color = pal.borderSubtle
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun CoveCodeBlockCard(language: String, code: String) {
    val pal = LocalCovePalette.current
    val l10n = LocalCoveL10n.current
    val clipboard = LocalClipboardManager.current
    val scope = rememberCoroutineScope()
    var copied by remember { mutableStateOf(false) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(pal.codeBg)
            .border(1.dp, pal.border, RoundedCornerShape(12.dp))
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(pal.surfaceMuted.copy(alpha = 0.75f))
                .padding(horizontal = 12.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                text = language.ifEmpty { "code" }.lowercase(),
                fontSize = 11.sp,
                fontWeight = FontWeight.Medium,
                fontFamily = FontFamily.Monospace,
                color = pal.textMuted
            )
            Spacer(Modifier.weight(1f))
            Row(
                modifier = Modifier
                    .clip(CircleShape)
                    .background(pal.surface)
                    .border(1.dp, pal.borderSubtle, CircleShape)
                    .clickable {
                        clipboard.setText(AnnotatedString(code))
                        copied = true
                        scope.launch {
                            delay(1600)
                            copied = false
                        }
                    }
                    .padding(horizontal = 8.dp, vertical = 3.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                Icon(
                    imageVector = if (copied) Icons.Rounded.Check else Icons.Rounded.ContentCopy,
                    contentDescription = null,
                    tint = if (copied) pal.success else pal.textSecondary,
                    modifier = Modifier.size(11.dp)
                )
                Text(
                    text = if (copied) l10n.t("code.copied") else l10n.t("code.copy"),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Medium,
                    color = if (copied) pal.success else pal.textSecondary
                )
            }
        }
        HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .horizontalScroll(rememberScrollState())
                .padding(horizontal = 12.dp, vertical = 10.dp)
        ) {
            val highlighted = remember(code, language, pal) {
                CoveSyntaxHighlighter.highlight(code, language, pal)
            }
            Text(
                text = highlighted,
                fontSize = 12.sp,
                fontFamily = FontFamily.Monospace,
                lineHeight = 17.sp
            )
        }
    }
}

@Composable
private fun MarkdownTableCard(
    table: CoveMarkdownBlock.Table,
    pal: CovePalette,
    onLinkClick: ((String) -> Unit)? = null
) {
    val colCount = maxOf(table.headers.size, table.alignments.size, table.rows.maxOfOrNull { it.size } ?: 0)
    if (colCount == 0) return

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
    ) {
        Column(
            modifier = Modifier
                .clip(RoundedCornerShape(12.dp))
                .border(1.dp, pal.border, RoundedCornerShape(12.dp))
        ) {
            Row(modifier = Modifier.background(pal.codeBg)) {
                for (c in 0 until colCount) {
                    val h = table.headers.getOrElse(c) { "" }
                    val align = table.alignments.getOrElse(c) { CoveMarkdownBlock.TableAlignment.LEADING }
                    Text(
                        text = buildInlineMarkdown(h, pal, 12.5.sp, FontWeight.SemiBold, onLinkClick = onLinkClick),
                        textAlign = align.toTextAlign(),
                        modifier = Modifier
                            .width(124.dp)
                            .padding(horizontal = 10.dp, vertical = 8.dp)
                    )
                }
            }
            HorizontalDivider(thickness = 1.dp, color = pal.border)
            table.rows.forEachIndexed { rIdx, row ->
                Row(
                    modifier = Modifier.background(
                        if (rIdx % 2 == 1) pal.surfaceMuted.copy(alpha = 0.35f) else pal.surface
                    )
                ) {
                    for (c in 0 until colCount) {
                        val v = row.getOrElse(c) { "" }
                        val align = table.alignments.getOrElse(c) { CoveMarkdownBlock.TableAlignment.LEADING }
                        Text(
                            text = buildInlineMarkdown(v, pal, 12.5.sp, baseColor = pal.textSecondary, onLinkClick = onLinkClick),
                            textAlign = align.toTextAlign(),
                            modifier = Modifier
                                .width(124.dp)
                                .padding(horizontal = 10.dp, vertical = 7.5.dp)
                        )
                    }
                }
                if (rIdx < table.rows.lastIndex) {
                    HorizontalDivider(thickness = 1.dp, color = pal.borderSubtle)
                }
            }
        }
    }
}

private fun CoveMarkdownBlock.TableAlignment.toTextAlign(): TextAlign = when (this) {
    CoveMarkdownBlock.TableAlignment.LEADING -> TextAlign.Start
    CoveMarkdownBlock.TableAlignment.CENTER -> TextAlign.Center
    CoveMarkdownBlock.TableAlignment.TRAILING -> TextAlign.End
}
