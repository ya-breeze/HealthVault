package net.ikoro.healthvault.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import net.ikoro.healthvault.R
import net.ikoro.healthvault.api.ApiResult
import net.ikoro.healthvault.api.HealthVaultApi
import net.ikoro.healthvault.store.ServiceTokenInput
import net.ikoro.healthvault.store.SecureStore
import net.ikoro.healthvault.store.serviceTokenFrom

/**
 * Neither field uses rememberSaveable: Android writes saved state to its own storage without
 * encryption.
 */
@Composable
internal fun ServiceTokenFields(
    clientId: String,
    clientSecret: String,
    hasSavedSecret: Boolean,
    enabled: Boolean,
    onClientId: (String) -> Unit,
    onClientSecret: (String) -> Unit,
) {
    OutlinedTextField(
        value = clientId,
        onValueChange = onClientId,
        enabled = enabled,
        label = { Text(stringResource(R.string.service_token_client_id)) },
        keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, keyboardType = KeyboardType.Ascii),
        singleLine = true,
        modifier = Modifier.fillMaxWidth(),
    )
    OutlinedTextField(
        value = clientSecret,
        onValueChange = onClientSecret,
        enabled = enabled,
        label = { Text(stringResource(R.string.service_token_client_secret)) },
        placeholder = if (hasSavedSecret) ({ Text(stringResource(R.string.service_token_secret_saved)) }) else null,
        keyboardOptions = KeyboardOptions(autoCorrectEnabled = false, keyboardType = KeyboardType.Password),
        visualTransformation = PasswordVisualTransformation(),
        singleLine = true,
        modifier = Modifier.fillMaxWidth(),
    )
}

/** Saves a token only after the server's Access page accepted it, so a typo can't cut the widget off. */
@Composable
fun ServiceTokenSetting(api: HealthVaultApi, store: SecureStore) {
    var saved by remember { mutableStateOf(store.serviceTokenFor(store.serverUrl)) }
    var clientId by remember { mutableStateOf(saved?.clientId ?: "") }
    var clientSecret by remember { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var outcome by remember { mutableStateOf<TokenOutcome?>(null) }
    val scope = rememberCoroutineScope()

    fun save() {
        busy = true
        outcome = null
        scope.launch {
            val result = withContext(Dispatchers.IO) { checkAndSaveServiceToken(api, store, clientId, clientSecret) }
            if (result.message == R.string.service_token_saved || result.message == R.string.service_token_removed) {
                clientSecret = ""
                saved = store.serviceTokenFor(store.serverUrl)
            }
            outcome = result
            busy = false
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(stringResource(R.string.service_token_title), style = MaterialTheme.typography.titleMedium)
        Text(stringResource(R.string.service_token_help))
        ServiceTokenFields(
            clientId = clientId,
            clientSecret = clientSecret,
            hasSavedSecret = saved != null && saved?.clientId == clientId.trim(),
            enabled = !busy,
            onClientId = { clientId = it },
            onClientSecret = { clientSecret = it },
        )
        TextButton(enabled = !busy, onClick = ::save) { Text(stringResource(R.string.service_token_check_and_save)) }
        outcome?.let { Text(stringResource(it.message, it.httpStatus)) }
    }
}

/** The message to show. Only the server error message uses [httpStatus]. */
internal data class TokenOutcome(val message: Int, val httpStatus: Int = 0)

internal fun checkAndSaveServiceToken(api: HealthVaultApi, store: SecureStore, clientId: String, clientSecret: String): TokenOutcome {
    val server = store.serverUrl ?: return TokenOutcome(R.string.setup_error_unreachable)
    val token = when (val input = serviceTokenFrom(server, clientId, clientSecret, store.serviceTokenFor(server))) {
        is ServiceTokenInput.Incomplete -> return TokenOutcome(R.string.service_token_incomplete)
        is ServiceTokenInput.InvalidCharacters -> return TokenOutcome(R.string.service_token_invalid_characters)
        is ServiceTokenInput.Valid -> input.token
    }
    if (token == null) {
        if (store.serviceTokenFor(server) != null) store.serviceToken = null
        return TokenOutcome(R.string.service_token_removed)
    }
    return when (val result = api.checkServiceToken(token)) {
        is ApiResult.Success -> if (result.value) {
            store.serviceToken = token
            TokenOutcome(R.string.service_token_saved)
        } else {
            TokenOutcome(R.string.service_token_not_needed)
        }
        is ApiResult.AccessChallenge -> TokenOutcome(R.string.service_token_rejected)
        is ApiResult.NetworkFailure -> TokenOutcome(R.string.setup_error_unreachable)
        else -> TokenOutcome(R.string.service_token_check_failed, (result as? ApiResult.ServerError)?.code ?: 0)
    }
}
