package server_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mise.tt/api/internal/platform/config"
	"mise.tt/api/internal/server"
)

// Sign in with Google / Apple. A fake provider publishes a key set and signs
// ID tokens the way Google and Apple do (RS256, kid in the header).

const (
	testGoogleWebClient = "web-client.apps.googleusercontent.com"
	testGoogleIOSClient = "ios-client.apps.googleusercontent.com"
	testAppleServicesID = "com.misett.web"
	testAppleBundleID   = "com.misett.mise"
)

type fakeProvider struct {
	key    *rsa.PrivateKey
	kid    string
	issuer string
	srv    *httptest.Server
}

func newFakeProvider(t *testing.T, issuer string) *fakeProvider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &fakeProvider{key: key, kid: "test-key-1", issuer: issuer}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "kid": p.kid, "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}})
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeProvider) token(t *testing.T, claims map[string]any) string {
	t.Helper()
	now := time.Now()
	base := map[string]any{"iss": p.issuer, "iat": now.Unix(), "exp": now.Add(10 * time.Minute).Unix()}
	for k, v := range claims {
		base[k] = v
	}
	enc := func(v any) string {
		b, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(b)
	}
	signing := enc(map[string]string{"alg": "RS256", "kid": p.kid, "typ": "JWT"}) + "." + enc(base)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func hashedNonce(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type socialHarness struct {
	*harness
	google, apple *fakeProvider
}

func newSocialHarness(t *testing.T, mutate ...func(*config.Config, *server.Limits)) *socialHarness {
	google := newFakeProvider(t, "https://accounts.google.com")
	apple := newFakeProvider(t, "https://appleid.apple.com")
	all := append([]func(*config.Config, *server.Limits){func(c *config.Config, _ *server.Limits) {
		c.GoogleClientIDs = []string{testGoogleWebClient, testGoogleIOSClient}
		c.AppleClientIDs = []string{testAppleServicesID, testAppleBundleID}
		c.GoogleKeysURL = google.srv.URL
		c.AppleKeysURL = apple.srv.URL
	}}, mutate...)
	return &socialHarness{harness: newHarness(t, all...), google: google, apple: apple}
}

func (h *socialHarness) googleWeb(sub, email, nonce string, extra map[string]any) response {
	claims := map[string]any{"aud": testGoogleWebClient, "sub": sub, "email": email, "email_verified": true,
		"nonce": nonce, "given_name": "Ana", "family_name": "Mohammed"}
	for k, v := range extra {
		claims[k] = v
	}
	return h.do("POST", "/api/v1/auth/social/google", map[string]any{
		"id_token": h.google.token(h.t, claims), "nonce": nonce, "accept_terms": true,
	})
}

func TestSocialSignInCreatesAccountAndSignsBackIn(t *testing.T) {
	h := newSocialHarness(t)

	providers := h.do("GET", "/api/v1/auth/providers", nil)
	h.wantStatus(providers, http.StatusOK)
	if got := string(providers.Raw); !strings.Contains(got, `"google"`) || !strings.Contains(got, `"apple"`) {
		t.Fatalf("providers = %s", got)
	}

	res := h.googleWeb("g-sub-1", "Ana.New@Example.com", "nonce-web-1", nil)
	h.wantStatus(res, http.StatusOK)
	if res.Data["created"] != true || res.Data["token"] == "" {
		t.Fatalf("first sign-in = %s", res.Raw)
	}
	user := res.Data["user"].(map[string]any)
	if user["email_verified"] != true || user["first_name"] != "Ana" || user["email"] != "ana.new@example.com" {
		t.Fatalf("user = %v", user)
	}
	tok := res.Data["token"].(string)
	h.wantStatus(h.do("GET", "/api/v1/me", nil, bearer(tok)), http.StatusOK)

	ids := h.do("GET", "/api/v1/me/identities", nil, bearer(tok))
	h.wantStatus(ids, http.StatusOK)
	if !strings.Contains(string(ids.Raw), `"provider":"google"`) {
		t.Fatalf("identities = %s", ids.Raw)
	}
	if n := h.count(`SELECT count(*) FROM password_credentials pc JOIN users u ON u.id = pc.user_id WHERE u.email = 'ana.new@example.com'`); n != 0 {
		t.Fatal("a provider account was given a password")
	}
	if n := h.count(`SELECT count(*) FROM audit_log WHERE action = 'account.registered' AND metadata->>'provider' = 'google'`); n != 1 {
		t.Fatalf("registration not audited (%d)", n)
	}

	// Same Google subject again: same account, not created, even if Google
	// now reports another address.
	again := h.googleWeb("g-sub-1", "ana.renamed@example.com", "nonce-web-2", nil)
	h.wantStatus(again, http.StatusOK)
	if again.Data["created"] != false || again.Data["user"].(map[string]any)["id"] != user["id"] {
		t.Fatalf("second sign-in = %s", again.Raw)
	}
	if n := h.count(`SELECT count(*) FROM users WHERE email_canonical LIKE 'ana%'`); n != 1 {
		t.Fatalf("users = %d, want 1", n)
	}

	// Password sign-in does not work for an account without a password.
	h.wantError(h.do("POST", "/api/v1/auth/login", map[string]string{"email": "ana.new@example.com", "password": customerPassword}),
		http.StatusUnauthorized, "invalid_credentials")
}

func TestSocialSignInLinksExistingAccounts(t *testing.T) {
	h := newSocialHarness(t)

	// A verified password account: Apple is attached, the password still works.
	h.customer("kavita@example.com")
	nonce := "apple-nonce-123456"
	res := h.do("POST", "/api/v1/auth/social/apple", map[string]any{
		"id_token": h.apple.token(t, map[string]any{"aud": testAppleServicesID, "sub": "apple-sub-1",
			"email": "kavita@example.com", "email_verified": "true", "nonce": hashedNonce(nonce)}),
		"nonce": nonce,
	})
	h.wantStatus(res, http.StatusOK)
	if res.Data["created"] != false {
		t.Fatalf("link = %s", res.Raw)
	}
	h.customerLogin("kavita@example.com", customerPassword)
	if n := h.count(`SELECT count(*) FROM audit_log WHERE action = 'account.provider_linked'`); n != 1 {
		t.Fatalf("link not audited (%d)", n)
	}

	// An unverified account registered by someone else: the real owner signs
	// in with Google, the stranger's password is removed and the email is
	// confirmed.
	h.wantStatus(h.do("POST", "/api/v1/auth/register", registerBody("marcus@example.com")), http.StatusAccepted)
	link := h.googleWeb("g-marcus", "marcus@example.com", "nonce-m", nil)
	h.wantStatus(link, http.StatusOK)
	if link.Data["user"].(map[string]any)["email_verified"] != true {
		t.Fatalf("not verified: %s", link.Raw)
	}
	h.wantError(h.do("POST", "/api/v1/auth/login", map[string]string{"email": "marcus@example.com", "password": customerPassword}),
		http.StatusUnauthorized, "invalid_credentials")
}

func TestSocialSignInRefusesBadTokens(t *testing.T) {
	h := newSocialHarness(t)
	g := func(claims map[string]any) string {
		base := map[string]any{"aud": testGoogleWebClient, "sub": "g-x", "email": "x@example.com", "email_verified": true, "nonce": "n-1"}
		for k, v := range claims {
			base[k] = v
		}
		return h.google.token(t, base)
	}
	post := func(tok, nonce string) response {
		return h.do("POST", "/api/v1/auth/social/google", map[string]any{"id_token": tok, "nonce": nonce, "accept_terms": true})
	}
	invalid := func(res response) { h.wantError(res, http.StatusUnauthorized, "provider_token_invalid") }

	invalid(post(g(map[string]any{"aud": "someone-else.apps.googleusercontent.com"}), "n-1"))
	invalid(post(g(nil), "a-different-nonce"))
	invalid(post(g(nil), "")) // the web always needs a nonce
	invalid(post(g(map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}), "n-1"))
	invalid(post(g(map[string]any{"iss": "https://evil.example"}), "n-1"))
	invalid(post(h.apple.token(t, map[string]any{"aud": testGoogleWebClient, "sub": "g-x", "nonce": "n-1"}), "n-1")) // wrong signer
	tampered := g(nil)
	parts := strings.Split(tampered, ".")
	parts[1] = base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"https://accounts.google.com","aud":"` + testGoogleWebClient +
		`","sub":"other","email":"x@example.com","email_verified":true,"nonce":"n-1","exp":9999999999}`))
	invalid(post(strings.Join(parts, "."), "n-1"))
	invalid(post("not-a-token", "n-1"))

	h.wantError(post(g(map[string]any{"email_verified": false}), "n-1"), http.StatusForbidden, "provider_email_unverified")
	h.wantError(h.do("POST", "/api/v1/auth/social/facebook", map[string]any{"id_token": "x"}), http.StatusNotFound, "provider_unavailable")

	// A new account needs the terms accepted.
	res := h.do("POST", "/api/v1/auth/social/google", map[string]any{"id_token": g(nil), "nonce": "n-1"})
	h.wantError(res, http.StatusUnprocessableEntity, "validation_failed")

	if n := h.count(`SELECT count(*) FROM users WHERE email = 'x@example.com'`); n != 0 {
		t.Fatal("a refused sign-in created an account")
	}
}

func TestMobileSocialSignIn(t *testing.T) {
	h := newSocialHarness(t)

	// Google in the app: the iOS client id is an accepted audience; no nonce needed.
	res := h.do("POST", "/api/v1/auth/mobile/social/google", map[string]any{
		"id_token": h.google.token(t, map[string]any{"aud": testGoogleIOSClient, "sub": "g-app", "email": "app@example.com", "email_verified": true}),
		"accept_terms": true, "device_name": "iPhone 16", "installation_id": "install-social-1",
	})
	h.wantStatus(res, http.StatusOK)
	if res.Data["token_type"] != "Bearer" || res.Data["created"] != true || res.Data["refresh_token"] == "" {
		t.Fatalf("grant = %s", res.Raw)
	}
	h.wantStatus(h.do("GET", "/api/v1/me", nil, bearer(res.Data["access_token"].(string))), http.StatusOK)

	// Apple in the app: the nonce is required, and the name the app passes is used.
	appleTok := func(nonce string) string {
		return h.apple.token(t, map[string]any{"aud": testAppleBundleID, "sub": "apple-app", "email": "abc123@privaterelay.appleid.com",
			"email_verified": "true", "is_private_email": "true", "nonce": hashedNonce(nonce)})
	}
	h.wantError(h.do("POST", "/api/v1/auth/mobile/social/apple", map[string]any{"id_token": appleTok("n"), "accept_terms": true}),
		http.StatusUnauthorized, "provider_token_invalid")
	ok := h.do("POST", "/api/v1/auth/mobile/social/apple", map[string]any{
		"id_token": appleTok("app-nonce-1"), "nonce": "app-nonce-1", "first_name": "Dion", "last_name": "Baptiste", "accept_terms": true,
	})
	h.wantStatus(ok, http.StatusOK)
	if u := ok.Data["user"].(map[string]any); u["first_name"] != "Dion" || u["last_name"] != "Baptiste" {
		t.Fatalf("user = %v", u)
	}
}

func TestSocialSignInWhenRegistrationClosed(t *testing.T) {
	closed := newSocialHarness(t, func(c *config.Config, _ *server.Limits) { c.CustomerRegistrationEnabled = false })
	closed.wantError(closed.googleWeb("g-new", "nobody@example.com", "n-closed", nil), http.StatusForbidden, "registration_closed")
}
