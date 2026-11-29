// Runs before every Function and static asset that _routes.json sends here:
// old and www hosts are redirected to the canonical site (env.ts
// canonicalRedirect); everything else is served as usual.
import { canonicalRedirect, type Env } from './_lib/env';

export const onRequest: PagesFunction<Env> = (ctx) => canonicalRedirect(ctx.request, ctx.env) ?? ctx.next();
