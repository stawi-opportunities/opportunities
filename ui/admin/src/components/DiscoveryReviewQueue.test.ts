import { describe, expect, it } from "vitest";
import { countrySummary, discoveryLabel, termsHref } from "./DiscoveryReviewQueue";
import type { DiscoveryEvidence } from "@/api/admin-client";

const evidence = (countries: Record<string, number>, extra: Partial<DiscoveryEvidence> = {}): DiscoveryEvidence => ({
  method: "ats",
  sampled_jobs: 10,
  african_jobs: 6,
  robots_allowed: true,
  discovered_at: "2026-12-02T00:00:00Z",
  countries,
  ...extra,
});

describe("countrySummary", () => {
  it("lists countries most jobs first, ties alphabetical", () => {
    expect(countrySummary(evidence({ UG: 1, KE: 3, TZ: 1 }))).toBe("KE 3 · TZ 1 · UG 1");
  });

  it("caps the list and counts the rest", () => {
    expect(countrySummary(evidence({ KE: 5, UG: 4, TZ: 3, RW: 2, ET: 1 }), 2)).toBe("KE 5 · UG 4 +3");
  });

  it("shows a dash with no evidence or no countries", () => {
    expect(countrySummary(undefined)).toBe("—");
    expect(countrySummary(evidence({}))).toBe("—");
  });
});

describe("discoveryLabel", () => {
  it("names the ATS platform and board", () => {
    expect(discoveryLabel({ discovered_by: "ats:workable", discovery_evidence: evidence({}, { platform: "workable", tenant: "acme" }) })).toBe(
      "workable · acme",
    );
  });

  it("names the other discovery methods", () => {
    expect(discoveryLabel({ discovered_by: "sitemap_jsonld" })).toBe("career site (JSON-LD)");
    expect(discoveryLabel({ discovered_by: "crawl_link" })).toBe("link on a crawled page");
    expect(discoveryLabel({})).toBe("—");
  });
});

describe("termsHref", () => {
  it.each([
    "javascript:alert(document.cookie)",
    "JaVaScRiPt:alert(1)",
    " javascript:alert(1)",
    "data:text/html,<script>alert(1)</script>",
    "DATA:text/html,x",
    "//evil.example.com/terms",
    "/terms",
    "vbscript:msgbox(1)",
    "",
  ])("refuses %s", (u) => {
    expect(termsHref(evidence({}, { terms_url: u }))).toBe("");
  });

  it("keeps an http(s) terms page, scheme case normalised", () => {
    expect(termsHref(evidence({}, { terms_url: "HTTPS://Acme.co.ke/terms" }))).toBe("https://acme.co.ke/terms");
    expect(termsHref(undefined)).toBe("");
  });
});
