import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("server-only", () => ({}));

const { appleName, authorizeUrl, enabledProviders, isProvider, sha256Hex } = await import("./social");

afterEach(() => vi.unstubAllEnvs());

describe("social sign-in helpers", () => {
  it("builds the Google URL as an implicit form_post request with state and nonce", () => {
    vi.stubEnv("CUSTOMER_APP_URL", "https://app.misett.com/");
    const url = new URL(authorizeUrl("google", "web-id", "st", "no"));
    expect(url.origin + url.pathname).toBe("https://accounts.google.com/o/oauth2/v2/auth");
    expect(Object.fromEntries(url.searchParams)).toMatchObject({
      client_id: "web-id",
      redirect_uri: "https://app.misett.com/auth/google/callback",
      response_type: "id_token",
      response_mode: "form_post",
      state: "st",
      nonce: "no",
    });
  });

  it("builds the Apple URL asking for name and email", () => {
    vi.stubEnv("CUSTOMER_APP_URL", "https://app.misett.com");
    const url = new URL(authorizeUrl("apple", "com.misett.web", "st", "no"));
    expect(url.host).toBe("appleid.apple.com");
    expect(url.searchParams.get("scope")).toBe("name email");
    expect(url.searchParams.get("response_mode")).toBe("form_post");
    expect(url.searchParams.get("redirect_uri")).toBe("https://app.misett.com/auth/apple/callback");
  });

  it("shows only configured providers", () => {
    vi.stubEnv("GOOGLE_WEB_CLIENT_ID", "");
    vi.stubEnv("APPLE_SERVICES_ID", "com.misett.web");
    expect(enabledProviders()).toEqual(["apple"]);
  });

  it("reads Apple's one-time name and ignores junk", () => {
    expect(appleName('{"name":{"firstName":"Dion","lastName":"Baptiste"},"email":"x@y.z"}')).toEqual({
      first_name: "Dion",
      last_name: "Baptiste",
    });
    expect(appleName("not json")).toEqual({});
    expect(appleName(null)).toEqual({});
    expect(appleName('{"name":{"firstName":42}}')).toEqual({ first_name: undefined, last_name: undefined });
  });

  it("knows its providers and hashes nonces", () => {
    expect(isProvider("google")).toBe(true);
    expect(isProvider("facebook")).toBe(false);
    expect(sha256Hex("abc")).toBe("ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad");
  });
});
