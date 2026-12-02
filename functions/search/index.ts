// /search/: the same list island as /jobs/, server-rendered, so a search
// from the home page or the 404 page (plain GET forms) shows results with
// or without JavaScript. Search results are noindex (see _lib/lists.ts).
import type { Env } from '../_lib/env';
import { JOB_LIST, serveIsland } from '../_lib/lists';

export const onRequest: PagesFunction<Env> = (ctx) => serveIsland(ctx as never, JOB_LIST);
