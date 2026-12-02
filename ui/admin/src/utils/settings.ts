import type { EffectiveReport, SettingDef, SettingView } from "@/api/admin-client";

const UNIT_NS: Record<string, number> = {
  ns: 1,
  us: 1e3,
  "µs": 1e3,
  "μs": 1e3,
  ms: 1e6,
  s: 1e9,
  m: 60e9,
  h: 3600e9,
};

/**
 * parseGoDuration reads a Go duration string ("90s", "1h30m", "250ms") into
 * nanoseconds, as time.ParseDuration does. Returns null when it is not one.
 */
export function parseGoDuration(raw: string): number | null {
  let s = raw.trim();
  if (!s) return null;
  let sign = 1;
  if (s[0] === "-" || s[0] === "+") {
    if (s[0] === "-") sign = -1;
    s = s.slice(1);
  }
  if (s === "0") return 0;
  if (!s) return null;
  const re = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/y;
  let total = 0;
  let pos = 0;
  while (pos < s.length) {
    re.lastIndex = pos;
    const m = re.exec(s);
    if (!m) return null;
    total += Number(m[1]) * (UNIT_NS[m[2]!] ?? 0);
    pos = re.lastIndex;
  }
  return sign * total;
}

/** formatNanos renders nanoseconds the way operators type them ("48h", "1m30s"). */
export function formatNanos(ns: number): string {
  if (ns === 0) return "0s";
  const neg = ns < 0;
  let rest = Math.abs(ns);
  if (rest < 1e9) {
    const ms = rest / 1e6;
    return `${neg ? "-" : ""}${Number.isInteger(ms) ? ms : ms.toFixed(3)}ms`;
  }
  const h = Math.floor(rest / 3600e9);
  rest -= h * 3600e9;
  const m = Math.floor(rest / 60e9);
  rest -= m * 60e9;
  const s = rest / 1e9;
  let out = "";
  if (h) out += `${h}h`;
  if (m) out += `${m}m`;
  if (s) out += `${Number.isInteger(s) ? s : Number(s.toFixed(3))}s`;
  return (neg ? "-" : "") + out;
}

/**
 * validateSetting mirrors crawlsettings.Def.Normalize: it returns an error
 * message for a value the server would refuse, or null. The server stays the
 * authority; this only saves a round trip.
 */
export function validateSetting(def: SettingDef, raw: string): string | null {
  const v = raw.trim();
  if (!v) return "Enter a value.";
  switch (def.type) {
    case "enum":
      return def.enum?.includes(v.toLowerCase()) ? null : `Choose one of ${(def.enum ?? []).join(", ")}.`;
    case "bool":
      return /^(1|0|t|f|true|false)$/i.test(v) ? null : "Enter true or false.";
    case "int": {
      if (!/^[+-]?\d+$/.test(v)) return "Enter a whole number.";
      return rangeError(def, Number(v));
    }
    case "float": {
      const n = Number(v);
      if (!/^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$/.test(v) || !Number.isFinite(n)) return "Enter a number.";
      return rangeError(def, n);
    }
    case "duration": {
      const ns = parseGoDuration(v);
      if (ns === null) return "Enter a duration such as 90s, 15m or 48h.";
      const lo = def.min ? parseGoDuration(def.min) : null;
      const hi = def.max ? parseGoDuration(def.max) : null;
      if (lo !== null && ns < lo) return `Must be at least ${def.min}.`;
      if (hi !== null && ns > hi) return `Must be at most ${def.max}.`;
      return null;
    }
    default:
      return null;
  }
}

function rangeError(def: SettingDef, n: number): string | null {
  if (def.min !== undefined && def.min !== "" && n < Number(def.min)) return `Must be at least ${def.min}.`;
  if (def.max !== undefined && def.max !== "" && n > Number(def.max)) return `Must be at most ${def.max}.`;
  return null;
}

/** The value a setting's input starts from: its override, else its default. */
export function initialValue(s: SettingView): string {
  return s.override ?? s.default;
}

/** Whether the typed value differs from what is stored (override or default). */
export function isDirty(s: SettingView, value: string): boolean {
  return value.trim() !== initialValue(s);
}

export const GROUP_ORDER = [
  "how_to_apply",
  "reconcile",
  "expiry",
  "crawl",
  "recipe",
  "inference",
  "frontier",
  "worker",
] as const;

export const GROUP_LABELS: Record<string, { title: string; blurb: string }> = {
  how_to_apply: {
    title: "How to apply",
    blurb: "What unpeeled listings show, and how fast the backfill peels them.",
  },
  reconcile: {
    title: "Reconcile",
    blurb: "Hiding listings a board stopped showing, and the breaker that parks a big hide.",
  },
  expiry: {
    title: "Expiry",
    blurb: "The retention sweep that hides listings nobody has seen for a while.",
  },
  crawl: { title: "Crawl", blurb: "Slice size, spacing and ingest backpressure." },
  recipe: { title: "Recipes", blurb: "When recipes are regenerated and how they are judged." },
  inference: { title: "Inference", blurb: "Model calls made by the crawl plane." },
  frontier: { title: "Frontier", blurb: "The URL frontier worker." },
  worker: { title: "Worker", blurb: "Ingest and embedding in the worker." },
};

/** groupSettings orders groups as the registry does, unknown groups last. */
export function groupSettings(views: SettingView[]): Array<{ group: string; items: SettingView[] }> {
  const by = new Map<string, SettingView[]>();
  for (const v of views) {
    const list = by.get(v.group) ?? [];
    list.push(v);
    by.set(v.group, list);
  }
  const known = GROUP_ORDER.filter((g) => by.has(g));
  const extra = [...by.keys()].filter((g) => !(GROUP_ORDER as readonly string[]).includes(g)).sort();
  return [...known, ...extra].map((group) => ({ group, items: by.get(group)! }));
}

/** What a confirm-gated switch does, shown in its confirmation dialog. */
export function confirmExplanation(def: SettingDef, next: string): string {
  switch (def.key) {
    case "how_to_apply.unpeeled_mode":
      if (next === "publish")
        return "Every listing not yet peeled will show its raw text publicly, paywalled how-to-apply instructions included.";
      if (next === "excerpt")
        return "Every listing not yet peeled will show the opening of its raw text; instructions near the top can leak.";
      return "Every listing not yet peeled will show a placeholder until the backfill peels it.";
    case "reconcile.mode":
    case "expiry.mode": {
      const what = def.key === "reconcile.mode" ? "Reconcile" : "The expiry sweep";
      if (next === "enforce") return `${what} will start hiding listings in bulk again (the breaker still applies).`;
      if (next === "dry_run") return `${what} will only measure; listings it would hide stay visible.`;
      return `${what} will stop entirely; stale listings stay visible until it is turned back on.`;
    }
    default:
      return "This switch can hide or expose listings in bulk.";
  }
}

/**
 * sameSettingValue compares two values of one setting the way the server
 * parses them, so "48h" equals "48h0m0s", "4" equals "4.0" and "TRUE" equals
 * "true".
 */
export function sameSettingValue(def: Pick<SettingDef, "type">, a: string, b: string): boolean {
  const x = a.trim();
  const y = b.trim();
  if (x === y) return true;
  switch (def.type) {
    case "duration": {
      const nx = parseGoDuration(x);
      return nx !== null && nx === parseGoDuration(y);
    }
    case "int":
    case "float":
      return x !== "" && y !== "" && Number(x) === Number(y);
    case "bool": {
      const t = (v: string) => /^(1|t|true)$/i.test(v);
      const f = (v: string) => /^(0|f|false)$/i.test(v);
      return (t(x) && t(y)) || (f(x) && f(y));
    }
    default:
      return x.toLowerCase() === y.toLowerCase();
  }
}

/**
 * pendingRestart is the override a restart-applied setting has not picked up
 * yet: set when some consumer still reports, from its start-up, a value other
 * than the override. Null for live settings, without an override, or when
 * every consumer already runs with it.
 */
export function pendingRestart(s: SettingView): string | null {
  if (s.apply !== "restart" || s.override === null || !s.effective) return null;
  const reported = Object.values(s.effective).flatMap(reportedValues);
  if (reported.length === 0) return null;
  return reported.some((v) => !sameSettingValue(s, v, s.override!)) ? s.override : null;
}

/** Every value a component's pods report: its distinct values, else the one value. */
export function reportedValues(e: EffectiveReport): string[] {
  return e.values && e.values.length > 0 ? e.values : [e.value];
}

/**
 * disagreement is the warning for a component whose pods report different
 * values ("crawler pods disagree: 2, 4 — a rollout may be in progress"), or
 * null when they agree.
 */
export function disagreement(component: string, e: EffectiveReport): string | null {
  if (!e.disagree) return null;
  const vals = reportedValues(e);
  return `${component} pods disagree: ${vals.join(", ")} — a rollout may be in progress`;
}

/** Whether a setting is a safety knob: a bulk switch or a breaker with a confirm rule. */
export function isSafetyKnob(s: Pick<SettingDef, "confirm"> & { confirm_when?: string }): boolean {
  return s.confirm || !!s.confirm_when;
}

/** What applies once the override is removed: the deploy env var, else the default. */
export function resetExplanation(s: SettingView): string {
  return `The override (${s.override}) is removed. After the reset the deploy env value of ${s.env} applies, or the default ${s.default}; the api cannot see the env value.`;
}

/**
 * confirmWhenHint reads the server's confirm_when ("below the default",
 * "above the default", "0 (no limit)") as a field hint.
 */
export function confirmWhenHint(s: Pick<SettingDef, "default"> & { confirm_when?: string }): string | null {
  const w = s.confirm_when?.trim();
  if (!w) return null;
  if (/^0\b/.test(w)) return `Asks for confirmation when set to ${w}.`;
  if (/the default$/.test(w)) return `Asks for confirmation when set ${w} (${s.default}).`;
  return `Asks for confirmation when set ${w}.`;
}

/**
 * serverConfirmMessage turns a 428 confirm_required message into dialog text:
 * the "resend with confirm=true" instruction is for API clients, not people.
 */
export function serverConfirmMessage(raw: string): string {
  const m = raw.replace(/[;,.]?\s*resend with confirm=true\.?\s*$/i, "").trim();
  if (!m) return "The server asks you to confirm this change.";
  return `${m.charAt(0).toUpperCase()}${m.slice(1)}${/[.!?]$/.test(m) ? "" : "."}`;
}
