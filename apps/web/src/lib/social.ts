import "server-only";

import { createHash, randomBytes } from "node:crypto";

import type { SocialProvider } from "@mise/api-client";

/**
 * Sign in with Google / Apple on the web, without any provider script on our
 * pages (the CSP stays 'self'):
 *
 *   1. /auth/{provider}/start makes a random `state` and `nonce`, keeps them
 *      in a short-lived httpOnly cookie, and redirects to the provider.
 *   2. The provider posts the ID token back to /auth/{provider}/callback
 *      (response_mode=form_post). The callback checks `state` against the
 *      cookie (no one else can start a sign-in into this browser), then hands
 *      the ID token and the raw nonce to the API, which verifies the token's
 *      signature, audience, expiry and nonce.
 *
 * The provider's POST is cross-site, so the state cookie is SameSite=None
 * (Secure). It holds no credential, only the state and nonce, for 10 minutes.
 */

export const OAUTH_COOKIE = "mise_oauth";
export const OAUTH_COOKIE_MAX_AGE = 600;

export interface OAuthState {
  provider: SocialProvider;
  state: string;
  nonce: string;
  next: string;
}

export function isProvider(value: string): value is SocialProvider {
  return value === "google" || value === "apple";
}

/** The public client id for a provider, or undefined when it is switched off. */
export function clientId(provider: SocialProvider): string | undefined {
  const value = provider === "google" ? process.env.GOOGLE_WEB_CLIENT_ID : process.env.APPLE_SERVICES_ID;
  return value?.trim() || undefined;
}

export function enabledProviders(): SocialProvider[] {
  return (["google", "apple"] as const).filter((p) => clientId(p));
}

export function appUrl(): string {
  return (process.env.CUSTOMER_APP_URL ?? "http://localhost:3102").replace(/\/+$/, "");
}

export function callbackUrl(provider: SocialProvider): string {
  return `${appUrl()}/auth/${provider}/callback`;
}

export function randomToken(): string {
  return randomBytes(32).toString("base64url");
}

export function sha256Hex(value: string): string {
  return createHash("sha256").update(value).digest("hex");
}

/** The provider's authorisation URL for one sign-in attempt. */
export function authorizeUrl(provider: SocialProvider, id: string, state: string, nonce: string): string {
  if (provider === "google") {
    const url = new URL("https://accounts.google.com/o/oauth2/v2/auth");
    url.search = new URLSearchParams({
      client_id: id,
      redirect_uri: callbackUrl(provider),
      response_type: "id_token",
      response_mode: "form_post",
      scope: "openid email profile",
      state,
      nonce,
      prompt: "select_account",
    }).toString();
    return url.toString();
  }
  const url = new URL("https://appleid.apple.com/auth/authorize");
  url.search = new URLSearchParams({
    client_id: id,
    redirect_uri: callbackUrl(provider),
    // Apple sends the ID token only together with a code; the code is unused.
    response_type: "code id_token",
    response_mode: "form_post",
    scope: "name email",
    state,
    nonce,
  }).toString();
  return url.toString();
}

/** Apple posts the person's name once, on the very first sign-in, as JSON. */
export function appleName(raw: FormDataEntryValue | null): { first_name?: string; last_name?: string } {
  if (typeof raw !== "string" || raw.length > 2000) return {};
  try {
    const user = JSON.parse(raw) as { name?: { firstName?: unknown; lastName?: unknown } };
    const first = typeof user.name?.firstName === "string" ? user.name.firstName.slice(0, 80) : undefined;
    const last = typeof user.name?.lastName === "string" ? user.name.lastName.slice(0, 80) : undefined;
    return { first_name: first, last_name: last };
  } catch {
    return {};
  }
}

/** Messages for the sign-in page, by API error code. */
export const SOCIAL_ERRORS: Record<string, string> = {
  cancelled: "Sign-in was cancelled.",
  expired: "That sign-in took too long or was started in another tab. Please try again.",
  provider_unavailable: "This sign-in option is not available.",
  provider_token_invalid: "We could not confirm that sign-in. Please try again.",
  provider_unreachable: "We could not reach the sign-in service. Please try again in a moment.",
  provider_email_unverified:
    "Your account with that provider has no confirmed email address. Confirm it there, or sign up with your email.",
  account_unavailable: "This account cannot sign in here. Contact support if you need help.",
  registration_closed: "Mise accounts are not open yet. Join the waitlist and we will let you know.",
  failed: "Something went wrong signing you in. Please try again.",
};
