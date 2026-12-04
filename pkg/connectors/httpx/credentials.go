package httpx

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// API credentials a recipe may send without holding them.
//
// A recipe header value of the exact form "{{secret:<name>}}" names a
// credential the crawler holds in its own configuration (environment
// variables, never the recipe or the database). The client replaces it with
// the configured value just before the request, and only for the host the
// credential belongs to: each known credential is bound, in code, to one
// HTTPS host, so a recipe (stored in the database, possibly generated) can
// never send a key anywhere else. A request naming a credential that is not
// configured is never sent (ErrCredentialMissing; the recipe crawl reports
// it as authorization_pending); one naming a credential bound to another
// host, or an unknown credential, is refused (ErrCredentialRefused).

// ErrCredentialMissing is a request whose headers name a credential the
// crawler has no value for. Nothing is requested.
var ErrCredentialMissing = errors.New("httpx: api credential not configured")

// ErrCredentialRefused is a request naming an unknown credential, or a
// credential bound to another host. Nothing is requested.
var ErrCredentialRefused = errors.New("httpx: api credential refused for this url")

// SecretUSAJobsAPIKey is the USAJOBS Search API key (owner-registered at
// developer.usajobs.gov; env USAJOBS_API_KEY on the crawler).
const SecretUSAJobsAPIKey = "usajobs_api_key"

// usajobsAPIHost serves the USAJOBS developer APIs.
const usajobsAPIHost = "data.usajobs.gov"

// usajobsSearchPath is the Search API endpoint (matched case-insensitively:
// USAJOBS documents both /api/Search and /api/search).
const usajobsSearchPath = "/api/search"

// secretHosts binds every credential a recipe may name to the one host it
// is sent to.
var secretHosts = map[string]string{
	SecretUSAJobsAPIKey: usajobsAPIHost,
}

var secretRef = regexp.MustCompile(`^\{\{secret:([a-z0-9_]+)\}\}$`)

// SecretRef reports the credential a header value names: ok is false for a
// plain value; err is set for a value that tries to name one but is not
// exactly "{{secret:<known name>}}" (Recipe.Validate refuses it).
func SecretRef(value string) (name string, ok bool, err error) {
	if !strings.Contains(value, "{{secret:") {
		return "", false, nil
	}
	m := secretRef.FindStringSubmatch(value)
	if m == nil {
		return "", true, fmt.Errorf("%w: %q is not {{secret:<name>}}", ErrCredentialRefused, value)
	}
	if _, known := secretHosts[m[1]]; !known {
		return m[1], true, fmt.Errorf("%w: unknown credential %q", ErrCredentialRefused, m[1])
	}
	return m[1], true, nil
}

// WithUSAJobs configures the USAJOBS Search API credentials: the API key and
// the contact email registered with it. USAJOBS requires the registered
// email as the User-Agent of every Search API request ("This value should
// be the email address used when requesting the API Key",
// developer.usajobs.gov/guides/authentication), so a request to the Search
// API that carries the key identifies with that email instead of the bot's
// product token: the one, host-scoped identity exception (see
// usajobsAuthorized). Both must be set; with either empty the credential
// stays unconfigured. Configure before the client is shared (it is not
// safe to call concurrently with requests). Returns the receiver for
// chaining.
func (c *Client) WithUSAJobs(apiKey, contactEmail string) *Client {
	apiKey, contactEmail = strings.TrimSpace(apiKey), strings.TrimSpace(contactEmail)
	if apiKey == "" || contactEmail == "" || !strings.Contains(contactEmail, "@") {
		return c
	}
	if c.secrets == nil {
		c.secrets = map[string]string{}
	}
	c.secrets[SecretUSAJobsAPIKey] = apiKey
	c.usajobsContact = contactEmail
	return c
}

// resolveSecrets returns headers with every credential reference replaced
// by its configured value, after checking each is bound to rawURL's host
// over HTTPS. The caller's map is not changed.
func (c *Client) resolveSecrets(rawURL string, headers map[string]string) (map[string]string, error) {
	var out map[string]string
	for k, v := range headers {
		name, ok, err := SecretRef(v)
		if !ok {
			continue
		}
		if err != nil {
			return nil, err
		}
		u, perr := url.Parse(rawURL)
		if perr != nil || !strings.EqualFold(u.Scheme, "https") || !strings.EqualFold(u.Hostname(), secretHosts[name]) ||
			u.Port() != "" || u.User != nil {
			return nil, fmt.Errorf("%w: %s is bound to https://%s", ErrCredentialRefused, name, secretHosts[name])
		}
		val := c.secrets[name]
		if val == "" {
			return nil, fmt.Errorf("%w: %s", ErrCredentialMissing, name)
		}
		if out == nil {
			out = make(map[string]string, len(headers))
			for hk, hv := range headers {
				out[hk] = hv
			}
		}
		out[k] = val
	}
	if out == nil {
		return headers, nil
	}
	return out, nil
}

// leavesCredentialHost reports whether a redirect goes from a host a
// credential is bound to anywhere else (another host, scheme or port).
func leavesCredentialHost(from, to *url.URL) bool {
	for _, host := range secretHosts {
		if strings.EqualFold(from.Hostname(), host) &&
			(!strings.EqualFold(to.Hostname(), host) || !strings.EqualFold(to.Scheme, "https") || to.Port() != "") {
			return true
		}
	}
	return false
}

// usajobsSearchEndpoint reports whether rawURL is the USAJOBS Search API.
func usajobsSearchEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") && strings.EqualFold(u.Hostname(), usajobsAPIHost) &&
		u.Port() == "" && u.User == nil && strings.EqualFold(strings.TrimSuffix(u.EscapedPath(), "/"), usajobsSearchPath)
}

// usajobsAuthorized reports whether a request is an authorised USAJOBS
// Search API call: the Search endpoint, with the configured key in its
// (resolved) Authorization-Key header. Only such a request is exempt from
// robots.txt (data.usajobs.gov answers "Disallow: /" to every agent; the
// key-gated API is OPM's documented interface for job boards, by the
// owner's decision) and identifies with the registered contact email.
func (c *Client) usajobsAuthorized(rawURL string, headers map[string]string) bool {
	key := c.secrets[SecretUSAJobsAPIKey]
	if key == "" || c.usajobsContact == "" || !usajobsSearchEndpoint(rawURL) {
		return false
	}
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "Authorization-Key") {
			return v == key
		}
	}
	return false
}
