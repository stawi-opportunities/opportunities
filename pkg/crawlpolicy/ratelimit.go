package crawlpolicy

import "errors"

// ErrRateLimited is a fetch the host answered 429 (Too Many Requests) after
// the client's own retries, robots.txt included. It is the site asking the
// crawler to slow down, not a fault of the source: the crawl backs off and
// resumes later without counting a failure or touching the source's health.
var ErrRateLimited = errors.New("host rate-limited the crawler (HTTP 429)")
