// WCAG contrast for every text/background token pair components use, in
// both themes. Run: node --test design/
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

const css = readFileSync(new URL('./tokens.css', import.meta.url), 'utf8');

function block(selector) {
  const start = css.indexOf(selector + ' {');
  assert.ok(start >= 0, `missing ${selector} block`);
  const body = css.slice(start, css.indexOf('\n}', start));
  const vars = {};
  for (const m of body.matchAll(/--sw-([\w-]+):\s*(\d+)\s+(\d+)\s+(\d+);/g)) vars[m[1]] = [+m[2], +m[3], +m[4]];
  return vars;
}

const light = block(':root');
const dark = { ...light, ...block('html.dark') };

function lum([r, g, b]) {
  const f = (c) => ((c /= 255) <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4);
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
}
export function ratio(a, b) {
  const [hi, lo] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (hi + 0.05) / (lo + 0.05);
}
const WHITE = [255, 255, 255];

// [foreground, background, minimum]
const TEXT = 4.5;
const PAIRS = [
  ...['page', 'surface', 'surface-muted', 'surface-hover', 'brand-soft'].map((bg) => ['main', bg, TEXT]),
  ...['page', 'surface', 'surface-muted'].map((bg) => ['secondary', bg, TEXT]),
  ...['page', 'surface', 'surface-muted', 'brand-soft'].map((bg) => ['brand-ink', bg, TEXT]),
  ['on-brand', 'brand', TEXT],
  ['on-brand', 'brand-deep', TEXT],
  ['on-inverse', 'inverse', TEXT],
  ['on-inverse-2', 'inverse', TEXT],
  ['on-inverse-2', 'inverse-2', TEXT],
  ['warning-ink', 'warning-soft', TEXT],
  ['danger-ink', 'danger-soft', TEXT],
  ['danger-ink', 'page', TEXT],
  ['info-ink', 'info-soft', TEXT],
  ['success-ink', 'success-soft', TEXT],
  // Large display type on the green block (two-tone headline): 3:1.
  ['mint', 'brand', 3],
  // Non-text: focus ring and control borders against the page.
  ['focus', 'page', 3],
  ['brand', 'page', 3],
];

for (const [name, theme] of [['light', light], ['dark', dark]]) {
  test(`${name} theme: token pairs meet WCAG AA`, () => {
    const failures = [];
    for (const [fg, bg, min] of PAIRS) {
      assert.ok(theme[fg] && theme[bg], `token missing: ${fg} or ${bg}`);
      const r = ratio(theme[fg], theme[bg]);
      if (r < min) failures.push(`${fg} on ${bg}: ${r.toFixed(2)} < ${min}`);
    }
    // White text on the danger button.
    const d = ratio(WHITE, theme.danger);
    if (d < TEXT) failures.push(`white on danger: ${d.toFixed(2)}`);
    assert.deepEqual(failures, []);
  });
}

test('ratio sanity: black on white is 21:1', () => {
  assert.equal(Math.round(ratio([0, 0, 0], WHITE)), 21);
});
