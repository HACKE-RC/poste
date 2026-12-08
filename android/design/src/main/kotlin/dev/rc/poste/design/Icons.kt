package dev.rc.poste.design

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.PathBuilder
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.unit.dp

/**
 * Poste's icon set: 24 dp grid, 1.75 dp round strokes, matching flysha's icon grammar.
 * Decorative icons inherit label grey (gray 11); only status/starred/selected icons carry colour.
 */
object PosteIcons {
    private const val STROKE = 1.75f

    private fun icon(name: String, block: ImageVector.Builder.() -> Unit): ImageVector =
        ImageVector.Builder(name, 24.dp, 24.dp, 24f, 24f).apply(block).build()

    private fun ImageVector.Builder.stroke(width: Float = STROKE, pathBuilder: PathBuilder.() -> Unit) =
        path(
            stroke = SolidColor(Color.White),
            strokeLineWidth = width,
            strokeLineCap = StrokeCap.Round,
            strokeLineJoin = StrokeJoin.Round,
            pathBuilder = pathBuilder,
        )

    private fun ImageVector.Builder.fill(pathBuilder: PathBuilder.() -> Unit) =
        path(fill = SolidColor(Color.White), pathBuilder = pathBuilder)

    private fun ImageVector.Builder.dot(x: Float, y: Float, r: Float = 1.4f) =
        fill {
            moveTo(x - r, y)
            arcTo(r, r, 0f, isMoreThanHalf = true, isPositiveArc = true, x1 = x + r, y1 = y)
            arcTo(r, r, 0f, isMoreThanHalf = true, isPositiveArc = true, x1 = x - r, y1 = y)
            close()
        }

    val Menu: ImageVector by lazy {
        icon("Menu") {
            stroke { moveTo(4.5f, 7f); lineTo(19.5f, 7f) }
            stroke { moveTo(4.5f, 12f); lineTo(16.5f, 12f) }
            stroke { moveTo(4.5f, 17f); lineTo(19.5f, 17f) }
        }
    }

    val Back: ImageVector by lazy {
        icon("Back") {
            stroke { moveTo(19f, 12f); lineTo(5.5f, 12f) }
            stroke { moveTo(11f, 6f); lineTo(5f, 12f); lineTo(11f, 18f) }
        }
    }

    val Close: ImageVector by lazy {
        icon("Close") {
            stroke { moveTo(6.5f, 6.5f); lineTo(17.5f, 17.5f) }
            stroke { moveTo(17.5f, 6.5f); lineTo(6.5f, 17.5f) }
        }
    }

    val More: ImageVector by lazy {
        icon("More") {
            dot(12f, 5.5f)
            dot(12f, 12f)
            dot(12f, 18.5f)
        }
    }

    val Check: ImageVector by lazy {
        icon("Check") {
            stroke { moveTo(5f, 12.5f); lineTo(9.75f, 17f); lineTo(19f, 7f) }
        }
    }

    val Plus: ImageVector by lazy {
        icon("Plus") {
            stroke { moveTo(12f, 5f); lineTo(12f, 19f) }
            stroke { moveTo(5f, 12f); lineTo(19f, 12f) }
        }
    }

    val Minus: ImageVector by lazy {
        icon("Minus") {
            stroke { moveTo(5f, 12f); lineTo(19f, 12f) }
        }
    }

    val ChevronRight: ImageVector by lazy {
        icon("ChevronRight") {
            stroke { moveTo(9.5f, 6f); lineTo(15.5f, 12f); lineTo(9.5f, 18f) }
        }
    }

    val ChevronDown: ImageVector by lazy {
        icon("ChevronDown") {
            stroke { moveTo(6f, 9.5f); lineTo(12f, 15.5f); lineTo(18f, 9.5f) }
        }
    }

    val Search: ImageVector by lazy {
        icon("Search") {
            stroke {
                moveTo(11f, 4.5f)
                arcTo(6.5f, 6.5f, 0f, true, true, 11f, 17.5f)
                arcTo(6.5f, 6.5f, 0f, true, true, 11f, 4.5f)
                close()
            }
            stroke { moveTo(15.8f, 15.8f); lineTo(20f, 20f) }
        }
    }

    val Inbox: ImageVector by lazy {
        icon("Inbox") {
            stroke {
                moveTo(4f, 13f); lineTo(5.8f, 5.8f); quadTo(6.1f, 4.5f, 7.5f, 4.5f)
                lineTo(16.5f, 4.5f); quadTo(17.9f, 4.5f, 18.2f, 5.8f); lineTo(20f, 13f)
                lineTo(20f, 17.5f); quadTo(20f, 19.5f, 18f, 19.5f)
                lineTo(6f, 19.5f); quadTo(4f, 19.5f, 4f, 17.5f); close()
            }
            stroke {
                moveTo(4f, 13f); lineTo(8.5f, 13f); lineTo(9.8f, 15.5f)
                lineTo(14.2f, 15.5f); lineTo(15.5f, 13f); lineTo(20f, 13f)
            }
        }
    }

    val Mail: ImageVector by lazy {
        icon("Mail") {
            stroke {
                moveTo(5f, 5.5f); lineTo(19f, 5.5f); quadTo(20.5f, 5.5f, 20.5f, 7f)
                lineTo(20.5f, 17f); quadTo(20.5f, 18.5f, 19f, 18.5f)
                lineTo(5f, 18.5f); quadTo(3.5f, 18.5f, 3.5f, 17f)
                lineTo(3.5f, 7f); quadTo(3.5f, 5.5f, 5f, 5.5f); close()
            }
            stroke { moveTo(4.2f, 6.8f); lineTo(12f, 12.8f); lineTo(19.8f, 6.8f) }
        }
    }

    val MailOpen: ImageVector by lazy {
        icon("MailOpen") {
            stroke {
                moveTo(3.5f, 9.5f); lineTo(12f, 4f); lineTo(20.5f, 9.5f)
                lineTo(20.5f, 18f); quadTo(20.5f, 19.5f, 19f, 19.5f)
                lineTo(5f, 19.5f); quadTo(3.5f, 19.5f, 3.5f, 18f); close()
            }
            stroke { moveTo(4f, 9.8f); lineTo(12f, 14.5f); lineTo(20f, 9.8f) }
        }
    }

    val Compose: ImageVector by lazy {
        icon("Compose") {
            stroke {
                moveTo(15.5f, 4.5f); lineTo(19.5f, 8.5f); lineTo(9.5f, 18.5f)
                lineTo(5f, 19.5f); lineTo(6f, 15f); close()
            }
            stroke { moveTo(13.2f, 6.8f); lineTo(17.2f, 10.8f) }
        }
    }

    val StarOutline: ImageVector by lazy {
        icon("StarOutline") {
            stroke {
                moveTo(12f, 3.8f); lineTo(14.5f, 8.9f); lineTo(20.1f, 9.7f)
                lineTo(16f, 13.7f); lineTo(17f, 19.3f); lineTo(12f, 16.6f)
                lineTo(7f, 19.3f); lineTo(8f, 13.7f); lineTo(3.9f, 9.7f)
                lineTo(9.5f, 8.9f); close()
            }
        }
    }

    val StarFilled: ImageVector by lazy {
        icon("StarFilled") {
            fill {
                moveTo(12f, 3.5f); lineTo(14.6f, 8.8f); lineTo(20.4f, 9.6f)
                lineTo(16.2f, 13.7f); lineTo(17.2f, 19.5f); lineTo(12f, 16.7f)
                lineTo(6.8f, 19.5f); lineTo(7.8f, 13.7f); lineTo(3.6f, 9.6f)
                lineTo(9.4f, 8.8f); close()
            }
        }
    }

    val Send: ImageVector by lazy {
        icon("Send") {
            stroke {
                moveTo(20.5f, 4f); lineTo(10.5f, 14f)
            }
            stroke {
                moveTo(20.5f, 4f); lineTo(14f, 20.5f); lineTo(10.5f, 14f)
                lineTo(3.5f, 10.5f); close()
            }
        }
    }

    val Draft: ImageVector by lazy {
        icon("Draft") {
            stroke {
                moveTo(6f, 4f); lineTo(14f, 4f); lineTo(18.5f, 8.5f)
                lineTo(18.5f, 18.5f); quadTo(18.5f, 20f, 17f, 20f)
                lineTo(6f, 20f); quadTo(4.5f, 20f, 4.5f, 18.5f)
                lineTo(4.5f, 5.5f); quadTo(4.5f, 4f, 6f, 4f); close()
            }
            stroke { moveTo(13.5f, 4f); lineTo(13.5f, 9f); lineTo(18.5f, 9f) }
            stroke { moveTo(8f, 13f); lineTo(15f, 13f) }
            stroke { moveTo(8f, 16.5f); lineTo(12.5f, 16.5f) }
        }
    }

    val Archive: ImageVector by lazy {
        icon("Archive") {
            stroke {
                moveTo(4f, 5f); lineTo(20f, 5f); quadTo(21f, 5f, 21f, 6f)
                lineTo(21f, 8.5f); quadTo(21f, 9.5f, 20f, 9.5f)
                lineTo(4f, 9.5f); quadTo(3f, 9.5f, 3f, 8.5f)
                lineTo(3f, 6f); quadTo(3f, 5f, 4f, 5f); close()
            }
            stroke {
                moveTo(5f, 9.5f); lineTo(5f, 18f); quadTo(5f, 19.5f, 6.5f, 19.5f)
                lineTo(17.5f, 19.5f); quadTo(19f, 19.5f, 19f, 18f); lineTo(19f, 9.5f)
            }
            stroke { moveTo(9.5f, 13.5f); lineTo(14.5f, 13.5f) }
        }
    }

    val Trash: ImageVector by lazy {
        icon("Trash") {
            stroke { moveTo(4.5f, 7f); lineTo(19.5f, 7f) }
            stroke { moveTo(9.5f, 7f); lineTo(9.5f, 4.5f); lineTo(14.5f, 4.5f); lineTo(14.5f, 7f) }
            stroke { moveTo(6.5f, 7f); lineTo(7.5f, 19.5f); lineTo(16.5f, 19.5f); lineTo(17.5f, 7f) }
            stroke { moveTo(10.5f, 10.5f); lineTo(10.5f, 16f) }
            stroke { moveTo(13.5f, 10.5f); lineTo(13.5f, 16f) }
        }
    }

    val Reply: ImageVector by lazy {
        icon("Reply") {
            stroke { moveTo(9.5f, 7f); lineTo(4.5f, 12f); lineTo(9.5f, 17f) }
            stroke { moveTo(5f, 12f); lineTo(14.5f, 12f); curveTo(18.5f, 12f, 20f, 14.5f, 20f, 18.5f) }
        }
    }

    val ReplyAll: ImageVector by lazy {
        icon("ReplyAll") {
            stroke { moveTo(8.5f, 7f); lineTo(3.5f, 12f); lineTo(8.5f, 17f) }
            stroke { moveTo(13f, 7f); lineTo(8f, 12f); lineTo(13f, 17f) }
            stroke { moveTo(8.5f, 12f); lineTo(15.5f, 12f); curveTo(19f, 12f, 20.5f, 14.5f, 20.5f, 18.5f) }
        }
    }

    val Forward: ImageVector by lazy {
        icon("Forward") {
            stroke { moveTo(14.5f, 7f); lineTo(19.5f, 12f); lineTo(14.5f, 17f) }
            stroke { moveTo(19f, 12f); lineTo(9.5f, 12f); curveTo(5.5f, 12f, 4f, 14.5f, 4f, 18.5f) }
        }
    }

    val Attachment: ImageVector by lazy {
        icon("Attachment") {
            stroke {
                moveTo(16.5f, 7.5f); lineTo(9.2f, 14.8f)
                curveTo(7.8f, 16.2f, 9.9f, 18.3f, 11.3f, 16.9f)
                lineTo(18.5f, 9.7f)
                curveTo(21f, 7.2f, 17.3f, 3.5f, 14.8f, 6f)
                lineTo(7.1f, 13.7f)
                curveTo(4.2f, 16.6f, 8.5f, 20.9f, 11.4f, 18f)
                lineTo(17.5f, 11.9f)
            }
        }
    }

    val Clock: ImageVector by lazy {
        icon("Clock") {
            stroke {
                moveTo(12f, 4f)
                arcTo(8f, 8f, 0f, true, true, 12f, 20f)
                arcTo(8f, 8f, 0f, true, true, 12f, 4f)
                close()
            }
            stroke { moveTo(12f, 7.5f); lineTo(12f, 12f); lineTo(15f, 14f) }
        }
    }

    val Folder: ImageVector by lazy {
        icon("Folder") {
            stroke {
                moveTo(3.5f, 7f); quadTo(3.5f, 5.5f, 5f, 5.5f); lineTo(9.5f, 5.5f)
                lineTo(11.5f, 8f); lineTo(19f, 8f); quadTo(20.5f, 8f, 20.5f, 9.5f)
                lineTo(20.5f, 17.5f); quadTo(20.5f, 19f, 19f, 19f)
                lineTo(5f, 19f); quadTo(3.5f, 19f, 3.5f, 17.5f); close()
            }
        }
    }

    val Label: ImageVector by lazy {
        icon("Label") {
            stroke {
                moveTo(4f, 7.5f); quadTo(4f, 6f, 5.5f, 6f); lineTo(14.5f, 6f)
                lineTo(20f, 12f); lineTo(14.5f, 18f); lineTo(5.5f, 18f)
                quadTo(4f, 18f, 4f, 16.5f); close()
            }
        }
    }

    val Settings: ImageVector by lazy {
        icon("Settings") {
            stroke {
                moveTo(12f, 9f)
                arcTo(3f, 3f, 0f, true, true, 12f, 15f)
                arcTo(3f, 3f, 0f, true, true, 12f, 9f)
                close()
            }
            stroke {
                moveTo(12f, 3.5f); lineTo(12f, 5.5f)
                moveTo(12f, 18.5f); lineTo(12f, 20.5f)
                moveTo(3.5f, 12f); lineTo(5.5f, 12f)
                moveTo(18.5f, 12f); lineTo(20.5f, 12f)
                moveTo(6f, 6f); lineTo(7.4f, 7.4f)
                moveTo(16.6f, 16.6f); lineTo(18f, 18f)
                moveTo(18f, 6f); lineTo(16.6f, 7.4f)
                moveTo(7.4f, 16.6f); lineTo(6f, 18f)
            }
        }
    }

    val SelectAll: ImageVector by lazy {
        icon("SelectAll") {
            stroke { moveTo(7f, 3.5f); lineTo(3.5f, 3.5f); lineTo(3.5f, 7f) }
            stroke { moveTo(11f, 3.5f); lineTo(14f, 3.5f) }
            stroke { moveTo(18f, 3.5f); lineTo(20.5f, 3.5f); lineTo(20.5f, 7f) }
            stroke { moveTo(3.5f, 11f); lineTo(3.5f, 14f) }
            stroke { moveTo(3.5f, 18f); lineTo(3.5f, 20.5f); lineTo(7f, 20.5f) }
            stroke { moveTo(11f, 20.5f); lineTo(14f, 20.5f) }
            stroke { moveTo(18f, 20.5f); lineTo(20.5f, 20.5f); lineTo(20.5f, 18f) }
            stroke { moveTo(20.5f, 11f); lineTo(20.5f, 14f) }
            stroke { moveTo(8f, 12f); lineTo(11.5f, 15.5f); lineTo(17f, 9.5f) }
        }
    }

    val Person: ImageVector by lazy {
        icon("Person") {
            stroke {
                moveTo(12f, 4.5f)
                arcTo(3.75f, 3.75f, 0f, true, true, 12f, 12f)
                arcTo(3.75f, 3.75f, 0f, true, true, 12f, 4.5f)
                close()
            }
            stroke {
                moveTo(5f, 19.75f)
                curveTo(5.5f, 16f, 8.5f, 14f, 12f, 14f)
                curveTo(15.5f, 14f, 18.5f, 16f, 19f, 19.75f)
            }
        }
    }

    val Shield: ImageVector by lazy {
        icon("Shield") {
            stroke {
                moveTo(12f, 3.5f); lineTo(19f, 6.2f); lineTo(19f, 11.8f)
                curveTo(19f, 16f, 16f, 18.8f, 12f, 20.5f)
                curveTo(8f, 18.8f, 5f, 16f, 5f, 11.8f)
                lineTo(5f, 6.2f); close()
            }
        }
    }

    val EyeOff: ImageVector by lazy {
        icon("EyeOff") {
            stroke { moveTo(4f, 4f); lineTo(20f, 20f) }
            stroke {
                moveTo(10.2f, 6.3f)
                curveTo(10.8f, 6.1f, 11.4f, 6f, 12f, 6f)
                curveTo(16.8f, 6f, 20.5f, 12f, 20.5f, 12f)
                curveTo(19.6f, 13.5f, 18.5f, 14.8f, 17.2f, 15.8f)
            }
            stroke {
                moveTo(6.8f, 8.2f)
                curveTo(5.2f, 9.4f, 4.1f, 11f, 3.5f, 12f)
                curveTo(3.5f, 12f, 7.2f, 18f, 12f, 18f)
                curveTo(13.2f, 18f, 14.3f, 17.6f, 15.3f, 17f)
            }
        }
    }

    val Code: ImageVector by lazy {
        icon("Code") {
            stroke { moveTo(8.5f, 7.5f); lineTo(4f, 12f); lineTo(8.5f, 16.5f) }
            stroke { moveTo(15.5f, 7.5f); lineTo(20f, 12f); lineTo(15.5f, 16.5f) }
            stroke { moveTo(13.5f, 5.5f); lineTo(10.5f, 18.5f) }
        }
    }

    val Refresh: ImageVector by lazy {
        icon("Refresh") {
            stroke {
                moveTo(19.5f, 10.5f)
                arcTo(7.5f, 7.5f, 0f, false, false, 6f, 7.8f)
                moveTo(19.5f, 5.5f); lineTo(19.5f, 10.5f); lineTo(14.5f, 10.5f)
            }
            stroke {
                moveTo(4.5f, 13.5f)
                arcTo(7.5f, 7.5f, 0f, false, false, 18f, 16.2f)
                moveTo(4.5f, 18.5f); lineTo(4.5f, 13.5f); lineTo(9.5f, 13.5f)
            }
        }
    }

    val Share: ImageVector by lazy {
        icon("Share") {
            stroke { moveTo(12f, 15f); lineTo(12f, 4.5f) }
            stroke { moveTo(8f, 8.5f); lineTo(12f, 4.5f); lineTo(16f, 8.5f) }
            stroke {
                moveTo(5f, 13.5f); lineTo(5f, 18f); quadTo(5f, 19.5f, 6.5f, 19.5f)
                lineTo(17.5f, 19.5f); quadTo(19f, 19.5f, 19f, 18f); lineTo(19f, 13.5f)
            }
        }
    }

    val ExternalLink: ImageVector by lazy {
        icon("ExternalLink") {
            stroke { moveTo(14f, 4.5f); lineTo(19.5f, 4.5f); lineTo(19.5f, 10f) }
            stroke { moveTo(11f, 13f); lineTo(19.5f, 4.5f) }
            stroke {
                moveTo(18f, 13.5f); lineTo(18f, 18f); quadTo(18f, 19.5f, 16.5f, 19.5f)
                lineTo(6f, 19.5f); quadTo(4.5f, 19.5f, 4.5f, 18f)
                lineTo(4.5f, 7.5f); quadTo(4.5f, 6f, 6f, 6f); lineTo(10.5f, 6f)
            }
        }
    }

    val Image: ImageVector by lazy {
        icon("Image") {
            stroke {
                moveTo(5.5f, 5f); lineTo(18.5f, 5f); quadTo(20f, 5f, 20f, 6.5f)
                lineTo(20f, 17.5f); quadTo(20f, 19f, 18.5f, 19f)
                lineTo(5.5f, 19f); quadTo(4f, 19f, 4f, 17.5f)
                lineTo(4f, 6.5f); quadTo(4f, 5f, 5.5f, 5f); close()
            }
            stroke { moveTo(4.5f, 16f); lineTo(9.5f, 11f); lineTo(14f, 15.5f) }
            stroke { moveTo(12.5f, 14f); lineTo(15f, 11.5f); lineTo(19.5f, 16f) }
            dot(15.5f, 8.5f, 1.3f)
        }
    }

    val Outbox: ImageVector by lazy {
        icon("Outbox") {
            stroke {
                moveTo(4f, 13f); lineTo(5.8f, 5.8f); quadTo(6.1f, 4.5f, 7.5f, 4.5f)
                lineTo(16.5f, 4.5f); quadTo(17.9f, 4.5f, 18.2f, 5.8f); lineTo(20f, 13f)
                lineTo(20f, 17.5f); quadTo(20f, 19.5f, 18f, 19.5f)
                lineTo(6f, 19.5f); quadTo(4f, 19.5f, 4f, 17.5f); close()
            }
            stroke { moveTo(12f, 13.5f); lineTo(12f, 7.5f) }
            stroke { moveTo(9.5f, 10f); lineTo(12f, 7.5f); lineTo(14.5f, 10f) }
        }
    }
}
