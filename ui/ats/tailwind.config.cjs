/** @type {import('tailwindcss').Config} */
// Hire uses the shared preset (ui/design); do not add colours here.
module.exports = {
  presets: [require('../design/tailwind-preset.cjs')],
  content: ['./index.html', './src/**/*.{ts,tsx}', '../design/**/*.css'],
};
