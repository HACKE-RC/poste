package dev.rc.poste.design

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.animateContentSize
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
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
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.delay

@Composable
internal fun pressedColor(pressed: Boolean, idle: Color, active: Color): Color =
    animateColor(if (pressed) active else idle)

@Composable
fun PosteText(
    text: String,
    style: TextStyle,
    modifier: Modifier = Modifier,
    color: Color = Poste.colors.textPrimary,
    align: TextAlign? = null,
    maxLines: Int = Int.MAX_VALUE,
) {
    BasicText(
        text = text,
        modifier = modifier,
        style = style.copy(color = color, textAlign = align ?: style.textAlign),
        maxLines = maxLines,
        overflow = TextOverflow.Ellipsis,
    )
}

@Composable
fun PosteAnnotatedText(
    text: AnnotatedString,
    style: TextStyle,
    modifier: Modifier = Modifier,
    color: Color = Poste.colors.textPrimary,
    maxLines: Int = Int.MAX_VALUE,
) {
    BasicText(
        text = text,
        modifier = modifier,
        style = style.copy(color = color),
        maxLines = maxLines,
        overflow = TextOverflow.Ellipsis,
    )
}

@Composable
fun PosteIcon(
    icon: ImageVector,
    contentDescription: String?,
    modifier: Modifier = Modifier,
    tint: Color = Poste.colors.textPrimary,
    size: Dp = 24.dp,
) {
    Image(icon, contentDescription, modifier.size(size), colorFilter = ColorFilter.tint(tint))
}

/** Round icon button: 44 dp disc (filled in TopBar) with 48 dp minimum touch target. */
@Composable
fun PosteIconButton(
    icon: ImageVector,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tint: Color = Poste.colors.textPrimary,
    enabled: Boolean = true,
    filled: Boolean = false,
    discSize: Dp = 44.dp,
    iconSize: Dp = 22.dp,
    container: Color = Poste.colors.surfaceRaised,
) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val disc = pressedColor(
        pressed,
        if (filled) container else Color.Transparent,
        if (filled) colors.surfaceHigh else colors.surfaceRaised,
    )
    Box(
        modifier
            .size(maxOf(discSize, Space.touchTarget))
            .clickable(interaction, null, enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics { this.contentDescription = contentDescription },
        contentAlignment = Alignment.Center,
    ) {
        Box(Modifier.size(discSize).clip(CircleShape).background(disc), contentAlignment = Alignment.Center) {
            PosteIcon(icon, null, tint = if (enabled) tint else colors.textDisabled, size = iconSize)
        }
    }
}

@Composable
fun StatusPill(text: String, status: Status, modifier: Modifier = Modifier) {
    val colors = Poste.colors
    val reduced = Poste.reducedMotion
    val fg = animateColor(colors.status(status))
    val bg = animateColor(colors.container(status))
    Box(
        modifier
            .clip(Shapes.pill)
            .background(bg)
            .animateContentSize(Motion.orInstant(reduced, Motion.move()))
            .padding(horizontal = 10.dp, vertical = 4.dp),
        contentAlignment = Alignment.Center,
    ) {
        PosteText(text, Poste.type.caption.copy(fontWeight = Poste.type.labelStrong.fontWeight), color = fg, maxLines = 1)
    }
}

/** Rolling numeric text for live counters (undo-send countdown, unread counts). */
@Composable
fun RollingText(
    text: String,
    style: TextStyle,
    color: Color,
    modifier: Modifier = Modifier,
) {
    val reduced = Poste.reducedMotion
    AnimatedContent(
        targetState = text,
        modifier = modifier,
        transitionSpec = {
            if (reduced) {
                EnterTransition.None togetherWith ExitTransition.None
            } else {
                (slideInVertically(Motion.change()) { it / 2 } + fadeIn(Motion.fade())) togetherWith
                    (slideOutVertically(Motion.change()) { -it / 2 } + fadeOut(Motion.fade()))
            }
        },
        label = "rolling",
    ) { target ->
        PosteText(target, style, color = color, maxLines = 1)
    }
}

@Composable
fun PosteCard(
    modifier: Modifier = Modifier,
    onClick: (() -> Unit)? = null,
    onClickLabel: String? = null,
    shape: Shape = Shapes.card,
    color: Color = Poste.colors.surface,
    borderColor: Color? = null,
    contentPadding: Dp = Space.cardPadding,
    content: @Composable ColumnScope.() -> Unit,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val reduced = Poste.reducedMotion
    val scale by animateFloatAsState(
        if (pressed && onClick != null) 0.985f else 1f,
        Motion.orInstant(reduced, tween(Motion.PRESS)),
        label = "cardPress",
    )
    Column(
        modifier
            .graphicsLayer { scaleX = scale; scaleY = scale }
            .clip(shape)
            .then(if (borderColor != null) Modifier.border(1.dp, borderColor, shape) else Modifier)
            .background(color)
            .then(
                if (onClick != null) {
                    Modifier.clickable(interaction, indication = null, onClickLabel = onClickLabel, role = Role.Button, onClick = onClick)
                } else Modifier,
            )
            .padding(contentPadding),
        content = content,
    )
}

/** Approved Night indigo focused surface for active banners (undo-send, pinned spotlight). */
@Composable
fun FocusBlock(
    modifier: Modifier = Modifier,
    onClick: (() -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = pressedColor(pressed && onClick != null, colors.focusCard, colors.focusCardPressed)
    Column(
        modifier
            .fillMaxWidth()
            .clip(Shapes.inset)
            .border(1.dp, colors.focusCardBorder, Shapes.inset)
            .background(bg)
            .then(if (onClick != null) Modifier.clickable(interaction, null, role = Role.Button, onClick = onClick) else Modifier)
            .padding(Space.cardPadding),
        content = content,
    )
}

@Composable
fun PrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    leading: (@Composable () -> Unit)? = null,
) {
    PillButton(text, onClick, modifier, enabled, Poste.colors.accent, Poste.colors.onAccent, leading)
}

@Composable
fun DestructiveButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    PillButton(text, onClick, modifier, enabled, Poste.colors.danger, Poste.colors.canvas, null)
}

@Composable
fun SecondaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    textColor: Color = Poste.colors.textPrimary,
    leading: (@Composable () -> Unit)? = null,
) {
    PillButton(text, onClick, modifier, enabled, Poste.colors.surfaceRaised, textColor, leading)
}

@Composable
private fun PillButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier,
    enabled: Boolean,
    container: Color,
    content: Color,
    leading: (@Composable () -> Unit)?,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val reduced = Poste.reducedMotion
    val scale by animateFloatAsState(
        if (pressed) 0.97f else 1f,
        Motion.orInstant(reduced, tween(Motion.PRESS)),
        label = "btnPress",
    )
    Row(
        modifier
            .graphicsLayer { scaleX = scale; scaleY = scale; alpha = if (enabled) 1f else 0.4f }
            .defaultMinSize(minHeight = 52.dp)
            .clip(Shapes.pill)
            .background(container)
            .clickable(interaction, indication = null, enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = 22.dp, vertical = 14.dp),
        horizontalArrangement = Arrangement.Center,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (leading != null) {
            leading()
            Spacer(Modifier.width(Space.s8))
        }
        PosteText(text, Poste.type.bodyStrong, color = content, maxLines = 1)
    }
}

@Composable
fun TextAction(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    color: Color = Poste.colors.accentText,
    enabled: Boolean = true,
) {
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = pressedColor(pressed, Color.Transparent, Poste.colors.surfaceRaised)
    Box(
        modifier
            .defaultMinSize(minHeight = Space.touchTarget)
            .clip(Shapes.pill)
            .background(bg)
            .clickable(interaction, null, enabled = enabled, role = Role.Button, onClick = onClick)
            .padding(horizontal = Space.s16, vertical = Space.s12),
        contentAlignment = Alignment.Center,
    ) {
        PosteText(text, Poste.type.bodyStrong, color = if (enabled) color else Poste.colors.textDisabled, maxLines = 1)
    }
}

/** Choice/filter chip: selected = accent 5 + accent 12 ink + leading check icon (never color alone). */
@Composable
fun PosteChip(
    text: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    icon: ImageVector? = null,
) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = animateColor(
        when {
            selected -> colors.accentSelected
            pressed -> colors.surfaceHigh
            else -> colors.surfaceRaised
        },
    )
    val ink = animateColor(if (selected) colors.accentScale[12] else colors.textPrimary)
    val leading = if (selected) PosteIcons.Check else icon
    Row(
        modifier
            .defaultMinSize(minHeight = 40.dp)
            .clip(Shapes.pill)
            .background(bg)
            .selectable(selected, interaction, indication = null, role = Role.RadioButton, onClick = onClick)
            .semantics { stateDescription = if (selected) "Selected" else "Not selected" }
            .animateContentSize(Motion.orInstant(Poste.reducedMotion, Motion.move()))
            .padding(horizontal = Space.s16, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (leading != null) {
            PosteIcon(leading, null, tint = ink, size = 16.dp)
            Spacer(Modifier.width(Space.s8))
        }
        PosteText(text, Poste.type.labelStrong, color = ink, maxLines = 1)
    }
}

@Composable
fun PosteSwitch(checked: Boolean, modifier: Modifier = Modifier) {
    val colors = Poste.colors
    val reduced = Poste.reducedMotion
    val track = animateColor(if (checked) colors.accent else colors.surfaceHigh)
    val thumb = animateColor(if (checked) colors.onAccent else colors.textSecondary)
    val x by animateDpAsState(
        if (checked) 20.dp else 0.dp,
        Motion.orInstant(reduced, tween(Motion.FADE, easing = Motion.Standard)),
        label = "switch",
    )
    Box(
        modifier
            .size(width = 50.dp, height = 30.dp)
            .clip(Shapes.pill)
            .background(track)
            .padding(3.dp),
    ) {
        Box(
            Modifier
                .offset(x = x)
                .size(24.dp)
                .clip(CircleShape)
                .background(thumb),
        )
    }
}

@Composable
fun Stepper(
    value: Int,
    onValueChange: (Int) -> Unit,
    range: IntRange,
    modifier: Modifier = Modifier,
    step: Int = 5,
    label: String? = null,
    format: (Int) -> String = { "${it}s" },
) {
    val colors = Poste.colors
    Row(
        modifier
            .clip(Shapes.pill)
            .background(colors.surfaceHigh)
            .padding(4.dp)
            .semantics(mergeDescendants = false) { stateDescription = format(value) },
        verticalAlignment = Alignment.CenterVertically,
    ) {
        StepperButton(PosteIcons.Minus, "Decrease${label?.let { " $it" } ?: ""}", value > range.first) {
            onValueChange((value - step).coerceIn(range))
        }
        Box(Modifier.weight(1f), contentAlignment = Alignment.Center) {
            RollingText(format(value), Poste.type.bodyStrong, colors.textPrimary, Modifier.padding(horizontal = Space.s8))
        }
        StepperButton(PosteIcons.Plus, "Increase${label?.let { " $it" } ?: ""}", value < range.last) {
            onValueChange((value + step).coerceIn(range))
        }
    }
}

@Composable
private fun StepperButton(icon: ImageVector, description: String, enabled: Boolean, onClick: () -> Unit) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = pressedColor(pressed, colors.surfaceRaised, colors.separator)
    Box(
        Modifier
            .size(44.dp)
            .clip(CircleShape)
            .background(bg)
            .clickable(interaction, null, enabled = enabled, role = Role.Button, onClick = onClick)
            .semantics { contentDescription = description },
        contentAlignment = Alignment.Center,
    ) {
        PosteIcon(icon, null, tint = if (enabled) colors.textPrimary else colors.textDisabled, size = 20.dp)
    }
}

@Composable
fun ListRow(
    label: String,
    modifier: Modifier = Modifier,
    value: String? = null,
    valueColor: Color = Poste.colors.textSecondary,
    supporting: String? = null,
    onClick: (() -> Unit)? = null,
    leading: ImageVector? = null,
    leadingTint: Color = Poste.colors.textSecondary,
    chevron: Boolean = onClick != null,
    trailing: @Composable (RowScope.() -> Unit)? = null,
) {
    val colors = Poste.colors
    val type = Poste.type
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = pressedColor(pressed && onClick != null, Color.Transparent, colors.surfaceHigh)
    Row(
        modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
            .background(bg)
            .then(if (onClick != null) Modifier.clickable(interaction, null, role = Role.Button, onClick = onClick) else Modifier)
            .padding(horizontal = Space.s20, vertical = Space.s12)
            .semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (leading != null) {
            PosteIcon(leading, null, tint = leadingTint, size = 22.dp)
            Spacer(Modifier.width(Space.s16))
        }
        Column(Modifier.weight(1f)) {
            PosteText(label, type.body, maxLines = 2)
            if (supporting != null) {
                PosteText(supporting, type.label, Modifier.padding(top = 2.dp), colors.textSecondary, maxLines = 3)
            }
        }
        if (value != null) {
            PosteText(value, type.label, Modifier.padding(start = Space.s12), valueColor, align = TextAlign.End, maxLines = 1)
        }
        if (trailing != null) {
            Spacer(Modifier.width(Space.s12))
            trailing()
        } else if (chevron) {
            Spacer(Modifier.width(Space.s8))
            PosteIcon(PosteIcons.ChevronRight, null, tint = colors.textTertiary, size = 18.dp)
        }
    }
}

@Composable
fun SwitchRow(
    label: String,
    checked: Boolean,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
    supporting: String? = null,
) {
    val colors = Poste.colors
    val interaction = remember { MutableInteractionSource() }
    val pressed by interaction.collectIsPressedAsState()
    val bg = pressedColor(pressed, Color.Transparent, colors.surfaceHigh)
    Row(
        modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 56.dp)
            .background(bg)
            .toggleable(checked, interaction, null, role = Role.Switch) { onToggle() }
            .padding(horizontal = Space.s20, vertical = Space.s12),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            PosteText(label, Poste.type.body, maxLines = 2)
            if (supporting != null) {
                PosteText(supporting, Poste.type.label, Modifier.padding(top = 2.dp), colors.textSecondary, maxLines = 3)
            }
        }
        Spacer(Modifier.width(Space.s16))
        PosteSwitch(checked)
    }
}

@Composable
fun RowDivider(modifier: Modifier = Modifier, inset: Dp = Space.s20) {
    Box(
        modifier
            .fillMaxWidth()
            .padding(start = inset)
            .height(1.dp)
            .background(Poste.colors.separator),
    )
}

/** Grouped block of rows: surfaceRaised, r20, edge-to-edge rows with inset hairlines. */
@Composable
fun Group(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    PosteCard(
        modifier = modifier.fillMaxWidth(),
        shape = Shapes.inset,
        color = Poste.colors.surfaceRaised,
        contentPadding = 0.dp,
        content = content,
    )
}

@Composable
fun GroupHeader(text: String, modifier: Modifier = Modifier, trailing: String? = null) {
    Row(
        modifier
            .fillMaxWidth()
            .padding(start = Space.s20, end = Space.s20, top = Space.s20, bottom = Space.s8),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PosteText(text, Poste.type.labelStrong, Modifier.weight(1f), Poste.colors.textSecondary, maxLines = 1)
        if (trailing != null) {
            PosteText(trailing, Poste.type.caption, color = Poste.colors.textSecondary, maxLines = 1)
        }
    }
}

@Composable
fun Notice(
    text: String,
    modifier: Modifier = Modifier,
    action: String? = null,
    onAction: (() -> Unit)? = null,
) {
    val colors = Poste.colors
    Row(
        modifier
            .fillMaxWidth()
            .clip(Shapes.inset)
            .background(colors.surfaceRaised)
            .padding(start = Space.s16, end = Space.s8, top = Space.s8, bottom = Space.s8)
            .defaultMinSize(minHeight = 48.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        PosteText(text, Poste.type.label, Modifier.weight(1f).padding(vertical = Space.s4), colors.textSecondary, maxLines = 3)
        if (action != null && onAction != null) TextAction(action, onAction)
    }
}

/** Floating accent pill with Undo action — matches Flysha's floating control grammar. */
@Composable
fun UndoPill(
    visible: Boolean,
    text: String,
    onUndo: () -> Unit,
    onTimeout: () -> Unit,
    modifier: Modifier = Modifier,
    durationMs: Long = 5_000L,
) {
    val timeout by rememberUpdatedState(onTimeout)
    LaunchedEffect(visible, text) {
        if (visible) {
            delay(durationMs)
            timeout()
        }
    }
    val reduced = Poste.reducedMotion
    AnimatedVisibility(
        visible,
        modifier,
        enter = if (reduced) EnterTransition.None else fadeIn(tween(Motion.FADE)) +
            slideInVertically(tween(Motion.FADE, easing = Motion.EmphasizedDecelerate)) { it / 2 },
        exit = if (reduced) ExitTransition.None else fadeOut(tween(Motion.FADE, easing = Motion.Standard)),
    ) {
        val colors = Poste.colors
        Row(
            Modifier
                .clip(CircleShape)
                .background(colors.accent)
                .padding(start = Space.s20, end = Space.s4)
                .defaultMinSize(minHeight = 48.dp)
                .semantics { liveRegion = LiveRegionMode.Polite },
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PosteText(text, Poste.type.body, color = colors.onAccent, maxLines = 1)
            Spacer(Modifier.width(Space.s8))
            TextAction("Undo", onUndo, color = colors.onAccent)
        }
    }
}

@Composable
fun Labelled(label: String, modifier: Modifier = Modifier, content: @Composable () -> Unit) {
    Column(modifier, verticalArrangement = Arrangement.spacedBy(Space.s8)) {
        PosteText(label, Poste.type.label, color = Poste.colors.textSecondary)
        content()
    }
}

/** Filled accent disc with check stroke: chosen theme, selected radio, or checked row. */
@Composable
fun CheckBadge(modifier: Modifier = Modifier, size: Dp = 22.dp) {
    val colors = Poste.colors
    Box(
        modifier
            .size(size)
            .clip(CircleShape)
            .background(colors.accent)
            .drawBehind {
                val w = this.size.width
                val check = Path().apply {
                    moveTo(w * 0.28f, w * 0.52f)
                    lineTo(w * 0.44f, w * 0.67f)
                    lineTo(w * 0.73f, w * 0.36f)
                }
                drawPath(check, colors.onAccent, style = Stroke(2.dp.toPx(), cap = StrokeCap.Round, join = StrokeJoin.Round))
            },
    )
}

/**
 * Deterministic sender monogram disc that upgrades seamlessly to a real profile picture or brand
 * logo when provided, and flips cleanly into a filled accent check disc when [selected].
 * Unselected rows always keep their real sender avatar intact (never blank empty checkboxes).
 * Dark transparent brand marks automatically receive a soft light backing (matching Flysha).
 */
@Composable
fun SenderAvatar(
    initials: String,
    seed: String,
    modifier: Modifier = Modifier,
    size: Dp = 40.dp,
    @Suppress("UNUSED_PARAMETER") selectionMode: Boolean = false,
    selected: Boolean = false,
    avatarBitmap: ImageBitmap? = null,
    hasTransparency: Boolean = false,
    needsLightBacking: Boolean = false,
    onClick: (() -> Unit)? = null,
) {
    val colors = Poste.colors
    val reduced = Poste.reducedMotion
    val showPhoto = !selected && avatarBitmap != null
    val bg = animateColor(
        when {
            selected -> colors.accent
            showPhoto && needsLightBacking -> Color(0xFFF3F4F8)
            showPhoto && hasTransparency -> colors.surfaceHigh
            showPhoto -> Color.Transparent
            else -> colors.avatarContainer(seed)
        },
    )
    val ink = colors.avatarInk(seed)
    Box(
        modifier
            .size(size)
            .clip(CircleShape)
            .background(bg)
            .then(if (onClick != null) Modifier.clickable(onClick = onClick) else Modifier),
        contentAlignment = Alignment.Center,
    ) {
        AnimatedContent(
            targetState = selected,
            transitionSpec = {
                if (reduced) {
                    EnterTransition.None togetherWith ExitTransition.None
                } else {
                    (fadeIn(tween(140)) + scaleIn(tween(160, easing = Motion.EmphasizedDecelerate), initialScale = 0.72f)) togetherWith
                        (fadeOut(tween(110)) + scaleOut(tween(120), targetScale = 0.72f))
                }
            },
            contentAlignment = Alignment.Center,
            label = "avatarSelect",
        ) { isSelected ->
            if (isSelected) {
                PosteIcon(PosteIcons.Check, null, tint = colors.onAccent, size = size * 0.5f)
            } else if (avatarBitmap != null) {
                val inset = if (hasTransparency || needsLightBacking) (size * 0.14f) else 0.dp
                Image(
                    bitmap = avatarBitmap,
                    contentDescription = null,
                    contentScale = if (hasTransparency || needsLightBacking) ContentScale.Fit else ContentScale.Crop,
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(size)
                        .padding(inset),
                )
            } else {
                val isMini = size < 30.dp
                val text = if (size <= 24.dp) initials.take(1) else initials
                val style = if (isMini) {
                    Poste.type.labelStrong.copy(
                        fontSize = (size.value * 0.50f).sp,
                        lineHeight = (size.value * 0.55f).sp,
                    )
                } else {
                    Poste.type.labelStrong
                }
                PosteText(
                    text,
                    style,
                    color = ink,
                    maxLines = 1,
                )
            }
        }
    }
}
