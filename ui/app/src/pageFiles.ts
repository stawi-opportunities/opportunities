// The app's side of ui/assets/js/page-files.js (inlined in head.html), which
// reloads a page once when its script files are gone after a release.

declare global {
  interface Window {
    stawiPageFiles?: { failed(): void; started(): void };
  }
}

const ignored = new WeakSet<object>();

/** Marks an import the page works without (analytics, for example, which ad
 *  blockers refuse): its failure never reloads the page or shows a message. */
export function optional<T>(load: Promise<T>): Promise<T> {
  return load.catch((err: unknown) => {
    if (typeof err === 'object' && err !== null) ignored.add(err);
    throw err;
  });
}

/** Vite raises this event for every import() whose file did not load. */
export function watchPageFiles(): void {
  window.addEventListener('vite:preloadError', (event) => {
    const err = (event as Event & { payload?: unknown }).payload;
    // The importer sees the same error right after this event.
    setTimeout(() => {
      if (!(typeof err === 'object' && err !== null && ignored.has(err))) {
        window.stawiPageFiles?.failed();
      }
    });
  });
}

/** Every part of the page has loaded. */
export function pageStarted(): void {
  window.stawiPageFiles?.started();
}
