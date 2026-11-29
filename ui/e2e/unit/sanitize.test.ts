// Job descriptions are crawled third-party HTML that the job-page Function
// now serves inside our own document. Every case below is checked twice:
// against the exact output string, and by parsing the output with a real
// HTML5 parser (jsdom) and asserting nothing executable survived. The second
// check is what catches mutation-XSS: what matters is what a browser builds.
import { JSDOM } from 'jsdom';
import { describe, expect, it } from 'vitest';
import { sanitizeDescription } from '../../../functions/_lib/sanitize';

const ALLOWED_TAGS = new Set([
  'P', 'BR', 'UL', 'OL', 'LI', 'STRONG', 'B', 'EM', 'I', 'U', 'S', 'H2', 'H3', 'H4', 'H5', 'H6',
  'BLOCKQUOTE', 'A', 'SPAN', 'TABLE', 'THEAD', 'TBODY', 'TR', 'TD', 'TH', 'HR', 'PRE', 'CODE',
  'SUB', 'SUP', 'DL', 'DT', 'DD',
]);

/** Parse like a browser would (inside a <section>) and report anything unsafe. */
function unsafeIn(html: string): string[] {
  const dom = new JSDOM(`<!doctype html><body><section id="s">${html}</section></body>`);
  const doc = dom.window.document;
  const problems: string[] = [];
  const root = doc.getElementById('s');
  if (!root) return ['description escaped its container'];
  // Nothing after the container: the description must not close it.
  if (doc.body.children.length !== 1) problems.push('content leaked outside the container');
  for (const el of Array.from(doc.querySelectorAll('*'))) {
    if (el === doc.documentElement || el === doc.head || el === doc.body || el === root) continue;
    if (!ALLOWED_TAGS.has(el.tagName)) problems.push(`tag ${el.tagName}`);
    for (const a of Array.from(el.attributes)) {
      const ok =
        (el.tagName === 'A' && a.name === 'href' && /^(https?:|mailto:)/i.test(a.value)) ||
        (el.tagName === 'A' && a.name === 'rel' && a.value === 'nofollow noopener noreferrer ugc') ||
        (el.tagName === 'A' && a.name === 'target' && a.value === '_blank');
      if (!ok) problems.push(`attr ${el.tagName}[${a.name}=${a.value}]`);
    }
  }
  return problems;
}

const CORPUS: [string, string][] = [
  ['script', '<p>hi</p><script>alert(1)</script>'],
  ['xmp raw text', '<xmp><script>alert(1)</script></xmp>'],
  ['noscript img', '<noscript><img src=x onerror=alert(1)></noscript>'],
  ['noembed', '<noembed><img src=x onerror=alert(1)></noembed>'],
  ['noframes', '<noframes><script>alert(1)</script></noframes>'],
  ['plaintext', '<plaintext><script>alert(1)</script>'],
  ['listing', '<listing><img src=x onerror=alert(1)></listing>'],
  ['title', '<title><script>alert(1)</script></title>'],
  ['textarea', '<textarea></textarea><script>alert(1)</script></textarea>'],
  ['iframe srcdoc', '<iframe srcdoc="<script>alert(1)</script>"></iframe>'],
  ['style', '<style>*{x:expression(alert(1))}</style><p>t</p>'],
  ['img onerror', '<img src=x onerror=alert(1)>'],
  ['event attr on kept tag', '<p onclick="alert(1)" style="x">t</p>'],
  ['javascript: href', '<a href="javascript:alert(1)">x</a>'],
  ['entity-encoded scheme', '<a href="&#106;avascript:alert(1)">x</a>'],
  ['hex entity scheme', '<a href="&#x6A;&#x61;vascript&colon;alert(1)">x</a>'],
  ['tab in scheme', '<a href="java\tscript:alert(1)">x</a>'],
  ['newline-split scheme', '<a href="java&#10;script:alert(1)">x</a>'],
  ['leading space scheme', '<a href="  javascript:alert(1)">x</a>'],
  ['data: href', '<a href="data:text/html,<script>alert(1)</script>">x</a>'],
  ['vbscript', '<a href="vbscript:msgbox(1)">x</a>'],
  ['svg', '<svg><script>alert(1)</script></svg>'],
  ['svg onload', '<svg onload=alert(1)>'],
  ['math mglyph', '<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>'],
  ['svg foreignObject', '<svg><foreignObject><img src=x onerror=alert(1)></foreignObject></svg>'],
  ['mxss noscript title', '<noscript><p title="</noscript><img src=x onerror=alert(1)>">'],
  ['mxss form/math', '<form><math><mtext></form><form><mglyph><svg><mtext><style><path id="</style><img onerror=alert(1) src>">'],
  ['comment breakout', '<!--><img src=x onerror=alert(1)>-->'],
  ['conditional comment', '<!--[if IE]><script>alert(1)</script><![endif]-->'],
  ['cdata', '<![CDATA[<img src=x onerror=alert(1)>]]>'],
  ['unclosed tag at end', '<p>ok</p><img src=x onerror=alert(1)'],
  ['attr without quotes then tag', '<a href=https://x.org/ onmouseover=alert(1)>x</a>'],
  ['slash separated attr', '<img/src/onerror=alert(1)>'],
  ['uppercase', '<SCRIPT>alert(1)</SCRIPT><A HREF="JAVASCRIPT:alert(1)">x</A>'],
  ['closing container', '</section></main><script>alert(1)</script>'],
  ['template', '<template><img src=x onerror=alert(1)></template>'],
  ['object/embed', '<object data="javascript:alert(1)"></object><embed src="x.swf">'],
  ['base/meta/link', '<base href="//evil/"><meta http-equiv=refresh content="0;url=//evil"><link rel=import href=//evil>'],
  ['form button', '<form action=//evil><button formaction=javascript:alert(1)>x</button></form>'],
  ['nul in tag', '<scr\0ipt>alert(1)</scr\0ipt>'],
  ['lt in attribute', '<p title="<script>alert(1)</script>">t</p>'],
  ['nested quotes', '<a href="https://ok.org/" title=\'"><script>alert(1)</script>\'>x</a>'],
];

describe('sanitizeDescription: XSS corpus', () => {
  for (const [name, input] of CORPUS) {
    it(`${name}: nothing executable survives`, async () => {
      const out = await sanitizeDescription(input);
      expect(unsafeIn(out), out).toEqual([]);
      // Every "<" in the output opens or closes an allowlisted tag; anything
      // else (e.g. the text of an unclosed "<img") is escaped as &lt;.
      const tags = [...out.matchAll(/<\/?([a-zA-Z0-9]+)/g)].map((m) => m[1]!.toUpperCase());
      expect(tags.filter((t) => !ALLOWED_TAGS.has(t))).toEqual([]);
      expect(out).not.toMatch(/href="\s*(javascript|data|vbscript):/i);
    });
  }
});

describe('sanitizeDescription: keeps real content', () => {
  it('keeps the formatting job ads use', async () => {
    const html =
      '<h2>Role</h2><p>The <strong>role</strong> entails:</p><ul><li>Design &amp; build</li><li>Ship</li></ul>';
    expect(await sanitizeDescription(html)).toBe(html);
  });

  it('keeps http(s) and mailto links and marks them ugc/nofollow', async () => {
    expect(await sanitizeDescription('<a href="https://ex.org/a?b=1&amp;c=2">apply</a>')).toBe(
      '<a href="https://ex.org/a?b=1&amp;c=2" rel="nofollow noopener noreferrer ugc" target="_blank">apply</a>'
    );
    expect(await sanitizeDescription('<a href="mailto:hr@ex.org">mail</a>')).toBe(
      '<a href="mailto:hr@ex.org" rel="nofollow noopener noreferrer ugc" target="_blank">mail</a>'
    );
  });

  it('drops links with other schemes but keeps their text', async () => {
    expect(await sanitizeDescription('<a href="javascript:alert(1)">x</a>')).toBe('<a>x</a>');
  });

  it('escapes text, never re-emitting it raw', async () => {
    expect(await sanitizeDescription('<p>1 < 2 &amp; 3 > 2 "q"</p>')).toBe(
      '<p>1 &lt; 2 &amp; 3 &gt; 2 &quot;q&quot;</p>'
    );
    expect(await sanitizeDescription('<p>a &lt;script&gt; b</p>')).toBe(
      '<p>a &lt;script&gt; b</p>'
    );
  });

  it('unwraps unknown tags but keeps their text, demotes h1', async () => {
    expect(await sanitizeDescription('<div><font color=red>Hi</font></div><h1>T</h1>')).toBe(
      'Hi<h2>T</h2>'
    );
  });

  it('balances tags so a description cannot close the page around it', async () => {
    expect(await sanitizeDescription('<ul><li>a<li>b')).toBe('<ul><li>a<li>b</li></li></ul>');
    expect(await sanitizeDescription('</p></div>text<p>x')).toBe('text<p>x</p>');
  });

  it('turns plain-text bodies into paragraphs', async () => {
    expect(await sanitizeDescription('Line one\nline two\n\nPara 2 & "more"')).toBe(
      '<p>Line one<br>line two</p>\n<p>Para 2 &amp; &quot;more&quot;</p>'
    );
  });

  it('returns empty for empty input', async () => {
    expect(await sanitizeDescription('')).toBe('');
    expect(await sanitizeDescription(undefined)).toBe('');
  });
});

describe('sanitizeDescription: linear time on hostile input', () => {
  // A tag that never closes used to send the tokenizer regex into
  // exponential backtracking (a Worker CPU-limit 1102 for that listing).
  const cases: [string, string][] = [
    ['long attribute run then a quote', '<a ' + 'a'.repeat(5000) + '"'],
    ['truncated unquoted href', '<p>x</p><a href=https://example.com/' + 'very/long/'.repeat(2000)],
    ['many attributes, no close', '<p ' + 'a=b '.repeat(5000)],
    ['tag name run', '<' + 'a'.repeat(20000)],
    ['nested lt', '<'.repeat(20000)],
    // Review of #233: unmatched close tags against a deep open stack were
    // quadratic (342 KiB took 5s, past the Workers CPU limit).
    ['deep opens, unmatched closes', '<b>'.repeat(60000) + '</i>'.repeat(60000)],
    ['deep matched nesting', '<span>'.repeat(30000) + 'x' + '</span>'.repeat(30000)],
    ['huge plain body', '<p>' + 'word '.repeat(400000) + '</p>'],
  ];
  for (const [name, input] of cases) {
    it(`${name} finishes fast and stays inert`, async () => {
      const t0 = performance.now();
      const out = await sanitizeDescription(input);
      expect(performance.now() - t0).toBeLessThan(200);
      expect(unsafeIn(out)).toEqual([]);
    });
  }
});

describe('sanitizeDescription: bounded output', () => {
  it('caps nesting depth (deeper tags are unwrapped, text kept)', async () => {
    const out = await sanitizeDescription('<span>'.repeat(1000) + 'deep' + '</span>'.repeat(1000));
    expect((out.match(/<span>/g) ?? []).length).toBeLessThanOrEqual(256);
    expect(out).toContain('deep');
    expect(unsafeIn(out)).toEqual([]);
  });

  it('caps input size', async () => {
    const out = await sanitizeDescription('<p>' + 'a'.repeat(2_000_000) + '</p>');
    expect(out.length).toBeLessThan(300_000);
    expect(out.startsWith('<p>')).toBe(true);
    expect(out.endsWith('</p>')).toBe(true);
  });
});
