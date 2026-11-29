import { useState, type ReactNode } from 'react';
import {
  QueryClient,
  QueryClientProvider,
  hydrate,
  type DehydratedState,
} from '@tanstack/react-query';

export function QueryProvider({
  children,
  initialState,
}: {
  children: ReactNode;
  /** Queries the server already ran for this island (ssr/render.tsx). */
  initialState?: DehydratedState;
}) {
  const [client] = useState(() => {
    const c = new QueryClient({
      defaultOptions: {
        queries: {
          // Jobs data changes but not per-second. A 30s stale time keeps
          // navigation cheap without users seeing stale content for long.
          staleTime: 30_000,
          retry: 1,
          refetchOnWindowFocus: false,
        },
        mutations: {
          retry: 0,
        },
      },
    });
    if (initialState) hydrate(c, initialState);
    return c;
  });
  return <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}
