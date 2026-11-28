import { NextResponse, type NextRequest } from "next/server";

import { safeNext } from "@/lib/safe-redirect";
import {
  OAUTH_COOKIE,
  OAUTH_COOKIE_MAX_AGE,
  appUrl,
  authorizeUrl,
  clientId,
  isProvider,
  randomToken,
  type OAuthState,
} from "@/lib/social";

/** Starts Sign in with Google / Apple: remembers state and nonce, then goes to the provider. */
export async function GET(request: NextRequest, { params }: { params: Promise<{ provider: string }> }) {
  const { provider } = await params;
  const id = isProvider(provider) ? clientId(provider) : undefined;
  if (!isProvider(provider) || !id) {
    return NextResponse.redirect(`${appUrl()}/sign-in?social_error=provider_unavailable`, 303);
  }
  const value: OAuthState = {
    provider,
    state: randomToken(),
    nonce: randomToken(),
    next: safeNext(request.nextUrl.searchParams.get("next"), ""),
  };
  const response = NextResponse.redirect(authorizeUrl(provider, id, value.state, value.nonce), 303);
  const secure = process.env.WEB_COOKIE_SECURE !== "false";
  response.cookies.set(OAUTH_COOKIE, JSON.stringify(value), {
    httpOnly: true,
    secure,
    // The provider posts back cross-site; a Lax cookie would not be sent.
    sameSite: secure ? "none" : "lax",
    path: `/auth/${provider}`,
    maxAge: OAUTH_COOKIE_MAX_AGE,
  });
  response.headers.set("Cache-Control", "no-store");
  return response;
}
