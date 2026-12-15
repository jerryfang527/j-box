package io.jbox.client.ui.theme

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Switch
import androidx.compose.material3.SwitchDefaults
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

object JBoxPalette {
    val DarkBgTop = Color(0xFF141C2E)
    val DarkBgBottom = Color(0xFF0B101D)
    val DarkTopBar = Color(0xFF172034)
    val DarkCard = Color(0xFF283244)
    val DarkCardBorder = Color(0xFF39455C)
    val DarkPillTrack = Color(0xFF1E2738)
    val DarkPillActive = Color(0xFF536280)
    val DarkTextPrimary = Color(0xFFF1F5F9)
    val DarkTextSecondary = Color(0xFF94A3B8)

    val LightBgTop = Color(0xFFF1F5F9)
    val LightBgBottom = Color(0xFFE2E8F0)
    val LightCard = Color(0xFFFFFFFF)
    val LightCardBorder = Color(0xFFCBD5E1)
    val LightPillTrack = Color(0xFFE2E8F0)
    val LightPillActive = Color(0xFF3B82F6)
    val LightTextPrimary = Color(0xFF0F172A)
    val LightTextSecondary = Color(0xFF64748B)

    val Emerald = Color(0xFF34C759)
    val AccentBlue = Color(0xFF60A5FA)
    val WarningOrange = Color(0xFFF59E0B)
    val ErrorRed = Color(0xFFF87171)
}

private val DarkColors = darkColorScheme(
    primary = JBoxPalette.DarkPillActive,
    onPrimary = Color.White,
    secondary = JBoxPalette.Emerald,
    background = JBoxPalette.DarkBgBottom,
    onBackground = JBoxPalette.DarkTextPrimary,
    surface = JBoxPalette.DarkCard,
    onSurface = JBoxPalette.DarkTextPrimary,
    surfaceVariant = JBoxPalette.DarkPillTrack,
    onSurfaceVariant = JBoxPalette.DarkTextSecondary,
    outline = JBoxPalette.DarkCardBorder,
    error = JBoxPalette.ErrorRed
)

private val LightColors = lightColorScheme(
    primary = JBoxPalette.LightPillActive,
    onPrimary = Color.White,
    secondary = JBoxPalette.Emerald,
    background = JBoxPalette.LightBgBottom,
    onBackground = JBoxPalette.LightTextPrimary,
    surface = JBoxPalette.LightCard,
    onSurface = JBoxPalette.LightTextPrimary,
    surfaceVariant = JBoxPalette.LightPillTrack,
    onSurfaceVariant = JBoxPalette.LightTextSecondary,
    outline = JBoxPalette.LightCardBorder,
    error = Color(0xFFDC2626)
)

@Composable
fun JBoxTheme(
    themeMode: String = "system",
    content: @Composable () -> Unit
) {
    val isDark = when (themeMode) {
        "dark" -> true
        "light" -> false
        else -> isSystemInDarkTheme()
    }
    MaterialTheme(
        colorScheme = if (isDark) DarkColors else LightColors,
        content = content
    )
}

@Composable
fun jboxBackgroundBrush(backgroundEnabled: Boolean): Brush {
    val isDark = MaterialTheme.colorScheme.background == JBoxPalette.DarkBgBottom
    return if (isDark) {
        if (backgroundEnabled) {
            Brush.verticalGradient(listOf(JBoxPalette.DarkBgTop, JBoxPalette.DarkBgBottom))
        } else {
            Brush.verticalGradient(listOf(JBoxPalette.DarkBgBottom, JBoxPalette.DarkBgBottom))
        }
    } else {
        Brush.verticalGradient(listOf(JBoxPalette.LightBgTop, JBoxPalette.LightBgBottom))
    }
}

@Composable
fun GlassCard(
    modifier: Modifier = Modifier,
    content: @Composable ColumnScope.() -> Unit
) {
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(22.dp),
        color = MaterialTheme.colorScheme.surface.copy(alpha = 0.88f),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.55f))
    ) {
        Column(
            modifier = Modifier.padding(16.dp),
            content = content
        )
    }
}

@Composable
fun PillSegmentedControl(
    items: List<String>,
    selectedIndex: Int,
    onSelect: (Int) -> Unit,
    modifier: Modifier = Modifier,
    compact: Boolean = false
) {
    Row(
        modifier = modifier
            .clip(CircleShape)
            .background(MaterialTheme.colorScheme.surfaceVariant)
            .border(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.5f), CircleShape)
            .padding(3.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        items.forEachIndexed { idx, label ->
            val selected = idx == selectedIndex
            Box(
                modifier = Modifier
                    .then(if (compact) Modifier else Modifier.weight(1f))
                    .clip(CircleShape)
                    .background(if (selected) MaterialTheme.colorScheme.primary else Color.Transparent)
                    .clickable { onSelect(idx) }
                    .padding(horizontal = if (compact) 11.dp else 10.dp, vertical = if (compact) 6.dp else 9.dp),
                contentAlignment = Alignment.Center
            ) {
                Text(
                    text = label,
                    fontSize = if (compact) 13.sp else 14.sp,
                    fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                    color = if (selected) Color.White else MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1
                )
            }
        }
    }
}

@Composable
fun EmeraldSwitch(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit
) {
    Switch(
        checked = checked,
        onCheckedChange = onCheckedChange,
        colors = SwitchDefaults.colors(
            checkedThumbColor = Color.White,
            checkedTrackColor = JBoxPalette.Emerald,
            uncheckedThumbColor = Color.White,
            uncheckedTrackColor = MaterialTheme.colorScheme.outline.copy(alpha = 0.7f),
            uncheckedBorderColor = Color.Transparent
        )
    )
}

@Composable
fun TopCapsuleToast(text: String) {
    Surface(
        shape = CircleShape,
        color = MaterialTheme.colorScheme.surface.copy(alpha = 0.96f),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline),
        shadowElevation = 8.dp
    ) {
        Text(
            text = text,
            color = MaterialTheme.colorScheme.onSurface,
            fontSize = 14.sp,
            fontWeight = FontWeight.Medium,
            modifier = Modifier.padding(horizontal = 20.dp, vertical = 10.dp)
        )
    }
}
