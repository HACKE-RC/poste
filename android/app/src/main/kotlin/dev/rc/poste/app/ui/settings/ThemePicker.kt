package dev.rc.poste.app.ui.settings

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import dev.rc.poste.design.CheckBadge
import dev.rc.poste.design.Motion
import dev.rc.poste.design.Poste
import dev.rc.poste.design.PostePalette
import dev.rc.poste.design.PosteText
import dev.rc.poste.design.PosteTheme
import dev.rc.poste.design.Shapes
import dev.rc.poste.design.Space

/**
 * Settings → Appearance: 2×2 grid of live theme cards, each rendered in its OWN palette
 * with a miniature inbox preview, accent pill, and animated selection ring + CheckBadge
 * (modeled directly on Flysha's AppearanceSection).
 */
@Composable
fun ThemePicker(
    selected: PostePalette,
    onSelect: (PostePalette) -> Unit,
    modifier: Modifier = Modifier,
) {
    val rows = remember { PostePalette.entries.chunked(2) }
    Column(
        modifier.fillMaxWidth().selectableGroup(),
        verticalArrangement = Arrangement.spacedBy(Space.s8),
    ) {
        rows.forEach { pair ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(Space.s8)) {
                pair.forEach { palette ->
                    ThemePreviewCard(
                        palette = palette,
                        selected = palette == selected,
                        onClick = { onSelect(palette) },
                        modifier = Modifier.weight(1f),
                    )
                }
            }
        }
    }
}

@Composable
private fun ThemePreviewCard(
    palette: PostePalette,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val reduced = Poste.reducedMotion
    PosteTheme(palette = palette, reducedMotion = reduced) {
        val colors = Poste.colors
        val type = Poste.type
        val interaction = remember { MutableInteractionSource() }
        val pressed by interaction.collectIsPressedAsState()
        val scale by animateFloatAsState(
            if (pressed) 0.98f else 1f,
            Motion.orInstant(reduced, tween(Motion.PRESS)),
            label = "themePress",
        )
        val chosen by animateFloatAsState(
            if (selected) 1f else 0f,
            Motion.orInstant(reduced, Motion.fade()),
            label = "themeChosen",
        )

        Box(
            modifier
                .graphicsLayer { scaleX = scale; scaleY = scale }
                .border(2.dp, colors.accent.copy(alpha = chosen), OUTER)
                .padding(4.dp)
                .clip(INNER)
                .background(colors.canvas)
                .selectable(selected, interaction, indication = null, role = Role.RadioButton, onClick = onClick)
                .padding(Space.s12),
        ) {
            Column {
                // Miniature inbox preview inside the theme's own canvas
                Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                    PosteText("Inbox", type.labelStrong, Modifier.weight(1f), colors.textPrimary, maxLines = 1)
                    CheckBadge(
                        Modifier.graphicsLayer {
                            alpha = chosen
                            scaleX = 0.6f + 0.4f * chosen
                            scaleY = 0.6f + 0.4f * chosen
                        },
                        size = 20.dp,
                    )
                }
                Spacer(Modifier.height(Space.s8))
                Box(Modifier.fillMaxWidth()) {
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .clip(Shapes.small)
                            .background(colors.surfaceRaised)
                            .padding(10.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        // Unread row miniature
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Box(Modifier.size(6.dp).clip(CircleShape).background(colors.accent))
                            Spacer(Modifier.width(6.dp))
                            Box(Modifier.weight(1f).height(6.dp).clip(Shapes.pill).background(colors.textPrimary))
                            Spacer(Modifier.width(12.dp))
                            Box(Modifier.size(8.dp).clip(CircleShape).background(colors.star))
                        }
                        Box(Modifier.fillMaxWidth().height(1.dp).background(colors.separator))
                        // Read row miniature + accent compose pill
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Box(Modifier.weight(0.6f).height(5.dp).clip(Shapes.pill).background(colors.textSecondary.copy(alpha = 0.7f)))
                            Spacer(Modifier.weight(0.2f))
                            Box(
                                Modifier
                                    .size(width = 24.dp, height = 10.dp)
                                    .clip(Shapes.pill)
                                    .background(colors.accent),
                            )
                        }
                    }
                }
                Spacer(Modifier.height(Space.s12))
                PosteText(
                    palette.label,
                    type.labelStrong,
                    Modifier.fillMaxWidth().heightIn(min = 20.dp),
                    color = if (selected) colors.textPrimary else colors.textSecondary,
                    maxLines = 1,
                )
            }
        }
    }
}

private val OUTER = RoundedCornerShape(24.dp)
private val INNER = RoundedCornerShape(20.dp)
