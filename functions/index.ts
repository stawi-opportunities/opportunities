// /: the home page with the visitor's fresh jobs in it (see _lib/home.ts).
import type { Env } from './_lib/env';
import { serveHome } from './_lib/home';

export const onRequest: PagesFunction<Env> = (ctx) => serveHome(ctx as never);
