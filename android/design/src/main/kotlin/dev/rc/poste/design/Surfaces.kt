package dev.rc.poste.design

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.graphics.Bitmap
import android.os.Handler
import android.os.Looper
import android.view.PixelCopy
import android.view.View
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.ModalBottomSheetProperties
import androidx.compose.material3.SheetValue
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume

val TopBarHeight: Dp = 64.dp
val TopBarEdge: Dp = Space.s8

@Composable
fun TopBarButton(
    icon: ImageVector,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tint: Color = Poste.colors.textPrimary,
) {
    PosteIconButton(icon, contentDescription, onClick, modifier, tint = tint, filled = true)
}

/** Unified screen top bar: back top-left, actions top-right, 64 dp under status bar. */
@Composable
fun TopBar(
    onBack: (() -> Unit)?,
    modifier: Modifier = Modifier,
    title: String? = null,
    subtitle: String? = null,
    leading: (@Composable () -> Unit)? = null,
    actions: @Composable RowScope.() -> Unit = {},
) {
    Row(
        modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .height(TopBarHeight)
            .padding(horizontal = TopBarEdge),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when {
            leading != null -> leading()
            onBack != null -> TopBarButton(PosteIcons.Back, "Back", onBack)
            else -> Spacer(Modifier.width(Space.s8))
        }
        Column(Modifier.weight(1f).padding(horizontal = Space.s8)) {
            if (title != null) {
                PosteText(title, Poste.type.title, Modifier.semantics { heading() }, maxLines = 1)
            }
            if (subtitle != null) {
                PosteText(subtitle, Poste.type.caption, color = Poste.colors.textSecondary, maxLines = 1)
            }
        }
        actions()
    }
}

@Composable
fun PosteDialog(
    title: String,
    body: String?,
    confirmText: String,
    onConfirm: () -> Unit,
    onDismiss: () -> Unit,
    dismissText: String = "Cancel",
    destructive: Boolean = false,
    content: (@Composable ColumnScope.() -> Unit)? = null,
) {
    Dialog(onDismissRequest = onDismiss, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        val colors = Poste.colors
        Column(
            Modifier
                .padding(horizontal = Space.s24)
                .widthIn(max = 420.dp)
                .fillMaxWidth()
                .clip(Shapes.heroCard)
                .background(colors.surface)
                .padding(Space.s24),
        ) {
            PosteText(title, Poste.type.title, Modifier.semantics { heading() })
            if (body != null) {
                Spacer(Modifier.height(Space.s12))
                PosteText(body, Poste.type.body, color = colors.textSecondary)
            }
            if (content != null) {
                Spacer(Modifier.height(Space.s16))
                content()
            }
            Spacer(Modifier.height(Space.s24))
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s12, Alignment.End)) {
                SecondaryButton(dismissText, onDismiss)
                if (destructive) DestructiveButton(confirmText, onConfirm) else PrimaryButton(confirmText, onConfirm)
            }
        }
    }
}

/** Material 3 ModalBottomSheet restyled to Flysha's surface/r32 grammar, zero tonal elevation. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun PosteSheet(
    onDismiss: () -> Unit,
    dismissEnabled: Boolean = true,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = Poste.colors
    val canDismiss by rememberUpdatedState(dismissEnabled)
    ModalBottomSheet(
        onDismissRequest = { if (canDismiss) onDismiss() },
        sheetState = rememberModalBottomSheetState(
            skipPartiallyExpanded = true,
            confirmValueChange = { it != SheetValue.Hidden || canDismiss },
        ),
        sheetGesturesEnabled = dismissEnabled,
        properties = ModalBottomSheetProperties(shouldDismissOnBackPress = dismissEnabled),
        shape = Shapes.sheetTop,
        containerColor = colors.surface,
        contentColor = colors.textPrimary,
        tonalElevation = 0.dp,
        scrimColor = Color.Black.copy(alpha = 0.6f),
        dragHandle = {
            Box(Modifier.padding(top = Space.s12, bottom = Space.s12)) {
                Box(Modifier.size(width = 36.dp, height = 4.dp).clip(Shapes.pill).background(colors.textDisabled))
            }
        },
        contentWindowInsets = { WindowInsets.navigationBars },
    ) {
        Column(Modifier.padding(horizontal = Space.s24).padding(bottom = Space.s24), content = content)
    }
}

data class SheetAction(
    val label: String,
    val icon: ImageVector? = null,
    val destructive: Boolean = false,
    val supporting: String? = null,
    val onClick: () -> Unit,
)

@Composable
fun PosteActionSheet(
    title: String,
    subtitle: String? = null,
    onDismiss: () -> Unit,
    actions: List<SheetAction>,
) {
    PosteSheet(onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState())) {
            PosteText(title, Poste.type.title, Modifier.semantics { heading() })
            if (!subtitle.isNullOrBlank()) {
                PosteText(subtitle, Poste.type.label, Modifier.padding(top = Space.s4), Poste.colors.textSecondary, maxLines = 2)
            }
            Spacer(Modifier.height(Space.s20))
            Column(Modifier.fillMaxWidth().clip(Shapes.inset).background(Poste.colors.surfaceRaised)) {
                actions.forEachIndexed { index, action ->
                    if (index > 0) {
                        Box(Modifier.fillMaxWidth().padding(start = 52.dp).height(1.dp).background(Poste.colors.separator))
                    }
                    SheetActionRow(action, onDismiss)
                }
            }
        }
    }
}

@Composable
private fun SheetActionRow(item: SheetAction, onDismiss: () -> Unit) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = pressedColor(pressed, Color.Transparent, colors.surfaceHigh)
    val ink = if (item.destructive) colors.danger else colors.textPrimary
    Row(
        Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 54.dp)
            .background(bg)
            .clickable(interaction, null, role = Role.Button) {
                onDismiss()
                item.onClick()
            }
            .padding(horizontal = Space.s16, vertical = Space.s12),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (item.icon != null) {
            PosteIcon(item.icon, null, tint = if (item.destructive) colors.danger else colors.textSecondary, size = 20.dp)
            Spacer(Modifier.width(Space.s16))
        }
        Column(Modifier.weight(1f)) {
            PosteText(item.label, Poste.type.body, color = ink)
            if (item.supporting != null) {
                PosteText(item.supporting, Poste.type.caption, color = colors.textSecondary, maxLines = 2)
            }
        }
    }
}

/** Focused destructive confirmation bottom sheet matching Flysha's exact geometry. */
@Composable
fun ConfirmDeleteSheet(
    title: String,
    body: String,
    actionLabel: String = "Delete",
    busy: Boolean = false,
    onConfirm: () -> Unit,
    onDismiss: () -> Unit,
) {
    PosteSheet(onDismiss = onDismiss, dismissEnabled = !busy) {
        Column(Modifier.fillMaxWidth().verticalScroll(rememberScrollState())) {
            PosteText(title, Poste.type.title, Modifier.semantics { heading() })
            PosteText(body, Poste.type.label, Modifier.padding(top = Space.s8), Poste.colors.textSecondary)
            Spacer(Modifier.height(Space.s24))
            Row(
                Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(Space.s8, Alignment.End),
            ) {
                SecondaryButton(
                    "Cancel",
                    onDismiss,
                    Modifier.weight(1f, fill = false).widthIn(min = 112.dp),
                    enabled = !busy,
                )
                DestructiveButton(
                    actionLabel,
                    onConfirm,
                    Modifier.weight(1f, fill = false).widthIn(min = 112.dp),
                    enabled = !busy,
                )
            }
        }
    }
}

@Composable
fun NavigationBarSpacer(extra: Dp = 0.dp) {
    Spacer(Modifier.windowInsetsPadding(WindowInsets.navigationBars).height(extra))
}

/** Seamless PixelCopy palette crossfade matching Flysha's PaletteCrossfade (no activity restart). */
@Composable
fun PaletteCrossfade(palette: PostePalette, content: @Composable (PostePalette) -> Unit) {
    val view = LocalView.current
    val reduced = rememberSystemReducedMotion()
    var shown by remember { mutableStateOf(palette) }
    var frame by remember { mutableStateOf<ImageBitmap?>(null) }
    val fade = remember { Animatable(0f) }

    LaunchedEffect(palette) {
        if (palette == shown) return@LaunchedEffect
        frame = if (reduced) null else view.copyWindow()?.asImageBitmap()
        shown = palette
        if (frame != null) {
            fade.snapTo(1f)
            fade.animateTo(0f, tween(Motion.FADE, easing = Motion.Standard))
        }
        frame = null
    }

    Box(Modifier.fillMaxSize()) {
        content(shown)
        frame?.let { old ->
            Canvas(Modifier.fillMaxSize()) {
                drawImage(old, dstSize = IntSize(size.width.toInt(), size.height.toInt()), alpha = fade.value)
            }
        }
    }
}

private suspend fun View.copyWindow(): Bitmap? {
    val window = context.activity()?.window ?: return null
    val root = window.decorView
    if (root.width == 0 || root.height == 0) return null
    val bitmap = Bitmap.createBitmap(root.width, root.height, Bitmap.Config.ARGB_8888)
    return suspendCancellableCoroutine { cont ->
        try {
            PixelCopy.request(window, bitmap, { result ->
                cont.resume(if (result == PixelCopy.SUCCESS) bitmap else null)
            }, Handler(Looper.getMainLooper()))
        } catch (_: IllegalArgumentException) {
            cont.resume(null)
        }
    }
}

private tailrec fun Context.activity(): Activity? = when (this) {
    is Activity -> this
    is ContextWrapper -> baseContext.activity()
    else -> null
}
