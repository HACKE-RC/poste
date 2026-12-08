package dev.rc.poste.design

import org.junit.Assert.assertTrue
import org.junit.Test

class ColorScaleTest {
    @Test
    fun allPalettesMeetWcagAAOnSurfacesAndAccentButtons() {
        for (palette in PostePalette.entries) {
            val c = PosteColors.of(palette)
            val surfaces = listOf(
                "canvas" to c.canvas,
                "surface" to c.surface,
                "surfaceRaised" to c.surfaceRaised,
                "focusCard" to c.focusCard,
            )
            for ((name, bg) in surfaces) {
                val primaryRatio = Apca.wcagRatio(c.textPrimary, bg)
                val secondaryRatio = Apca.wcagRatio(c.textSecondary, bg)
                assertTrue("${palette.label} textPrimary on $name: $primaryRatio", primaryRatio >= 7.0)
                assertTrue("${palette.label} textSecondary on $name: $secondaryRatio", secondaryRatio >= 4.5)
            }
            val onAccentRatio = Apca.wcagRatio(c.onAccent, c.accent)
            assertTrue("${palette.label} onAccent on accent: $onAccentRatio", onAccentRatio >= 4.5)

            val accentTextRatio = Apca.wcagRatio(c.accentText, c.surfaceRaised)
            assertTrue("${palette.label} accentText on surfaceRaised: $accentTextRatio", accentTextRatio >= 4.5)

            val positiveRatio = Apca.wcagRatio(c.positive, c.positiveContainer)
            val warningRatio = Apca.wcagRatio(c.warning, c.warningContainer)
            val dangerRatio = Apca.wcagRatio(c.danger, c.dangerContainer)
            assertTrue("${palette.label} positive pill: $positiveRatio", positiveRatio >= 4.5)
            assertTrue("${palette.label} warning pill: $warningRatio", warningRatio >= 4.5)
            assertTrue("${palette.label} danger pill: $dangerRatio", dangerRatio >= 4.5)

            val dangerBtnRatio = Apca.wcagRatio(c.canvas, c.danger)
            assertTrue("${palette.label} destructive button: $dangerBtnRatio", dangerBtnRatio >= 4.5)
        }
    }
}
