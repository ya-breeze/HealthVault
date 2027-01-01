package net.ikoro.healthvault.api

import net.ikoro.healthvault.R
import net.ikoro.healthvault.store.AccessServiceToken
import net.ikoro.healthvault.store.ServiceTokenInput
import net.ikoro.healthvault.store.FakeSharedPreferences
import net.ikoro.healthvault.store.SecureStore
import net.ikoro.healthvault.store.serviceTokenFrom
import net.ikoro.healthvault.ui.checkAndSaveServiceToken
import net.ikoro.healthvault.ui.signIn
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

private const val ID = "phone.access"
private const val SECRET = "secret-value"

class ServiceTokenTest {

    private val server = MockWebServer()
    private val origin by lazy { server.url("/").toString().trimEnd('/') }
    private val store = SecureStore(FakeSharedPreferences())
    private val api by lazy { HealthVaultApi(store, SessionCookieJar(store)) }

    @After
    fun tearDown() = server.shutdown()

    private fun savedSession(token: AccessServiceToken?) = store.saveSession(origin, "alice", "password", token)
    private fun RecordedRequest.token() = getHeader("CF-Access-Client-Id") to getHeader("CF-Access-Client-Secret")
    private fun rejection() = MockResponse().setResponseCode(302)
        .setHeader("Location", "https://team.cloudflareaccess.com/cdn-cgi/access/login")

    @Test
    fun `requests, refreshes and retries carry the stored token`() {
        savedSession(AccessServiceToken(origin, ID, SECRET))
        server.enqueue(MockResponse().setResponseCode(401))
        server.enqueue(MockResponse().setResponseCode(200))
        server.enqueue(MockResponse().setResponseCode(500))
        api.summaryToday()
        val requests = List(3) { server.takeRequest() }
        assertEquals("/api/auth/refresh", requests[1].path)
        requests.forEach { assertEquals(ID to SECRET, it.token()) }
    }

    @Test
    fun `a redirect to another origin does not receive the token`() {
        MockWebServer().use { other ->
            other.enqueue(MockResponse().setResponseCode(500))
            server.enqueue(MockResponse().setResponseCode(302).setHeader("Location", other.url("/elsewhere")))
            savedSession(AccessServiceToken(origin, ID, SECRET))
            api.summaryToday()
            assertEquals(ID to SECRET, server.takeRequest().token())
            assertEquals(null to null, other.takeRequest().token())
        }
    }

    @Test
    fun `a stored token is not sent to a different server`() {
        savedSession(AccessServiceToken("https://health.example", ID, SECRET))
        server.enqueue(MockResponse().setResponseCode(500))
        api.summaryToday()
        assertEquals(null to null, server.takeRequest().token())
    }

    @Test
    fun `sign-in uses the entered token, or none when the fields are empty`() {
        store.serviceToken = AccessServiceToken(origin, "old", "old")
        repeat(2) { server.enqueue(MockResponse().setResponseCode(200)) }
        api.login(origin, "alice", "password", AccessServiceToken(origin, ID, SECRET))
        api.login(origin, "alice", "password", null)
        assertEquals(ID to SECRET, server.takeRequest().token())
        assertEquals(null to null, server.takeRequest().token())
    }

    @Test
    fun `setup refuses a rejected token before it sends the password`() {
        repeat(2) { server.enqueue(rejection()) }
        val result = signIn(api, store, origin, "alice", "password", AccessServiceToken(origin, ID, SECRET))
        assertEquals(ApiResult.AccessChallenge, result)
        assertEquals(listOf("/", "/"), List(server.requestCount) { server.takeRequest().path })
        assertNull(store.serviceToken)
        assertNull(store.username)
    }

    @Test
    fun `setup saves the accepted token with the session`() {
        server.enqueue(rejection())
        repeat(2) { server.enqueue(MockResponse().setResponseCode(200)) }
        val token = AccessServiceToken(origin, ID, SECRET)
        assertTrue(signIn(api, store, origin, "alice", "password", token) is ApiResult.Success)
        assertEquals(listOf("/", "/", "/api/auth/login"), List(3) { server.takeRequest().path })
        assertEquals(token, store.serviceToken)
    }

    @Test
    fun `a server without Access saves no token and keeps the token of another server`() {
        val other = AccessServiceToken("https://health.example", ID, SECRET)
        savedSession(other)
        repeat(3) { server.enqueue(MockResponse().setResponseCode(200)) }
        assertEquals(R.string.service_token_not_needed, checkAndSaveServiceToken(api, store, "typed", "typed").message)
        val typed = AccessServiceToken(origin, "typed", "typed")
        assertTrue(signIn(api, store, origin, "alice", "password", typed) is ApiResult.Success)
        repeat(3) { assertEquals(null to null, server.takeRequest().token()) }
        assertEquals(other, store.serviceToken)
    }

    @Test
    fun `setup without a token keeps the token of another server and drops its own`() {
        repeat(2) { server.enqueue(MockResponse().setResponseCode(200)) }
        val other = AccessServiceToken("https://health.example", ID, SECRET)
        store.serviceToken = other
        signIn(api, store, origin, "alice", "password", null)
        assertEquals(other, store.serviceToken)
        store.serviceToken = AccessServiceToken(origin, ID, SECRET)
        signIn(api, store, origin, "alice", "password", null)
        assertNull(store.serviceToken)
    }

    @Test
    fun `setup keeps the saved token while Access does not gate its server`() {
        val saved = AccessServiceToken(origin, ID, SECRET)
        store.serviceToken = saved
        repeat(2) { server.enqueue(MockResponse().setResponseCode(200)) }
        assertTrue(signIn(api, store, origin, "alice", "password", saved) is ApiResult.Success)
        assertEquals(saved, store.serviceToken)
    }

    @Test
    fun `settings save a token that opens the gated page`() {
        savedSession(null)
        server.enqueue(rejection())
        server.enqueue(MockResponse().setResponseCode(200))
        assertEquals(R.string.service_token_saved, checkAndSaveServiceToken(api, store, " $ID ", SECRET).message)
        val requests = List(2) { server.takeRequest() }
        assertEquals(listOf("/", "/"), requests.map { it.path })
        assertEquals(listOf(null to null, ID to SECRET), requests.map { it.token() })
        assertEquals(AccessServiceToken(origin, ID, SECRET), store.serviceToken)
    }

    @Test
    fun `settings keep the saved token when the new one fails`() {
        val saved = AccessServiceToken(origin, "old", "old")
        savedSession(saved)
        listOf(rejection(), MockResponse().setResponseCode(403), MockResponse().setResponseCode(502)).forEach {
            server.enqueue(rejection())
            server.enqueue(it)
        }
        assertEquals(R.string.service_token_rejected, checkAndSaveServiceToken(api, store, ID, SECRET).message)
        assertEquals(R.string.service_token_rejected, checkAndSaveServiceToken(api, store, ID, SECRET).message)
        assertEquals(R.string.service_token_check_failed, checkAndSaveServiceToken(api, store, ID, SECRET).message)
        server.shutdown()
        assertEquals(R.string.setup_error_unreachable, checkAndSaveServiceToken(api, store, ID, SECRET).message)
        assertEquals(saved, store.serviceToken)
    }

    @Test
    fun `settings remove the token when both fields are empty`() {
        savedSession(AccessServiceToken(origin, ID, SECRET))
        assertEquals(R.string.service_token_removed, checkAndSaveServiceToken(api, store, "", "").message)
        assertNull(store.serviceToken)
    }

    @Test
    fun `settings do not remove or reuse the token of another server`() {
        val other = AccessServiceToken("https://health.example", ID, SECRET)
        savedSession(other)
        assertNull(store.serviceTokenFor(origin))
        assertEquals(R.string.service_token_removed, checkAndSaveServiceToken(api, store, "", "").message)
        assertEquals(R.string.service_token_incomplete, checkAndSaveServiceToken(api, store, ID, "").message)
        assertEquals(other, store.serviceToken)
        assertEquals(0, server.requestCount)
    }

    @Test
    fun `a redirect proves the token only on the same origin`() {
        savedSession(null)
        server.enqueue(rejection())
        server.enqueue(MockResponse().setResponseCode(301).setHeader("Location", "https://health.example/"))
        server.enqueue(rejection())
        server.enqueue(MockResponse().setResponseCode(302).setHeader("Location", "/food/"))
        val rejected = checkAndSaveServiceToken(api, store, ID, SECRET)
        assertEquals(R.string.service_token_check_failed, rejected.message)
        assertEquals(301, rejected.httpStatus)
        assertNull(store.serviceToken)
        assertEquals(R.string.service_token_saved, checkAndSaveServiceToken(api, store, ID, SECRET).message)
    }

    @Test
    fun `sign-out keeps the token`() {
        savedSession(AccessServiceToken(origin, ID, SECRET))
        store.clearSession()
        assertEquals(AccessServiceToken(origin, ID, SECRET), store.serviceToken)
    }

    @Test
    fun `an empty secret keeps the saved one only for the same server and client ID`() {
        val saved = AccessServiceToken(origin, ID, SECRET)
        assertEquals(ServiceTokenInput.Valid(saved), serviceTokenFrom(origin, ID, "", saved))
        assertEquals(ServiceTokenInput.Incomplete, serviceTokenFrom("https://other.example", ID, "", saved))
        assertEquals(ServiceTokenInput.Incomplete, serviceTokenFrom(origin, "another", "", saved))
        assertEquals(ServiceTokenInput.Incomplete, serviceTokenFrom(origin, "", SECRET, saved))
    }

    @Test
    fun `characters a header can not carry are refused`() {
        assertEquals(ServiceTokenInput.InvalidCharacters, serviceTokenFrom(origin, ID, "sec ret", null))
        assertEquals(ServiceTokenInput.InvalidCharacters, serviceTokenFrom(origin, "idé", SECRET, null))
    }

    @Test
    fun `the token never appears in text`() {
        assertEquals("AccessServiceToken", AccessServiceToken(origin, ID, SECRET).toString())
    }

    @Test
    fun `Access cookies are not stored`() {
        savedSession(AccessServiceToken(origin, ID, SECRET))
        server.enqueue(
            MockResponse().setResponseCode(500)
                .addHeader("Set-Cookie", "CF_Authorization=jwt; Path=/; Max-Age=3600")
                .addHeader("Set-Cookie", "kin_access=session; Path=/; Max-Age=3600"),
        )
        api.summaryToday()
        val names = store.loadCookies().map { it.name }
        assertTrue("kin_access" in names)
        assertFalse("CF_Authorization" in names)
    }
}
