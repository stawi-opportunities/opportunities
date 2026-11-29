import type { ReactNode } from "react";
import { BRAND } from "@design/brand";
import { SECTIONS, hrefFor, navigate, type Section } from "../router";
import { Lockup } from "./Lockup";

const ICONS: Record<Section, ReactNode> = {
  today: <path d="M4 5h16v15H4zM4 10h16M9 3v4M15 3v4" />,
  jobs: <path d="M4 8h16v11H4zM9 8V5h6v3" />,
  pipeline: <path d="M4 6h4v12H4zM10 6h4v8h-4zM16 6h4v5h-4z" />,
  interviews: <path d="M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18ZM12 7v5l3 2" />,
  settings: <path d="M4 7h10M18 7h2M4 17h4M12 17h8M14 5v4M8 15v4" />,
};

function Icon({ id }: { id: Section }) {
  return (
    <svg className="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      {ICONS[id]}
    </svg>
  );
}

/** Header pill shared by the signed-out landing and the app. */
export function HireHeader({ children }: { children?: ReactNode }) {
  return (
    <header className="sticky top-0 z-40 px-2 pt-2 sm:px-3 sm:pt-3">
      <div className="mx-auto flex min-h-[60px] max-w-container items-center justify-between gap-3 rounded-full bg-nav-bg/95 py-2 pl-4 pr-2 shadow-nav backdrop-blur-xl sm:pl-5">
        <a href={hrefFor("today")} className="flex shrink-0 items-center gap-2 rounded-full" aria-label={`${BRAND.hireName} home`}>
          <Lockup product={BRAND.hireName.replace(BRAND.parentName, "").trim()} />
        </a>
        <div className="flex items-center gap-1.5">
          <a href="/" className="btn-ghost btn-sm hidden sm:inline-flex">
            {BRAND.name} job search
          </a>
          {children}
        </div>
      </div>
    </header>
  );
}

/**
 * Signed-in frame: section rail on desktop, five-tab bottom bar on phones
 * (every tab fits on one row), main content in between.
 */
export function Shell({ section, children, headerExtra }: { section: Section; children: ReactNode; headerExtra?: ReactNode }) {
  const go = (e: React.MouseEvent<HTMLAnchorElement>, id: Section) => {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
    e.preventDefault();
    navigate(id);
  };
  return (
    <div className="min-h-dvh pb-24 lg:pb-0">
      <a
        href="#main-content"
        className="sr-only focus:not-sr-only focus:fixed focus:left-4 focus:top-4 focus:z-[70] focus:rounded-full focus:bg-main focus:px-5 focus:py-3 focus:text-page"
      >
        Skip to main content
      </a>
      <HireHeader>{headerExtra}</HireHeader>
      <div className="mx-auto flex max-w-container gap-8 px-gutter pt-6 lg:pt-10">
        <nav aria-label="Hire" className="sticky top-28 hidden h-fit w-52 shrink-0 lg:block">
          <ul className="flex flex-col gap-1">
            {SECTIONS.map((s) => (
              <li key={s.id}>
                <a
                  href={hrefFor(s.id)}
                  onClick={(e) => go(e, s.id)}
                  aria-current={section === s.id ? "page" : undefined}
                  className={`flex min-h-[44px] items-center gap-3 rounded-full px-4 font-medium ${
                    section === s.id ? "bg-brand-soft font-semibold text-brand-ink" : "text-main hover:bg-surface-muted"
                  }`}
                >
                  <Icon id={s.id} />
                  {s.label}
                </a>
              </li>
            ))}
          </ul>
        </nav>
        <main id="main-content" tabIndex={-1} className="min-w-0 flex-1 pb-12 focus:outline-none">
          {children}
        </main>
      </div>

      <nav aria-label="Hire" className="fixed inset-x-0 bottom-0 z-40 border-t border-muted bg-nav-bg pb-[env(safe-area-inset-bottom)] lg:hidden">
        <ul className="grid grid-cols-5">
          {SECTIONS.map((s) => (
            <li key={s.id}>
              <a
                href={hrefFor(s.id)}
                onClick={(e) => go(e, s.id)}
                aria-current={section === s.id ? "page" : undefined}
                className={`flex min-h-[60px] flex-col items-center justify-center gap-1 px-1 text-center text-xs font-semibold leading-tight ${
                  section === s.id ? "text-brand-ink" : "text-secondary"
                }`}
              >
                <Icon id={s.id} />
                <span>{s.id === "interviews" ? "Interviews" : s.label}</span>
              </a>
            </li>
          ))}
        </ul>
      </nav>
    </div>
  );
}
