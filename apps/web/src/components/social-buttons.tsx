import { enabledProviders } from "@/lib/social";

const siteUrl = process.env.NEXT_PUBLIC_SITE_URL ?? "http://localhost:3100";

function GoogleMark() {
  return (
    <svg aria-hidden="true" viewBox="0 0 18 18" width="18" height="18" className="shrink-0">
      <path fill="#4285F4" d="M17.64 9.2c0-.64-.06-1.25-.16-1.84H9v3.48h4.84a4.14 4.14 0 0 1-1.8 2.72v2.26h2.92c1.7-1.57 2.68-3.88 2.68-6.62z" />
      <path fill="#34A853" d="M9 18c2.43 0 4.47-.8 5.96-2.18l-2.92-2.26c-.8.54-1.84.86-3.04.86-2.34 0-4.32-1.58-5.03-3.7H.96v2.33A9 9 0 0 0 9 18z" />
      <path fill="#FBBC05" d="M3.97 10.72A5.4 5.4 0 0 1 3.68 9c0-.6.1-1.18.29-1.72V4.95H.96A9 9 0 0 0 0 9c0 1.45.35 2.83.96 4.05l3.01-2.33z" />
      <path fill="#EA4335" d="M9 3.58c1.32 0 2.5.45 3.44 1.35l2.58-2.58A9 9 0 0 0 .96 4.95l3.01 2.33C4.68 5.16 6.66 3.58 9 3.58z" />
    </svg>
  );
}

function AppleMark() {
  return (
    // The Apple mark as required on Sign in with Apple buttons (Apple HIG).
    <svg aria-hidden="true" viewBox="0 0 24 24" width="20" height="20" fill="currentColor" className="shrink-0">
      <path d="M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701" />
    </svg>
  );
}

/**
 * "Continue with Google / Apple". Plain links to our own /auth/{provider}/start
 * (no provider script on the page). Shows nothing when no provider is set up.
 */
export function SocialButtons({ next }: { next?: string }) {
  const providers = enabledProviders();
  if (providers.length === 0) return null;
  const query = next ? `?next=${encodeURIComponent(next)}` : "";
  const button =
    "flex min-h-14 w-full items-center justify-center gap-3 border border-border-strong px-5 text-[1.0625rem] font-medium transition-colors hover:border-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-primary";
  return (
    <div className="mt-6 grid gap-3">
      {providers.includes("apple") ? (
        // Apple's guidelines: black button, white mark and text.
        <a href={`/auth/apple/start${query}`} className={button}
          style={{ backgroundColor: "#000", borderColor: "#000", color: "#fff" }}
        >
          <AppleMark />
          Continue with Apple
        </a>
      ) : null}
      {providers.includes("google") ? (
        <a href={`/auth/google/start${query}`} className={`${button} bg-white text-[#1f1f1f]`}>
          <GoogleMark />
          Continue with Google
        </a>
      ) : null}
      <p className="type-body-sm text-muted">
        By continuing, you accept the Mise{" "}
        <a href={`${siteUrl}/terms`} className="underline underline-offset-4">
          terms
        </a>{" "}
        and{" "}
        <a href={`${siteUrl}/privacy`} className="underline underline-offset-4">
          privacy policy
        </a>
        .
      </p>
      <div className="type-body-sm flex items-center gap-3 text-muted" role="separator">
        <span className="h-px flex-1 bg-border" />
        or with your email
        <span className="h-px flex-1 bg-border" />
      </div>
    </div>
  );
}
