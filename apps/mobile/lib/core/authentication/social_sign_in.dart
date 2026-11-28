import 'dart:convert';
import 'dart:io' show Platform;
import 'dart:math';

import 'package:crypto/crypto.dart';
import 'package:google_sign_in/google_sign_in.dart';
import 'package:sign_in_with_apple/sign_in_with_apple.dart';

import '../../app/environment.dart';

/// What a provider hands back: an ID token for the Mise API to verify, and
/// for Apple the raw nonce and the one-time name.
class SocialCredential {
  const SocialCredential({required this.provider, required this.idToken, this.nonce, this.firstName, this.lastName});

  /// `google` or `apple`, as in the API path.
  final String provider;
  final String idToken;
  final String? nonce;
  final String? firstName;
  final String? lastName;
}

/// The person closed the provider sheet. Not an error to show.
class SocialSignInCancelled implements Exception {
  const SocialSignInCancelled();
}

/// The provider failed (no network, misconfiguration). Shown as a message.
class SocialSignInFailed implements Exception {
  const SocialSignInFailed(this.message);
  final String message;
}

/// Runs the native Google and Apple sign-in sheets. The app never sees a
/// password; it gets an ID token, which only the API trusts after checking
/// its signature, audience and expiry.
class SocialSignIn {
  SocialSignIn(this.env);

  final Environment env;
  bool _googleReady = false;

  bool get googleAvailable => env.googleSignIn && (!Platform.isIOS || env.googleIosClientId != null);

  /// Apple's rules: offered on iOS, where it is native. (Android would need a
  /// web flow through a Services id; not offered there.)
  bool get appleAvailable => env.appleSignIn && Platform.isIOS;

  Future<SocialCredential> google() async {
    final g = GoogleSignIn.instance;
    try {
      if (!_googleReady) {
        await g.initialize(clientId: Platform.isIOS ? env.googleIosClientId : null, serverClientId: env.googleServerClientId);
        _googleReady = true;
      }
      final account = await g.authenticate(scopeHint: const ['email', 'profile']);
      final token = account.authentication.idToken;
      if (token == null || token.isEmpty) throw const SocialSignInFailed('Google did not return a sign-in token.');
      // Forget the Google choice on this device so the next sign-in can pick
      // another account; the Mise session is what keeps the person signed in.
      await g.signOut();
      return SocialCredential(provider: 'google', idToken: token);
    } on GoogleSignInException catch (e) {
      if (e.code == GoogleSignInExceptionCode.canceled || e.code == GoogleSignInExceptionCode.interrupted) {
        throw const SocialSignInCancelled();
      }
      throw const SocialSignInFailed('Google sign-in did not work. Please try again.');
    }
  }

  Future<SocialCredential> apple() async {
    final raw = randomNonce();
    try {
      final c = await SignInWithApple.getAppleIDCredential(
        scopes: const [AppleIDAuthorizationScopes.email, AppleIDAuthorizationScopes.fullName],
        // Apple puts this hash in the token; the API checks it against the raw nonce.
        nonce: sha256Hex(raw),
      );
      final token = c.identityToken;
      if (token == null || token.isEmpty) throw const SocialSignInFailed('Apple did not return a sign-in token.');
      return SocialCredential(provider: 'apple', idToken: token, nonce: raw, firstName: c.givenName, lastName: c.familyName);
    } on SignInWithAppleAuthorizationException catch (e) {
      if (e.code == AuthorizationErrorCode.canceled) throw const SocialSignInCancelled();
      throw const SocialSignInFailed('Apple sign-in did not work. Please try again.');
    }
  }
}

/// 32 random bytes, URL-safe.
String randomNonce() {
  final r = Random.secure();
  return base64UrlEncode(List<int>.generate(32, (_) => r.nextInt(256))).replaceAll('=', '');
}

String sha256Hex(String value) => sha256.convert(utf8.encode(value)).toString();
