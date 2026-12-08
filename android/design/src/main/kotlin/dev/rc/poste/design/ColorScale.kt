package dev.rc.poste.design

import androidx.compose.runtime.Immutable
import androidx.compose.ui.graphics.Color
import kotlin.math.abs
import kotlin.math.cbrt
import kotlin.math.hypot
import kotlin.math.pow
import kotlin.math.roundToInt

/**
 * A 12-step colour scale shaped like a Radix dark scale, matching the flysha design system:
 * 1 app canvas · 2 subtle surface · 3 component/grouped surface · 4 hovered/pressed · 5 selected ·
 * 6 subtle border/separator · 7 border · 8 strong border/disabled · 9 solid hue · 10 hovered solid ·
 * 11 low-contrast text (APCA Lc ≈ 62 on step 2) · 12 high-contrast text (APCA Lc ≈ 90 on step 2).
 */
@Immutable
data class ColorScale(val steps: List<Color>) {
    init {
        require(steps.size == 12) { "a scale has 12 steps, not ${steps.size}" }
    }

    /** Step [step] (1–12). */
    operator fun get(step: Int): Color = steps[step - 1]

    companion object {
        fun neutral(background: Long, solid: Long, foreground: Long): ColorScale =
            build(Lab.of(background), Lab.of(solid), Lab.of(foreground))

        fun hue(background: Long, solid: Long): ColorScale = build(Lab.of(background), Lab.of(solid), null)

        private val LIGHTNESS = doubleArrayOf(0.0, 0.034, 0.073, 0.104, 0.133, 0.168, 0.220, 0.310)
        private const val SOLID_RISE = 0.358
        private val HUE_CHROMA = doubleArrayOf(0.0, 0.22, 0.50, 0.60, 0.66, 0.70, 0.76, 0.86)
        private val NEUTRAL_TINT = doubleArrayOf(0.0, 0.10, 0.20, 0.28, 0.34, 0.40, 0.48, 0.64)
        private const val NEUTRAL_SOLID_CHROMA = 0.035
        private const val NEUTRAL_LOW_TEXT_CHROMA = 0.016
        private const val NEUTRAL_HIGH_TEXT_CHROMA = 0.008
        private const val HUE_LOW_TEXT_CHROMA = 0.85
        private const val HUE_HIGH_TEXT_CHROMA = 0.25
        private const val HOVER_RISE = 0.04
        private const val LOW_TEXT_LC = 62.0
        private const val HIGH_TEXT_LC = 90.0

        private fun build(bg: Lab, themeSolid: Lab, fg: Lab?): ColorScale {
            val solid = if (fg != null) themeSolid.withChromaAtMost(NEUTRAL_SOLID_CHROMA) else themeSolid
            val compress = ((solid.l - bg.l) / SOLID_RISE).coerceIn(0.0, 1.0)
            val chroma = hypot(solid.a, solid.b)
            val steps = ArrayList<Color>(12)
            steps += bg.toColor()
            for (i in 1 until 8) {
                val l = bg.l + LIGHTNESS[i] * compress
                steps += if (fg != null) {
                    val w = NEUTRAL_TINT[i]
                    Lab(l, bg.a + (solid.a - bg.a) * w, bg.b + (solid.b - bg.b) * w)
                } else {
                    Lab(l, solid.a * HUE_CHROMA[i], solid.b * HUE_CHROMA[i])
                }.toColor()
            }
            steps += solid.toColor()
            steps += Lab((solid.l + HOVER_RISE).coerceAtMost(0.99), solid.a, solid.b).toColor()
            val subtle = steps[1]
            val unit = if (chroma > 0) 1 / chroma else 0.0
            val (c11, c12) = if (fg != null) {
                NEUTRAL_LOW_TEXT_CHROMA to minOf(NEUTRAL_HIGH_TEXT_CHROMA, hypot(fg.a, fg.b))
            } else {
                chroma * HUE_LOW_TEXT_CHROMA to chroma * HUE_HIGH_TEXT_CHROMA
            }
            val (a11, b11) = solid.a * unit * c11 to solid.b * unit * c11
            val (a12, b12) = solid.a * unit * c12 to solid.b * unit * c12
            steps += Lab(lightnessFor(a11, b11, subtle, LOW_TEXT_LC), a11, b11).toColor()
            val l12 = lightnessFor(a12, b12, subtle, HIGH_TEXT_LC).let { if (fg != null) maxOf(it, fg.l) else it }
            steps += Lab(l12, a12, b12).toColor()
            return ColorScale(steps)
        }

        private fun lightnessFor(a: Double, b: Double, background: Color, target: Double): Double {
            var lo = 0.0
            var hi = 1.0
            repeat(40) {
                val mid = (lo + hi) / 2
                if (abs(Apca.contrast(Lab(mid, a, b).toColor(), background)) < target) lo = mid else hi = mid
            }
            return hi
        }
    }
}

/** APCA 0.0.98G lightness contrast (Lc) + WCAG 2.1 contrast ratio helper. */
object Apca {
    fun contrast(text: Color, background: Color): Double {
        val yt = clampBlack(luminance(text))
        val yb = clampBlack(luminance(background))
        return if (yb > yt) {
            val s = (yb.pow(0.56) - yt.pow(0.57)) * 1.14
            if (s < 0.1) 0.0 else (s - 0.027) * 100
        } else {
            val s = (yb.pow(0.65) - yt.pow(0.62)) * 1.14
            if (s > -0.1) 0.0 else (s + 0.027) * 100
        }
    }

    fun wcagRatio(a: Color, b: Color): Double {
        val la = wcagLuminance(a)
        val lb = wcagLuminance(b)
        val hi = maxOf(la, lb)
        val lo = minOf(la, lb)
        return (hi + 0.05) / (lo + 0.05)
    }

    private fun wcagLuminance(c: Color): Double {
        fun lin(v: Double) = if (v <= 0.04045) v / 12.92 else ((v + 0.055) / 1.055).pow(2.4)
        return 0.2126 * lin(c.red.toDouble()) + 0.7152 * lin(c.green.toDouble()) + 0.0722 * lin(c.blue.toDouble())
    }

    private fun luminance(c: Color): Double =
        0.2126729 * c.red.toDouble().pow(2.4) + 0.7151522 * c.green.toDouble().pow(2.4) + 0.0721750 * c.blue.toDouble().pow(2.4)

    private fun clampBlack(y: Double): Double = if (y < 0.022) y + (0.022 - y).pow(1.414) else y
}

private data class Lab(val l: Double, val a: Double, val b: Double) {
    fun withChromaAtMost(max: Double): Lab {
        val c = hypot(a, b)
        return if (c <= max) this else Lab(l, a * max / c, b * max / c)
    }

    fun toColor(): Color {
        var rgb = linear(l, a, b)
        if (!inGamut(rgb) && hypot(a, b) > 0) {
            var lo = 0.0
            var hi = 1.0
            repeat(30) {
                val m = (lo + hi) / 2
                if (inGamut(linear(l, a * m, b * m))) lo = m else hi = m
            }
            rgb = linear(l, a * lo, b * lo)
        }
        val (r, g, bl) = rgb.map { (encode(it.coerceIn(0.0, 1.0)) * 255).roundToInt() }
        return Color(r, g, bl)
    }

    companion object {
        fun of(argb: Long): Lab = of(Color(argb))

        fun of(color: Color): Lab {
            val r = decode(color.red.toDouble())
            val g = decode(color.green.toDouble())
            val b = decode(color.blue.toDouble())
            val l = cbrt(0.4122214708 * r + 0.5363325363 * g + 0.0514459929 * b)
            val m = cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
            val s = cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
            return Lab(
                0.2104542553 * l + 0.7936177850 * m - 0.0040720468 * s,
                1.9779984951 * l - 2.4285922050 * m + 0.4505937099 * s,
                0.0259040371 * l + 0.7827717662 * m - 0.8086757660 * s,
            )
        }

        private fun linear(l: Double, a: Double, b: Double): List<Double> {
            val l3 = (l + 0.3963377774 * a + 0.2158037573 * b).pow(3)
            val m3 = (l - 0.1055613458 * a - 0.0638541728 * b).pow(3)
            val s3 = (l - 0.0894841775 * a - 1.2914855480 * b).pow(3)
            return listOf(
                4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3,
                -1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3,
                -0.0041960863 * l3 - 0.7034186147 * m3 + 1.7076147010 * s3,
            )
        }

        private fun inGamut(rgb: List<Double>) = rgb.all { it in -1e-4..1.0001 }
        private fun decode(c: Double) = if (c <= 0.04045) c / 12.92 else ((c + 0.055) / 1.055).pow(2.4)
        private fun encode(c: Double) = if (c <= 0.0031308) 12.92 * c else 1.055 * c.pow(1 / 2.4) - 0.055
    }
}
