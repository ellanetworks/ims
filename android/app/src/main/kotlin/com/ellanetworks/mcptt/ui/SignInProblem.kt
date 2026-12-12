package com.ellanetworks.mcptt.ui

import androidx.annotation.StringRes
import com.ellanetworks.mcptt.R
import com.ellanetworks.mcptt.auth.Problem

@StringRes
fun Problem.text(): Int = when (this) {
    Problem.NOT_HTTPS -> R.string.sign_in_not_https
    Problem.UNREACHABLE -> R.string.sign_in_unreachable
    Problem.UNTRUSTED -> R.string.sign_in_untrusted
    Problem.NOT_A_PROVIDER -> R.string.sign_in_not_a_provider
    Problem.WRONG_ISSUER -> R.string.sign_in_wrong_issuer
    Problem.REFUSED -> R.string.sign_in_refused
    Problem.NO_MCPTT_ID -> R.string.sign_in_no_mcptt_id
    Problem.EXPIRED -> R.string.sign_in_expired
    Problem.NO_BROWSER -> R.string.sign_in_no_browser
    Problem.UNEXPECTED -> R.string.sign_in_unexpected
    Problem.NOT_AUTHORISED -> R.string.sign_in_not_authorised
}
