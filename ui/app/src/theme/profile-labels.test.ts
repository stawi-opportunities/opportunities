import { describe, expect, it } from 'vitest';
import { relabelProfileSignIn, SIGN_IN_LABEL } from './profile-labels';

// Builds what @stawi/profile 1.3.x mounts: a host with an open shadow root
// holding the signed-out button labelled "Login".
function widgetHost(): { host: HTMLElement; shadow: ShadowRoot } {
  const host = document.createElement('div');
  const widget = document.createElement('div');
  widget.setAttribute('data-antinvestor-profile', '');
  host.appendChild(widget);
  const shadow = widget.attachShadow({ mode: 'open' });
  return { host, shadow };
}

function signInButton(): HTMLButtonElement {
  const btn = document.createElement('button');
  btn.className = 'aiw-signin-trigger';
  btn.setAttribute('aria-label', 'Login');
  const label = document.createElement('span');
  label.className = 'aiw-signin-label';
  label.textContent = 'Login';
  btn.appendChild(label);
  return btn;
}

const flush = () => new Promise((r) => setTimeout(r, 0));

describe('relabelProfileSignIn', () => {
  it('relabels a button already rendered', () => {
    const { host, shadow } = widgetHost();
    shadow.appendChild(signInButton());
    const stop = relabelProfileSignIn(host);
    const btn = shadow.querySelector('.aiw-signin-trigger')!;
    expect(btn.getAttribute('aria-label')).toBe(SIGN_IN_LABEL);
    expect(btn.querySelector('.aiw-signin-label')!.textContent).toBe(SIGN_IN_LABEL);
    stop();
  });

  it('relabels a button the widget renders later, and again after it re-renders', async () => {
    const { host, shadow } = widgetHost();
    const stop = relabelProfileSignIn(host);
    shadow.appendChild(signInButton());
    await flush();
    const btn = shadow.querySelector('.aiw-signin-trigger')!;
    expect(btn.querySelector('.aiw-signin-label')!.textContent).toBe('Sign in');

    btn.setAttribute('aria-label', 'Login');
    btn.querySelector('.aiw-signin-label')!.textContent = 'Login';
    await flush();
    expect(btn.getAttribute('aria-label')).toBe('Sign in');
    expect(btn.querySelector('.aiw-signin-label')!.textContent).toBe('Sign in');
    stop();
  });

  it('stops watching once stopped', async () => {
    const { host, shadow } = widgetHost();
    const stop = relabelProfileSignIn(host);
    stop();
    shadow.appendChild(signInButton());
    await flush();
    expect(shadow.querySelector('.aiw-signin-label')!.textContent).toBe('Login');
  });

  it('is a no-op when the widget did not mount', () => {
    const stop = relabelProfileSignIn(document.createElement('div'));
    expect(() => stop()).not.toThrow();
  });
});
