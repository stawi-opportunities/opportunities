import { useEffect, useState } from "react";

/** Hire's sections. Each has a real URL so reload and back/forward work. */
export type Section = "today" | "jobs" | "pipeline" | "interviews" | "settings";

export const SECTIONS: { id: Section; label: string; path: string }[] = [
  { id: "today", label: "Today", path: "" },
  { id: "jobs", label: "Jobs", path: "jobs/" },
  { id: "pipeline", label: "Pipeline", path: "pipeline/" },
  { id: "settings", label: "Settings", path: "settings/" },
];

/**
 * Pages outside the employer sections: "My interviews" is the candidate's
 * own page (the interview email links here). It needs no company
 * workspace and is not in the employer navigation.
 */
export const CANDIDATE_PAGES: { id: Section; label: string; path: string }[] = [
  { id: "interviews", label: "My interviews", path: "interviews/" },
];

const BASE = import.meta.env.BASE_URL; // "/ats/" in production, "/" in dev

export interface Route {
  section: Section;
  /** Selected job on the pipeline (?job=). */
  jobId: string;
  /** On the invite page (/ats/invite?token=…). */
  invite: boolean;
  /** The invite token on the invite page, else "". */
  inviteToken: string;
}

export function parseRoute(pathname: string, search: string): Route {
  const rest = pathname.startsWith(BASE) ? pathname.slice(BASE.length) : pathname.replace(/^\//, "");
  const first = rest.split("/")[0] ?? "";
  const found = [...SECTIONS, ...CANDIDATE_PAGES].find((s) => s.path === (first ? `${first}/` : ""));
  const q = new URLSearchParams(search);
  return {
    section: found?.id ?? "today",
    jobId: q.get("job") ?? "",
    invite: first === "invite",
    inviteToken: first === "invite" ? (q.get("token") ?? "") : "",
  };
}

export function hrefFor(section: Section, jobId = ""): string {
  const s = [...SECTIONS, ...CANDIDATE_PAGES].find((x) => x.id === section)!;
  return `${BASE}${s.path}${jobId ? `?job=${encodeURIComponent(jobId)}` : ""}`;
}

export function navigate(section: Section, jobId = "", replace = false): void {
  const href = hrefFor(section, jobId);
  if (replace) window.history.replaceState(null, "", href);
  else window.history.pushState(null, "", href);
  window.dispatchEvent(new PopStateEvent("popstate"));
  window.scrollTo(0, 0);
}

export function useRoute(): Route {
  const [route, setRoute] = useState(() => parseRoute(window.location.pathname, window.location.search));
  useEffect(() => {
    const on = () => setRoute(parseRoute(window.location.pathname, window.location.search));
    window.addEventListener("popstate", on);
    return () => window.removeEventListener("popstate", on);
  }, []);
  return route;
}
