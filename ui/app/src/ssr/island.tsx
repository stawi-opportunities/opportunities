import { createContext, useContext, type ReactNode } from 'react';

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
