import { enabledProviders } from "@/lib/social";

const siteUrl = process.env.NEXT_PUBLIC_SITE_URL ?? "http://localhost:3100";

function GoogleMark() {
  return (
    <svg aria-hidden="true" viewBox="0 0 18 18" width="18" height="18">
      <path fill="#4285F4" d="M17.64 9.2c0-.64-.06-1.25-.16-1.84H9v3.48h4.84a4.14 4.14 0 0 1-1.8 2.72v2.26h2.92c1.7-1.57 2.68-3.88 2.68-6.62z" />
      <path fill="#34A853" d="M9 18c2.43 0 4.47-.8 5.96-2.18l-2.92-2.26c-.8.54-1.84.86-3.04.86-2.34 0-4.32-1.58-5.03-3.7H.96v2.33A9 9 0 0 0 9 18z" />
      <path fill="#FBBC05" d="M3.97 10.72A5.4 5.4 0 0 1 3.68 9c0-.6.1-1.18.29-1.72V4.95H.96A9 9 0 0 0 0 9c0 1.45.35 2.83.96 4.05l3.01-2.33z" />
      <path fill="#EA4335" d="M9 3.58c1.32 0 2.5.45 3.44 1.35l2.58-2.58A9 9 0 0 0 .96 4.95l3.01 2.33C4.68 5.16 6.66 3.58 9 3.58z" />
    </svg>
  );
}

function AppleMark() {
  return (
    <svg aria-hidden="true" viewBox="0 0 17 20" width="16" height="19" fill="currentColor">
      <path d="M14.06 10.63c-.02-2.3 1.88-3.4 1.96-3.46a4.24 4.24 0 0 0-3.33-1.8c-1.42-.15-2.77.83-3.49.83-.72 0-1.83-.81-3.01-.79A4.47 4.47 0 0 0 2.4 7.7c-1.6 2.78-.41 6.9 1.15 9.16.76 1.1 1.67 2.34 2.86 2.3 1.15-.05 1.58-.74 2.97-.74 1.38 0 1.77.74 2.98.72 1.23-.02 2.01-1.12 2.77-2.23a9.8 9.8 0 0 0 1.25-2.58 4.02 4.02 0 0 1-2.32-3.7zM11.78 3.88A4 4 0 0 0 12.7.98a4.1 4.1 0 0 0-2.66 1.37 3.83 3.83 0 0 0-.94 2.8 3.4 3.4 0 0 0 2.68-1.27z" />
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
        <a href={`/auth/apple/start${query}`} className={`${button} border-black bg-black text-white hover:border-black`}>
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
