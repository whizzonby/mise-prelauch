# Build settings per environment

Public values only (no secrets): API address, site, and the Google / Apple sign-in client ids.
Use with `--dart-define-from-file`, for example:

    flutter build appbundle --release --flavor prod --dart-define-from-file=config/prod.json
    flutter build ipa --release --dart-define-from-file=config/prod.json

Google sign-in: the server client id is the **web** OAuth client (the ID token's audience on Android);
the iOS client id must match `GOOGLE_REVERSED_CLIENT_ID` in `ios/Flutter/SignIn.xcconfig`.
The API must list all of them in `GOOGLE_CLIENT_IDS` (web, iOS, Android).
