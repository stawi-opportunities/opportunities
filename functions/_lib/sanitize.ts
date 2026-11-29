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

type Tok =
  | { t: 'text'; v: string }
  | { t: 'open'; name: string; attrs: string; selfClose: boolean }
  | { t: 'close'; name: string };

const TAG = /<(\/?)([a-zA-Z][^\s/>\0]*)((?:\s*[^\s"'>/=\0][^\s"'>/=\0]*(?:\s*=\s*(?:"[^"]*"|'[^']*'|[^\s"'=<>`]+))?|\s*\/(?!>))*)\s*(\/?)>/y;

/** Split into text / start tag / end tag; comments, doctypes, CDATA and PIs vanish. */
function* tokens(src: string): Generator<Tok> {
  let i = 0;
  let text = '';
  const flush = function* () {
    if (text) yield { t: 'text', v: text } as Tok;
    text = '';
  };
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
    TAG.lastIndex = i;
    const m = TAG.exec(src);
    if (!m) {
      text += '<';
      i += 1;
      continue;
    }
    yield* flush();
    const name = m[2]!.toLowerCase();
    if (m[1]) yield { t: 'close', name };
    else yield { t: 'open', name, attrs: m[3] ?? '', selfClose: m[4] === '/' };
    i = TAG.lastIndex;
  }
  yield* flush();
}

const ATTR = /([^\s"'>/=\0]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;

function hrefOf(attrs: string): string | null {
  for (const m of attrs.matchAll(ATTR)) {
    if (m[1]!.toLowerCase() !== 'href') continue;
    const raw = decodeEntities(m[2] ?? m[3] ?? m[4] ?? '');
    // Browsers ignore ASCII whitespace/control chars inside the scheme.
    const probe = raw.replace(/[\u0000- \u007f-\u009f]/g, '');
    return SAFE_SCHEME.test(probe) ? raw.trim() : null;
  }
  return null;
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

  for (const tok of tokens(src.replace(/\0/g, ''))) {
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
  if (!body.includes('<')) return textToHtml(body);
  return sanitizeHtml(body);
}
