// Types for entry.js; keep in sync with render.tsx (the app typecheck checks
// render.tsx, and ui/app/src/ssr/entry.test.ts checks these names exist).
export interface IslandEnv {
  pathname: string;
  search: string;
  dataset: Record<string, string | undefined>;
  /** Server clock (E2E_NOW in tests) for the rows' first paint; unset in the browser. */
  now?: number;
}
export interface Need {
  key: readonly unknown[];
  path: string;
  params: Record<string, string>;
}
export interface Rendered {
  html: string;
  state: unknown;
}
export declare function jobListNeeds(env: IslandEnv): Need[];
export declare function renderJobList(env: IslandEnv, data: unknown[]): Rendered;
export declare function categoryNeeds(env: IslandEnv): Need[];
export declare function renderCategory(env: IslandEnv, data: unknown[]): Rendered;
export declare function shardNeeds(env: IslandEnv): Need[];
export declare function renderShard(env: IslandEnv, data: unknown[]): Rendered;
/** Category/type heading for a list page, or null when the static one stands. */
export declare function listingHeading(env: IslandEnv): { title: string; crumb: string } | null;
/** A pick of recent jobs for the home page (utils/freshJobs.ts). */
export interface FreshDraw {
  at: number;
  country: string;
  sections: { tier: 'local' | 'regional' | 'global'; label: string; jobs: unknown[] }[];
}
export declare function freshParams(
  country: string | undefined
): Record<string, string | number | undefined>;
export declare function drawFresh(
  feed: unknown,
  opts: { random: () => number; now: number }
): FreshDraw;
export declare function renderHome(env: IslandEnv, draw: FreshDraw): Rendered;
