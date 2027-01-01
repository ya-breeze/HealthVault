package net.ikoro.healthvault.api

import kotlinx.serialization.Serializable
import net.ikoro.healthvault.store.SecureStore
import okhttp3.Cookie
import okhttp3.CookieJar
import okhttp3.HttpUrl
import okhttp3.Interceptor

/**
 * A plain-data mirror of the fields of okhttp3.Cookie that matter for
 * persistence and re-matching. kotlinx.serialization can't serialize
 * okhttp3.Cookie directly, and round-tripping through Cookie.toString() /
 * Cookie.parse() is fragile (parse() needs a base URL to default an
 * unspecified Domain attribute, and toString()'s format is not a documented
 * contract) — so this stores the fields explicitly and rebuilds an
 * okhttp3.Cookie with Cookie.Builder on load.
 */
@Serializable
data class PersistedCookie(
    val name: String,
    val value: String,
    val expiresAtMillis: Long,
    val domain: String,
    val hostOnly: Boolean,
    val path: String,
    val secure: Boolean,
    val httpOnly: Boolean,
)

fun Cookie.toPersisted(): PersistedCookie = PersistedCookie(
    name = name,
    value = value,
    expiresAtMillis = expiresAt,
    domain = domain,
    hostOnly = hostOnly,
    path = path,
    secure = secure,
    httpOnly = httpOnly,
)

fun PersistedCookie.toCookie(): Cookie {
    val builder = Cookie.Builder()
        .name(name)
        .value(value)
        .expiresAt(expiresAtMillis)
        .path(path)
    if (hostOnly) builder.hostOnlyDomain(domain) else builder.domain(domain)
    if (secure) builder.secure()
    if (httpOnly) builder.httpOnly()
    return builder.build()
}

/**
 * A persistent CookieJar backed by SecureStore. Domain, path and expiry
 * matching is delegated to okhttp3.Cookie.matches(url), which already
 * implements the RFC 6265 semantics this needs — in particular, kin-core's
 * SetRefreshCookie scopes kin_refresh to Path=/api/auth/refresh
 * (backend/pkg/server/auth.go), and matches() is what keeps that cookie off
 * every other request, including GET /api/summary/today.
 *
 * Every mutation writes through to SecureStore synchronously, before this
 * call returns — a widget update runs in a freshly started process almost
 * every time, so a rotated cookie that isn't durably written before the
 * process is killed is gone forever.
 */
class SessionCookieJar(private val secureStore: SecureStore) : CookieJar {

    private val lock = Any()
    private val requestGeneration = ThreadLocal<Long>()
    private val storedCookies: MutableList<Cookie> =
        secureStore.loadCookies().map { it.toCookie() }.toMutableList()

    override fun saveFromResponse(url: HttpUrl, cookies: List<Cookie>) {
        // Access answers a service token with its own session cookies. Every request carries the
        // token, so storing them would only cost a disk write and outlive a revoked token.
        val sessionCookies = cookies.filterNot { it.name.startsWith("CF_") }
        if (sessionCookies.isEmpty()) return
        synchronized(lock) {
            val generation = requestGeneration.get()
            if (generation != null && !secureStore.isCurrentSession(generation)) return
            val updated = storedCookies.toMutableList()
            for (cookie in sessionCookies) {
                updated.removeAll { existing ->
                    existing.name == cookie.name && existing.domain == cookie.domain && existing.path == cookie.path
                }
                // expiresAt <= now is okhttp's own convention for "delete
                // this cookie" (a Set-Cookie with Max-Age=0 or a past
                // Expires), so honour it as a removal rather than storing an
                // already-dead cookie.
                if (cookie.expiresAt > System.currentTimeMillis()) {
                    updated.add(cookie)
                }
            }
            if (secureStore.saveCookies(updated.map { it.toPersisted() }, generation)) {
                storedCookies.clear()
                storedCookies.addAll(updated)
            }
        }
    }

    override fun loadForRequest(url: HttpUrl): List<Cookie> {
        synchronized(lock) {
            val generation = requestGeneration.get()
            if (generation != null && !secureStore.isCurrentSession(generation)) return emptyList()
            val now = System.currentTimeMillis()
            val hadExpired = storedCookies.removeAll { it.expiresAt <= now }
            if (hadExpired) persistLocked(generation)
            return storedCookies.filter { it.matches(url) }
        }
    }

    /** Used by sign-out: drops every cookie, including the refresh token. */
    fun clear() {
        synchronized(lock) {
            storedCookies.clear()
            persistLocked()
        }
    }

    /**
     * Drops the process-local copy after SecureStore.clearSession() has
     * already removed the durable jar atomically with the credentials.
     * Persisting an empty jar again would split sign-out back into two disk
     * commits and recreate the process-death window that atomic clear avoids.
     */
    fun clearInMemory() {
        synchronized(lock) {
            storedCookies.clear()
        }
    }

    /**
     * Pins every cookie read/write made by one OkHttp call to the session that
     * started it. Application interceptors wrap redirects and nested refresh
     * calls, so a late response from an old account cannot overwrite the new
     * account's tokens after sign-out/sign-in.
     */
    fun sessionGenerationInterceptor(): Interceptor = Interceptor { chain ->
        val inherited = requestGeneration.get()
        val generation = inherited ?: secureStore.currentSessionGeneration
        withSessionGeneration(generation) { chain.proceed(chain.request()) }
    }

    internal val pinnedSessionGeneration: Long get() = requestGeneration.get() ?: secureStore.currentSessionGeneration

    internal fun <T> withSessionGeneration(generation: Long, block: () -> T): T {
        val previous = requestGeneration.get()
        requestGeneration.set(generation)
        return try {
            block()
        } finally {
            if (previous == null) requestGeneration.remove() else requestGeneration.set(previous)
        }
    }

    private fun persistLocked(expectedSessionGeneration: Long? = null) {
        secureStore.saveCookies(storedCookies.map { it.toPersisted() }, expectedSessionGeneration)
    }
}
