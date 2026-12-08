package dev.rc.poste.core.protocol

import dev.rc.poste.core.mime.MimeCodec
import java.util.Locale

internal data class BodyPartSpec(
    val partId: String,
    val mimeType: String,
    val charset: String,
    val encoding: String,
    val sizeBytes: Long,
    val filename: String?,
    val contentId: String?,
    val inline: Boolean,
    val isAttachment: Boolean,
)

/**
 * Minimal, rock-solid RFC 3501 BODYSTRUCTURE S-expression parser.
 * Locates exact text/plain, text/html, and attachment part IDs without downloading full attachment payloads.
 */
internal object BodyStructureParser {
    sealed interface Node {
        data class Atom(val value: String?) : Node
        data class ListNode(val items: List<Node>) : Node
    }

    fun parse(input: String): Node? {
        val cursor = IntArray(1) { 0 }
        return readNode(input, cursor)
    }

    fun collectParts(root: Node): List<BodyPartSpec> {
        val out = mutableListOf<BodyPartSpec>()
        walk(root, prefix = "", out = out)
        return out
    }

    private fun walk(node: Node, prefix: String, out: MutableList<BodyPartSpec>) {
        val list = node as? Node.ListNode ?: return
        if (list.items.isEmpty()) return

        // Multipart: starts with one or more nested ListNodes followed by the subtype atom.
        if (list.items.first() is Node.ListNode) {
            var idx = 1
            for (child in list.items) {
                if (child is Node.ListNode) {
                    val childId = if (prefix.isEmpty()) "$idx" else "$prefix.$idx"
                    walk(child, childId, out)
                    idx++
                } else {
                    break
                }
            }
            return
        }

        // Single-part body: type, subtype, params, id, description, encoding, size, ...
        val type = atom(list.items.getOrNull(0))?.lowercase(Locale.US) ?: return
        val subtype = atom(list.items.getOrNull(1))?.lowercase(Locale.US) ?: return
        val mime = "$type/$subtype"
        val params = pairMap(list.items.getOrNull(2))
        val contentId = atom(list.items.getOrNull(3))?.trim('<', '>')?.ifBlank { null }
        val encoding = atom(list.items.getOrNull(5)) ?: "7bit"
        val sizeBytes = atom(list.items.getOrNull(6))?.toLongOrNull() ?: 0L

        // Disposition sits at index 8 for non-text/message, or index 9 for text/* (extra line-count field).
        val dispIndex = if (type == "text") 9 else 8
        val dispNode = list.items.getOrNull(dispIndex) as? Node.ListNode
        val dispType = dispNode?.items?.getOrNull(0)?.let { atom(it) }?.lowercase(Locale.US).orEmpty()
        val dispParams = pairMap(dispNode?.items?.getOrNull(1))

        val rawName = dispParams["filename"] ?: params["name"]
        val filename = rawName?.let { MimeCodec.decodeHeaderValue(it) }?.ifBlank { null }
        val charset = params["charset"] ?: "utf-8"
        val inline = dispType == "inline" || contentId != null
        val isAttachment = dispType == "attachment" || (!type.equals("text", true) && (filename != null || contentId != null))

        out += BodyPartSpec(
            partId = prefix.ifEmpty { "1" },
            mimeType = mime,
            charset = charset,
            encoding = encoding,
            sizeBytes = sizeBytes,
            filename = filename,
            contentId = contentId,
            inline = inline,
            isAttachment = isAttachment,
        )
    }

    private fun atom(node: Node?): String? = (node as? Node.Atom)?.value

    private fun pairMap(node: Node?): Map<String, String> {
        val list = node as? Node.ListNode ?: return emptyMap()
        val out = LinkedHashMap<String, String>()
        var i = 0
        while (i + 1 < list.items.size) {
            val k = atom(list.items[i])?.lowercase(Locale.US)
            val v = atom(list.items[i + 1])
            if (k != null && v != null) out[k] = v
            i += 2
        }
        return out
    }

    private fun readNode(s: String, pos: IntArray): Node? {
        skipWs(s, pos)
        if (pos[0] >= s.length) return null
        return when (s[pos[0]]) {
            '(' -> {
                pos[0]++
                val items = mutableListOf<Node>()
                while (pos[0] < s.length) {
                    skipWs(s, pos)
                    if (pos[0] >= s.length) break
                    if (s[pos[0]] == ')') {
                        pos[0]++
                        break
                    }
                    items += readNode(s, pos) ?: break
                }
                Node.ListNode(items)
            }
            '"' -> {
                pos[0]++
                val sb = StringBuilder()
                while (pos[0] < s.length) {
                    val c = s[pos[0]++]
                    if (c == '\\' && pos[0] < s.length) {
                        sb.append(s[pos[0]++])
                    } else if (c == '"') {
                        break
                    } else {
                        sb.append(c)
                    }
                }
                Node.Atom(sb.toString())
            }
            else -> {
                val start = pos[0]
                while (pos[0] < s.length && !s[pos[0]].isWhitespace() && s[pos[0]] != '(' && s[pos[0]] != ')') {
                    pos[0]++
                }
                val raw = s.substring(start, pos[0])
                Node.Atom(if (raw.equals("NIL", ignoreCase = true)) null else raw)
            }
        }
    }

    private fun skipWs(s: String, pos: IntArray) {
        while (pos[0] < s.length && s[pos[0]].isWhitespace()) pos[0]++
    }
}
