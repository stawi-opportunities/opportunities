// Allowlist sanitiser for crawled job descriptions served inside our own
// HTML (and JSON-LD). It never re-emits source bytes: the input is tokenised,
// and the output is rebuilt from scratch, with
//   - text always entity-decoded and then re-escaped,
//   - only allowlisted tags, opened and closed in a balanced stack,
//   - no attributes at all, except href on <a> (http, https or mailto after
//     decoding entities and stripping control/whitespace characters), plus
//     the rel/target we set ourselves,
//   - raw-text, RCDATA and foreign-content elements (script, style, xmp,
//     iframe, noscript, noembed, noframes, textarea, title, template, svg,
//     math, ...) dropped together with everything inside them; <plaintext>
//     drops the rest of the input.
// Pure TypeScript (no HTMLRewriter/DOM), so it is unit-tested under Node with
// an XSS corpus parsed back by a real HTML5 parser (ui/e2e/unit/sanitize.test.ts).

import { decodeEntities, escapeHtml } from './job-page';

const KEEP = new Set([
  'p', 'br', 'ul', 'ol', 'li', 'strong', 'b', 'em', 'i', 'u', 's', 'h2', 'h3', 'h4', 'h5', 'h6',
  'blockquote', 'a', 'span', 'table', 'thead', 'tbody', 'tr', 'td', 'th', 'hr', 'pre', 'code',
  'sub', 'sup', 'dl', 'dt', 'dd',
]);
const VOID = new Set(['br', 'hr']);
const RENAME: Record<string, string> = { h1: 'h2' };

// Dropped with their whole content. Includes every raw-text / RCDATA element
// (their content is not markup, so unwrapping them would turn text into tags),
// foreign content (svg/math parsing differs), and active/embedding elements.
const DROP_WITH_CONTENT = new Set([
  'script', 'style', 'xmp', 'iframe', 'noembed', 'noframes', 'noscript', 'textarea', 'title',
  'template', 'svg', 'math', 'object', 'embed', 'applet', 'audio', 'video', 'canvas', 'select',
  'option', 'datalist', 'frameset', 'frame', 'head', 'listing', 'button', 'form', 'map',
]);

const SAFE_SCHEME = /^(https?:|mailto:)/i;

/** Open-element depth limit: deeper tags are unwrapped (keeps close-tag lookup bounded). */
const MAX_DEPTH = 256;
/** Input limit in characters (~200 KB); longer descriptions are cut first. */
const MAX_INPUT = 200_000;

type Attr = { name: string; value: string };
type Tok =
  | { t: 'text'; v: string }
  | { t: 'open'; name: string; attrs: Attr[]; selfClose: boolean }
  | { t: 'close'; name: string };

const isSpace = (c: string) => c === ' ' || c === '\t' || c === '\n' || c === '\r' || c === '\f';
const isAlpha = (c: string) => (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z');

/**
 * Scan one tag starting at src[i] === '<'. Hand-written and linear: every
 * character is looked at once (no regex backtracking on hostile input).
 * Returns the token and the index after '>', 'text' when '<' does not start
 * a tag, or 'eof' when the tag runs to the end of input (browsers drop an
 * unterminated tag, and so do we, together with everything after it).
 */
function scanTag(src: string, i: number): { tok: Tok; next: number } | 'text' | 'eof' {
  let j = i + 1;
  const closing = src[j] === '/';
  if (closing) j++;
  if (j >= src.length) return 'eof';
  if (!isAlpha(src[j]!)) return 'text';
  const nameStart = j;
  while (j < src.length && !isSpace(src[j]!) && src[j] !== '/' && src[j] !== '>') j++;
  const name = src.slice(nameStart, j).toLowerCase();
  const attrs: Attr[] = [];
  let selfClose = false;
  for (;;) {
    while (j < src.length && (isSpace(src[j]!) || src[j] === '/')) {
      selfClose = src[j] === '/';
      j++;
    }
    if (j >= src.length) return 'eof';
    if (src[j] === '>') {
      j++;
      break;
    }
    selfClose = false;
    const aStart = j;
    while (j < src.length && !isSpace(src[j]!) && src[j] !== '/' && src[j] !== '>' && src[j] !== '=') j++;
    const aName = src.slice(aStart, j).toLowerCase();
    while (j < src.length && isSpace(src[j]!)) j++;
    let value = '';
    if (src[j] === '=') {
      j++;
      while (j < src.length && isSpace(src[j]!)) j++;
      const q = src[j];
      if (q === '"' || q === "'") {
        const close = src.indexOf(q, j + 1);
        if (close < 0) return 'eof';
        value = src.slice(j + 1, close);
        j = close + 1;
      } else {
        const vStart = j;
        while (j < src.length && !isSpace(src[j]!) && src[j] !== '>') j++;
        value = src.slice(vStart, j);
      }
    }
    if (aName) attrs.push({ name: aName, value });
  }
  return {
    tok: closing ? { t: 'close', name } : { t: 'open', name, attrs, selfClose },
    next: j,
  };
}

/** Split into text / start tag / end tag; comments, doctypes, CDATA and PIs vanish. */
function* tokens(src: string): Generator<Tok> {
  let i = 0;
  let text = '';
  while (i < src.length) {
    const lt = src.indexOf('<', i);
    if (lt < 0) {
      text += src.slice(i);
      break;
    }
    text += src.slice(i, lt);
    i = lt;
    if (src.startsWith('<!--', i)) {
      // "<!-->" and "<!--->" end the comment at once, as in the HTML tokenizer.
      if (src.startsWith('<!-->', i)) i += 5;
      else if (src.startsWith('<!--->', i)) i += 6;
      else {
        const end = src.indexOf('-->', i + 4);
        i = end < 0 ? src.length : end + 3;
      }
      continue;
    }
    if (src[i + 1] === '!' || src[i + 1] === '?') {
      const end = src.indexOf('>', i);
      i = end < 0 ? src.length : end + 1;
      continue;
    }
    const r = scanTag(src, i);
    if (r === 'eof') break;
    if (r === 'text') {
      text += '<';
      i += 1;
      continue;
    }
    if (text) yield { t: 'text', v: text };
    text = '';
    yield r.tok;
    i = r.next;
  }
  if (text) yield { t: 'text', v: text };
}

function hrefOf(attrs: Attr[]): string | null {
  const a = attrs.find((x) => x.name === 'href');
  if (!a) return null;
  const raw = decodeEntities(a.value);
  // Browsers ignore ASCII whitespace/control chars inside the scheme.
  const probe = raw.replace(/[\u0000-\u0020\u007f-\u009f]/g, '');
  return SAFE_SCHEME.test(probe) ? raw.trim() : null;
}

/** Plain-text bodies (legacy rows) become paragraphs with line breaks. */
export function textToHtml(text: string): string {
  return text
    .trim()
    .split(/\n{2,}/)
    .map((para) => `<p>${escapeHtml(para.trim()).replace(/\n/g, '<br>')}</p>`)
    .join('\n');
}

export function sanitizeHtml(src: string): string {
  const out: string[] = [];
  const stack: string[] = [];
  let skip: string | null = null; // inside a dropped element: its name

  for (const tok of tokens(src.slice(0, MAX_INPUT).replace(/\0/g, ''))) {
    if (skip) {
      if (tok.t === 'close' && tok.name === skip) skip = null;
      continue;
    }
    if (tok.t === 'text') {
      out.push(escapeHtml(decodeEntities(tok.v)));
      continue;
    }
    if (tok.name === 'plaintext') break; // everything after it is text: drop it
    if (tok.t === 'open') {
      if (DROP_WITH_CONTENT.has(tok.name)) {
        if (!tok.selfClose) skip = tok.name;
        continue;
      }
      const name = RENAME[tok.name] ?? tok.name;
      if (!KEEP.has(name)) continue; // unwrap: drop the tag, keep the (escaped) text
      if (!VOID.has(name) && stack.length >= MAX_DEPTH) continue; // too deep: unwrap
      if (name === 'a') {
        const href = hrefOf(tok.attrs);
        out.push(
          href
            ? `<a href="${escapeHtml(href)}" rel="nofollow noopener noreferrer ugc" target="_blank">`
            : '<a>'
        );
      } else {
        out.push(`<${name}>`);
      }
      if (!VOID.has(name)) stack.push(name);
      continue;
    }
    // close tag: only for an element we opened; closes anything opened inside it
    const name = RENAME[tok.name] ?? tok.name;
    const at = stack.lastIndexOf(name);
    if (at < 0) continue;
    while (stack.length > at) out.push(`</${stack.pop()}>`);
  }
  while (stack.length) out.push(`</${stack.pop()}>`);
  return out.join('');
}

export async function sanitizeDescription(raw: string | undefined): Promise<string> {
  const body = (raw ?? '').trim();
  if (!body) return '';
  if (!body.includes('<')) return textToHtml(body.slice(0, MAX_INPUT));
  return sanitizeHtml(body);
}
