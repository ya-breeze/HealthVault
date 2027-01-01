# HealthVault Android client

A thin native client (`net.ikoro.healthvault`) plus home-screen and Samsung FlexWindow widgets, all reading
`GET /api/summary/today`. See `docs/specs/build-the-native-android-app-and-its-hom.md` for the
full design, and `docs/adr/ADR-014-android-client-in-repo.md` /
`docs/adr/ADR-015-android-cookie-session-auth.md` for why it's built the way it is.

The development deliverable remains a debug APK that can be sideloaded by hand. Production-style
delivery uses the repository's `android-delivery.json` contract and the shared local Android
delivery service to build a signed App Bundle and publish it only to Google Play Internal Testing.

## Prerequisites

- **Android Studio** (any recent version) or a standalone Android SDK + JDK 17.
- **Android SDK Platform 36**, plus build-tools matching `compileSdk = 36` in
  `app/build.gradle.kts`.
- No emulator is required to build the debug APK or run the unit tests — this project has no
  instrumented (device/emulator) tests, and none are planned (see ADR-014).

The repository checkout itself does not contain the SDK. `make test`/`make lint` detect a missing
local SDK and print a skip notice for the Android targets rather than failing; see the Makefile's
`test-android`/`lint-android` targets. The shared control host can run Android builds in its
`android-build` container through `/data/android-build.py`.

## First-time setup

1. Open `android/` as a project root in Android Studio, **or** point the Gradle wrapper at your SDK
   by creating `android/local.properties`:
   ```
   sdk.dir=/path/to/Android/sdk
   ```
2. From `android/`: `./gradlew tasks` should succeed once the SDK is found.

## Building the debug APK

```
cd android
./gradlew assembleDebug
# APK lands at app/build/outputs/apk/debug/app-debug.apk
```

Equivalently, from the repository root: `make android-apk`.

Install it over ADB (device or emulator, developer mode + USB debugging enabled):

```
adb install -r android/app/build/outputs/apk/debug/app-debug.apk
```

## Google Play Internal delivery

`android-delivery.json` is the public, non-secret build contract. A delivery build supplies
`androidDeliveryVersionCode` and `androidDeliveryVersionName` together and activates the release
signing configuration. The upload keystore path, its passwords, and its alias arrive through the
four standard `ANDROID_DELIVERY_*` environment variables. They never belong in this repository.

The shared delivery service resolves the app-scoped credentials from Infisical, builds in the
shared Android container, and publishes only to the `internal` track. Use its canonical operator
runbook at `/data/Useful/ai/truenas/android-delivery/README.md`; do not assemble or pass signing
secrets on a command line.

## Galaxy Z Flip FlexWindow

The APK registers a separate full-screen widget for Samsung's outer FlexWindow. On a supported
Galaxy Z Flip, open **Settings → Cover screen → Widgets**, add **HealthVault FlexWindow**, then
swipe left on the closed phone to reach it. The normal resizable home-screen widget remains a
separate picker entry.

The FlexWindow surface shows the saved calorie and macro summary and can refresh without opening
the phone. **Log food** still uses the existing Chrome Custom Tab flow; One UI may ask you to open
the phone so that flow can continue on the main display.

## Running the unit tests / lint locally

```
cd android
./gradlew testDebugUnitTest   # or: make test-android, from the repository root
./gradlew lintDebug           # or: make lint-android
```

These are plain JVM tests (no emulator) over the parts worth testing in isolation — cookie jar
path/expiry matching, single-flight refresh under concurrent 401s, response parsing, 429 handling,
and the widget's pure state mapping. See ADR-014 for what they do and don't cover.

## Pointing the app at a stack

On first run, the app asks for a server URL, username, and password, and validates them with a
real login call.

- **The production LAN hostname, `https://healthvault.lan.ikoro.in`:** works in release builds. The
  LAN proxy presents a publicly trusted certificate and routes the hostname to HealthVault without a
  Cloudflare Access challenge. It is reachable only from the trusted LAN.
- **A direct LAN stack, e.g. `http://192.168.1.54:8892`:** works out of the box in a **debug** build
  only — `app/src/debug/res/xml/network_security_config.xml` permits cleartext HTTP there. A
  release build enforces HTTPS everywhere (`app/src/main/res/xml/network_security_config.xml`).
- **A public hostname behind Cloudflare Access, `https://healthvault.ikoro.in`:** needs a Cloudflare
  Access service token. Each phone has its own token. Enter the client ID and the client secret on
  the setup screen, or later in **Settings → Cloudflare Access service token**. The app saves a
  token only when the server needs one and Access accepts it. HealthVault's own sign-in still applies. The app sends
  the token only to the server it was saved for, and keeps it in encrypted storage. Sign-out keeps
  the token. To cut off a lost phone, revoke its token in Cloudflare. See
  `docs/adr/ADR-024-android-access-service-token.md`.

## What this app deliberately does not do

Native camera capture, native food entry, and native Google Sign-In remain deferred.
Food entry still goes through the web UI — **Log food** opens
`<server>/food/upload/` in a Chrome Custom Tab rather than reimplementing the upload flow natively.


## Green home-screen nutrition widget (Idea 764)

The resizable home-screen widget follows the phone's light/dark theme with a fixed green palette.
Calories stay centered and large; the calorie target remains in the accessibility description,
without a second visible target row. Square sizes use compact protein/fat/carbs/fiber rows with
aligned amount columns and a rail for every nutrient;
wide sizes use two pairs and retain all four rails. Tiny sizes prioritize calories, and larger
system fonts reduce supporting content instead of clipping it.

A calorie or macro target overrun turns its amount and rail red; equal to target remains green.
Fiber is summed from confirmed meals for the current local day. Its adult reference target is
25 g/day, independent of weight and macro target availability. Open **Settings → Fiber target**
to save a manual target (1–200 g) or reset to the reference. Known under-18 profiles receive no
automatic adult target. Fiber stays green above its target. An older server/cache without a
fiber target keeps a neutral rail; missing fiber consumption shows an unknown amount (`—`),
not zero. The separate FlexWindow design and pacing behavior are unchanged.

The debug APK, shared-container build, and WIP API checks do not prove launcher rendering.
Check the real phone at small, 2x2, wide, and intermediate sizes, in both phone themes and with
larger text. Verify stale data, signed-out state, food-entry return, and refresh as well.
A debug APK uses a different signing key from a Play-installed build; use signed Internal Testing
for an update to that installation. Do not uninstall the existing app just to bypass signing.

## Optional background weather history

Open **Settings** from the Today header and enable **Weather history**. Grant approximate foreground location first.
The explanation stays collapsed under **More details**; the short disclosure stays visible before enabling.
Use the switch to disable collection. **Sign out** is also on the Settings screen.
On Android 10, grant background access in the separate system dialog. On Android 11+, open
app settings, allow location **all the time**, keep approximate location selected, then return.
The feature defaults off and needs no home-screen widget. An hourly WorkManager job can run
late due to Android battery management. It uses the platform network location provider only;
a disabled/unavailable provider produces gaps. A fix must be at most 15 minutes old in both
wall time and elapsed realtime. Coordinates round to 0.1 degrees before any persistence.
Reported accuracy includes the displacement caused by rounding.

An encrypted queue holds at most 336 observations for up to 14 days. Offline collection keeps
UUID, observation time, rounded coordinates and accuracy unchanged for a later upload.
Disable, sign out or sign in again to clear consent and pending observations. Permission
revocation stops collection and clears the queue on the next activity resume or worker run.
Revocation can kill the process; Android cannot execute app cleanup while it is stopped.
Already accepted server history is retained. Uploads use the existing session-cookie recovery.

Phone acceptance (not proved by JVM tests or a build):

1. Confirm coarse-only permission and separate background access on Android 10 and 11+.
2. Enable collection without placing a widget. Verify a background observation after Android
   permits scheduled work; hourly execution is approximate.
3. Disable networking. Verify later uploads retain UUID/time and never contain exact coordinates.
4. Disable collection and revoke permissions. Verify no new observations and pending-data cleanup.
5. Sign out, replace the account and restart the process. Verify consent remains off and no old
   observation uploads under the new account.
6. Check disabled location services, stale fixes and travel. Expect gaps; a trip between samples
   can remain undetected. No claim of a causal health effect is shown.

## Sync diagnostics

Open **Settings → Diagnostics** to see the last successful summary refresh, current summary
error, recent request history and pending reports. Use **Send reports** to upload manually.
Successful summary or weather synchronization also schedules an upload without blocking the
original operation. Existing synchronization retries remain unchanged.

The encrypted phone journal retains at most 200 events for 14 days. It records closed technical
categories, timestamps, duration, attempts, HTTP status, app version, Android API level and
request IDs. It excludes response bodies, exception messages, credentials, health and location
data. Sign-out or account replacement clears the local journal and pending reports.
The server accepts authenticated reports only for the current user, deduplicates retries and
retains events for 365 days from server receipt, without a per-user event count cap. Server API
logs include the same request ID.

This feature adds no alerts, crash SDK or extra automatic recovery. JVM tests cover storage,
acknowledgments, classification and API contracts. Builds do not prove phone rendering or
Android process lifecycle behavior; this project has no instrumented device tests.

Widget refresh diagnostics also record browser launch/return, work scheduling and replacement requests,
worker execution, aggregate fetch outcomes, snapshot acceptance/change/age and each provider update
submission. A shared flow UUID and WorkManager UUID correlate these stages. These records contain
no food content, health values, server URLs or exception text. Widget telemetry writes use a bounded
background queue. Update submission success does not prove launcher rendering. Existing queued work
without a trigger tag is left unspecified rather than labeled periodic. Session generation persists
atomically with login/logout so saved flows survive process recreation and stay isolated across accounts.
The server must support the extended diagnostic contract before publishing this Android update.
