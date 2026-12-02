import { test } from 'node:test';
import assert from 'node:assert/strict';
import { scan } from './lint-colors.mjs';

const hits = (src, file = 'x.tsx') => scan(src, file).map((p) => p.match);

test('flags raw palette classes, with variants and opacity', () => {
  assert.deepEqual(hits('className="bg-gray-100 dark:text-slate-300 hover:bg-accent-500/10"'), [
    'bg-gray-100',
    'dark:text-slate-300',
    'hover:bg-accent-500/10',
  ]);
});

test('flags hard-coded colours', () => {
  assert.deepEqual(hits("color: '#0f8534'"), ['#0f8534']);
  assert.equal(hits('box-shadow: 0 1px rgba(0,0,0,.1)').length, 1);
});

test('allows tokens, var() colours and opted-out lines', () => {
  assert.deepEqual(hits('className="bg-surface text-secondary border-muted-strong bg-brand/10"'), []);
  assert.deepEqual(hits("color: 'rgb(var(--sw-brand))'"), []);
  assert.deepEqual(hits("stroke: '#fff' // lint-colors: allow brand mark"), []);
});

test('markdown anchors are not colours', () => {
  assert.deepEqual(hits('[Top](#faq)', 'a.md'), []);
});
