#!/usr/bin/env node
// Palette lock. Fails when source uses a raw Tailwind palette class
// (`bg-gray-100`, `text-blue-600`, `accent-500`…) or a hard-coded colour
// (`#1f6628`, `rgb(…)` with literal numbers) instead of a design token.
//
//   node design/lint-colors.mjs            # scan the default roots
//   node design/lint-colors.mjs path ...   # scan specific files/dirs
//
// Allowed: semantic token classes from design/tailwind-preset.cjs,
// `rgb(var(--sw-…))`, and colours inside design/ itself (the token source).
// A line can opt out with a trailing `lint-colors: allow <reason>` comment;
// keep those rare (third-party widget CSS, brand marks).
import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join, relative, resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const UI = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const ROOTS = ['app/src', 'admin/src', 'ats/src', 'layouts', 'assets/css', 'content', '../functions'];
// Files with their own fixed palette by design: the printable CV templates
// are standalone documents, not site UI.
const EXEMPT = ['app/src/utils/cvExport.ts'];
const EXT = /\.(tsx?|jsx?|css|html|md)$/;
const SKIP = /(node_modules|\.test\.|__tests__|\/dist\/)/;

const FAMILIES =
  'slate|gray|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose|navy|accent';
const PROPS =
  'bg|text|border(?:-[trblxy])?|ring(?:-offset)?|from|via|to|divide|fill|stroke|outline|placeholder|shadow|decoration|caret|accent';
const RAW_CLASS = new RegExp(`(?<![\\w-])(?:[\\w\\[\\]=&-]+:)*(?:${PROPS})-(?:${FAMILIES})-\\d{2,3}(?:/\\d+)?(?![\\w-])`, 'g');
const HEX = /(?<![\w&/-])#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})(?![\w-])/g;
const RGB_LITERAL = /\b(?:rgba?|hsla?)\(\s*\d/g;
const ALLOW = /lint-colors:\s*allow/;

function* walk(p) {
  const st = statSync(p, { throwIfNoEntry: false });
  if (!st) return;
  if (st.isDirectory()) {
    for (const e of readdirSync(p)) yield* walk(join(p, e));
  } else if (EXT.test(p) && !SKIP.test(p)) {
    yield p;
  }
}

export function scan(text, file = '') {
  const problems = [];
  const isMarkup = /\.(md|html)$/.test(file);
  text.split('\n').forEach((line, i) => {
    if (ALLOW.test(line)) return;
    for (const m of line.matchAll(RAW_CLASS)) problems.push({ line: i + 1, match: m[0], why: 'raw palette class' });
    // Markdown/HTML may contain `#anchor` hrefs and entity refs; only flag hex in style/class contexts there.
    if (!isMarkup || /style=|<style|fill=|stroke=|color/.test(line)) {
      for (const m of line.matchAll(HEX)) {
        if (/^#[0-9]+$/.test(m[0]) && !/[a-fA-F]/.test(m[0]) && line.includes(`href="${m[0]}`)) continue;
        problems.push({ line: i + 1, match: m[0], why: 'hard-coded colour' });
      }
    }
    for (const m of line.matchAll(RGB_LITERAL)) problems.push({ line: i + 1, match: m[0] + '…', why: 'hard-coded colour' });
  });
  return problems;
}

const isMain = process.argv[1] && fileURLToPath(import.meta.url) === resolve(process.argv[1]);
if (isMain) {
  const targets = process.argv.length > 2 ? process.argv.slice(2).map((p) => resolve(p)) : ROOTS.map((r) => join(UI, r));
  let count = 0;
  for (const root of targets) {
    for (const file of walk(root)) {
      if (EXEMPT.includes(relative(UI, file))) continue;
      for (const p of scan(readFileSync(file, 'utf8'), file)) {
        count++;
        console.log(`${relative(UI, file)}:${p.line}  ${p.why}: ${p.match}`);
      }
    }
  }
  if (count) {
    console.error(`\n${count} raw colour use(s). Use a token from design/tailwind-preset.cjs (bg-surface, text-secondary, bg-brand, text-danger-ink…).`);
    process.exit(1);
  }
  console.log('lint-colors: no raw colours');
}
