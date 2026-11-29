import { useCallback, useEffect, useRef, useState } from 'react';
import { StawiAuth } from './StawiAuth';
import { useAuth } from '@/providers/AuthProvider';
import { useFocusTrap } from '@/hooks/useFocusTrap';
import { useI18n } from '@/i18n/I18nProvider';
import type { StringKey } from '@/i18n/strings';

type NavLink = { href: string; labelKey: StringKey; fallback: string };

/**
 * Public links. Keep in sync with layouts/partials/navbar.html, which renders
 * the same markup before this island mounts (so the header does not shift).
 */
export const PUBLIC_LINKS: NavLink[] = [
  { href: '/jobs/', labelKey: 'nav.jobs', fallback: 'Jobs' },
  { href: '/search/', labelKey: 'nav.searchShort', fallback: 'Search' },
  { href: '/pricing/', labelKey: 'nav.pricing', fallback: 'Pricing' },
  { href: '/faq/', labelKey: 'nav.faq', fallback: 'FAQ' },
];

export const SIGNED_IN_LINKS: NavLink[] = [
  { href: '/dashboard/', labelKey: 'nav.dashboard', fallback: 'Dashboard' },
  { href: '/dashboard/#saved', labelKey: 'nav.saved', fallback: 'Saved' },
];

/** True when `href` is the section the visitor is on (for aria-current). */
export function isCurrent(href: string, pathname: string): boolean {
  const path = href.split('#')[0] ?? href;
  if (href.includes('#')) return false;
  return pathname === path || (path !== '/' && pathname.startsWith(path));
}

/** Site chrome: logo, primary links, account control, and a phone menu. */
export default function Nav() {
  const { t } = useI18n();
  const { hasSession } = useAuth();
  const [open, setOpen] = useState(false);
  const panelRef = useRef<HTMLDivElement | null>(null);
  const pathname = typeof window === 'undefined' ? '/' : window.location.pathname;
  const links = hasSession ? [...PUBLIC_LINKS, ...SIGNED_IN_LINKS] : PUBLIC_LINKS;

  // Stable callback: a new one each render would re-run the trap's effect and
  // yank focus back to the first link on every re-render while open.
  const close = useCallback(() => setOpen(false), []);
  useFocusTrap(panelRef, open, close);

  // Close the phone menu if the viewport grows past the breakpoint.
  useEffect(() => {
    if (!open) return;
    const mq = window.matchMedia('(min-width: 768px)');
    const onChange = () => mq.matches && setOpen(false);
    mq.addEventListener('change', onChange);
    return () => mq.removeEventListener('change', onChange);
  }, [open]);

  const label = (l: NavLink) => t(l.labelKey, l.fallback);

  return (
    <header
      className="sticky top-0 z-40 border-b border-muted bg-nav-bg/95 backdrop-blur-xl"
      role="banner"
    >
      <div className="mx-auto flex h-14 max-w-7xl items-center justify-between gap-4 px-4 sm:px-6 lg:px-8">
        <div className="flex min-w-0 items-center gap-6">
          <a href="/" className="flex-shrink-0" aria-label="Stawi home">
            <img src="/images/logo.svg" alt="Stawi" width="80" height="32" className="h-8 w-auto" />
          </a>
          <nav aria-label={t('nav.mainNavigation', 'Main')} className="hidden md:block">
            <ul className="flex items-center gap-1">
              {links.map((l) => (
                <li key={l.href}>
                  <a
                    href={l.href}
                    aria-current={isCurrent(l.href, pathname) ? 'page' : undefined}
                    className="rounded-md px-3 py-2 text-sm font-medium text-secondary hover:bg-surface-hover hover:text-main aria-[current=page]:text-main"
                  >
                    {label(l)}
                  </a>
                </li>
              ))}
            </ul>
          </nav>
        </div>
        <div className="flex items-center gap-2">
          <StawiAuth />
          <button
            type="button"
            className="inline-flex h-11 w-11 items-center justify-center rounded-md text-main hover:bg-surface-hover md:hidden"
            aria-expanded={open}
            aria-controls={open ? 'mobile-nav' : undefined}
            aria-label={open ? t('nav.closeMenu', 'Close menu') : t('nav.menu', 'Menu')}
            onClick={() => setOpen((v) => !v)}
          >
            <svg
              className="h-6 w-6"
              fill="none"
              stroke="currentColor"
              viewBox="0 0 24 24"
              aria-hidden="true"
            >
              {open ? (
                <path strokeLinecap="round" strokeWidth="2" d="M6 18L18 6M6 6l12 12" />
              ) : (
                <path strokeLinecap="round" strokeWidth="2" d="M4 7h16M4 12h16M4 17h16" />
              )}
            </svg>
          </button>
        </div>
      </div>

      {open && (
        <>
          {/* Overlay below the header; the panel floats, so the page does not move. */}
          <div
            className="fixed inset-x-0 bottom-0 top-14 z-30 bg-black/30 md:hidden"
            aria-hidden="true"
            onClick={() => setOpen(false)}
          />
          <div
            id="mobile-nav"
            ref={panelRef}
            className="absolute inset-x-0 top-full z-40 border-b border-muted bg-surface shadow-lg md:hidden"
          >
            <nav aria-label={t('nav.mainNavigation', 'Main')}>
              <ul className="mx-auto max-w-7xl px-2 py-2">
                {links.map((l) => (
                  <li key={l.href}>
                    <a
                      href={l.href}
                      onClick={() => setOpen(false)}
                      aria-current={isCurrent(l.href, pathname) ? 'page' : undefined}
                      className="flex min-h-[48px] items-center rounded-md px-3 text-base font-medium text-main hover:bg-surface-hover aria-[current=page]:bg-surface-hover"
                    >
                      {label(l)}
                    </a>
                  </li>
                ))}
              </ul>
            </nav>
          </div>
        </>
      )}
    </header>
  );
}
