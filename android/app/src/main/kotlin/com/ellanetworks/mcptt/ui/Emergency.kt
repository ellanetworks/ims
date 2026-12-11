package com.ellanetworks.mcptt.ui

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.size
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Warning
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import com.ellanetworks.mcptt.R
import com.ellanetworks.mcptt.call.EmergencyRefusal
import com.ellanetworks.mcptt.call.GroupEmergency
import com.ellanetworks.mcptt.call.groupName
import com.ellanetworks.mcptt.ui.theme.Spacing

// TS 24.379 clause 10.1.1.2.1.2
// TS 24.379 clause 12.1.1.3
@Composable
internal fun emergencyText(group: String, emergency: GroupEmergency?, user: Boolean): String {
    val lines = listOfNotNull(
        emergency?.let { e ->
            e.initiator?.let { stringResource(R.string.emergency_by, groupName(group), alias(it)) } ?: stringResource(R.string.emergency_in, groupName(group))
        },
        if (user) stringResource(R.string.emergency_you) else null,
    )
    return lines.joinToString("\n")
}

@Composable
internal fun EmergencyBanner(group: String, emergency: GroupEmergency?, user: Boolean, inCall: Boolean, onCancel: () -> Unit, modifier: Modifier = Modifier) {
    val action = when {
        inCall -> stringResource(R.string.emergency_cancel)
        user -> stringResource(R.string.emergency_clear)
        else -> null
    }
    Banner(
        emergencyText(group, emergency, user),
        MaterialTheme.colorScheme.errorContainer,
        MaterialTheme.colorScheme.onErrorContainer,
        action,
        onCancel.takeIf { action != null },
        modifier,
    )
}

@Composable
internal fun EmergencyButton(onClick: () -> Unit, modifier: Modifier = Modifier) {
    OutlinedButton(
        onClick = onClick,
        modifier = modifier.fillMaxWidth().heightIn(min = Spacing.fieldTarget),
        colors = ButtonDefaults.outlinedButtonColors(contentColor = MaterialTheme.colorScheme.error),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.error),
    ) {
        Icon(Icons.Rounded.Warning, contentDescription = null)
        Spacer(Modifier.size(Spacing.s))
        Text(stringResource(R.string.emergency), style = MaterialTheme.typography.labelLarge)
    }
}

@Composable
internal fun EmergencyConfirm(group: String, onConfirm: () -> Unit, onDismiss: () -> Unit, modifier: Modifier = Modifier) {
    AlertDialog(
        onDismissRequest = onDismiss,
        modifier = modifier,
        icon = { Icon(Icons.Rounded.Warning, contentDescription = null, tint = MaterialTheme.colorScheme.error) },
        title = { Text(stringResource(R.string.emergency_start_title)) },
        text = { Text(stringResource(R.string.emergency_start_text, groupName(group))) },
        confirmButton = {
            TextButton(onClick = onConfirm, colors = ButtonDefaults.textButtonColors(contentColor = MaterialTheme.colorScheme.error)) {
                Text(stringResource(R.string.emergency_start))
            }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.cancel)) } },
    )
}

// TS 24.379 clause 6.2.8.1.5
@Composable
internal fun EmergencyRefusal.reason(): String = when {
    error != null -> stringResource(R.string.emergency_failed)
    status == FORBIDDEN && cancel -> stringResource(R.string.emergency_cancel_not_allowed)
    status == FORBIDDEN -> stringResource(R.string.emergency_not_allowed)
    else -> stringResource(R.string.emergency_failed)
}

internal const val FORBIDDEN = 403
