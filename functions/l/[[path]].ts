// /l/<cc>/: country landing page with its feed server-rendered for an
// anonymous visitor (see _lib/lists.ts). The index /l/ stays static.
import type { Env } from '../_lib/env';
import { SHARD, serveIsland } from '../_lib/lists';

export const onRequest: PagesFunction<Env, 'path'> = (ctx) => {
  const segs = ((ctx.params.path as string[] | undefined) ?? []).filter(Boolean);
  if (segs.length !== 1) return ctx.next();
  return serveIsland(ctx as never, SHARD);
};
