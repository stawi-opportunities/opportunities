import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import { Link, Outlet, useLocation, useNavigate } from "react-router-dom";
import { authRuntime } from "@/api/admin-client";
import { useToast } from "@/components/ui/Toast";
import { useFocusTrap } from "@/hooks/useFocusTrap";
import { BRAND } from "@design/brand";
import { Lockup } from "@/components/Lockup";
import { POSTS_TO_REVIEW, useAccess } from "@/components/access";

/** "Admin": the app name without the parent brand. */
const ADMIN_WORD = BRAND.adminName.replace(BRAND.parentName, "").trim();

interface Breadcrumb {
  label: string;
  path?: string;
}

function useBreadcrumbs(): Breadcrumb[] {
  const { pathname } = useLocation();
  const segs = pathname.split("/").filter(Boolean);

  const labelMap: Record<string, string> = {
    definitions: "Definitions",
    sources: "Sources",
    variants: "Variants",
    opportunities: "Opportunities",
    seeds: "Seeds",
    digest: "Digest",
    jobs: "Jobs",
    rejections: "Rejections",
    settings: "Crawl settings",
    operations: "Operations",
    audit: "Audit log",
    "payer-reviews": "Payer names",
    "opt-outs": "Opt-outs",
    users: "Users & settings",
  };

  const crumbs: Breadcrumb[] = [{ label: "Ops", path: "/" }];

  if (segs.length === 0) return crumbs;

  if (segs[0] === "definitions") {
    crumbs.push({ label: "Definitions", path: "/definitions" });
    if (segs[1]) crumbs.push({ label: segs[1] });
    if (segs[2]) crumbs.push({ label: segs[2] });
    return crumbs;
  }

  if (segs[0] === "sources") {
    crumbs.push({ label: "Sources", path: "/sources" });
    if (segs[1] === "new") crumbs.push({ label: "Add source" });
    else if (segs[1]) crumbs.push({ label: segs[1] });
    return crumbs;
  }

  if (segs[0] === "jobs") {
    crumbs.push({ label: "Jobs", path: "/jobs" });
    return crumbs;
  }

  if (
    segs[0] === "settings" ||
    segs[0] === "operations" ||
    segs[0] === "audit" ||
    segs[0] === "payer-reviews" ||
    segs[0] === "users"
  ) {
    crumbs.push({ label: labelMap[segs[0]] ?? segs[0] });
    return crumbs;
  }

  if (segs[0] === "rejections") {
    crumbs.push({ label: "Rejections", path: "/rejections" });
    return crumbs;
  }

  if (segs[0] === "variants" && segs[1]) {
    crumbs.push({ label: "Variants" }, { label: segs[1] });
    return crumbs;
  }

  if (segs[0] === "opportunities" && segs[1]) {
    crumbs.push({ label: "Opportunities" }, { label: segs[1] });
    return crumbs;
  }

  if (segs[0] === "seeds" && segs[1]) {
    crumbs.push({ label: "Seeds" }, { label: segs[1] }, { label: "Digest" });
    return crumbs;
  }

  for (const s of segs) {
    crumbs.push({ label: labelMap[s] ?? s });
  }
  return crumbs;
}

function useAuthUser() {
  const [email, setEmail] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    authRuntime()
      .getClaims()
      .then(
        (claims: Record<string, unknown>) => {
          if (!cancelled)
            setEmail(
              String(
                claims.email ?? claims.preferred_username ?? claims.sub ?? "",
              ),
            );
        },
        () => {
          /* not authenticated */
        },
      );
    return () => {
      cancelled = true;
    };
  }, []);

  return email;
}

interface NavItemDef {
  to: string;
  label: string;
  match: (p: string) => boolean;
}

interface NavGroupDef {
  title: string;
  items: NavItemDef[];
}

// Grouped by what an operator is doing, so the sidebar reads as a map of the
// system: day-to-day operations, the content directory, people and money,
// platform configuration, and the shared admin that every partition uses.
const NAV: NavGroupDef[] = [
  {
    title: "Operations",
    items: [
      { to: "/", label: "Ops overview", match: (p) => p === "/" },
      { to: "/operations", label: "Operations", match: (p) => p.startsWith("/operations") },
      { to: "/jobs", label: "Jobs", match: (p) => p.startsWith("/jobs") },
      { to: "/rejections", label: "Rejections", match: (p) => p.startsWith("/rejections") },
    ],
  },
  {
    title: "Directory",
    items: [
      { to: "/sources", label: "Sources", match: (p) => p.startsWith("/sources") },
      { to: "/definitions", label: "Definitions", match: (p) => p.startsWith("/definitions") },
    ],
  },
  {
    title: "People and money",
    items: [
      { to: "/payer-reviews", label: "Payer names", match: (p) => p.startsWith("/payer-reviews") },
      { to: "/opt-outs", label: "Opt-outs", match: (p) => p.startsWith("/opt-outs") },
      { to: "/users", label: "Users & settings", match: (p) => p.startsWith("/users") },
    ],
  },
  {
    title: "Platform",
    items: [
      { to: "/settings", label: "Crawl settings", match: (p) => p.startsWith("/settings") },
      { to: "/audit", label: "Audit log", match: (p) => p.startsWith("/audit") },
    ],
  },
  {
    title: "Shared admin",
    items: [
      { to: "/thesa", label: "Thesa admin", match: (p) => p.startsWith("/thesa") },
    ],
  },
];

// A moderator reviews held posts and nothing else.
const MODERATOR_NAV: NavGroupDef[] = [
  {
    title: "Moderation",
    items: [{ to: POSTS_TO_REVIEW, label: "Posts to review", match: (p) => p.startsWith("/jobs") }],
  },
];

export function Layout() {
  const navigate = useNavigate();
  const location = useLocation();
  const access = useAccess();
  const nav = access === "moderator" ? MODERATOR_NAV : NAV;
  const crumbs = useBreadcrumbs();
  const userEmail = useAuthUser();
  const { toast } = useToast();
  const [sidebarOpen, setSidebarOpen] = useState(false);
  const sidebarRef = useRef<HTMLElement>(null);

  const toggleRef = useRef<HTMLButtonElement>(null);
  // The toggle sits outside the drawer; keep it in the Tab cycle so the
  // drawer can be closed without a pointer.
  useFocusTrap(sidebarRef, sidebarOpen, () => setSidebarOpen(false), [toggleRef]);

  const goSlug = useCallback(
    (e: FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const data = new FormData(e.currentTarget);
      const slug = String(data.get("slug") ?? "").trim();
      if (slug) {
        navigate(`/opportunities/${encodeURIComponent(slug)}`);
        setSidebarOpen(false);
      }
    },
    [navigate],
  );

  const goVariant = useCallback(
    (e: FormEvent<HTMLFormElement>) => {
      e.preventDefault();
      const data = new FormData(e.currentTarget);
      const id = String(data.get("variant") ?? "").trim();
      if (id) {
        navigate(`/variants/${encodeURIComponent(id)}`);
        setSidebarOpen(false);
      }
    },
    [navigate],
  );

  const handleLogout = useCallback(async () => {
    try {
      // Top-level navigation to Hydra's end-session endpoint: a background
      // request would go without Hydra's cookie where third-party cookies
      // are blocked.
      await authRuntime().logout({ redirectToIdP: true });
    } catch {
      toast("Logout failed", { type: "error" });
    }
  }, [toast]);

  useEffect(() => {
    const handler = (e: KeyboardEvent) => {
      if (
        e.key === "/" &&
        !e.metaKey &&
        !e.ctrlKey &&
        !(
          e.target instanceof HTMLInputElement ||
          e.target instanceof HTMLTextAreaElement
        )
      ) {
        e.preventDefault();
        const input =
          document.querySelector<HTMLInputElement>('input[name="slug"]');
        input?.focus();
      }
    };
    document.addEventListener("keydown", handler);
    return () => document.removeEventListener("keydown", handler);
  }, []);

  // Close the phone drawer after navigating.
  useEffect(() => {
    setSidebarOpen(false);
  }, [location.pathname]);

  return (
    <>
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[300] focus:rounded-full focus:bg-main focus:px-5 focus:py-3 focus:text-page"
      >
        Skip to main content
      </a>

      {/* Phone top bar: brand + drawer toggle. Hidden from 768px up. */}
      <div className="sticky top-0 z-[90] flex h-14 items-center justify-between border-b border-muted bg-surface px-3 md:hidden">
        <Link to="/" className="flex items-center rounded-full text-main" aria-label={`${BRAND.adminName} home`}>
          <Lockup product={ADMIN_WORD} size="sm" />
        </Link>
        <button
          ref={toggleRef}
          type="button"
          onClick={() => setSidebarOpen((o) => !o)}
          className="nav-toggle grid h-11 w-11 place-items-center rounded-full hover:bg-surface-muted"
          aria-label={sidebarOpen ? "Close menu" : "Menu"}
          aria-expanded={sidebarOpen}
          aria-controls="sidebar"
        >
          <svg className="h-6 w-6" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" aria-hidden="true">
            {sidebarOpen ? <path d="M6 6l12 12M18 6 6 18" /> : <path d="M4 7h16M4 12h16M4 17h16" />}
          </svg>
        </button>
      </div>

      {sidebarOpen && (
        <div className="fixed inset-0 z-[99] bg-black/30 md:hidden" onClick={() => setSidebarOpen(false)} />
      )}

      <aside
        ref={sidebarRef}
        id="sidebar"
        aria-label="Admin"
        className={`fixed inset-y-0 left-0 z-[100] flex w-[var(--sidebar-width)] flex-col overflow-y-auto border-r border-muted bg-surface transition-transform md:translate-x-0 ${
          sidebarOpen ? "translate-x-0 shadow-lift" : "-translate-x-full"
        } ${sidebarOpen ? "" : "invisible md:visible"}`}
      >
        <div className="border-b border-muted px-4 py-4">
          <Link to="/" className="flex items-center rounded-full text-main" aria-label={`${BRAND.adminName} home`}>
            <Lockup product={ADMIN_WORD} size="sm" />
          </Link>
        </div>

        <nav aria-label="Admin sections" className="flex-1 px-3 pt-4">
          {nav.map((group) => (
            <div key={group.title} className="mt-5 first:mt-0">
              <p className="mb-2 px-1 text-xs font-semibold uppercase tracking-wide text-secondary">
                {group.title}
              </p>
              <ul className="flex flex-col gap-0.5">
                {group.items.map((n) => {
                  const active = n.match(location.pathname);
                  return (
                    <li key={n.to}>
                      <Link
                        to={n.to}
                        aria-current={active ? "page" : undefined}
                        className={`flex min-h-[40px] items-center rounded-full px-3.5 text-sm ${
                          active ? "bg-brand-soft font-semibold text-brand-ink" : "text-main hover:bg-surface-muted"
                        }`}
                      >
                        {n.label}
                      </Link>
                    </li>
                  );
                })}
              </ul>
            </div>
          ))}

          {access === "admin" && (
          <div className="mt-6 border-t border-muted pt-4">
            <p className="mb-2 px-1 text-xs font-semibold text-secondary">Quick jump</p>
            <form onSubmit={goSlug} className="mb-2">
              <label htmlFor="quick-slug" className="sr-only">
                Opportunity slug
              </label>
              <input id="quick-slug" name="slug" placeholder="Opportunity slug…" className="input-field !min-h-[40px] !px-3 text-sm" />
            </form>
            <form onSubmit={goVariant}>
              <label htmlFor="quick-variant" className="sr-only">
                Variant ID
              </label>
              <input id="quick-variant" name="variant" placeholder="Variant id…" className="input-field !min-h-[40px] !px-3 text-sm" />
            </form>
          </div>
          )}
        </nav>

        <div className="border-t border-muted p-4 text-sm text-secondary">
          {userEmail && <p className="truncate">{userEmail}</p>}
          <a href="/" className="link mt-1 inline-block text-sm">
            Back to {BRAND.name}
          </a>
        </div>
      </aside>

      <div className="min-h-screen md:ml-[var(--sidebar-width)]">
        <div className="flex items-center justify-between gap-3 border-b border-muted bg-surface px-4 py-2.5 text-sm md:px-8">
          <nav aria-label="Breadcrumb" className="min-w-0">
            <ol className="flex flex-wrap items-center gap-1.5">
              {crumbs.map((c, i) => (
                <li key={i} className="flex min-w-0 items-center gap-1.5">
                  {i > 0 && (
                    <span aria-hidden="true" className="text-secondary">
                      /
                    </span>
                  )}
                  {c.path ? (
                    <Link to={c.path} className="text-secondary underline-offset-2 hover:text-main hover:underline">
                      {c.label}
                    </Link>
                  ) : (
                    <span className="truncate font-semibold" aria-current={i === crumbs.length - 1 ? "page" : undefined}>
                      {c.label}
                    </span>
                  )}
                </li>
              ))}
            </ol>
          </nav>
          <button type="button" onClick={handleLogout} className="btn-ghost btn-sm !min-h-[36px] shrink-0">
            Sign out
          </button>
        </div>

        <main id="main-content" tabIndex={-1} className="px-4 py-6 md:px-8">
          <Outlet />
        </main>
      </div>
    </>
  );
}
