#!/usr/bin/env node
/**
 * Count currently listed (hidden=false) jobs per crawling seed/source shown on
 * the admin Sources page.
 *
 * Usage:
 *   ADMIN_API_URL=https://api.stawi.org ADMIN_TOKEN=<admin-jwt> \
 *     node .opencode/skills/crawl-seed-job-count/scripts/seed-job-counts.mjs \
 *     [--name <substring>] [--json]
 *
 * Calls GET /admin/sources (paginated) and then
 * GET /admin/opportunities?source_id=<id>&hidden=false&limit=1 for each source,
 * reading `total`. Requires an admin OIDC Bearer JWT; the token is never logged.
 */

const args = process.argv.slice(2);
const nameIdx = args.indexOf("--name");
const nameFilter = nameIdx >= 0 ? (args[nameIdx + 1] || "").trim().toLowerCase() : "";
const asJson = args.includes("--json");

const api = (process.env.ADMIN_API_URL || "https://api.stawi.org").replace(/\/+$/, "");
const token = (process.env.ADMIN_TOKEN || "").trim();

if (!token) {
  console.error("ADMIN_TOKEN is required (admin OIDC Bearer JWT).");
  process.exit(2);
}

async function adminGet(path) {
  const res = await fetch(`${api}${path}`, {
    headers: { Authorization: `Bearer ${token}`, Accept: "application/json" },
  });
  if (!res.ok) {
    const body = await res.text().catch(() => "");
    throw new Error(`GET ${path} -> ${res.status} ${body.slice(0, 300)}`);
  }
  return res.json();
}

async function listSources() {
  const out = [];
  const limit = 100;
  for (let offset = 0; ; ) {
    const page = await adminGet(`/admin/sources?limit=${limit}&offset=${offset}`);
    const batch = Array.isArray(page.sources) ? page.sources : [];
    out.push(...batch);
    offset += batch.length;
    if (batch.length === 0 || offset >= (page.total ?? 0)) break;
  }
  return out;
}

async function countJobs(sourceId) {
  const page = await adminGet(
    `/admin/opportunities?source_id=${encodeURIComponent(sourceId)}&hidden=false&limit=1`,
  );
  return Number(page.total ?? 0);
}

async function main() {
  let sources = await listSources();
  if (nameFilter) {
    sources = sources.filter((s) =>
      [s.name, s.base_url, s.id, s.country]
        .filter(Boolean)
        .some((v) => String(v).toLowerCase().includes(nameFilter)),
    );
  }

  const rows = [];
  for (const s of sources) {
    rows.push({
      id: s.id,
      seed: s.name || s.base_url || s.id,
      base_url: s.base_url || "",
      type: s.type || "",
      status: s.status || "",
      country: s.country || "",
      jobs: await countJobs(s.id),
    });
  }
  rows.sort((a, b) => b.jobs - a.jobs || a.seed.localeCompare(b.seed));

  if (asJson) {
    console.log(
      JSON.stringify(
        {
          api,
          filter: nameFilter || null,
          sources: rows.length,
          total_jobs: rows.reduce((n, r) => n + r.jobs, 0),
          counts: rows,
        },
        null,
        2,
      ),
    );
    return;
  }

  const seedW = Math.max(4, ...rows.map((r) => r.seed.length));
  const urlW = Math.max(9, ...rows.map((r) => r.base_url.length));
  const statusW = Math.max(6, ...rows.map((r) => r.status.length));
  console.log(
    `${"Seed".padEnd(seedW)}  ${"Base URL".padEnd(urlW)}  ${"Status".padEnd(statusW)}  Jobs`,
  );
  for (const r of rows) {
    console.log(
      `${r.seed.padEnd(seedW)}  ${r.base_url.padEnd(urlW)}  ${r.status.padEnd(statusW)}  ${r.jobs}`,
    );
  }
  console.log(
    `\n${rows.length} sources · ${rows.reduce((n, r) => n + r.jobs, 0)} listed jobs`,
  );
}

main().catch((err) => {
  console.error(String(err?.message || err));
  process.exit(1);
});
