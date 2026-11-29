// /categories/<slug>/: category page with its first page server-rendered
// (see _lib/lists.ts). The index /categories/ stays static.
import type { Env } from '../_lib/env';
import { CATEGORY, serveIsland } from '../_lib/lists';

export const onRequest: PagesFunction<Env, 'path'> = (ctx) => {
  const segs = ((ctx.params.path as string[] | undefined) ?? []).filter(Boolean);
  if (segs.length !== 1) return ctx.next();
  return serveIsland(ctx as never, CATEGORY);
};
