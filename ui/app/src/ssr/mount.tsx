import { StrictMode, Suspense, useEffect, type ComponentType } from 'react';
import { createRoot, hydrateRoot, type Root } from 'react-dom/client';
import type { DehydratedState } from '@tanstack/react-query';
import { AppProviders } from '@/providers/AppProviders';
import { ErrorBoundary } from '@/components/common/ErrorBoundary';
import { IslandProvider, ServerArticleProvider, type IslandEnv } from '@/ssr/island';

/** Marks the mount once React has committed (server-rendered markup looks
 *  the same before and after, so tests and tooling need a signal). */
function MarkReady({ el }: { el: HTMLElement }) {
  useEffect(() => {
    el.setAttribute('data-island-ready', '');
  }, [el]);
  return null;
}

/** Query state a Pages Function rendered this island with, if any. */
export function serverState(id: string): DehydratedState | undefined {
  const el = document.getElementById(`ssr-state-${id}`);
  if (!el?.textContent) return undefined;
  try {
    const state = JSON.parse(el.textContent) as DehydratedState;
    // The page may have come from the edge cache: count the data as fetched
    // now, so the island does not refetch (and re-layout) on first paint.
    const now = Date.now();
    for (const q of state.queries) q.state.dataUpdatedAt = now;
    return state;
  } catch {
    return undefined;
  }
}

/** Logged (and asserted absent by the e2e suite) when React had to throw the
 *  server markup away: the island then re-renders from scratch, which is the
 *  repaint hydration exists to avoid. */
export const HYDRATION_MISMATCH = 'island hydration mismatch';

/**
 * Mounts an island. When a Pages Function rendered it (ssr-state-<id> is in
 * the page, ssr/render.tsx), React hydrates the server markup in place: the
 * rows already on screen are kept, not replaced by identical new nodes, so
 * the browser paints nothing new and the LCP stays the server's first paint.
 * When the mount holds a string-rendered article marked data-enhance (the
 * job page), the island renders beside it and adds its interactive parts to
 * the article's slots (useServerArticle). Otherwise (static shell, API
 * fallback) the island renders from scratch.
 */
export function mountIsland(
  el: HTMLElement,
  Component: ComponentType<unknown>,
  id: string = el.id
): Root {
  const state = serverState(id);
  // A string-rendered article to keep (job pages): the island renders next
  // to it and fills its slots, so the heading on screen is never replaced.
  const article = el.querySelector<HTMLElement>(':scope > [data-enhance]');
  const env: IslandEnv = {
    pathname: window.location.pathname,
    search: window.location.search,
    dataset: { ...el.dataset },
  };
  const tree = (
    <StrictMode>
      <AppProviders initialState={state} hydrating={!!state}>
        <IslandProvider value={env}>
          <ServerArticleProvider value={article}>
            <ErrorBoundary>
              <Suspense fallback={null}>
                <Component />
                <MarkReady el={el} />
              </Suspense>
            </ErrorBoundary>
          </ServerArticleProvider>
        </IslandProvider>
      </AppProviders>
    </StrictMode>
  );
  if (article) {
    const host = document.createElement('div');
    host.dataset.islandRoot = id;
    host.style.display = 'contents';
    el.after(host);
    const root = createRoot(host);
    root.render(tree);
    return root;
  }
  if (!state) {
    const root = createRoot(el);
    root.render(tree);
    return root;
  }
  return hydrateRoot(el, tree, {
    onRecoverableError(err, info) {
      console.error(HYDRATION_MISMATCH, id, err, info?.componentStack ?? '');
    },
  });
}
