package identity

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Verifying ID tokens from Google and Apple (OpenID Connect). The app or the
// browser signs the person in with the provider and hands Mise the provider's
// ID token; Mise trusts it only after checking, here:
//
//   - the RS256 signature against the provider's published keys (JWKS),
//   - the issuer, the audience (one of our configured client ids), expiry and
//     issue time (with a little clock leeway),
//   - the nonce, when the caller supplies one (always on the web and on Apple),
//     so a token captured elsewhere cannot be replayed into a Mise sign-in.
//
// No provider secret is needed for this. The keys are fetched over HTTPS and
// cached; an unknown key id triggers at most one refetch per minute.

// Provider is a sign-in provider.
type Provider string

const (
	ProviderGoogle Provider = "google"
	ProviderApple  Provider = "apple"
)

// ProviderConfig is one provider's verification settings.
type ProviderConfig struct {
	// ClientIDs are the accepted audiences: the web client id and the app
	// client ids (Google), or the Services id and bundle ids (Apple).
	ClientIDs []string
	// JWKSURL and Issuers default to the provider's real values; tests point
	// them at a fake server.
	JWKSURL string
	Issuers []string
}

// Enabled reports whether the provider has any client configured.
func (c ProviderConfig) Enabled() bool { return len(c.ClientIDs) > 0 }

func defaultProviderConfig(p Provider, c ProviderConfig) ProviderConfig {
	switch p {
	case ProviderGoogle:
		if c.JWKSURL == "" {
			c.JWKSURL = "https://www.googleapis.com/oauth2/v3/certs"
		}
		if len(c.Issuers) == 0 {
			c.Issuers = []string{"https://accounts.google.com", "accounts.google.com"}
		}
	case ProviderApple:
		if c.JWKSURL == "" {
			c.JWKSURL = "https://appleid.apple.com/auth/keys"
		}
		if len(c.Issuers) == 0 {
			c.Issuers = []string{"https://appleid.apple.com"}
		}
	}
	return c
}

// ProviderClaims is what Mise uses from a verified ID token.
type ProviderClaims struct {
	Subject       string
	Email         string
	EmailVerified bool
	// GivenName / FamilyName come from Google's token. Apple never puts the
	// name in the token; the app passes it once, on first sign-in.
	GivenName  string
	FamilyName string
}

var errIDTokenInvalid = errors.New("id token invalid")

const clockLeeway = 2 * time.Minute

// tokenVerifier checks ID tokens for one provider.
type tokenVerifier struct {
	provider Provider
	cfg      ProviderConfig
	client   *http.Client
	now      func() time.Time

	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetchedAt time.Time
}

func newTokenVerifier(p Provider, cfg ProviderConfig, now func() time.Time) *tokenVerifier {
	return &tokenVerifier{
		provider: p,
		cfg:      defaultProviderConfig(p, cfg),
		client:   &http.Client{Timeout: 10 * time.Second},
		now:      now,
	}
}

type idTokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// flexBool accepts true, "true" (Apple sends strings) and their false forms.
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	*b = flexBool(s == "true")
	return nil
}

// flexAudience accepts a single audience or a list.
type flexAudience []string

func (a *flexAudience) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*a = []string{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(data, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

type idTokenClaims struct {
	Iss           string       `json:"iss"`
	Aud           flexAudience `json:"aud"`
	Sub           string       `json:"sub"`
	Exp           int64        `json:"exp"`
	Iat           int64        `json:"iat"`
	Nonce         string       `json:"nonce"`
	Email         string       `json:"email"`
	EmailVerified flexBool     `json:"email_verified"`
	GivenName     string       `json:"given_name"`
	FamilyName    string       `json:"family_name"`
}

// Verify checks a token and returns its claims. rawNonce, when not empty,
// must match the token's nonce: Apple's token carries the SHA-256 hex of the
// nonce the app generated, Google's carries it as given, so both forms are
// accepted. Every failure is errIDTokenInvalid (details are logged by the caller).
func (v *tokenVerifier) Verify(ctx context.Context, raw, rawNonce string) (*ProviderClaims, error) {
	if raw == "" || len(raw) > 8192 {
		return nil, fmt.Errorf("%w: empty or too long", errIDTokenInvalid)
	}
	parts := strings.Split(raw, ".")
	if len(parts) != 3 {
		return nil, fmt.Errorf("%w: not a JWT", errIDTokenInvalid)
	}
	var hdr idTokenHeader
	if err := decodeSegment(parts[0], &hdr); err != nil {
		return nil, fmt.Errorf("%w: header: %v", errIDTokenInvalid, err)
	}
	if hdr.Alg != "RS256" || hdr.Kid == "" {
		return nil, fmt.Errorf("%w: algorithm %q", errIDTokenInvalid, hdr.Alg)
	}
	key, err := v.key(ctx, hdr.Kid)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("%w: signature encoding", errIDTokenInvalid)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, fmt.Errorf("%w: signature", errIDTokenInvalid)
	}

	var c idTokenClaims
	if err := decodeSegment(parts[1], &c); err != nil {
		return nil, fmt.Errorf("%w: claims: %v", errIDTokenInvalid, err)
	}
	now := v.now()
	switch {
	case !slices.Contains(v.cfg.Issuers, c.Iss):
		return nil, fmt.Errorf("%w: issuer %q", errIDTokenInvalid, c.Iss)
	case !slices.ContainsFunc(c.Aud, func(a string) bool { return slices.Contains(v.cfg.ClientIDs, a) }):
		return nil, fmt.Errorf("%w: audience %v", errIDTokenInvalid, []string(c.Aud))
	case c.Exp == 0 || now.After(time.Unix(c.Exp, 0).Add(clockLeeway)):
		return nil, fmt.Errorf("%w: expired", errIDTokenInvalid)
	case c.Iat != 0 && time.Unix(c.Iat, 0).After(now.Add(clockLeeway)):
		return nil, fmt.Errorf("%w: issued in the future", errIDTokenInvalid)
	case c.Sub == "" || len(c.Sub) > 255:
		return nil, fmt.Errorf("%w: subject", errIDTokenInvalid)
	}
	if rawNonce != "" && !nonceMatches(c.Nonce, rawNonce) {
		return nil, fmt.Errorf("%w: nonce", errIDTokenInvalid)
	}
	return &ProviderClaims{
		Subject: c.Sub, Email: c.Email, EmailVerified: bool(c.EmailVerified),
		GivenName: c.GivenName, FamilyName: c.FamilyName,
	}, nil
}

func nonceMatches(claim, raw string) bool {
	if claim == "" {
		return false
	}
	sum := sha256.Sum256([]byte(raw))
	hashed := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(claim), []byte(raw)) == 1 ||
		subtle.ConstantTimeCompare([]byte(claim), []byte(hashed)) == 1
}

func decodeSegment(seg string, into any) error {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

// key returns the public key for a key id, refetching the key set when the id
// is unknown (providers rotate keys) at most once a minute.
func (v *tokenVerifier) key(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok && v.now().Sub(v.fetchedAt) < 24*time.Hour {
		return k, nil
	}
	if v.keys != nil && v.now().Sub(v.fetchedAt) < time.Minute {
		if k, ok := v.keys[kid]; ok {
			return k, nil
		}
		return nil, fmt.Errorf("%w: unknown key id", errIDTokenInvalid)
	}
	keys, err := v.fetch(ctx)
	if err != nil {
		// Keep using the old set if the provider is briefly unreachable.
		if k, ok := v.keys[kid]; ok {
			return k, nil
		}
		return nil, err
	}
	v.keys, v.fetchedAt = keys, v.now()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("%w: unknown key id", errIDTokenInvalid)
}

func (v *tokenVerifier) fetch(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.cfg.JWKSURL, nil)
	if err != nil {
		return nil, err
	}
	res, err := v.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s keys: %w", v.provider, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s keys: status %d", v.provider, res.StatusCode)
	}
	var set struct {
		Keys []struct {
			Kty string `json:"kty"`
			Kid string `json:"kid"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&set); err != nil {
		return nil, fmt.Errorf("decode %s keys: %w", v.provider, err)
	}
	keys := make(map[string]*rsa.PublicKey, len(set.Keys))
	for _, k := range set.Keys {
		if k.Kty != "RSA" || k.Kid == "" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil || len(e) == 0 || len(e) > 4 {
			continue
		}
		exp := 0
		for _, b := range e {
			exp = exp<<8 | int(b)
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: exp}
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("%s published no usable keys", v.provider)
	}
	return keys, nil
}
