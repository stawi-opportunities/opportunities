/// <reference types="vite/client" />
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import SCRIPT from '../../assets/js/page-files.js?raw';
import { optional, pageStarted, watchPageFiles } from './pageFiles';

type Api = { failed(): void; started(): void; reload(): void };
const api = () => window.stawiPageFiles as unknown as Api;
let reload: ReturnType<typeof vi.fn<() => void>>;
let undo: Array<() => void> = [];

function dropListeners() {
  undo.forEach((f) => f());
  undo = [];
}

/** Runs the inlined script as a page load does: fresh state, same tab storage. */
function loadPage(build: string, body = '<main></main>') {
  dropListeners();
  document.head.innerHTML = `<script type="text/plain" data-main src="/app/assets/main-${build}.js"></script>`;
  document.body.innerHTML = body;
  for (const target of [document, window]) {
    const add = target.addEventListener.bind(target);
    vi.spyOn(target, 'addEventListener').mockImplementation(
      (type: string, fn: EventListenerOrEventListenerObject | null, opts?: unknown) => {
        add(type, fn as EventListener, opts as boolean);
        undo.push(() => target.removeEventListener(type, fn as EventListener, opts as boolean));
      }
    );
  }
  new Function(SCRIPT)();
  watchPageFiles();
  vi.restoreAllMocks();
  reload = vi.fn<() => void>();
  api().reload = reload;
}

const message = () => document.querySelector('[role="alert"]');

beforeEach(() => sessionStorage.clear());
afterEach(() => {
  dropListeners();
  vi.useRealTimers();
  vi.restoreAllMocks();
});

describe('a page whose script files are gone', () => {
  it('reloads once, however many files are missing', () => {
    loadPage('a');
    api().failed();
    api().failed();
    expect(reload).toHaveBeenCalledTimes(1);
    expect(message()).toBeNull();
  });

  it.each(['a', 'b'])('says so when the reloaded page (build %s) fails too', (build) => {
    loadPage('a');
    api().failed();
    loadPage(build);
    api().failed();
    expect(reload).not.toHaveBeenCalled();
    expect(message()?.textContent).toContain('did not load');
    message()!.querySelector('button')!.click();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('reloads again for a later release once the page has started', () => {
    loadPage('a');
    api().failed();
    loadPage('b');
    pageStarted();
    api().failed();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('never loops when the page starts and then misses the same file', () => {
    loadPage('a');
    api().failed();
    loadPage('a');
    pageStarted();
    api().failed();
    expect(reload).not.toHaveBeenCalled();
    expect(message()).not.toBeNull();
  });

  it('shows the message when session storage is unavailable', () => {
    loadPage('a');
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError');
    });
    api().failed();
    expect(reload).not.toHaveBeenCalled();
    expect(message()).not.toBeNull();
  });
});

describe('unsaved input', () => {
  const typed = (el: Element) => el.dispatchEvent(new Event('input', { bubbles: true }));
  const clicked = (el: Element) => (el as HTMLElement).click();

  it.each([
    ['typed text', '<main><textarea></textarea></main>', 'textarea', typed],
    ['a choice button', '<main><button>Remote</button></main>', 'button', clicked],
  ])('%s is kept: a message, no reload', (_, body, selector, act) => {
    loadPage('a', body);
    act(document.querySelector(selector)!);
    api().failed();
    expect(reload).not.toHaveBeenCalled();
    expect(message()?.textContent).toContain('not saved');
    expect(document.querySelector(selector)).not.toBeNull();
  });

  it.each([
    ['a tab', '<main><button role="tab">CV</button></main>'],
    ['the site menu', '<header><button>Menu</button></header>'],
  ])('%s is not input', (_, body) => {
    loadPage('a', body);
    clicked(document.querySelector('button')!);
    api().failed();
    expect(reload).toHaveBeenCalledTimes(1);
  });
});

describe('vite:preloadError', () => {
  // As Vite's import helper does: raise the event, then reject the import.
  const missing = () => {
    const err = new TypeError('Failed to fetch dynamically imported module');
    const event = Object.assign(new Event('vite:preloadError'), { payload: err });
    return Promise.resolve().then(() => {
      window.dispatchEvent(event);
      throw err;
    });
  };
  const settle = () => new Promise((r) => setTimeout(r, 5));

  it('reloads for a missing part of the page', async () => {
    loadPage('a');
    await missing().catch(() => undefined);
    await settle();
    expect(reload).toHaveBeenCalledTimes(1);
  });

  it('ignores an import the page works without', async () => {
    loadPage('a');
    await optional(missing()).catch(() => undefined);
    await settle();
    expect(reload).not.toHaveBeenCalled();
    expect(message()).toBeNull();
  });

  it('does not stop a visitor who is leaving', () => {
    vi.useFakeTimers();
    loadPage('a');
    window.dispatchEvent(new Event('beforeunload'));
    api().failed();
    expect(reload).not.toHaveBeenCalled();
    vi.advanceTimersByTime(5000); // the page is still here: it was no navigation
    expect(reload).toHaveBeenCalledTimes(1);
  });
});
