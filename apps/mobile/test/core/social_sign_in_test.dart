import 'package:flutter_test/flutter_test.dart';
import 'package:mise_mobile/app/environment.dart';
import 'package:mise_mobile/core/authentication/social_sign_in.dart';

void main() {
  test('nonces are random, URL-safe and long enough', () {
    final a = randomNonce();
    final b = randomNonce();
    expect(a, isNot(b));
    expect(a.length, greaterThanOrEqualTo(43));
    expect(RegExp(r'^[A-Za-z0-9_-]+$').hasMatch(a), isTrue);
  });

  test('the Apple nonce hash is SHA-256 hex, as the API checks it', () {
    expect(sha256Hex('abc'), 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad');
  });

  test('providers stay hidden until the build configures them', () {
    const plain = Environment(
      env: MiseEnv.local,
      apiBaseUrl: 'http://10.0.2.2:8090/api/v1',
      siteUrl: 'http://10.0.2.2:3100',
      mediaBaseUrl: 'http://10.0.2.2:3102',
      appScheme: 'mise-local',
      deepLinkHost: null,
      pushEnabled: false,
      crashReportingEnabled: false,
      logHttp: false,
    );
    final s = SocialSignIn(plain);
    expect(plain.googleSignIn, isFalse);
    expect(s.googleAvailable, isFalse);
    expect(s.appleAvailable, isFalse); // not configured, and these tests do not run on iOS
  });
}
