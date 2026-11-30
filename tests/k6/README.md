# k6 load tests

`api_load.js`: public API load (search, feed, job page, related listings), with
per-endpoint p95/p99 and error-rate thresholds. Run it with Docker, no install:

    docker run --rm --network host -v "$PWD/tests/k6:/scripts:ro" grafana/k6:0.57.0 run \
      -e BASE_URL=http://localhost:8082 -e PROFILE=smoke /scripts/api_load.js

`BASE_URL` includes the gateway prefix (`https://<host>/opportunities`).
`PROFILE` is smoke, launch (default) or soak; `RATE_SCALE`, `HOLD` and
`CACHE_BUST=1` (bypass Cloudflare to load the origin) are described in the
script header. `smoke_post_cut.js` is the post-cutover smoke.
