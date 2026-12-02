// Public API load test: search, the home feed, the job page and related
// listings, each its own scenario with its own latency threshold.
//
//   k6 run -e BASE_URL=https://<host>/opportunities tests/k6/api_load.js
//   k6 run -e BASE_URL=http://localhost:8082 -e PROFILE=smoke tests/k6/api_load.js
//
// Env:
//   BASE_URL    api root, prefix included (the public gateway serves the api
//               under /opportunities; a direct port-forward serves it at /).
//   PROFILE     smoke (1 min, light) | launch (default; ramps to the launch
//               rates) | soak (launch rates held for 30 min).
//   RATE_SCALE  multiplies every scenario's arrival rate (default 1).
//   HOLD        how long the launch profile holds the peak (default 3m).
//   CACHE_BUST  1 adds a unique parameter to every request so Cloudflare
//               cannot answer it: measures the origin, not the edge.
//
// Launch sizing: ~5,000 visitors arriving over an hour or two after a
// campaign, ~10 page views each, peaking at a few hundred concurrent. Each
// page view costs about one API read; at 2x headroom that is ~40 searches,
// ~20 feeds, ~30 job pages and ~15 related reads per second at peak.
import http from "k6/http";
import { check, fail } from "k6";
import { Trend } from "k6/metrics";

const BASE = (__ENV.BASE_URL || "http://localhost:8082").replace(/\/$/, "");
const PROFILE = __ENV.PROFILE || "launch";
const SCALE = Number(__ENV.RATE_SCALE || "1");
const BUST = __ENV.CACHE_BUST === "1";

const QUERIES = [
  "nurse", "engineer", "teacher", "accountant", "driver", "sales", "marketing",
  "data analyst", "software developer", "project manager", "scholarship",
  "internship", "remote", "nairobi", "lagos", "kampala", "customer service",
  "finance", "health", "logistics",
];
const COUNTRIES = ["KE", "UG", "TZ", "NG", "ZA", "GH", "RW", "ET"];
const KINDS = ["", "", "", "job", "scholarship", "tender", "funding"];

const latency = {
  search: new Trend("search_duration", true),
  feed: new Trend("feed_duration", true),
  job: new Trend("job_page_duration", true),
  related: new Trend("related_duration", true),
};

// Peak arrival rates per second (scaled by RATE_SCALE).
const PEAK = { search: 40, feed: 20, job: 30, related: 15 };

function scenario(name, exec) {
  const peak = Math.max(1, Math.round(PEAK[name] * SCALE));
  const vus = { preAllocatedVUs: Math.max(10, peak * 2), maxVUs: Math.max(50, peak * 10) };
  const tags = { scenario_name: name };
  if (PROFILE === "smoke") {
    return { executor: "constant-arrival-rate", rate: Math.max(1, Math.round(peak / 10)), timeUnit: "1s",
      duration: "1m", exec, tags, ...vus };
  }
  const hold = __ENV.HOLD || (PROFILE === "soak" ? "30m" : "3m");
  return {
    executor: "ramping-arrival-rate", startRate: 1, timeUnit: "1s", exec, tags, ...vus,
    stages: [
      { target: Math.round(peak / 2), duration: "1m" },
      { target: peak, duration: "1m" },
      { target: peak, duration: hold },
      { target: 0, duration: "30s" },
    ],
  };
}

export const options = {
  scenarios: {
    search: scenario("search", "search"),
    feed: scenario("feed", "feed"),
    job_page: scenario("job", "jobPage"),
    related: scenario("related", "related"),
  },
  thresholds: {
    http_req_failed: ["rate<0.01"],
    checks: ["rate>0.99"],
    search_duration: ["p(95)<800", "p(99)<2000"],
    feed_duration: ["p(95)<800", "p(99)<2000"],
    job_page_duration: ["p(95)<300", "p(99)<1000"],
    related_duration: ["p(95)<800", "p(99)<2000"],
  },
  summaryTrendStats: ["avg", "min", "med", "p(90)", "p(95)", "p(99)", "max"],
};

function pick(list) {
  return list[Math.floor(Math.random() * list.length)];
}

function url(path, params) {
  const qs = Object.entries(params || {})
    .filter(([, v]) => v !== "" && v !== undefined)
    .map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`);
  if (BUST) qs.push(`_k6=${Date.now()}-${Math.random().toString(36).slice(2)}`);
  return `${BASE}${path}${qs.length ? "?" + qs.join("&") : ""}`;
}

function get(kind, target) {
  const res = http.get(target, { tags: { endpoint: kind }, headers: { Accept: "application/json" } });
  latency[kind].add(res.timings.duration);
  return res;
}

// setup collects live slugs for the job page and related scenarios.
export function setup() {
  const slugs = new Set();
  for (const q of ["", "nurse", "engineer", "teacher", "sales"]) {
    const res = http.get(url("/api/search", { q, limit: 50 }));
    if (res.status !== 200) continue;
    for (const r of res.json("results") || []) {
      if (r.slug) slugs.add(r.slug);
    }
  }
  if (slugs.size === 0) fail(`no listings found at ${BASE}/api/search`);
  return { slugs: Array.from(slugs) };
}

export function search() {
  const params = { q: Math.random() < 0.8 ? pick(QUERIES) : "", limit: 20 };
  if (Math.random() < 0.3) params.country = pick(COUNTRIES);
  const kind = pick(KINDS);
  if (kind) params.kind = kind;
  const res = get("search", url("/api/search", params));
  check(res, {
    "search 200": (r) => r.status === 200,
    "search has results array": (r) => r.status === 200 && Array.isArray(r.json("results")),
  });
}

export function feed() {
  const res = get("feed", url("/api/feed", { country: pick(COUNTRIES), tier_limit: 20, sort: "recent" }));
  check(res, {
    "feed 200": (r) => r.status === 200,
    "feed has tiers": (r) => r.status === 200 && Array.isArray(r.json("tiers")),
  });
}

export function jobPage(data) {
  const slug = pick(data.slugs);
  const res = get("job", url(`/api/opportunities/${encodeURIComponent(slug)}`));
  // A listing can close mid-run: 410 Gone is a correct answer.
  check(res, { "job page 200 or 410": (r) => r.status === 200 || r.status === 410 });
}

export function related(data) {
  const slug = pick(data.slugs);
  const res = get("related", url(`/api/opportunities/${encodeURIComponent(slug)}/related`, { limit: 8 }));
  check(res, { "related 200 or 410": (r) => r.status === 200 || r.status === 410 });
}
