/**
 * Tailwind preset shared by the site + candidate app (ui/tailwind.config.js),
 * Hire (ui/ats) and admin (ui/admin). Every value resolves to a CSS variable
 * in design/tokens.css, so dark mode is a variable swap and a brand change
 * touches tokens.css only.
 *
 * The colour palette is REPLACED, not extended: raw `gray-*`, `blue-*`,
 * `accent-*` and similar classes do not compile, and design/lint-colors.mjs
 * fails CI if any appear in source. Use the semantic names below.
 */
const c = (name) => `rgb(var(--sw-${name}) / <alpha-value>)`;
const v = (name) => `var(--sw-${name})`;

module.exports = {
  darkMode: 'class',
  theme: {
    colors: {
      transparent: 'transparent',
      current: 'currentColor',
      inherit: 'inherit',
      white: '#ffffff',
      black: '#000000',

      page: c('page'),
      surface: { DEFAULT: c('surface'), muted: c('surface-muted'), hover: c('surface-hover') },
      'nav-bg': c('nav-bg'),
      main: c('main'),
      secondary: c('secondary'),
      muted: { DEFAULT: c('muted'), strong: c('muted-strong') },

      brand: {
        DEFAULT: c('brand'),
        deep: c('brand-deep'),
        ink: c('brand-ink'),
        soft: c('brand-soft'),
        tint: c('brand-tint'),
        on: c('on-brand'),
      },
      inverse: {
        DEFAULT: c('inverse'),
        2: c('inverse-2'),
        on: c('on-inverse'),
        'on-2': c('on-inverse-2'),
      },
      millet: c('millet'),
      mint: c('mint'),

      success: { DEFAULT: c('success'), ink: c('success-ink'), soft: c('success-soft') },
      warning: { DEFAULT: c('warning'), ink: c('warning-ink'), soft: c('warning-soft') },
      danger: { DEFAULT: c('danger'), ink: c('danger-ink'), soft: c('danger-soft') },
      info: { DEFAULT: c('info'), ink: c('info-ink'), soft: c('info-soft') },
      focus: c('focus'),
    },
    fontFamily: {
      sans: v('font'),
      display: v('font'),
      mono: v('font-mono'),
    },
    // 13px is the floor: nothing smaller ships. Headings scale fluidly.
    fontSize: {
      xs: ['0.8125rem', { lineHeight: '1.4' }],
      sm: ['0.9375rem', { lineHeight: '1.5' }],
      base: ['1rem', { lineHeight: '1.6' }],
      lg: ['1.125rem', { lineHeight: '1.55' }],
      xl: ['1.25rem', { lineHeight: '1.4' }],
      '2xl': ['1.5rem', { lineHeight: '1.25', letterSpacing: '-0.02em' }],
      '3xl': ['clamp(1.75rem, 1.4rem + 1.5vw, 2.25rem)', { lineHeight: '1.12', letterSpacing: '-0.03em' }],
      '4xl': ['clamp(2rem, 1.4rem + 2.4vw, 3rem)', { lineHeight: '1.06', letterSpacing: '-0.035em' }],
      '5xl': ['clamp(2.5rem, 1.6rem + 3.6vw, 4rem)', { lineHeight: '1.04', letterSpacing: '-0.04em' }],
      '6xl': ['clamp(2.75rem, 1.6rem + 4.6vw, 4.6rem)', { lineHeight: '1.02', letterSpacing: '-0.045em' }],
    },
    borderRadius: {
      none: '0',
      xs: v('radius-xs'),
      sm: v('radius-sm'),
      DEFAULT: v('radius-sm'),
      md: '10px',
      lg: v('radius'),
      xl: v('radius-lg'),
      '2xl': '24px',
      '3xl': v('radius-block'),
      block: v('radius-block'),
      leaf: v('radius-leaf'),
      'leaf-sm': v('radius-leaf-sm'),
      full: v('pill'),
    },
    boxShadow: {
      none: 'none',
      sm: '0 1px 2px rgb(16 22 15 / 0.05)',
      DEFAULT: '0 1px 2px rgb(16 22 15 / 0.05)',
      md: v('shadow-pop'),
      lg: v('shadow-pop'),
      xl: v('shadow-lift'),
      '2xl': v('shadow-lift'),
      inner: 'inset 0 1px 2px rgb(16 22 15 / 0.06)',
      nav: v('shadow-nav'),
      pop: v('shadow-pop'),
      lift: v('shadow-lift'),
      sticky: v('shadow-sticky'),
    },
    extend: {
      spacing: { gutter: v('gutter'), control: v('control-h'), nav: v('nav-h') },
      maxWidth: { container: v('container'), measure: v('measure') },
      minHeight: { control: v('control-h') },
      transitionTimingFunction: { DEFAULT: v('ease') },
      transitionDuration: { DEFAULT: v('dur') },
      ringColor: { DEFAULT: c('focus') },
      ringOffsetColor: { DEFAULT: c('page') },
    },
  },
};
