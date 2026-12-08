package dev.rc.poste.design

import androidx.compose.runtime.Immutable
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.em
import androidx.compose.ui.unit.sp

/** Google Sans Flex (OFL, bundled, opsz/wght/ROND). One typeface everywhere, matching flysha. */
@OptIn(ExperimentalTextApi::class)
object PosteFonts {
    const val ROUNDNESS = 50f

    private fun face(weight: Int, opticalSize: Float) = Font(
        resId = R.font.google_sans_flex,
        weight = FontWeight(weight),
        variationSettings = FontVariation.Settings(
            FontVariation.weight(weight),
            FontVariation.Setting("ROND", ROUNDNESS),
            FontVariation.Setting("opsz", opticalSize),
        ),
    )

    val Text: FontFamily = FontFamily(
        face(400, 18f),
        face(450, 18f),
        face(500, 18f),
        face(600, 18f),
        face(650, 18f),
        face(700, 18f),
    )

    val Display: FontFamily = FontFamily(
        face(600, 48f),
        face(700, 48f),
        face(750, 48f),
    )
}

/**
 * Type scale: nothing below 13 sp, sentence-case labels, tabular numerals (tnum) everywhere.
 * Reading body uses generous 1.45× line height for calm long-form email legibility.
 */
@Immutable
data class PosteType(
    val largeTitle: TextStyle,
    val title: TextStyle,
    val subtitle: TextStyle,
    val value: TextStyle,
    val body: TextStyle,
    val bodyStrong: TextStyle,
    val reading: TextStyle,
    val label: TextStyle,
    val labelStrong: TextStyle,
    val caption: TextStyle,
) {
    companion object {
        private fun style(
            family: FontFamily,
            size: TextUnit,
            weight: Int,
            lineHeight: Float,
            tracking: TextUnit = 0.em,
        ) = TextStyle(
            fontFamily = family,
            fontWeight = FontWeight(weight),
            fontSize = size,
            lineHeight = size * lineHeight,
            letterSpacing = tracking,
            fontFeatureSettings = "tnum",
            platformStyle = PlatformTextStyle(includeFontPadding = false),
            lineHeightStyle = LineHeightStyle(LineHeightStyle.Alignment.Center, LineHeightStyle.Trim.None),
        )

        val Phone = PosteType(
            largeTitle = style(PosteFonts.Display, 34.sp, 700, 1.15f, (-0.01).em),
            title = style(PosteFonts.Text, 22.sp, 650, 1.22f),
            subtitle = style(PosteFonts.Text, 18.sp, 600, 1.25f),
            value = style(PosteFonts.Display, 26.sp, 700, 1.15f),
            body = style(PosteFonts.Text, 16.sp, 450, 1.38f),
            bodyStrong = style(PosteFonts.Text, 16.sp, 600, 1.38f),
            reading = style(PosteFonts.Text, 16.5.sp, 450, 1.48f),
            label = style(PosteFonts.Text, 14.sp, 500, 1.3f),
            labelStrong = style(PosteFonts.Text, 14.sp, 600, 1.3f),
            caption = style(PosteFonts.Text, 13.sp, 450, 1.3f),
        )
    }
}
