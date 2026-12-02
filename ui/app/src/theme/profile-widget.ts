// How the @stawi/profile account widget looks on this site. The widget
// renders in a shadow root, but custom properties inherit into it, so every
// value points at the design tokens (ui/design/tokens.css) and follows the
// light/dark switch without a remount.

import type { ProfileWidgetTokens } from '@stawi/profile';

const tok = (name: string) => `rgb(var(--sw-${name}))`;

export const profileWidgetTokens: ProfileWidgetTokens = {
  colorBg: tok('page'),
  colorSurface: tok('surface'),
  colorText: tok('main'),
  colorTextSecondary: tok('secondary'),
  colorBorder: tok('muted'),
  colorMuted: tok('surface-muted'),
  colorMutedStrong: tok('muted-strong'),
  colorPrimary: tok('brand'),
  colorPrimaryHover: tok('brand-deep'),
  colorDanger: tok('danger'),
  colorDangerHover: tok('danger-ink'),
  colorFocusRing: tok('focus'),
  radius: 'var(--sw-radius-lg)',
  radiusSm: 'var(--sw-radius-sm)',
  shadow: 'var(--sw-shadow-pop)',
  fontHeading: 'var(--sw-font)',
  fontBody: 'var(--sw-font)',
  fontWeightHeading: 700,
  triggerSize: '40px',
  avatarLargeSize: '72px',
};

// Shadow-DOM overrides: a pill "Sign in" that matches the site's secondary
// button, and a circular avatar trigger.
export const profileWidgetCSS = `
  .aiw-signin-trigger {
    min-height: 40px;
    padding: 0 18px;
    font: 600 0.9375rem/1 var(--sw-font);
    letter-spacing: -0.01em;
    color: ${tok('main')};
    background: ${tok('surface')};
    border: 1.5px solid ${tok('muted')};
    border-radius: var(--sw-pill);
    gap: 8px;
    box-shadow: none;
  }
  .aiw-signin-trigger:hover {
    color: ${tok('main')};
    border-color: ${tok('main')};
    box-shadow: none;
  }
  .aiw-signin-trigger:focus-visible,
  .aiw-trigger:focus-visible {
    outline: 3px solid ${tok('focus')};
    outline-offset: 3px;
  }
  .aiw-signin-avatar { display: none; }

  .aiw-trigger {
    width: var(--aiw-trigger-size, 40px);
    height: var(--aiw-trigger-size, 40px);
    min-width: var(--aiw-trigger-size, 40px);
    min-height: var(--aiw-trigger-size, 40px);
    border-radius: var(--sw-pill);
    overflow: hidden;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    padding: 0;
    border: 1.5px solid ${tok('muted')};
    background: ${tok('surface-muted')};
    cursor: pointer;
  }
  .aiw-trigger:hover { border-color: ${tok('brand')}; }
  .aiw-trigger img,
  .aiw-trigger picture,
  .aiw-trigger [data-avatar],
  .aiw-avatar-overlay img {
    width: 100%;
    height: 100%;
    object-fit: cover;
    border-radius: var(--sw-pill);
    display: block;
  }
  .aiw-trigger-initials,
  .aiw-avatar-initials {
    width: 100%;
    height: 100%;
    display: inline-flex;
    align-items: center;
    justify-content: center;
    font-size: 0.8125rem;
    font-weight: 700;
    color: ${tok('brand-ink')};
    background: ${tok('brand-soft')};
    border-radius: var(--sw-pill);
  }
`;
