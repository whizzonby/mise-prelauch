import { ApiError } from "@mise/api-client";

import { api, sessionToken } from "@/lib/session";

/** Streams an original recipe document from the API, which checks access, refuses quarantined files and audits the download. Never cached. */
export async function GET(_: Request, { params }: { params: Promise<{ id: string }> }) {
  const token = await sessionToken();
  if (!token) return new Response("Sign in to download.", { status: 401 });
  const { id } = await params;
  try {
    const upstream = await api.ci.download(token, id);
    return new Response(upstream.body, {
      status: 200,
      headers: {
        "Content-Type": upstream.headers.get("Content-Type") ?? "application/octet-stream",
        "Content-Disposition": upstream.headers.get("Content-Disposition") ?? 'attachment; filename="recipe-document"',
        "Cache-Control": "no-store, private",
        "X-Content-Type-Options": "nosniff",
      },
    });
  } catch (error) {
    if (error instanceof ApiError) return new Response(error.message, { status: error.status });
    return new Response("The document could not be downloaded. Try again.", { status: 502 });
  }
}
