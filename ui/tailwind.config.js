/** @type {import('tailwindcss').Config} */
// Site (Hugo) + candidate app. Theme comes from the shared preset; see
// design/tailwind-preset.cjs. Do not add colours here.
module.exports = {
  presets: [require('./design/tailwind-preset.cjs')],
  // functions/: the Pages Functions emit server-rendered markup with these classes.
  content: ['./layouts/**/*.html', './assets/js/**/*.js', './content/**/*.md', './app/src/**/*.{ts,tsx}', './design/**/*.{css,ts}', '../functions/**/*.ts'],
  theme: {
    extend: {
      // Long-form pages (about, terms, FAQ answers) on tokens, both themes.
      typography: {
        DEFAULT: {
          css: {
            '--tw-prose-body': 'rgb(var(--sw-main))',
            '--tw-prose-headings': 'rgb(var(--sw-main))',
            '--tw-prose-lead': 'rgb(var(--sw-secondary))',
            '--tw-prose-links': 'rgb(var(--sw-brand-ink))',
            '--tw-prose-bold': 'rgb(var(--sw-main))',
            '--tw-prose-counters': 'rgb(var(--sw-secondary))',
            '--tw-prose-bullets': 'rgb(var(--sw-brand))',
            '--tw-prose-hr': 'rgb(var(--sw-muted))',
            '--tw-prose-quotes': 'rgb(var(--sw-main))',
            '--tw-prose-quote-borders': 'rgb(var(--sw-brand))',
            '--tw-prose-captions': 'rgb(var(--sw-secondary))',
            '--tw-prose-code': 'rgb(var(--sw-main))',
            '--tw-prose-th-borders': 'rgb(var(--sw-muted-strong))',
            '--tw-prose-td-borders': 'rgb(var(--sw-muted))',
            maxWidth: 'var(--sw-measure)',
            a: { fontWeight: '600', textUnderlineOffset: '3px' },
          },
        },
      },
      animation: {
        'fade-in': 'fadeIn 150ms ease-out',
        'slide-up': 'slideUp 200ms ease-out',
        'slide-down': 'slideDown 200ms ease-out',
      },
      keyframes: {
        fadeIn: { '0%': { opacity: '0' }, '100%': { opacity: '1' } },
        slideUp: { '0%': { transform: 'translateY(100%)' }, '100%': { transform: 'translateY(0)' } },
        slideDown: {
          '0%': { opacity: '0', transform: 'translateY(-8px)' },
          '100%': { opacity: '1', transform: 'translateY(0)' },
        },
      },
    },
  },
  plugins: [require('@tailwindcss/forms')({ strategy: 'class' }), require('@tailwindcss/typography')],
};
