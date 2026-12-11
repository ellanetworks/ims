package com.ellanetworks.mcptt.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.ui.Modifier
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onRoot
import com.ellanetworks.mcptt.call.GroupEmergency
import com.ellanetworks.mcptt.ui.theme.EllaTheme
import com.ellanetworks.mcptt.ui.theme.Spacing
import com.ellanetworks.mcptt.ui.theme.ThemeMode
import com.github.takahirom.roborazzi.captureRoboImage
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.ParameterizedRobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode

private const val GROUP = "sip:fire@mcptt.example"

@RunWith(ParameterizedRobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
@Config(sdk = [35], qualifiers = "w360dp-h360dp-xxhdpi")
class EmergencyScreenshotTest(private val mode: ThemeMode) {
    @get:Rule
    val compose = createComposeRule()

    @Test
    fun screenshot() {
        val byAlice = GroupEmergency("sip:alice@mcptt.example")
        compose.setContent {
            EllaTheme(mode) {
                Surface(color = MaterialTheme.colorScheme.background) {
                    Column(Modifier.padding(Spacing.m), verticalArrangement = Arrangement.spacedBy(Spacing.m)) {
                        EmergencyBanner(GROUP, byAlice, user = false, inCall = false, onCancel = {})
                        EmergencyBanner(GROUP, byAlice, user = true, inCall = true, onCancel = {})
                        EmergencyBanner(GROUP, null, user = true, inCall = false, onCancel = {})
                        EmergencyButton(onClick = {})
                    }
                }
            }
        }
        compose.onRoot().captureRoboImage("emergency/controls_${mode.name.lowercase()}.png")
    }

    companion object {
        @JvmStatic
        @ParameterizedRobolectricTestRunner.Parameters(name = "{0}")
        fun modes(): List<Array<Any?>> = listOf(ThemeMode.LIGHT, ThemeMode.DARK).map { arrayOf(it) }
    }
}
