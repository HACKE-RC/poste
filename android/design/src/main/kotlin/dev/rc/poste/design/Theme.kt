package dev.rc.poste.design

import android.animation.ValueAnimator
import android.content.ContentResolver
import android.database.ContentObserver
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.LocalTextSelectionColors
import androidx.compose.foundation.text.selection.TextSelectionColors
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Shapes as M3Shapes
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp

val LocalPosteColors = staticCompositionLocalOf { PosteColors.CatppuccinMocha }
val LocalPosteType = staticCompositionLocalOf { PosteType.Phone }
val LocalPostePalette = staticCompositionLocalOf { PostePalette.Default }
val LocalReducedMotion = staticCompositionLocalOf { false }

/**
 * Root theme for Poste: provides semantic tokens AND maps Material 3's ColorScheme, Typography,
 * and Shapes onto those exact tokens (with zero tonal elevation / surface tint) so Material 3
 * components (PullToRefresh, ModalBottomSheet, ExtendedFAB, SwipeToDismissBox, NavigationDrawer)
 * inherit the bespoke dark aesthetic seamlessly.
 */
@Composable
fun PosteTheme(
    palette: PostePalette = PostePalette.Default,
    reducedMotion: Boolean = rememberSystemReducedMotion(),
    content: @Composable () -> Unit,
) {
    val colors = PosteColors.of(palette)
    val type = PosteType.Phone
    val scheme = darkColorScheme(
        primary = colors.accent,
        onPrimary = colors.onAccent,
        primaryContainer = colors.accentContainer,
        onPrimaryContainer = colors.accentText,
        secondary = colors.textSecondary,
        onSecondary = colors.canvas,
        secondaryContainer = colors.surfaceRaised,
        onSecondaryContainer = colors.textPrimary,
        tertiary = colors.star,
        onTertiary = colors.canvas,
        background = colors.canvas,
        onBackground = colors.textPrimary,
        surface = colors.surface,
        onSurface = colors.textPrimary,
        surfaceVariant = colors.surfaceRaised,
        onSurfaceVariant = colors.textSecondary,
        surfaceTint = Color.Transparent,
        outline = colors.surfaceHigh,
        outlineVariant = colors.separator,
        error = colors.danger,
        onError = colors.canvas,
        errorContainer = colors.dangerContainer,
        onErrorContainer = colors.danger,
        scrim = Color.Black,
        surfaceContainerLowest = colors.canvas,
        surfaceContainerLow = colors.surface,
        surfaceContainer = colors.surface,
        surfaceContainerHigh = colors.surfaceRaised,
        surfaceContainerHighest = colors.surfaceHigh,
    )
    val m3Typography = Typography(
        displayLarge = type.largeTitle,
        displayMedium = type.largeTitle,
        displaySmall = type.value,
        headlineLarge = type.largeTitle,
        headlineMedium = type.title,
        headlineSmall = type.subtitle,
        titleLarge = type.title,
        titleMedium = type.bodyStrong,
        titleSmall = type.labelStrong,
        bodyLarge = type.body,
        bodyMedium = type.body,
        bodySmall = type.label,
        labelLarge = type.bodyStrong,
        labelMedium = type.label,
        labelSmall = type.caption,
    )
    val m3Shapes = M3Shapes(
        extraSmall = RoundedCornerShape(12.dp),
        small = RoundedCornerShape(16.dp),
        medium = RoundedCornerShape(20.dp),
        large = RoundedCornerShape(24.dp),
        extraLarge = RoundedCornerShape(28.dp),
    )

    CompositionLocalProvider(
        LocalPosteColors provides colors,
        LocalPosteType provides type,
        LocalPostePalette provides palette,
        LocalReducedMotion provides reducedMotion,
        LocalTextSelectionColors provides TextSelectionColors(colors.accent, colors.accentContainer),
    ) {
        MaterialTheme(
            colorScheme = scheme,
            typography = m3Typography,
            shapes = m3Shapes,
            content = content,
        )
    }
}

object Poste {
    val colors: PosteColors
        @Composable @ReadOnlyComposable get() = LocalPosteColors.current
    val type: PosteType
        @Composable @ReadOnlyComposable get() = LocalPosteType.current
    val palette: PostePalette
        @Composable @ReadOnlyComposable get() = LocalPostePalette.current
    val reducedMotion: Boolean
        @Composable @ReadOnlyComposable get() = LocalReducedMotion.current
}

@Composable
fun animateColor(color: Color): Color {
    val reduced = Poste.reducedMotion
    val animated by animateColorAsState(color, Motion.orInstant(reduced, Motion.fade()), label = "color")
    return animated
}

@Composable
fun rememberSystemReducedMotion(): Boolean {
    val context = LocalContext.current
    var reduced by remember { mutableStateOf(readReducedMotion(context.contentResolver)) }
    DisposableEffect(context) {
        val resolver = context.contentResolver
        val observer = object : ContentObserver(Handler(Looper.getMainLooper())) {
            override fun onChange(selfChange: Boolean) {
                reduced = readReducedMotion(resolver)
            }
        }
        resolver.registerContentObserver(
            Settings.Global.getUriFor(Settings.Global.ANIMATOR_DURATION_SCALE),
            false,
            observer,
        )
        onDispose { resolver.unregisterContentObserver(observer) }
    }
    return reduced
}

private fun readReducedMotion(resolver: ContentResolver): Boolean =
    !ValueAnimator.areAnimatorsEnabled() ||
        Settings.Global.getFloat(resolver, Settings.Global.ANIMATOR_DURATION_SCALE, 1f) == 0f
