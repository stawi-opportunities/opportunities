// Entry point the Pages Functions import (functions/_lib/lists.ts). Plain JS
// re-export so the Functions' typecheck reads entry.d.ts instead of pulling
// the whole React app (DOM types, JSX) into the Workers program; esbuild
// follows it to render.tsx when wrangler bundles the Functions.
export {
  jobListNeeds,
  renderJobList,
  categoryNeeds,
  renderCategory,
  shardNeeds,
  renderShard,
  listingHeading,
  renderHome,
  drawFresh,
  freshParams,
  readSeen,
} from './render.tsx';
