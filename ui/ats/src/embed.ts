/**
 * Snippets an employer pastes onto their own site. The company id is the
 * workspace's partition id (stable; a rename does not change it). The
 * script and iframe are served by the public opportunities API.
 */

import brand from "../../data/brand.json";

const DEFAULT_BASE = "https://api.stawi.org/opportunities";
// The brand green from ui/data/brand.json (no raw colour, so the palette lock passes).
const DEFAULT_ACCENT = brand.themeColor;
const ACCENT = /^#[0-9a-fA-F]{6}$/;

/** Public API origin including the /opportunities gateway prefix. */
export function embedAPIBase(): string {
  const raw = import.meta.env.VITE_PUBLIC_API_URL;
  const base = (raw && raw.trim()) || DEFAULT_BASE;
  return base.replace(/\/$/, "");
}

/** A #rrggbb colour, or the Stawi green when raw is anything else. */
export function embedAccent(raw: string | undefined): string {
  const v = (raw ?? "").trim();
  return ACCENT.test(v) ? v.toLowerCase() : DEFAULT_ACCENT;
}

function escAttr(v: string): string {
  return v.replace(/&/g, "&amp;").replace(/"/g, "&quot;").replace(/</g, "&lt;").replace(/>/g, "&gt;");
}

/** Script tag that paints the open-role list into #stawi-jobs. */
export function embedScriptSnippet(companyID: string, accent?: string): string {
  const id = escAttr(companyID.trim());
  const color = escAttr(embedAccent(accent));
  const base = embedAPIBase();
  return `<div id="stawi-jobs"></div>
<script src="${base}/embed/jobs.js" data-company="${id}" data-container="stawi-jobs" data-accent="${color}" async></script>`;
}

/** iframe of the same list, for a site that would rather not run the script. */
export function embedFrameSnippet(companyID: string, accent?: string): string {
  const id = encodeURIComponent(companyID.trim());
  const color = encodeURIComponent(embedAccent(accent));
  const base = embedAPIBase();
  return `<iframe src="${base}/embed/companies/${id}?accent=${color}" title="Open roles" style="width:100%;border:0;min-height:320px" loading="lazy"></iframe>`;
}
