import { timingSafeEqual } from "node:crypto";

import { ApiError } from "@mise/api-client";
import { NextResponse, type NextRequest } from "next/server";

import { safeNext } from "@/lib/safe-redirect";
import { api } from "@/lib/session";
import { SESSION_COOKIE } from "@/lib/session";
import { OAUTH_COOKIE, SOCIAL_ERRORS, appUrl, appleName, isProvider, type OAuthState } from "@/lib/social";

function sameString(a: string, b: string): boolean {
  const x = Buffer.from(a);
  const y = Buffer.from(b);
  return x.length === y.length && timingSafeEqual(x, y);
}

function readState(raw: string | undefined): OAuthState | null {
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as OAuthState;
    return typeof v.state === "string" && typeof v.nonce === "string" && isProvider(v.provider) ? v : null;
  } catch {
    return null;
  }
}

/**
 * The provider posts the ID token here (form_post). State is checked against
 * the cookie set by /start; the API verifies the token itself.
 */
export async function POST(request: NextRequest, { params }: { params: Promise<{ provider: string }> }) {
  const { provider } = await params;
  const base = appUrl();
  const saved = readState(request.cookies.get(OAUTH_COOKIE)?.value);

  const fail = (code: string) => {
    const r = NextResponse.redirect(`${base}/sign-in?social_error=${code in SOCIAL_ERRORS ? code : "failed"}`, 303);
    r.cookies.delete({ name: OAUTH_COOKIE, path: `/auth/${provider}` });
    return r;
  };

  if (!isProvider(provider)) return fail("provider_unavailable");
  const form = await request.formData().catch(() => null);
  if (!form) return fail("failed");
  if (typeof form.get("error") === "string") return fail("cancelled");

  const state = form.get("state");
  const idToken = form.get("id_token");
  if (!saved || saved.provider !== provider || typeof state !== "string" || !sameString(state, saved.state)) {
    return fail("expired");
  }
  if (typeof idToken !== "string" || idToken.length === 0) return fail("failed");

  try {
    const result = await api.auth.social(provider, {
      id_token: idToken,
      nonce: saved.nonce,
      // The sign-in buttons say that continuing accepts the terms.
      accept_terms: true,
      ...(provider === "apple" ? appleName(form.get("user")) : {}),
    });
    let destination = safeNext(saved.next);
    if (!saved.next) {
      const onboarding = await api.account.onboarding(result.token).catch(() => null);
      if (result.created || (onboarding && !onboarding.completed_at && onboarding.step === "welcome")) destination = "/onboarding";
    }
    const r = NextResponse.redirect(`${base}${destination}`, 303);
    r.cookies.delete({ name: OAUTH_COOKIE, path: `/auth/${provider}` });
    r.cookies.set(SESSION_COOKIE, result.token, {
      httpOnly: true,
      secure: process.env.WEB_COOKIE_SECURE !== "false",
      sameSite: "lax",
      path: "/",
      maxAge: result.expires_in,
    });
    r.headers.set("Cache-Control", "no-store");
    return r;
  } catch (error) {
    return fail(error instanceof ApiError ? error.code : "failed");
  }
}
