/**
 * @stawi/profile (1.3.x) labels its signed-out button "Login" and takes no
 * label option. The site says "Sign in" everywhere, so relabel the button
 * (visible text and accessible name) inside the widget's open shadow root,
 * and keep it relabelled when the widget re-renders.
 */
export const SIGN_IN_LABEL = 'Sign in';

function relabel(root: ParentNode): void {
  root.querySelectorAll<HTMLElement>('.aiw-signin-trigger').forEach((btn) => {
    if (btn.getAttribute('aria-label') !== SIGN_IN_LABEL)
      btn.setAttribute('aria-label', SIGN_IN_LABEL);
    const label = btn.querySelector<HTMLElement>('.aiw-signin-label');
    if (label && label.textContent !== SIGN_IN_LABEL) label.textContent = SIGN_IN_LABEL;
  });
}

/** Relabels the widget mounted under host; returns a function that stops watching. */
export function relabelProfileSignIn(host: HTMLElement): () => void {
  const shadow = host.querySelector<HTMLElement>('[data-antinvestor-profile]')?.shadowRoot;
  if (!shadow || typeof MutationObserver === 'undefined') return () => undefined;
  relabel(shadow);
  const observer = new MutationObserver(() => relabel(shadow));
  observer.observe(shadow, {
    childList: true,
    subtree: true,
    characterData: true,
    attributes: true,
    attributeFilter: ['aria-label'],
  });
  return () => observer.disconnect();
}
