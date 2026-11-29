#!/usr/bin/env node
// Local stand-in for https://api.stawi.org/opportunities used by the Pages
// Functions under `wrangler pages dev` (the browser side is mocked with
// Playwright routes from the same fixtures). Logs each hit so tests can
// assert edge caching behaviour if they need to.
import http from 'node:http';
import { route } from './fixtures/data.mjs';

const PORT = Number(process.env.FIXTURE_API_PORT || 8790);
let hits = 0;

const server = http.createServer((req, res) => {
  const url = new URL(req.url || '/', `http://${req.headers.host}`);
  if (url.pathname === '/__hits') {
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ hits }));
    return;
  }
  hits++;
  const { status, body } = route(url.pathname, url.searchParams);
  res.writeHead(status, { 'content-type': 'application/json' });
  res.end(JSON.stringify(body));
});

server.listen(PORT, '127.0.0.1', () => {
  console.log(`fixture api on http://127.0.0.1:${PORT}`);
});
