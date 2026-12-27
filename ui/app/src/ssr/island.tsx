import { Suspense, createContext, useContext, type ReactNode } from 'react';

/**
 * Where an island is rendered: the page URL and its mount element's
 * data-* attributes. In the browser main.tsx provides it from window and
 * the mount element; the Pages Functions provide it when they render the
 * same island on the server (ssr/render.tsx), so components never touch
 * window/document while rendering.
 */
export interface IslandEnv {
  pathname: string;
  search: string;
  dataset: Record<string, string | undefined>;
  /** Server clock (E2E_NOW in tests) for the rows' first paint; unset in the browser. */
  now?: number;
}

const IslandCtx = createContext<IslandEnv | null>(null);

export function IslandProvider({ value, children }: { value: IslandEnv; children: ReactNode }) {
  return <IslandCtx.Provider value={value}>{children}</IslandCtx.Provider>;
}

export function useIsland(): IslandEnv {
  const ctx = useContext(IslandCtx);
  if (ctx) return ctx;
  if (typeof window === 'undefined') return { pathname: '/', search: '', dataset: {} };
  return { pathname: window.location.pathname, search: window.location.search, dataset: {} };
}

/**
 * The server's stand-in for the client tree around every island
 * (ssr/mount.tsx): ToastProvider renders [children, toast portal] and the
 * Suspense renders [island, MarkReady]. useId derives ids from these
 * two-child forks, so the server must have the same forks (with null in the
 * second slot, as the client has on its first render) or every generated id
 * differs and hydration does not match.
 */
export function ServerIslandFrame({ children }: { children: ReactNode }) {
  return (
    <>
      <Suspense fallback={null}>
        {children}
        {null}
      </Suspense>
      {null}
    </>
  );
}

const ServerArticleCtx = createContext<HTMLElement | null>(null);

/**
 * Server markup an island enhances instead of replacing (ssr/mount.tsx): the
 * job article the Pages Function renders (functions/_lib/job-page.ts,
 * data-enhance). Null when the island renders the whole mount itself.
 */
export function ServerArticleProvider({
  value,
  children,
}: {
  value: HTMLElement | null;
  children: ReactNode;
}) {
  return <ServerArticleCtx.Provider value={value}>{children}</ServerArticleCtx.Provider>;
}

export function useServerArticle(): HTMLElement | null {
  return useContext(ServerArticleCtx);
}
