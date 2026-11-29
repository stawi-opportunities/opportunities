import { useEffect, useState } from "react";

/** Hire's sections. Each has a real URL so reload and back/forward work. */
export type Section = "today" | "jobs" | "pipeline" | "interviews" | "settings";

export const SECTIONS: { id: Section; label: string; path: string }[] = [
  { id: "today", label: "Today", path: "" },
  { id: "jobs", label: "Jobs", path: "jobs/" },
  { id: "pipeline", label: "Pipeline", path: "pipeline/" },
  // "My interviews" (candidate booking) is hidden: main's interview RPCs are
  // tenant-scoped to the employer, so a candidate cannot list or book from
  // here yet. Bring it back when the API has candidate interview calls.
  { id: "settings", label: "Settings", path: "settings/" },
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
  const found = SECTIONS.find((s) => s.path === (first ? `${first}/` : ""));
  const q = new URLSearchParams(search);
  return {
    section: found?.id ?? "today",
    jobId: q.get("job") ?? "",
    invite: first === "invite",
    inviteToken: first === "invite" ? (q.get("token") ?? "") : "",
  };
}

export function hrefFor(section: Section, jobId = ""): string {
  const s = SECTIONS.find((x) => x.id === section)!;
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
