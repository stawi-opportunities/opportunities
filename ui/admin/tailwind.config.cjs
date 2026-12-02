/** @type {import('tailwindcss').Config} */
// Admin uses the shared preset (ui/design); do not add colours here.
module.exports = {
  presets: [require('../design/tailwind-preset.cjs')],
  content: ['./src/**/*.{ts,tsx}', '../design/**/*.css'],
};
