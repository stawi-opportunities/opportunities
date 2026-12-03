package portfolio

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Photo variants.
const (
	VariantFull  = "full"
	VariantThumb = "thumb"
)

// DefaultURLTTL is how long a signed photo URL works.
const DefaultURLTTL = 15 * time.Minute

// signingLabel separates this key from any other use of the base secret.
const signingLabel = "stawi-portfolio-photo-url-v1"

// Signer issues and checks capability URLs for portfolio photos: the
// browser cannot attach the bearer token to <img src>, so the URL itself
// carries a short-lived HMAC over the photo id, variant and expiry.
type Signer struct {
	key     []byte
	baseURL string
	ttl     time.Duration
	now     func() time.Time
}

// MinSigningKeyBytes is the shortest accepted PORTFOLIO_URL_SIGNING_KEY.
const MinSigningKeyBytes = 32

// NewSigner builds a signer from a dedicated secret (at least
// MinSigningKeyBytes). The working key is HMAC(secret, label), so the
// configured value is never used directly.
// baseURL is the public origin + path prefix the photo route is reachable
// at, e.g. https://api.stawi.org/matching.
func NewSigner(secret, baseURL string, ttl time.Duration, now func() time.Time) (*Signer, error) {
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("portfolio: no URL signing secret configured")
	}
	if len(strings.TrimSpace(secret)) < MinSigningKeyBytes {
		return nil, fmt.Errorf("portfolio: URL signing secret must be at least %d bytes", MinSigningKeyBytes)
	}
	if ttl <= 0 {
		ttl = DefaultURLTTL
	}
	if now == nil {
		now = time.Now
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(signingLabel))
	return &Signer{key: mac.Sum(nil), baseURL: strings.TrimRight(baseURL, "/"), ttl: ttl, now: now}, nil
}

func (s *Signer) sig(id, variant string, exp int64) string {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(id + "|" + variant + "|" + strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

// URL returns the signed URL of a photo variant. Expiry is rounded up to
// the minute so URLs issued within the same minute are identical (browser
// cache hits across refetches).
func (s *Signer) URL(id, variant string) string {
	exp := s.now().Add(s.ttl).Truncate(time.Minute).Add(time.Minute).Unix()
	q := url.Values{"exp": {strconv.FormatInt(exp, 10)}, "sig": {s.sig(id, variant, exp)}}
	return s.baseURL + "/portfolio/photos/" + url.PathEscape(id) + "/" + variant + "?" + q.Encode()
}

// Verify checks a signature and that the URL has not expired.
func (s *Signer) Verify(id, variant, expRaw, sig string) bool {
	if variant != VariantFull && variant != VariantThumb {
		return false
	}
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil || s.now().Unix() > exp {
		return false
	}
	// A far-future expiry would make a leaked URL long-lived.
	if time.Unix(exp, 0).Sub(s.now()) > s.ttl+2*time.Minute {
		return false
	}
	want := s.sig(id, variant, exp)
	return hmac.Equal([]byte(want), []byte(strings.ToLower(sig)))
}
