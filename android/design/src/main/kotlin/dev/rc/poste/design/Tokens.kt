package dev.rc.poste.design

import androidx.compose.animation.core.CubicBezierEasing
import androidx.compose.animation.core.Easing
import androidx.compose.animation.core.FiniteAnimationSpec
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.tween
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** 4 dp spacing grid matching flysha. */
object Space {
    val s4: Dp = 4.dp
    val s8: Dp = 8.dp
    val s12: Dp = 12.dp
    val s16: Dp = 16.dp
    val s20: Dp = 20.dp
    val s24: Dp = 24.dp
    val s32: Dp = 32.dp
    val s48: Dp = 48.dp

    val screen: Dp = 16.dp
    val trayMargin: Dp = 12.dp
    val cardPadding: Dp = 16.dp
    val touchTarget: Dp = 48.dp
}

/** Corner shapes: generous, contemporary. Depth is surface lightness only. */
object Shapes {
    val card = RoundedCornerShape(24.dp)
    val heroCard = RoundedCornerShape(28.dp)
    val inset = RoundedCornerShape(20.dp)
    val small = RoundedCornerShape(12.dp)
    val sheetTop = RoundedCornerShape(topStart = 32.dp, topEnd = 32.dp)
    val pill = CircleShape
}

/** Motion explains change; nothing moves for decoration. */
object Motion {
    val EmphasizedDecelerate: Easing = CubicBezierEasing(0.05f, 0.7f, 0.1f, 1.0f)
    val Standard: Easing = CubicBezierEasing(0.2f, 0f, 0f, 1f)

    const val PRESS = 100
    const val NAV = 240
    const val FADE = 250
    const val ROLL = 340
    const val MOVE = 300

    fun <T> fade(): FiniteAnimationSpec<T> = tween(FADE, easing = Standard)
    fun <T> move(): FiniteAnimationSpec<T> = tween(MOVE, easing = EmphasizedDecelerate)
    fun <T> change(delay: Int = 0): FiniteAnimationSpec<T> = tween(ROLL, delay, EmphasizedDecelerate)

    fun <T> orInstant(reduced: Boolean, spec: FiniteAnimationSpec<T>): FiniteAnimationSpec<T> =
        if (reduced) snap() else spec
}
