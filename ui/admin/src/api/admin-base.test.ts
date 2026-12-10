import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { adminAPIBase } from "@/utils/config";

// The gateway routes only /opportunities/admin/* to the api's /admin/*: every
// admin call must be made against the site's apiURL (prefix included), never
// the bare api.stawi.org root.

const created: Array<{ apiBaseUrl?: string }> = [];
vi.mock("@stawi/auth-runtime", () => ({
  createAuthRuntime: (cfg: { apiBaseUrl?: string }) => {
    created.push(cfg);
    return {
      // The runtime joins `${apiBaseUrl}${path}`; echo the URL it would call.
      fetch: async (path: string) => `${cfg.apiBaseUrl}${path}`,
      upload: async (path: string) => `${cfg.apiBaseUrl}${path}`,
      getRoles: async () => [],
    };
  },
}));

function siteParams(params: Record<string, string>) {
  vi.stubGlobal("window", { location: { origin: "https://stawicv.test" } });
  vi.stubGlobal("document", {
    querySelector: (sel: string) => (sel === 'meta[name="site-params"]' ? { content: JSON.stringify(params) } : null),
  });
}

describe("adminAPIBase", () => {
  it("is the apiURL, prefix kept", () =>
    expect(`${adminAPIBase({ apiURL: "https://api.stawi.org/opportunities" })}/admin/settings`).toBe(
      "https://api.stawi.org/opportunities/admin/settings",
    ));

  it("does not double a trailing slash", () =>
    expect(`${adminAPIBase({ apiURL: "https://api.stawi.org/opportunities/" })}/admin/settings`).toBe(
      "https://api.stawi.org/opportunities/admin/settings",
    ));
});

describe("admin client base URL", () => {
  beforeEach(() => {
    vi.resetModules();
    created.length = 0;
  });
  afterEach(() => vi.unstubAllGlobals());

  it("calls <apiURL>/admin/... from the site params, not candidatesAPIURL", async () => {
    siteParams({ apiURL: "https://api.example.test/opportunities/", candidatesAPIURL: "https://api.example.test" });
    const { fetchAdminJSON, listSettings } = await import("./admin-client");
    expect(await fetchAdminJSON("/admin/ops/overview")).toBe("https://api.example.test/opportunities/admin/ops/overview");
    expect(await listSettings()).toBe("https://api.example.test/opportunities/admin/settings");
    expect(created).toHaveLength(1);
  });

  it("defaults to the production opportunities prefix", async () => {
    vi.stubGlobal("window", { location: { origin: "https://stawicv.test" } });
    vi.stubGlobal("document", { querySelector: () => null });
    const { fetchAdminJSON } = await import("./admin-client");
    expect(await fetchAdminJSON("/admin/audit")).toBe("https://api.stawi.org/opportunities/admin/audit");
  });
});
