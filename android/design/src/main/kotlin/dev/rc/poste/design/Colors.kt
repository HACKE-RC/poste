package dev.rc.poste.design

import androidx.compose.runtime.Immutable
import androidx.compose.ui.graphics.Color

enum class Status { Positive, Warning, Danger, Neutral }

/**
 * Curated dark palettes: the three Flysha themes (Catppuccin Mocha default, Tokyo Night, Dracula)
 * plus Poste's signature calm ink-and-sage reading room palette.
 */
enum class PostePalette(val id: String, val label: String) {
    CatppuccinMocha("catppuccin-mocha", "Catppuccin Mocha"),
    Poste("poste", "Poste"),
    TokyoNight("tokyo-night", "Tokyo Night"),
    Dracula("dracula", "Dracula");

    companion object {
        val Default = CatppuccinMocha
        fun of(id: String?): PostePalette = entries.firstOrNull { it.id == id } ?: Default
    }
}

/**
 * Every surface reads tokens from [PosteColors], never raw hex.
 * Built on Radix-style 12-step OKLab scales: one tinted gray, one accent, and semantic status scales.
 * Approved Night indigo (#1B1D32 / #2F324D / #B4BEFE / #262840) highlights a single focused card or active banner.
 */
@Immutable
data class PosteColors(
    val canvas: Color,
    val surface: Color,
    val surfaceRaised: Color,
    val surfaceHigh: Color,
    val separator: Color,
    val textPrimary: Color,
    val textSecondary: Color,
    val textTertiary: Color,
    val textDisabled: Color,
    val positive: Color,
    val warning: Color,
    val danger: Color,
    val positiveContainer: Color,
    val warningContainer: Color,
    val dangerContainer: Color,
    val accent: Color,
    val accentText: Color,
    val accentContainer: Color,
    val accentSelected: Color,
    val onAccent: Color,
    val star: Color,
    val link: Color,
    val focusCard: Color,
    val focusCardBorder: Color,
    val focusCardAccent: Color,
    val focusCardPressed: Color,
    val gray: ColorScale,
    val accentScale: ColorScale,
    val success: ColorScale,
    val caution: ColorScale,
    val error: ColorScale,
) {
    fun status(status: Status): Color = when (status) {
        Status.Positive -> positive
        Status.Warning -> warning
        Status.Danger -> danger
        Status.Neutral -> textSecondary
    }

    fun container(status: Status): Color = when (status) {
        Status.Positive -> positiveContainer
        Status.Warning -> warningContainer
        Status.Danger -> dangerContainer
        Status.Neutral -> surfaceRaised
    }

    /** Quiet, low-saturation avatar disc tone for a sender key — calm and cohesive, never loud. */
    fun avatarContainer(seed: String): Color {
        val idx = (seed.lowercase().hashCode() and Int.MAX_VALUE) % 4
        return when (idx) {
            0 -> surfaceHigh
            1 -> accentScale[3]
            2 -> success[3]
            else -> caution[3]
        }
    }

    fun avatarInk(seed: String): Color {
        val idx = (seed.lowercase().hashCode() and Int.MAX_VALUE) % 4
        return when (idx) {
            0 -> textPrimary
            1 -> accentScale[11]
            2 -> success[11]
            else -> caution[11]
        }
    }

    companion object {
        private val CatppuccinSource = ThemeSource(
            canvas = 0xFF11111B,
            neutral = 0xFF6C7086,
            textPrimary = 0xFFCDD6F4,
            accent = 0xFFCBA6F7,
            positive = 0xFFA6E3A1,
            warning = 0xFFFAB387,
            danger = 0xFFF38BA8,
            star = 0xFFF9E2AF,
            link = 0xFF89DCEB,
        )

        private val PosteSource = ThemeSource(
            canvas = 0xFF13161A,
            neutral = 0xFF6D747A,
            textPrimary = 0xFFE4E0D8,
            accent = 0xFFB1C9AA,
            positive = 0xFFA5CA9D,
            warning = 0xFFD7B879,
            danger = 0xFFE29489,
            star = 0xFFD7B879,
            link = 0xFF96BDC4,
        )

        private val TokyoSource = ThemeSource(
            canvas = 0xFF16161E,
            neutral = 0xFF565F89,
            textPrimary = 0xFFC0CAF5,
            accent = 0xFF7AA2F7,
            positive = 0xFF9ECE6A,
            warning = 0xFFFF9E64,
            danger = 0xFFF7768E,
            star = 0xFFE0AF68,
            link = 0xFF7DCFFF,
        )

        private val DraculaSource = ThemeSource(
            canvas = 0xFF191A21,
            neutral = 0xFF6272A4,
            textPrimary = 0xFFF8F8F2,
            accent = 0xFFBD93F9,
            positive = 0xFF50FA7B,
            warning = 0xFFFFB86C,
            danger = 0xFFFF5555,
            star = 0xFFF1FA8C,
            link = 0xFF8BE9FD,
        )

        val CatppuccinMocha: PosteColors = build(CatppuccinSource)
        val Poste: PosteColors = build(PosteSource)
        val TokyoNight: PosteColors = build(TokyoSource)
        val Dracula: PosteColors = build(DraculaSource)

        fun of(palette: PostePalette): PosteColors = when (palette) {
            PostePalette.CatppuccinMocha -> CatppuccinMocha
            PostePalette.Poste -> Poste
            PostePalette.TokyoNight -> TokyoNight
            PostePalette.Dracula -> Dracula
        }

        private fun build(s: ThemeSource): PosteColors {
            val gray = ColorScale.neutral(s.canvas, s.neutral, s.textPrimary)
            val accent = ColorScale.hue(s.canvas, s.accent)
            val success = ColorScale.hue(s.canvas, s.positive)
            val caution = ColorScale.hue(s.canvas, s.warning)
            val error = ColorScale.hue(s.canvas, s.danger)
            val starScale = ColorScale.hue(s.canvas, s.star)
            val linkScale = ColorScale.hue(s.canvas, s.link)
            return PosteColors(
                canvas = gray[1],
                surface = gray[2],
                surfaceRaised = gray[3],
                surfaceHigh = gray[5],
                separator = gray[6],
                textPrimary = gray[12],
                textSecondary = gray[11],
                textTertiary = gray[11],
                textDisabled = gray[8],
                positive = success[11],
                warning = caution[11],
                danger = error[11],
                positiveContainer = success[3],
                warningContainer = caution[3],
                dangerContainer = error[3],
                accent = accent[9],
                accentText = accent[11],
                accentContainer = accent[3],
                accentSelected = accent[5],
                onAccent = gray[1],
                star = starScale[11],
                link = linkScale[11],
                focusCard = Color(0xFF1B1D32),
                focusCardBorder = Color(0xFF2F324D),
                focusCardAccent = Color(0xFFB4BEFE),
                focusCardPressed = Color(0xFF262840),
                gray = gray,
                accentScale = accent,
                success = success,
                caution = caution,
                error = error,
            )
        }
    }
}

private class ThemeSource(
    val canvas: Long,
    val neutral: Long,
    val textPrimary: Long,
    val accent: Long,
    val positive: Long,
    val warning: Long,
    val danger: Long,
    val star: Long,
    val link: Long,
)
