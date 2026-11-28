# Codemagic setup (iOS and Android release builds)

The workflows live in `codemagic.yaml` at the repo root:

- `ios-testflight`: builds the IPA on a Mac and uploads it to TestFlight.
- `android-internal`: builds the prod app bundle and uploads it to Play internal testing as a draft.

Both start from the Codemagic UI, or when a tag such as `mobile-v0.10.0` is pushed. Nothing secret is in the repo; everything below is
entered in Codemagic (Teams → your team).

## 1. Connect the repository

Codemagic → Add application → GitHub → `whizzonby/mise-prelauch` → project type **Flutter App (via codemagic.yaml)**.

## 2. App Store Connect API key (iOS signing and upload)

1. App Store Connect → Users and Access → Integrations → App Store Connect API → **Generate API Key**, access **App Manager**.
   Download the `.p8` (it can be downloaded only once). Note the Issuer ID and Key ID.
2. Codemagic → Team integrations → Developer Portal → **Manage keys** → add the key. Name it exactly `Mise ASC`.
3. Codemagic → Code signing identities → iOS certificates → **Generate certificate** (type Apple Distribution) with the `Mise ASC` key.
   Then iOS provisioning profiles → **Fetch profiles**, or create an App Store profile for `com.misett.mise` in the Apple portal first.
4. App Store Connect → Apps → **+ New App**: iOS, name Mise, bundle ID `com.misett.mise`, SKU `mise-ios`. Copy its **Apple ID** (a number,
   under App Information) into `APP_STORE_APP_ID` in `codemagic.yaml`.

The App ID `com.misett.mise` must have **Sign in with Apple** and **Push Notifications** enabled, or signing fails.

## 3. Android upload key

Codemagic → Code signing identities → Android keystores → upload `E:\FULL MISE DEV\keys\mise-upload.jks`, with its passwords and alias
`upload`. Reference name: `mise_upload`. The build writes `android/key.properties` from it.

## 4. Firebase configuration files

Both files are git-ignored. Encode them in PowerShell on the dev PC:

```powershell
[Convert]::ToBase64String([IO.File]::ReadAllBytes("E:\FULL MISE DEV\mise\apps\mobile\android\app\google-services.json")) | Set-Clipboard
[Convert]::ToBase64String([IO.File]::ReadAllBytes("E:\FULL MISE DEV\mise\apps\mobile\ios\Runner\GoogleService-Info.plist")) | Set-Clipboard
```

Codemagic → the app → Environment variables → group **firebase**: `GOOGLE_SERVICES_JSON` and `GOOGLE_SERVICE_INFO_PLIST` (paste each
after running its line), both marked Secure.

## 5. Google Play upload

1. Play Console → Create app: Mise, default language, App, Free.
2. **The first app bundle must be uploaded by hand**: run the Android workflow once (the Play upload step fails, that is expected), download
   the `.aab` from the build's artifacts and upload it in Play Console → Testing → Internal testing → Create release.
3. Google Cloud → IAM → Service accounts → create `codemagic-play`, add a JSON key. Play Console → Users and permissions → Invite the
   service account's email with release permissions for Mise.
4. Codemagic environment group **google_play**: `GCLOUD_SERVICE_ACCOUNT_CREDENTIALS` = the whole JSON, Secure.
5. Play Console → Setup → App signing: copy the **app signing key SHA-1** and add a second Android OAuth client in Google Cloud
   (package `com.misett.mise`, that SHA-1), then add its client ID to `GOOGLE_CLIENT_IDS` on the server. Without it Google sign-in fails
   in builds installed from Play.

## Build numbers

Each build takes the store's latest build number plus one, falling back to Codemagic's own build counter. The version name comes from
`version:` in `apps/mobile/pubspec.yaml`.
