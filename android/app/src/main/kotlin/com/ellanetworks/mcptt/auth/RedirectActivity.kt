package com.ellanetworks.mcptt.auth

import android.app.Activity
import android.content.Intent
import android.os.Bundle
import com.ellanetworks.mcptt.McpttApp
import com.ellanetworks.mcptt.service.SessionService
import com.ellanetworks.mcptt.ui.MainActivity
import kotlinx.coroutines.launch

// RFC 8252 section 7.1
class RedirectActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val app = application as McpttApp
        val uri = intent?.data
        if (uri != null && uri.path == "/oauth2redirect") {
            app.scope.launch {
                app.signIn.complete(uri)
                SessionService.start(app, visible = true)
            }
        }
        startActivity(Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP))
        finish()
    }
}
