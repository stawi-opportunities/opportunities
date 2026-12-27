#!/usr/bin/env node
// Local stand-in for https://api.stawi.org/opportunities used by the Pages
// Functions under `wrangler pages dev` (the browser side is mocked with
// Playwright routes from the same fixtures). Logs each hit so tests can
// assert edge caching behaviour if they need to.
import http from 'node:http';
import { delay, route } from './fixtures/data.mjs';

const PORT = Number(process.env.FIXTURE_API_PORT || 8790);
let hits = 0;
/** Path+query of every hit, so a test can count only its own requests. */
const log = [];

const server = http.createServer((req, res) => {
  const url = new URL(req.url || '/', `http://${req.headers.host}`);
  // Browsers call this directly in the Lighthouse run (cross-origin).
  res.setHeader('access-control-allow-origin', '*');
  res.setHeader('access-control-allow-headers', '*');
  if (req.method === 'OPTIONS') {
    res.writeHead(204);
    res.end();
    return;
  }
  if (url.pathname === '/__hits') {
    res.writeHead(200, { 'content-type': 'application/json' });
    // ?match=a&match=b counts only hits whose path+query contains every match.
    const want = url.searchParams.getAll('match');
    const n = want.length ? log.filter((u) => want.every((m) => u.includes(m))).length : hits;
    res.end(JSON.stringify({ hits: n }));
    return;
  }
  hits++;
  log.push(decodeURIComponent(url.pathname + url.search));
  const { status, body, headers } = route(url.pathname, url.searchParams);
  const answer = () => {
    res.writeHead(status, { 'content-type': 'application/json', ...headers });
    res.end(JSON.stringify(body));
  };
  const wait = delay(url.pathname, url.searchParams);
  if (wait) setTimeout(answer, wait);
  else answer();
});

server.listen(PORT, '127.0.0.1', () => {
  console.log(`fixture api on http://127.0.0.1:${PORT}`);
});
