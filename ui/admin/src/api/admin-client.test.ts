import { describe, expect, it } from "vitest";
import { opportunitiesAdminAuthScopes } from "./admin-client";

describe("opportunities admin auth runtime scopes", () => {
  it("requests only scopes allowed by the OAuth client", () => {
    expect(opportunitiesAdminAuthScopes).toEqual([
      "openid",
      "profile",
      "offline_access",
    ]);
  });
});

import { parseAdminError, refanoutQuery } from "./admin-client";

describe("parseAdminError", () => {
  it("reads the api's error envelope", () => {
    const e = parseAdminError(
      new Error('API 400: {"error":{"code":"invalid_value","message":"how_to_apply.backfill_limit: 999 is above the maximum 200"}}\n'),
    );
    expect(e.status).toBe(400);
    expect(e.code).toBe("invalid_value");
    expect(e.message).toBe("how_to_apply.backfill_limit: 999 is above the maximum 200");
  });

  it("reads a body the runtime cut at 200 characters", () => {
    const body = `{"error":{"code":"no_recipe","message":"${"x".repeat(250)}"}}`.slice(0, 200);
    const e = parseAdminError(new Error(`API 409: ${body}`));
    expect(e.status).toBe(409);
    expect(e.code).toBe("no_recipe");
    expect(e.message.endsWith("…")).toBe(true);
  });

  it("keeps a non-API error's message", () => {
    const e = parseAdminError(new Error("fetch failed"));
    expect(e.status).toBe(0);
    expect(e.message).toBe("fetch failed");
  });
});

describe("refanoutQuery", () => {
  it("dry run carries dry_run and no confirm", () => {
    const q = new URLSearchParams(refanoutQuery({ mode: "retire", kind: "job", limit: 50, seen_since: "2026-11-01" }, true));
    expect(q.get("retire")).toBe("true");
    expect(q.get("dry_run")).toBe("true");
    expect(q.get("confirm")).toBeNull();
    expect(q.get("kind")).toBe("job");
  });

  it("apply carries confirm and no dry_run; blank fields are left out", () => {
    const q = new URLSearchParams(refanoutQuery({ mode: "refanout", kind: " ", after_id: "abc" }, false));
    expect(q.get("confirm")).toBe("true");
    expect(q.get("dry_run")).toBeNull();
    expect(q.has("kind")).toBe(false);
    expect(q.get("after_id")).toBe("abc");
    expect(q.has("retire")).toBe(false);
  });
});
