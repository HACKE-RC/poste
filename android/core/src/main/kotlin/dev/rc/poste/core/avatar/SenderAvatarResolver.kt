package dev.rc.poste.core.avatar

import java.security.MessageDigest
import java.util.Locale

data class AvatarCandidate(
    val url: String,
    val isBrandIcon: Boolean,
)

/**
 * Resolves ordered profile picture / brand icon candidates for a sender email address.
 *
 * Strategy:
 * - Demo / reserved domains (`*.example`, `localhost`, invalid addresses) -> none (keeps monogram).
 * - Personal freemail domains (`gmail.com`, `yahoo.com`, `outlook.com`, `icloud.com`, `proton.me`, …)
 *   -> Gravatar SHA-256 (`d=404` so missing photos cleanly keep initials instead of showing a Google/Yahoo icon).
 * - Automated / role addresses on brand domains (`notifications@github.com`, `receipts@email.uber.com`)
 *   -> root brand domain high-res icons (Google S2 128px + DuckDuckGo fallback).
 * - Personal addresses on custom company domains (`alex@stripe.com`)
 *   -> Gravatar (`d=404`) raced in parallel with the company's root-domain brand logo!
 */
object SenderAvatarResolver {
    fun candidatesFor(email: String): List<AvatarCandidate> {
        val clean = email.trim().lowercase(Locale.US)
        val at = clean.indexOf('@')
        if (at <= 0 || at >= clean.lastIndex) return emptyList()
        val local = clean.substring(0, at)
        val domain = clean.substring(at + 1).trimEnd('.')
        if (!domain.contains('.') || domain.endsWith(".example") || domain == "example.com" || domain.endsWith(".local")) {
            return emptyList()
        }

        val root = extractRootDomain(domain)
        val isApexFreemail = domain in FREEMAIL_DOMAINS
        val isAutomated = isAutomatedLocalPart(local)
        // Personal humans on apex freemail (alice@gmail.com, bob@yahoo.com) never get Google/Yahoo logos;
        // automated company addresses (no-reply@yahoo.com) and subdomains (cc.yahoo.com, accounts.google.com) DO!
        val isPersonalFreemail = isApexFreemail && !isAutomated
        val out = mutableListOf<AvatarCandidate>()

        if (!isAutomated) {
            val hash = sha256Hex(clean)
            out += AvatarCandidate("https://gravatar.com/avatar/$hash?s=128&d=404", isBrandIcon = false)
        }
        if (!isPersonalFreemail) {
            out += brandCandidatesForRoot(root)
        }
        return out
    }

    /** Returns the registrable brand domain for [email], or null for personal freemail / demo / invalid addresses. */
    fun brandDomainFor(email: String): String? {
        val clean = email.trim().lowercase(Locale.US)
        val at = clean.indexOf('@')
        if (at <= 0 || at >= clean.lastIndex) return null
        val local = clean.substring(0, at)
        val domain = clean.substring(at + 1).trimEnd('.')
        if (!domain.contains('.') || domain.endsWith(".example") || domain == "example.com" || domain.endsWith(".local")) {
            return null
        }
        val isPersonalFreemail = domain in FREEMAIL_DOMAINS && !isAutomatedLocalPart(local)
        return if (isPersonalFreemail) null else extractRootDomain(domain)
    }

    fun brandCandidatesForRoot(root: String): List<AvatarCandidate> = listOf(
        AvatarCandidate("https://www.google.com/s2/favicons?domain=$root&sz=128", isBrandIcon = true),
        AvatarCandidate("https://icons.duckduckgo.com/ip3/$root.ico", isBrandIcon = true),
    )

    /**
     * Reduces mail-sending subdomains like `mail.instagram.com`, `e.delta.com`,
     * or `updates.hdfcbank.co.in` to their registrable brand domain (`instagram.com`,
     * `delta.com`, `hdfcbank.co.in`).
     */
    fun extractRootDomain(domain: String): String {
        val parts = domain.lowercase(Locale.US).split('.').filter { it.isNotBlank() }
        if (parts.size <= 2) return parts.joinToString(".")
        val lastTwo = "${parts[parts.size - 2]}.${parts[parts.size - 1]}"
        return if (lastTwo in TWO_PART_TLDS && parts.size >= 3) {
            "${parts[parts.size - 3]}.$lastTwo"
        } else {
            lastTwo
        }
    }

    private fun isAutomatedLocalPart(local: String): Boolean {
        val base = local.substringBefore('+').replace(".", "").replace("-", "").replace("_", "")
        return base in AUTOMATED_LOCALS ||
            base.contains("noreply") ||
            base.contains("donotreply") ||
            base.contains("noresponse") ||
            base.startsWith("bounce") ||
            base.startsWith("mailer") ||
            base.startsWith("notify") ||
            base.startsWith("notification") ||
            base.startsWith("account") ||
            base.startsWith("security") ||
            base.startsWith("verify") ||
            base.startsWith("signin") ||
            base.startsWith("login") ||
            base.startsWith("service") ||
            base.startsWith("system") ||
            base.startsWith("alert") ||
            base.startsWith("support") ||
            base.startsWith("help") ||
            base.startsWith("info")
    }

    private fun sha256Hex(input: String): String {
        val digest = MessageDigest.getInstance("SHA-256").digest(input.toByteArray(Charsets.UTF_8))
        return digest.joinToString("") { "%02x".format(it) }
    }

    private val FREEMAIL_DOMAINS = setOf(
        "gmail.com", "googlemail.com", "yahoo.com", "yahoo.co.in", "yahoo.co.uk",
        "outlook.com", "hotmail.com", "live.com", "msn.com", "icloud.com", "me.com", "mac.com",
        "proton.me", "protonmail.com", "pm.me", "fastmail.com", "fastmail.fm", "hey.com",
        "aol.com", "zoho.com", "zohomail.com", "gmx.com", "gmx.net", "mail.com", "yandex.com",
        "tutanota.com", "tuta.io", "duck.com", "rediffmail.com",
    )

    private val AUTOMATED_LOCALS = setOf(
        "noreply", "donotreply", "notifications", "notification", "notify", "alerts", "alert",
        "support", "help", "info", "hello", "hi", "hey", "team", "billing", "receipts", "receipt",
        "orders", "order", "news", "newsletter", "digest", "updates", "update", "security",
        "account", "accounts", "myaccount", "member", "care", "service", "services", "admin",
        "postmaster", "marketing", "sales", "contact", "reply", "replies", "feedback", "press",
        "mail", "email", "comms", "confirm", "confirmation", "booking", "bookings", "reservations",
        "dispatch", "statements", "yahoo", "google", "apple", "microsoft", "proton", "icloud", "outlook",
    )

    private val TWO_PART_TLDS = setOf(
        "co.uk", "org.uk", "ac.uk", "gov.uk", "edu.uk",
        "co.in", "org.in", "gov.in", "net.in", "ac.in", "bank.in", "fin.in", "edu.in", "res.in",
        "com.au", "net.au", "org.au", "edu.au", "gov.au",
        "co.jp", "ne.jp", "or.jp",
        "com.br", "com.mx", "com.sg", "com.hk", "com.tr", "com.cn", "com.tw",
        "com.ar", "com.co", "com.pe", "com.my", "com.ph", "com.vn", "com.pk", "com.ua",
        "com.sa", "com.ae", "com.ng", "com.eg",
        "co.nz", "co.za", "co.kr", "co.il", "co.id", "co.ke", "co.tz",
    )
}
