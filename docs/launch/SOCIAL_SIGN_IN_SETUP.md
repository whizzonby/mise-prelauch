# Sign in with Google and Apple: console setup

All values below are public client ids, not secrets. Nothing from these consoles is a password or private key.

## Google (Google Cloud console, the Firebase project's Google Cloud project)

1. **APIs & Services → OAuth consent screen**: External, app name `Mise`, support email, logo, home page `https://misett.com`,
   privacy `https://misett.com/privacy`, terms `https://misett.com/terms`, authorised domain `misett.com` (uploading a logo starts a brand review of a few days; the buttons work meanwhile). Scopes: `openid`, `email`,
   `profile` only (no verification review needed for these). Publish the app (status "In production").
2. **Credentials → Create OAuth client id**:
   - **Web application** `Mise web`: authorised redirect URI `https://app.misett.com/auth/google/callback` (plus
     `http://localhost:3102/auth/google/callback` for local testing).
   - **Android** `Mise Android`: package `com.misett.mise`, SHA-1 of the **upload key** *and* (after the first Play upload) of the
     **Play App Signing key** (Play Console → Setup → App signing). One Android client per SHA-1.
   - **iOS** `Mise iOS`: bundle id `com.misett.mise`. Note its client id and the "iOS URL scheme" (reversed client id).
3. Configure:
   - API `.env.production`: `GOOGLE_CLIENT_IDS=<web id>,<android id(s)>,<ios id>`
   - Web: `GOOGLE_WEB_CLIENT_ID=<web id>`
   - App build: `--dart-define=MISE_GOOGLE_SERVER_CLIENT_ID=<web id> --dart-define=MISE_GOOGLE_IOS_CLIENT_ID=<ios id>`
   - iOS: `GOOGLE_REVERSED_CLIENT_ID` in `apps/mobile/ios/Flutter/SignIn.xcconfig` = the iOS URL scheme.

## Apple (developer.apple.com → Certificates, Identifiers & Profiles)

1. **Identifiers → App IDs → com.misett.mise**: tick **Sign in with Apple** (Enable as a primary App ID). Save. (The app's
   `Runner.entitlements` already asks for it.)
2. **Identifiers → + → Services IDs**: description `Mise Signin`, identifier `com.misett.app` (the web Services ID; the app itself is `com.misett.mise`). Tick **Sign in with Apple → Configure**:
   primary App ID `com.misett.mise`; domains `app.misett.com`; return URL `https://app.misett.com/auth/apple/callback`.
3. **Sign in with Apple for Email Communication** (Services → configure): add domain `misett.com` and the `MAIL_FROM` address, and
   publish the SPF record Apple shows, so mail reaches private relay addresses.
4. Configure:
   - API: `APPLE_CLIENT_IDS=com.misett.app,com.misett.mise`
   - Web: `APPLE_SERVICES_ID=com.misett.app`
   - App build: `--dart-define=MISE_APPLE_SIGN_IN=true`

## Check

- `GET https://api.../api/v1/auth/providers` lists `google` and `apple`.
- `https://app.misett.com/sign-in` shows both buttons; each completes and lands on the dashboard (or onboarding for a new account).
- iOS build (TestFlight): both buttons. Android build: Google only (Apple's rules require it on iOS only).
