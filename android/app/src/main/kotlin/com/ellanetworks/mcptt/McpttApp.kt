package com.ellanetworks.mcptt

import android.app.Application
import com.ellanetworks.mcptt.auth.SignIn
import com.ellanetworks.mcptt.settings.userSettingsStore
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob

class McpttApp : Application() {
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
    val settings by lazy { userSettingsStore(this) }
    val signIn by lazy { SignIn(this) }
    val sessions by lazy { Sessions(this, settings, signIn) }
}
