package net.ikoro.healthvault.store

import kotlinx.serialization.Serializable
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/**
 * A Cloudflare Access service token, bound to the one server that may receive it. It lets a request
 * through Access; HealthVault's own sign-in still applies behind it. See docs/adr/ADR-024.
 */
@Serializable
data class AccessServiceToken(val serverUrl: String, val clientId: String, val clientSecret: String) {

    fun belongsTo(url: HttpUrl): Boolean {
        val server = serverUrl.toHttpUrlOrNull() ?: return false
        return url.hasOriginOf(server)
    }

    /** A data class prints every field, and a log must never contain the secret. */
    override fun toString(): String = "AccessServiceToken"
}

internal fun HttpUrl.hasOriginOf(other: HttpUrl): Boolean =
    scheme == other.scheme && host == other.host && port == other.port

sealed interface ServiceTokenInput {
    /** [token] is null when the server needs no token. */
    data class Valid(val token: AccessServiceToken?) : ServiceTokenInput
    data object Incomplete : ServiceTokenInput
    data object InvalidCharacters : ServiceTokenInput
}

/**
 * Checks what the owner typed. An empty secret keeps the [saved] one, but only for the same server and
 * client ID, so that a changed address can't receive a saved secret.
 */
fun serviceTokenFrom(serverUrl: String, clientId: String, clientSecret: String, saved: AccessServiceToken?): ServiceTokenInput {
    val id = clientId.trim()
    val secret = clientSecret.trim().ifEmpty {
        saved?.takeIf { it.serverUrl == serverUrl && it.clientId == id }?.clientSecret.orEmpty()
    }
    return when {
        id.isEmpty() && secret.isEmpty() -> ServiceTokenInput.Valid(null)
        id.isEmpty() || secret.isEmpty() -> ServiceTokenInput.Incomplete
        // OkHttp puts a rejected header value in its exception text, so reject it here first.
        !(id + secret).all { it in '!'..'~' } -> ServiceTokenInput.InvalidCharacters
        else -> ServiceTokenInput.Valid(AccessServiceToken(serverUrl, id, secret))
    }
}
