// Runs before every Function and static page that _routes.json sends here:
// www.<site host> is redirected to the apex (env.ts canonicalRedirect);
// everything else is served as usual.
import { canonicalRedirect, type Env } from './_lib/env';

export const onRequest: PagesFunction<Env> = (ctx) => canonicalRedirect(ctx.request, ctx.env) ?? ctx.next();
