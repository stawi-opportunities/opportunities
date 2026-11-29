#!/usr/bin/env node
// Local stand-in for Cloudflare Pages `_redirects` (Hugo server does not
// apply them). Sits in front of `hugo server` and rewrites dynamic detail
// routes to the pre-built shell pages React hydrates from.
//
// Usage: HUGO_ORIGIN=http://127.0.0.1:5171 node local-redirects.mjs
// Listens on LISTEN_PORT (default 5170).

import http from 'node:http';
import { URL } from 'node:url';

const LISTEN = Number(process.env.LISTEN_PORT || 5170);
const HUGO = process.env.HUGO_ORIGIN || 'http://127.0.0.1:5171';

// Mirrors ui/static/_redirects. First match wins.
// Every listing type: list page + shared detail shell.
const RULES = [
  { from: /^\/jobs\/$/, to: '/jobs/', status: 200 },
  { from: /^\/jobs\/.+/, to: '/job/', status: 200 },
  { from: /^\/scholarships\/$/, to: '/scholarships/', status: 200 },
  { from: /^\/scholarships\/.+/, to: '/scholarship/', status: 200 },
  { from: /^\/tenders\/$/, to: '/tenders/', status: 200 },
  { from: /^\/tenders\/.+/, to: '/tender/', status: 200 },
  { from: /^\/deals\/$/, to: '/deals/', status: 200 },
  { from: /^\/deals\/.+/, to: '/deal/', status: 200 },
  { from: /^\/funding\/$/, to: '/funding/', status: 200 },
  { from: /^\/funding\/.+/, to: '/funding-detail/', status: 200 },
  { from: /^\/ats\/(?!assets\/|auth\/callback\/$).+/, to: '/ats/', status: 200 },
  { from: /^\/admin\/.+/, to: '/admin/', status: 200 },
  { from: /^\/categories\/$/, to: '/categories/', status: 200 },
  // Curated category pages (content/categories/*.md) keep their own page.
  {
    from: /^\/categories\/(?!(customer-support|data|design|devops|education|healthcare|management|marketing|other|product|programming|sales)\/$).+/,
    to: '/category/',
    status: 200,
  },
];

function match(pathname) {
  for (const r of RULES) {
    if (r.from.test(pathname)) return r;
  }
  return null;
}

const server = http.createServer((req, res) => {
  const incoming = new URL(req.url || '/', `http://${req.headers.host}`);
  const rule = match(incoming.pathname);

  if (rule && rule.status === 301) {
    const loc = rule.to + (incoming.search || '');
    res.writeHead(301, { Location: loc });
    res.end();
    return;
  }

  const targetPath = rule ? rule.to : incoming.pathname;
  const target = new URL(targetPath + incoming.search, HUGO);

  const headers = { ...req.headers, host: new URL(HUGO).host };
  const proxy = http.request(
    target,
    { method: req.method, headers },
    (upstream) => {
      res.writeHead(upstream.statusCode || 502, upstream.headers);
      upstream.pipe(res);
    }
  );
  proxy.on('error', (err) => {
    res.writeHead(502, { 'content-type': 'text/plain' });
    res.end(`local-redirects proxy error: ${err.message}`);
  });
  req.pipe(proxy);
});

server.listen(LISTEN, '0.0.0.0', () => {
  console.log(`[local-redirects] http://0.0.0.0:${LISTEN} → ${HUGO}`);
});
