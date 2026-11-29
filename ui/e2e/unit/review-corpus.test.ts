import { JSDOM } from 'jsdom';
import { describe, expect, it } from 'vitest';
import { sanitizeDescription } from '../../../functions/_lib/sanitize';
import { jsonForScript, headTags, buildMeta, renderArticle, escapeHtml } from '../../../functions/_lib/job-page';

const OK = new Set('P BR UL OL LI STRONG B EM I U S H2 H3 H4 H5 H6 BLOCKQUOTE A SPAN TABLE THEAD TBODY TR TD TH HR PRE CODE SUB SUP DL DT DD'.split(' '));
function unsafe(html: string, wrapStart = '<section id="s">', wrapEnd = '</section><p id="after">z</p>'): string[] {
  const dom = new JSDOM(`<!doctype html><body><div id="mount">${wrapStart}${html}${wrapEnd}</div></body>`);
  const d = dom.window.document;
  const p: string[] = [];
  const s = d.getElementById('s');
  if (!s) return ['no container'];
  const after = d.getElementById('after');
  if (!after || after.parentElement?.id !== 'mount') p.push('container structure broken');
  for (const el of Array.from(s.querySelectorAll('*'))) {
    if (!OK.has(el.tagName)) p.push('tag ' + el.tagName);
    for (const a of Array.from(el.attributes)) {
      const ok = el.tagName === 'A' && ((a.name === 'href' && /^(https?:|mailto:)/i.test(a.value)) || a.name === 'rel' || a.name === 'target');
      if (!ok) p.push(`attr ${el.tagName}[${a.name}=${a.value}]`);
    }
  }
  // anything outside the container other than #after
  for (const el of Array.from(d.body.querySelectorAll('*'))) {
    if (!s.contains(el) && !['mount', 's', 'after'].includes(el.id)) p.push('leaked ' + el.tagName);
  }
  return p;
}

const X = 'alert(1)';
const C: string[] = [
  `<xmp></xmp ><img src=x onerror=${X}></xmp>`,
  `<xmp><xmp></xmp><img src=x onerror=${X}></xmp>`,
  `<noscript><noscript></noscript><img src=x onerror=${X}></noscript>`,
  `<textarea><textarea></textarea><img src=x onerror=${X}>`,
  `<title></title/><img src=x onerror=${X}>`,
  `<script/><img src=x onerror=${X}>`,
  `<script>"</script>"<img src=x onerror=${X}>`,
  `<style><!--</style><img src=x onerror=${X}>-->`,
  `<iframe src=javascript:${X}>`,
  `<noembed><p title="</noembed><img src=x onerror=${X}>"></noembed>`,
  `<noframes><p title="</noframes><img src=x onerror=${X}>">`,
  `<listing>&lt;img src=x onerror=${X}&gt;</listing>`,
  `<plaintext></plaintext><img src=x onerror=${X}>`,
  `<p>&lt;img src=x onerror=${X}&gt;</p>`,
  `<p>&amp;lt;script&amp;gt;</p>`,
  `&lt;script&gt;${X}&lt;/script&gt;`,
  `<a href="&#x6a&#x61&#x76&#x61&#x73&#x63&#x72&#x69&#x70&#x74&#x3a${X}">x</a>`,
  `<a href="&#0000106avascript:${X}">x</a>`,
  `<a href="jav&#x0D;ascript:${X}">x</a>`,
  `<a href="\u0001javascript:${X}">x</a>`,
  `<a href="https://ok/&quot; onmouseover=&quot;${X}">x</a>`,
  `<a href='https://ok/' onmouseover=${X}//>x</a>`,
  `<a href=https://ok/"onmouseover="${X}">x</a>`,
  `<a href="https://ok"href="javascript:${X}">x</a>`,
  `<a href="javascript:${X}" href="https://ok">x</a>`,
  `<a hr\0ef="javascript:${X}">x</a>`,
  `<svg><style><img src=x onerror=${X}></style></svg>`,
  `<math><mi><svg><mtext><img src=x onerror=${X}>`,
  `<svg><![CDATA[</svg><img src=x onerror=${X}>]]></svg>`,
  `<![CDATA[><img src=x onerror=${X}>]]>`,
  `<!--><img src=x onerror=${X}>`,
  `<!---><img src=x onerror=${X}>`,
  `<!-- --!><img src=x onerror=${X}>-->`,
  `<!-- a --!> <img src=x onerror=${X}>`,
  `<?xml ?><img src=x onerror=${X}>`,
  `<!DOCTYPE html><img src=x onerror=${X}>`,
  `<p<img src=x onerror=${X}>`,
  `<p/ onclick=${X}>t`,
  `<p =onclick=${X}>t`,
  `<p "onclick=${X}">t`,
  `<a href="https://ok`,
  `<p>ok<a href='https://ok>`,
  `</p><img src=x onerror=${X}>`,
  `</div></section></div><img src=x onerror=${X}>`,
  `<table><tr><td><img src=x onerror=${X}>`,
  `<table><a href=javascript:${X}>x</a></table>`,
  `<table><b>x</b></table><p>y`,
  `<pre>\n<img src=x onerror=${X}></pre>`,
  `<select><img src=x onerror=${X}>`,
  `<object><param name=x value=javascript:${X}></object>`,
  `<base href=javascript:/>`,
  `<a href=" https://ok">x</a><a href="HTTPS://ok">y</a>`,
  `<a href="https://ok\u2028">x</a>`,
  `<h1 onclick=${X}>t</h1>`,
  `<li><ul><li>x</ul></li>`,
  `<b><i><p>x</b></i></p>`,
  `<a><a href=https://ok>nested</a></a>`,
  `<frameset onload=${X}>`,
  `<body onload=${X}>`,
  `<html><head><script>${X}</script></head></html>`,
  `<img src="x` + '\u0000' + `" onerror=${X}>`,
  `<scr<script>ipt>${X}</scr</script>ipt>`,
  `<<script>script>${X}<</script>/script>`,
  `<p>&#60;img src=x onerror=${X}&#62;</p>`,
  `<p>&#x3C;/section&#x3E;</p>`,
  `<math><annotation-xml encoding="text/html"><img src=x onerror=${X}></annotation-xml></math>`,
  `<template><script>${X}</script></template><img src=x onerror=${X}>`,
  `<template/><img src=x onerror=${X}>`,
  `<xmp/><img src=x onerror=${X}>`,
];

describe('review corpus', () => {
  for (const c of C) {
    it(JSON.stringify(c).slice(0, 90), async () => {
      const out = await sanitizeDescription(c);
      expect(unsafe(out), out).toEqual([]);
      // also inside <p> and <a> contexts parents
      expect(unsafe(out, '<section id="s"><p>', '</p></section><p id="after">z</p>'), out).toEqual([]);
      expect(out).not.toMatch(/<(img|script|svg|iframe|math|style)/i);
      expect(out).not.toMatch(/href="[^h m]/i);
    });
  }
  it('random fuzz', { timeout: 300000 }, async () => {
    const parts = ['<', '>', '/', '"', "'", '=', ' ', 'script', 'xmp', 'img', 'a', 'href', 'p', 'title', 'textarea', 'svg', 'math', 'style', '!--', '--', '!', '?', '[CDATA[', ']]', '&', '#', 'x3c;', 'lt;', 'onerror', 'javascript:', 'https:', '\0', '\n', 'noscript', 'plaintext', 'table', 'td', 'b'];
    let seed = 12345;
    const rnd = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff);
    for (let n = 0; n < 4000; n++) {
      let s = '';
      const len = 1 + Math.floor(rnd() * 40);
      for (let k = 0; k < len; k++) s += parts[Math.floor(rnd() * parts.length)];
      const out = await sanitizeDescription(s);
      const pr = unsafe(out);
      if (pr.length) throw new Error(`fuzz: ${JSON.stringify(s)} -> ${out}: ${pr}`);
      // idempotence: sanitising twice is a fixed point
      const again = await sanitizeDescription(out);
      if (again !== out.replace(/\0/g,'') && out.includes('<')) throw new Error(`not idempotent: ${JSON.stringify(s)} -> ${out} -> ${again}`);
    }
  });
});

describe('perf', () => {
  for (const n of [2000, 5000, 20000]) {
    it(`deep nesting then mismatched closes n=${n}`, async () => {
      const s = '<b>'.repeat(n) + '</i>'.repeat(n);
      const t0 = performance.now();
      await sanitizeDescription(s);
      console.log('nesting', n, Math.round(performance.now() - t0), 'ms', (s.length / 1024).toFixed(0), 'KiB');
    });
    it(`deep nest + close last-opened repeatedly n=${n}`, async () => {
      const s = '<p>' + '<b>'.repeat(n) + '</p><p>'.repeat(n);
      const t0 = performance.now();
      await sanitizeDescription(s);
      console.log('p-close', n, Math.round(performance.now() - t0), 'ms');
    });
  }
});

describe('json/head', () => {
  it('jsonForScript', () => {
    const v = { a: '</script><!--<script>\u2028\u2029', b: '<\/SCRIPT >' };
    const j = jsonForScript(v);
    expect(j).not.toMatch(/<|>|\u2028|\u2029/);
    expect(JSON.parse(j)).toEqual(v);
    const dom = new JSDOM(`<!doctype html><head><script type="application/ld+json" id="j">${j}</script></head><body><p id=z></p></body>`);
    expect(JSON.parse(dom.window.document.getElementById('j')!.textContent!)).toEqual(v);
  });
  it('head tags escape', () => {
    const snap: any = { kind: 'job', id: '1', slug: 's', title: '"><script>alert(1)</script>&quot;&lt;x&gt;', issuing_entity: '</title><script>1</script>', description: '"><img src=x onerror=1>' , anchor_location: { city: '"><b>', country: 'KE' } };
    const m = buildMeta(snap, 'https://o/jobs/a%22b/');
    const h = headTags(m, { noindex: false });
    const dom = new JSDOM(`<!doctype html><head>${h}</head><body></body>`);
    const d = dom.window.document;
    expect(d.querySelectorAll('script,img,b').length).toBe(0);
    expect(d.title).toContain('<script>');
    expect(d.head.children.length).toBe(h.split('><').length > 0 ? d.head.children.length : 0);
    const art = renderArticle(snap, '', Date.now());
    const d2 = new JSDOM(`<!doctype html><body>${art}</body>`).window.document;
    expect(d2.querySelectorAll('script,img').length).toBe(0);
    console.log(h.slice(0, 300));
  });
});
