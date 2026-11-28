package identity

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/audit"
	"mise.tt/api/internal/identity/store"
	"mise.tt/api/internal/platform/db"
	platformemail "mise.tt/api/internal/platform/email"
	"mise.tt/api/internal/platform/httpx"
)

// Sign in with Google and Sign in with Apple, for customers, on the web (BFF
// session cookie) and in the app (token pair). The provider proves who the
// person is with an ID token (idtoken.go); this file decides which Mise
// account that is:
//
//  1. A known provider identity (provider + subject) signs into its account.
//  2. Otherwise the provider's verified email decides. If a Mise account has
//     that address, the identity is attached to it (owner decision: link
//     automatically). If that account had never confirmed its email, its
//     password is removed first: someone who registered the address without
//     owning it must not keep a way in once the real owner arrives.
//  3. Otherwise a new customer account is created, already verified, with no
//     password (the person can set one later with "forgot password").
//
// Staff accounts are not reachable this way: the session is always a
// customer session, and an account without the customer role is refused.

var (
	errProviderUnavailable = httpx.NewError(http.StatusNotFound, "provider_unavailable",
		"This sign-in option is not available.")
	errProviderTokenInvalid = httpx.NewError(http.StatusUnauthorized, "provider_token_invalid",
		"We could not confirm that sign-in. Please try again.")
	errProviderUnreachable = httpx.NewError(http.StatusServiceUnavailable, "provider_unreachable",
		"We could not reach the sign-in service. Please try again in a moment.")
	errProviderEmailUnverified = httpx.NewError(http.StatusForbidden, "provider_email_unverified",
		"Your account with that provider has no confirmed email address. Confirm it there, or sign up with your email.")
	errAccountUnavailable = httpx.NewError(http.StatusForbidden, "account_unavailable",
		"This account cannot sign in here. Contact support if you need help.")
)

// SocialInput is one provider sign-in attempt.
type SocialInput struct {
	Provider Provider
	IDToken  string
	// Nonce is the raw nonce the client sent to the provider. Required on the
	// web and for Apple; optional for Google in the app.
	Nonce string
	// Names are used only when a new account is created. Apple sends the name
	// to the app once, on the very first sign-in, and never in the token.
	FirstName   string
	LastName    string
	AcceptTerms bool
}

// SocialResult says who signed in and whether the account is new.
type SocialResult struct {
	Principal *Principal
	Created   bool
	Linked    bool
}

// ProviderEnabled reports whether a provider is configured.
func (s *Service) ProviderEnabled(p Provider) bool { return s.verifiers[p] != nil }

// EnabledProviders lists the configured providers.
func (s *Service) EnabledProviders() []Provider {
	var out []Provider
	for _, p := range []Provider{ProviderGoogle, ProviderApple} {
		if s.ProviderEnabled(p) {
			out = append(out, p)
		}
	}
	return out
}

// resolveSocial verifies the token and finds or creates the customer.
func (s *Service) resolveSocial(ctx context.Context, in SocialInput, requireNonce bool) (*SocialResult, error) {
	v := s.verifiers[in.Provider]
	if v == nil {
		return nil, errProviderUnavailable
	}
	if (requireNonce || in.Provider == ProviderApple) && in.Nonce == "" {
		return nil, errProviderTokenInvalid
	}
	if len(in.Nonce) > 256 {
		return nil, errProviderTokenInvalid
	}
	claims, err := v.Verify(ctx, in.IDToken, in.Nonce)
	if err != nil {
		if errors.Is(err, errIDTokenInvalid) {
			slog.WarnContext(ctx, "provider sign-in refused", "event", "auth.provider_token_invalid", "provider", string(in.Provider), "reason", err.Error())
			return nil, errProviderTokenInvalid
		}
		slog.ErrorContext(ctx, "provider keys unavailable", "provider", string(in.Provider), "error", err.Error())
		return nil, errProviderUnreachable
	}

	var res *SocialResult
	attempt := func(tx pgx.Tx) error {
		r, err := s.resolveClaims(ctx, tx, in, claims)
		res = r
		return err
	}
	for try := 0; ; try++ {
		err := db.InTx(ctx, s.pool, attempt)
		// Two first sign-ins at the same moment: the loser runs again and
		// finds what the winner created.
		if err != nil && try == 0 && (db.IsUniqueViolation(err, "users_email_canonical_key") ||
			db.IsUniqueViolation(err, "user_identities_provider_subject_key") ||
			db.IsUniqueViolation(err, "user_identities_user_provider_key")) {
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}

	p := res.Principal
	if err := s.loadAccess(ctx, store.New(s.pool), p); err != nil {
		return nil, err
	}
	if !p.HasRole(RoleCustomer) {
		s.logFailedLogin(ctx, AudienceCustomer, p.UserID)
		return nil, errAccountUnavailable
	}
	return res, nil
}

func (s *Service) resolveClaims(ctx context.Context, tx pgx.Tx, in SocialInput, c *ProviderClaims) (*SocialResult, error) {
	q := store.New(tx)
	provider := string(in.Provider)
	var reportedEmail *string
	if c.Email != "" && len(c.Email) <= 254 {
		reportedEmail = ptr(strings.ToLower(strings.TrimSpace(c.Email)))
	}

	// 1. A known identity.
	ident, err := q.GetIdentity(ctx, store.GetIdentityParams{Provider: provider, Subject: c.Subject})
	switch {
	case err == nil:
		u, err := q.GetUserByID(ctx, ident.UserID)
		if err != nil {
			return nil, err
		}
		if u.Status != "active" {
			return nil, errAccountUnavailable
		}
		if err := q.TouchIdentity(ctx, store.TouchIdentityParams{ID: ident.ID, Email: reportedEmail}); err != nil {
			return nil, err
		}
		return &SocialResult{Principal: principalOf(u)}, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}

	// 2 and 3 need an address the provider vouches for.
	if c.Email == "" || !c.EmailVerified {
		return nil, errProviderEmailUnverified
	}
	address, canonical, ok := platformemail.Normalize(c.Email)
	if !ok {
		return nil, errProviderEmailUnverified
	}

	u, err := q.GetUserByCanonicalEmail(ctx, canonical)
	switch {
	case err == nil:
		// 2. Link to the existing account.
		if u.Status != "active" {
			return nil, errAccountUnavailable
		}
		// Never attach a provider to a staff-only account.
		roles, err := q.UserRoles(ctx, u.ID)
		if err != nil {
			return nil, err
		}
		if !contains(roles, RoleCustomer) {
			return nil, errAccountUnavailable
		}
		if u.EmailVerifiedAt == nil {
			if err := q.DeletePassword(ctx, u.ID); err != nil {
				return nil, err
			}
			if err := s.markVerified(ctx, tx, u.ID, "account.email_verified"); err != nil {
				return nil, err
			}
			if u, err = q.GetUserByID(ctx, u.ID); err != nil {
				return nil, err
			}
		}
		if err := q.CreateIdentity(ctx, store.CreateIdentityParams{UserID: u.ID, Provider: provider, Subject: c.Subject, Email: reportedEmail}); err != nil {
			return nil, err
		}
		if err := audit.Record(ctx, tx, audit.Entry{
			ActorUserID: u.ID, Action: "account.provider_linked", TargetType: "user", TargetID: u.ID,
			Metadata: map[string]any{"provider": provider},
		}); err != nil {
			return nil, err
		}
		return &SocialResult{Principal: principalOf(u), Linked: true}, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, err
	}

	// 3. A new account.
	if !s.opts.RegistrationEnabled {
		return nil, errRegistrationClosed
	}
	if !in.AcceptTerms {
		return nil, httpx.ValidationError([]httpx.FieldError{{Field: "accept_terms", Code: "required", Message: "Accept the terms to create an account."}})
	}
	first, last := pickName(in.FirstName, c.GivenName), pickName(in.LastName, c.FamilyName)
	nu, err := q.CreateUser(ctx, store.CreateUserParams{Email: address, EmailCanonical: canonical, FirstName: first, LastName: last})
	if err != nil {
		return nil, err
	}
	if err := q.GrantRole(ctx, store.GrantRoleParams{UserID: nu.ID, RoleKey: RoleCustomer}); err != nil {
		return nil, err
	}
	if err := s.hooks.CustomerRegistered(ctx, tx, nu.ID, s.opts.TermsVersion); err != nil {
		return nil, err
	}
	if err := audit.Record(ctx, tx, audit.Entry{
		ActorUserID: nu.ID, Action: "account.registered", TargetType: "user", TargetID: nu.ID,
		Metadata: map[string]any{"provider": provider},
	}); err != nil {
		return nil, err
	}
	// The provider has confirmed the address; this also links a waitlist lead.
	if err := s.markVerified(ctx, tx, nu.ID, "account.email_verified"); err != nil {
		return nil, err
	}
	if err := q.CreateIdentity(ctx, store.CreateIdentityParams{UserID: nu.ID, Provider: provider, Subject: c.Subject, Email: reportedEmail}); err != nil {
		return nil, err
	}
	nu, err = q.GetUserByID(ctx, nu.ID)
	if err != nil {
		return nil, err
	}
	return &SocialResult{Principal: principalOf(nu), Created: true}, nil
}

// pickName prefers what the person typed or the app passed, then the
// provider's value; an unusable name is left empty for the person to fill in.
func pickName(given, fromProvider string) string {
	for _, raw := range []string{given, fromProvider} {
		if n, ok := cleanName(raw); ok {
			return n
		}
	}
	return ""
}

func principalOf(u store.User) *Principal {
	return &Principal{
		UserID: u.ID, Email: u.Email, FirstName: u.FirstName, LastName: u.LastName,
		EmailVerified: u.EmailVerifiedAt != nil, Audience: AudienceCustomer, MFA: MFANotApplicable,
	}
}

// SocialLogin signs a customer in on the web (session for the BFF cookie).
func (s *Service) SocialLogin(ctx context.Context, in SocialInput, meta ClientMeta) (*Grant, *SocialResult, error) {
	res, err := s.resolveSocial(ctx, in, true)
	if err != nil {
		return nil, nil, err
	}
	g, err := s.openWebSession(ctx, res.Principal, meta, map[string]any{"audience": string(AudienceCustomer), "provider": string(in.Provider)})
	return g, res, err
}

// MobileSocialLogin signs a customer in from the app (token pair).
func (s *Service) MobileSocialLogin(ctx context.Context, in SocialInput, dev MobileDevice, meta ClientMeta) (*MobileGrant, *SocialResult, error) {
	name, installation, err := cleanDevice(dev)
	if err != nil {
		return nil, nil, err
	}
	res, err := s.resolveSocial(ctx, in, false)
	if err != nil {
		return nil, nil, err
	}
	g, err := s.openMobileSession(ctx, res.Principal, name, installation, meta,
		map[string]any{"audience": string(AudienceCustomer), "client": "mobile", "provider": string(in.Provider)})
	return g, res, err
}

// IdentityInfo is one linked provider, as the customer sees it.
type IdentityInfo struct {
	Provider string `json:"provider"`
	Email    string `json:"email,omitempty"`
}

// LinkedIdentities lists the providers attached to an account.
func (s *Service) LinkedIdentities(ctx context.Context, p *Principal) ([]IdentityInfo, error) {
	rows, err := store.New(s.pool).ListUserIdentities(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	out := make([]IdentityInfo, 0, len(rows))
	for _, r := range rows {
		info := IdentityInfo{Provider: r.Provider}
		if r.Email != nil {
			info.Email = *r.Email
		}
		out = append(out, info)
	}
	return out, nil
}

// ---------------------------------------------------------------- handlers

type socialBody struct {
	IDToken        string `json:"id_token"`
	Nonce          string `json:"nonce"`
	FirstName      string `json:"first_name"`
	LastName       string `json:"last_name"`
	AcceptTerms    bool   `json:"accept_terms"`
	DeviceName     string `json:"device_name"`
	InstallationID string `json:"installation_id"`
}

func (h *Handler) decodeSocial(w http.ResponseWriter, r *http.Request) (SocialInput, socialBody, bool) {
	var in socialBody
	provider := Provider(r.PathValue("provider"))
	if provider != ProviderGoogle && provider != ProviderApple {
		httpx.Fail(w, r, errProviderUnavailable)
		return SocialInput{}, in, false
	}
	if err := httpx.Decode(w, r, &in, maxBody+8<<10); err != nil {
		httpx.Fail(w, r, err)
		return SocialInput{}, in, false
	}
	return SocialInput{
		Provider: provider, IDToken: in.IDToken, Nonce: in.Nonce,
		FirstName: in.FirstName, LastName: in.LastName, AcceptTerms: in.AcceptTerms,
	}, in, true
}

func (h *Handler) socialLogin(w http.ResponseWriter, r *http.Request) {
	in, _, ok := h.decodeSocial(w, r)
	if !ok {
		return
	}
	g, res, err := h.Service.SocialLogin(r.Context(), in, clientMeta(r))
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	httpx.JSON(w, r, http.StatusOK, map[string]any{
		"token":      g.Token,
		"expires_in": expiresIn(g, h.Service.now()),
		"user":       customerView(g.Principal),
		"created":    res.Created,
	})
}

func (h *Handler) mobileSocialLogin(w http.ResponseWriter, r *http.Request) {
	in, body, ok := h.decodeSocial(w, r)
	if !ok {
		return
	}
	g, res, err := h.Service.MobileSocialLogin(r.Context(), in,
		MobileDevice{Name: body.DeviceName, InstallationID: body.InstallationID}, clientMeta(r))
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	view := struct {
		mobileGrantView
		Created bool `json:"created"`
	}{h.mobileGrant(g), res.Created}
	w.Header().Set("Cache-Control", "no-store")
	httpx.JSON(w, r, http.StatusOK, view)
}

func (h *Handler) listIdentities(w http.ResponseWriter, r *http.Request) {
	list, err := h.Service.LinkedIdentities(r.Context(), PrincipalFrom(r.Context()))
	if err != nil {
		httpx.Fail(w, r, err)
		return
	}
	httpx.JSON(w, r, http.StatusOK, map[string]any{"identities": list})
}

func (h *Handler) socialProviders(w http.ResponseWriter, r *http.Request) {
	list := []string{}
	for _, p := range h.Service.EnabledProviders() {
		list = append(list, string(p))
	}
	httpx.JSON(w, r, http.StatusOK, map[string]any{"providers": list})
}
