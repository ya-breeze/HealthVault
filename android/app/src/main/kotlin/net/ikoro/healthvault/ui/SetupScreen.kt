package net.ikoro.healthvault.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import net.ikoro.healthvault.R
import net.ikoro.healthvault.api.ApiResult
import net.ikoro.healthvault.api.HealthVaultApi
import net.ikoro.healthvault.api.failureOrNull
import net.ikoro.healthvault.store.AccessServiceToken
import net.ikoro.healthvault.store.ServiceTokenInput
import net.ikoro.healthvault.store.SecureStore
import net.ikoro.healthvault.store.serviceTokenFrom
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/**
 * Normalizes a user-entered server address to an origin: adds `https://` if
 * no scheme was typed, and drops any path/query/fragment/trailing slash. The
 * caller decides what to do with a non-https result (SetupScreen shows a
 * warning) rather than this function silently upgrading it, since a LAN
 * stack like http://192.168.1.54:8892 is a legitimate target.
 */
internal fun normalizeServerUrl(input: String): String? {
    val trimmed = input.trim()
    if (trimmed.isEmpty()) return null
    val withScheme = if (trimmed.contains("://")) trimmed else "https://$trimmed"
    val url = withScheme.toHttpUrlOrNull() ?: return null
    return url.newBuilder()
        .username("")
        .password("")
        .encodedPath("/")
        .query(null)
        .fragment(null)
        .build()
        .toString()
        .trimEnd('/')
}

/**
 * Checks a service token before the password goes out. Sign-in alone can't prove the token while an
 * Access bypass covers `/api`. Runs off the UI thread: SecureStore commits synchronously.
 */
internal fun signIn(
    api: HealthVaultApi,
    store: SecureStore,
    server: String,
    username: String,
    password: String,
    token: AccessServiceToken?,
): ApiResult<Unit> {
    var accepted: AccessServiceToken? = null
    if (token != null) {
        val check = api.checkServiceToken(token)
        check.failureOrNull()?.let { return it }
        accepted = token.takeIf { check is ApiResult.Success && check.value }
    }
    val result = api.login(server, username, password, accepted)
    if (result is ApiResult.Success) {
        // Cloudflare shows a secret only once. Only empty fields remove the saved token of this server.
        val kept = store.serviceToken?.takeIf { token != null || it.serverUrl != server }
        store.saveSession(server, username, password, accepted ?: kept)
    }
    return result
}

private sealed class SetupError {
    data object InvalidCredentials : SetupError()
    data class LockedOut(val retrySeconds: Long) : SetupError()
    data object AccessChallenge : SetupError()
    data object IncompleteToken : SetupError()
    data object InvalidTokenCharacters : SetupError()
    data object Unreachable : SetupError()
    data class Other(val code: Int) : SetupError()
}

@Composable
private fun SetupError.message(): String = when (this) {
    is SetupError.InvalidCredentials -> stringResource(R.string.setup_error_invalid_credentials)
    is SetupError.LockedOut -> stringResource(R.string.setup_error_locked_out, retrySeconds)
    is SetupError.AccessChallenge -> stringResource(R.string.setup_error_access_challenge)
    is SetupError.IncompleteToken -> stringResource(R.string.service_token_incomplete)
    is SetupError.InvalidTokenCharacters -> stringResource(R.string.service_token_invalid_characters)
    is SetupError.Unreachable -> stringResource(R.string.setup_error_unreachable)
    is SetupError.Other -> stringResource(R.string.setup_error_server, code)
}

@Composable
fun SetupScreen(
    api: HealthVaultApi,
    secureStore: SecureStore,
    onSignedIn: () -> Unit,
) {
    var serverUrlInput by remember { mutableStateOf(secureStore.serverUrl ?: "") }
    var username by remember { mutableStateOf("") }
    var password by remember { mutableStateOf("") }
    val storedToken = remember { secureStore.serviceToken }
    var typedClientId by remember { mutableStateOf<String?>(null) }
    var clientSecret by remember { mutableStateOf("") }
    var loading by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<SetupError?>(null) }
    val scope = rememberCoroutineScope()

    val normalized = normalizeServerUrl(serverUrlInput)
    val savedToken = storedToken?.takeIf { it.serverUrl == normalized }
    val clientId = typedClientId ?: savedToken?.clientId.orEmpty()

    Surface(modifier = Modifier.fillMaxSize()) {
        Column(
            modifier = Modifier
                .fillMaxSize()
                .safeDrawingPadding()
                .verticalScroll(rememberScrollState())
                .padding(24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text(text = stringResource(R.string.setup_title), style = MaterialTheme.typography.headlineSmall)

            OutlinedTextField(
                value = serverUrlInput,
                onValueChange = { serverUrlInput = it },
                label = { Text(stringResource(R.string.setup_server_url)) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )
            if (serverUrlInput.isNotBlank() && normalized != null && !normalized.startsWith("https://")) {
                Text(text = stringResource(R.string.setup_http_warning))
            }

            OutlinedTextField(
                value = username,
                onValueChange = { username = it },
                label = { Text(stringResource(R.string.setup_username)) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth(),
            )

            OutlinedTextField(
                value = password,
                onValueChange = { password = it },
                label = { Text(stringResource(R.string.setup_password)) },
                singleLine = true,
                visualTransformation = PasswordVisualTransformation(),
                modifier = Modifier.fillMaxWidth(),
            )

            Text(text = stringResource(R.string.service_token_title), style = MaterialTheme.typography.titleMedium)
            Text(text = stringResource(R.string.service_token_help))
            ServiceTokenFields(
                clientId = clientId,
                clientSecret = clientSecret,
                hasSavedSecret = savedToken != null && savedToken.clientId == clientId.trim(),
                enabled = !loading,
                onClientId = { typedClientId = it },
                onClientSecret = { clientSecret = it },
            )

            error?.let { Text(text = it.message(), color = MaterialTheme.colorScheme.error) }

            if (loading) {
                CircularProgressIndicator()
            } else {
                Button(
                    enabled = normalized != null && username.isNotBlank() && password.isNotBlank(),
                    onClick = {
                        val target = normalized ?: return@Button
                        val token = when (val input = serviceTokenFrom(target, clientId, clientSecret, savedToken)) {
                            is ServiceTokenInput.Valid -> input.token
                            is ServiceTokenInput.Incomplete -> {
                                error = SetupError.IncompleteToken
                                return@Button
                            }
                            is ServiceTokenInput.InvalidCharacters -> {
                                error = SetupError.InvalidTokenCharacters
                                return@Button
                            }
                        }
                        loading = true
                        error = null
                        scope.launch {
                            val result = withContext(Dispatchers.IO) {
                                signIn(api, secureStore, target, username, password, token)
                            }
                            loading = false
                            error = when (result) {
                                is ApiResult.Success -> {
                                    onSignedIn()
                                    null
                                }
                                is ApiResult.Unauthenticated -> SetupError.InvalidCredentials
                                is ApiResult.RateLimited -> SetupError.LockedOut(result.retryAfter.inWholeSeconds)
                                is ApiResult.AccessChallenge -> SetupError.AccessChallenge
                                is ApiResult.NetworkFailure -> SetupError.Unreachable
                                is ApiResult.ServerError -> SetupError.Other(result.code)
                            }
                        }
                    },
                ) {
                    Text(stringResource(R.string.setup_sign_in))
                }
            }
        }
    }
}
