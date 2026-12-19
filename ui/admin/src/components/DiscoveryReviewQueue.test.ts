import { describe, expect, it } from "vitest";
import { countrySummary, discoveryLabel, locatedSummary } from "./DiscoveryReviewQueue";
import type { DiscoveryEvidence } from "@/api/admin-client";

const evidence = (countries: Record<string, number>, extra: Partial<DiscoveryEvidence> = {}): DiscoveryEvidence => ({
  method: "ats",
  sampled_jobs: 10,
  located_jobs: 6,
  discovered_at: "2026-12-02T00:00:00Z",
  countries,
  ...extra,
});

describe("locatedSummary", () => {
  it("counts the jobs that name a country, on old evidence too", () => {
    const ev = evidence({ DE: 6 });
    expect(locatedSummary(ev)).toBe(`6 of ${ev.sampled_jobs}`);
    expect(locatedSummary({ ...ev, located_jobs: undefined, african_jobs: 3 })).toBe(`3 of ${ev.sampled_jobs}`);
  });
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
