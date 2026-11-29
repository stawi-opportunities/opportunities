/** Build identity of a shell page: its hashed app entry (changes every deploy
 *  that changes the app). Part of every edge-cache key for rendered HTML. */
export function buildId(shellHtml: string): string {
  return shellHtml.match(/\/app\/assets\/main-[A-Za-z0-9_-]+\.js/)?.[0] ?? 'none';
}
