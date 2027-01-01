# ADR-024: The Android app passes Cloudflare Access with a service token

## Status

Accepted

## Context

The Android app reaches the public hostname only because Cloudflare Access bypasses `/api/*`. HealthVault is moving from the cloud VM to the home server (Idea 1730), where Access gates every public path. The app signs in with a HealthVault cookie session (ADR-015) and can't complete the interactive Access login, least of all from a background widget refresh.

## Decision

Give each phone its own Access service token. The app sends it in the `CF-Access-Client-Id` and `CF-Access-Client-Secret` headers. HealthVault sign-in stays unchanged behind Access, so a token alone gives no access to health data.

- The owner types the token into the app. The APK, Git and the server never contain it.
- `SecureStore` keeps the token in encrypted storage, bound to the server origin. Sign-out keeps it, because it identifies the phone and not the account.
- A network interceptor adds the headers to each request only when its scheme, host and port match that origin. A redirect to another host doesn't receive them.
- The app checks a new token against `/`, which Access gates on the public hostname. It saves the token only when `/` refuses a request without it and answers a request with it.
- The app doesn't store `CF_*` cookies, so a revoked token stops working at once.

## Consequences

The `/api/*` bypass can go after every phone works with its token. Revoking one token cuts off one phone. To replace a token, create a new one in Cloudflare and attach its policy to the HealthVault Access app. Tokens expire, and the owner must enter a new one before its token expires. A build without token support stops working when the bypass goes.
