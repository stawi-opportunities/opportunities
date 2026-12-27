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

import { parseAdminError, refanoutQuery, withReason } from "./admin-client";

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

describe("withReason", () => {
  it("puts the reason in a POST body that had none", () =>
    expect(withReason("/admin/sources/s1/stop", "POST", undefined, " board gone ")).toEqual({
      path: "/admin/sources/s1/stop",
      body: { reason: "board gone" },
    }));

  it("adds the reason next to the body's fields", () =>
    expect(withReason("/admin/sources/s1/crawl-limits", "PUT", { delay_ms: 500 }, "slow host")).toEqual({
      path: "/admin/sources/s1/crawl-limits",
      body: { delay_ms: 500, reason: "slow host" },
    }));

  it("keeps a reason the body already carries", () =>
    expect(withReason("/x", "POST", { reason: "spam board" }, "other").body).toEqual({ reason: "spam board" }));

  it("puts a DELETE's reason in the query, encoded", () =>
    expect(withReason("/admin/sources/s1", "DELETE", undefined, "dup of s2 & s3")).toEqual({
      path: "/admin/sources/s1?reason=dup%20of%20s2%20%26%20s3",
      body: undefined,
    }));

  it("appends to an existing query", () =>
    expect(withReason("/admin/settings/k?expected_version=2", "DELETE", undefined, "r").path).toBe(
      "/admin/settings/k?expected_version=2&reason=r",
    ));

  it("leaves the request alone without a reason", () =>
    expect(withReason("/admin/sources/s1/pause", "POST", undefined, "  ")).toEqual({ path: "/admin/sources/s1/pause", body: undefined }));
});

import { closedReleaseHidden, closedReleaseMessage } from "./admin-client";

describe("closedReleaseMessage", () => {
  const refused = (status: number, code: string, message: string) =>
    new Error(`API ${status}: ${JSON.stringify({ error: { code, message } })}`);

  it.each([
    ["release_busy", "An expiry sweep is running on this source; nothing was released. Retry in a minute."],
    ["release_too_large", "This source has more than 10000 stale listings; nothing was released. Contact engineering."],
    ["park_stale", "The source's latest crawl is no longer closed; nothing was released."],
    ["not_parked", "This source was already released or is not parked."],
  ])("explains the %s refusal", (code, want) => {
    expect(closedReleaseMessage(refused(409, code, "server text"))).toBe(want);
  });

  it.each([
    [409, "worker_policy_unknown", "the worker has not reported its settings in the last few minutes"],
    [409, "worker_policy_disagrees", "worker pods report different expiry settings"],
    [503, "audit_unavailable", "the change was not attempted because its audit record could not be written; retry"],
  ])("keeps the server message for %s %s", (status, code, msg) => {
    expect(closedReleaseMessage(refused(status, code, msg))).toBe(msg);
  });

  it("falls back to a fixed text when the server sent no message", () => {
    expect(closedReleaseMessage(new Error("API 503: "))).toBe("The release failed; nothing was released.");
    expect(closedReleaseMessage(new Error('API 409: {"error":{"code":"worker_policy_unknown","message":""}}'))).toMatch(
      /^The worker has not reported/,
    );
  });

  it("keeps a network error's message", () => {
    expect(closedReleaseMessage(new Error("fetch failed"))).toBe("fetch failed");
  });
});

describe("closedReleaseHidden", () => {
  it("reads the snake_case hidden count", () => {
    expect(closedReleaseHidden({ expired: 7 })).toBe(7);
    expect(closedReleaseHidden({})).toBe(0);
    expect(closedReleaseHidden(undefined)).toBe(0);
  });
});

import { isHeld, isPost, moderationErrorText } from "./admin-client";

describe("free posts in the Jobs page", () => {
  it("knows a post by is_post or, on an older api, by its apply channel", () => {
    expect(isPost({ is_post: true })).toBe(true);
    expect(isPost({ attributes: { apply_channel: "stawi_post" } })).toBe(true);
    expect(isPost({ is_post: false, attributes: { apply_channel: "stawi_hire" } })).toBe(false);
  });

  it("tells a review hold from a moderator's hide", () => {
    expect(isHeld({ hidden: true, hidden_reason: "held: new poster review" })).toBe(true);
    expect(isHeld({ hidden: true, hidden_reason: "rejected: fee" })).toBe(false);
    expect(isHeld({ hidden: false, hidden_reason: "held: x" })).toBe(false);
  });

  it("explains an approve the listing's closure or expiry blocked", () => {
    expect(
      moderationErrorText(
        new Error('API 409: {"error":{"code":"employer_unlisted","message":"the employer has taken this listing down"}}'),
      ),
    ).toBe("This listing expired or was closed by the poster, so it cannot be approved.");
    expect(
      moderationErrorText(
        new Error('API 409: {"error":{"code":"listing_changed","message":"this post was already reviewed"}}'),
      ),
    ).toBe("Another moderator already reviewed this post. Reload to see what was decided.");
    expect(moderationErrorText(new Error('API 500: {"error":{"code":"x","message":"boom"}}'))).toBe("boom");
  });
});
