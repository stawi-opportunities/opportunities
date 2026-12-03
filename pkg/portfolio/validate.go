package portfolio

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Limits are the server-enforced portfolio limits; the UI mirrors them.
type Limits struct {
	MaxPhotos        int   `json:"max_photos"`
	MaxWork          int   `json:"max_work"`
	MaxLinks         int   `json:"max_links"`
	MaxPhotoBytes    int64 `json:"max_photo_bytes"`
	UploadsPerHour   int   `json:"uploads_per_hour"`
	CaptionMax       int   `json:"caption_max"`
	TitleMax         int   `json:"title_max"`
	WhereMax         int   `json:"where_max"`
	WhenMax          int   `json:"when_max"`
	DescriptionMax   int   `json:"description_max"`
	URLMax           int   `json:"url_max"`
	LabelMax         int   `json:"label_max"`
	MaxPixels        int   `json:"-"`
	HeavyMaxPixels   int   `json:"-"`
	MinSide          int   `json:"-"`
	FullLongSide     int   `json:"-"`
	ThumbLongSide    int   `json:"-"`
	JPEGQuality      int   `json:"-"`
	ThumbJPEGQuality int   `json:"-"`
}

// DefaultLimits are the production limits.
var DefaultLimits = Limits{
	MaxPhotos:        12,
	MaxWork:          20,
	MaxLinks:         10,
	MaxPhotoBytes:    5 << 20,
	UploadsPerHour:   30,
	CaptionMax:       140,
	TitleMax:         100,
	WhereMax:         100,
	WhenMax:          40,
	DescriptionMax:   600,
	URLMax:           500,
	LabelMax:         80,
	MaxPixels:        12_000_000, // plenty for a 1600 px result
	HeavyMaxPixels:   6_000_000,  // CMYK, progressive JPEG, 16-bit
	MinSide:          64,
	FullLongSide:     1600,
	ThumbLongSide:    480,
	JPEGQuality:      82,
	ThumbJPEGQuality: 78,
}

// ValidationError is a client error with a stable code for the UI.
type ValidationError struct {
	Code    string
	Message string
	// Index is the offending list position, -1 when not about a list entry.
	Index int
}

func (e *ValidationError) Error() string { return e.Message }

func invalid(code string, index int, format string, args ...any) error {
	return &ValidationError{Code: code, Message: fmt.Sprintf(format, args...), Index: index}
}

// IsValidation reports whether err is a ValidationError.
func IsValidation(err error) (*ValidationError, bool) {
	var ve *ValidationError
	if errors.As(err, &ve) {
		return ve, true
	}
	return nil, false
}

// CleanText trims, folds whitespace runs (keeping single newlines when
// multiline) and drops control and invisible format characters. The result
// is plain text; callers render it as text, never HTML.
func CleanText(s string, multiline bool) string {
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	var b strings.Builder
	b.Grow(len(s))
	// pending is the separator owed before the next visible rune:
	// 0 none, 1 a space, 2 a newline. Runs collapse; edges are trimmed.
	pending := 0
	for _, r := range s {
		switch {
		case r == '\n' && multiline:
			pending = 2
		case unicode.IsSpace(r):
			pending = max(pending, 1)
		case r == '\u200c' || r == '\u200d':
			// ZWNJ / ZWJ shape emoji sequences and Persian or Indic text.
			b.WriteRune(r)
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			// Zero-width spaces, bidi overrides and other format characters.
		default:
			if b.Len() > 0 {
				switch pending {
				case 1:
					b.WriteByte(' ')
				case 2:
					b.WriteByte('\n')
				}
			}
			pending = 0
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func tooLong(s string, max int) bool { return utf8.RuneCountInString(s) > max }

// WorkInput is one past-work entry as sent by the seeker.
type WorkInput struct {
	Title       string `json:"title"`
	Where       string `json:"where"`
	When        string `json:"when"`
	Description string `json:"description"`
}

// LinkInput is one link as sent by the seeker.
type LinkInput struct {
	URL   string `json:"url"`
	Label string `json:"label"`
}

// PhotoInput sets a photo's caption; list order is display order.
type PhotoInput struct {
	ID      string `json:"id"`
	Caption string `json:"caption"`
}

// CleanCaption validates a photo caption.
func (l Limits) CleanCaption(s string, index int) (string, error) {
	c := CleanText(s, false)
	if tooLong(c, l.CaptionMax) {
		return "", invalid("caption_too_long", index, "caption is longer than %d characters", l.CaptionMax)
	}
	return c, nil
}

// CleanWork validates and normalises work entries.
func (l Limits) CleanWork(in []WorkInput) ([]WorkInput, error) {
	if len(in) > l.MaxWork {
		return nil, invalid("too_many_work", -1, "at most %d past work entries", l.MaxWork)
	}
	out := make([]WorkInput, 0, len(in))
	for i, w := range in {
		c := WorkInput{
			Title:       CleanText(w.Title, false),
			Where:       CleanText(w.Where, false),
			When:        CleanText(w.When, false),
			Description: CleanText(w.Description, true),
		}
		if c.Title == "" && c.Where == "" && c.When == "" && c.Description == "" {
			continue // an empty row the form left behind
		}
		switch {
		case c.Title == "":
			return nil, invalid("invalid_work", i, "past work %d needs a title", i+1)
		case tooLong(c.Title, l.TitleMax):
			return nil, invalid("invalid_work", i, "past work %d: title is longer than %d characters", i+1, l.TitleMax)
		case tooLong(c.Where, l.WhereMax):
			return nil, invalid("invalid_work", i, "past work %d: where is longer than %d characters", i+1, l.WhereMax)
		case tooLong(c.When, l.WhenMax):
			return nil, invalid("invalid_work", i, "past work %d: when is longer than %d characters", i+1, l.WhenMax)
		case tooLong(c.Description, l.DescriptionMax):
			return nil, invalid("invalid_work", i, "past work %d: description is longer than %d characters", i+1, l.DescriptionMax)
		}
		out = append(out, c)
	}
	return out, nil
}

// CleanLinks validates and normalises links.
func (l Limits) CleanLinks(in []LinkInput) ([]LinkInput, error) {
	if len(in) > l.MaxLinks {
		return nil, invalid("too_many_links", -1, "at most %d links", l.MaxLinks)
	}
	out := make([]LinkInput, 0, len(in))
	seen := map[string]bool{}
	for i, k := range in {
		raw := strings.TrimSpace(k.URL)
		label := CleanText(k.Label, false)
		if raw == "" && label == "" {
			continue
		}
		u, err := NormalizeLink(raw, l.URLMax)
		if err != nil {
			return nil, invalid("invalid_link", i, "link %d: %s", i+1, err.Error())
		}
		if tooLong(label, l.LabelMax) {
			return nil, invalid("invalid_link", i, "link %d: label is longer than %d characters", i+1, l.LabelMax)
		}
		if seen[u] {
			continue
		}
		seen[u] = true
		out = append(out, LinkInput{URL: u, Label: label})
	}
	return out, nil
}

// NormalizeLink accepts only absolute http(s) URLs with a public-looking
// host and no credentials, and returns the normalised form. A bare
// "example.com/x" gets https:// prepended (people type links that way).
func NormalizeLink(raw string, max int) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("add a web address")
	}
	if tooLong(raw, max) {
		return "", fmt.Errorf("web address is longer than %d characters", max)
	}
	for _, r := range raw {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", errors.New("web address cannot contain spaces")
		}
	}
	if !strings.Contains(raw, "://") && !looksLikeScheme(raw) {
		raw = "https://" + raw // "example.com/x", "example.com:8080/x"
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("not a valid web address")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("only http and https links are allowed")
	}
	if u.User != nil {
		return "", errors.New("links cannot contain a user name or password")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", errors.New("not a valid web address")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
			return "", errors.New("links must point to a public website")
		}
	} else if host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") ||
		!hasLetter(host[strings.LastIndex(host, ".")+1:]) {
		// The last check refuses odd IP spellings such as 0x7f.1 or 127.1.
		return "", errors.New("links must point to a public website")
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}

// looksLikeScheme reports whether raw starts with "name:" that is a URL
// scheme (javascript:, mailto:, data:) rather than "host:port".
func looksLikeScheme(raw string) bool {
	i := strings.IndexByte(raw, ':')
	if i <= 0 {
		return false
	}
	for k, r := range raw[:i] {
		isLetter := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
		isSchemeChar := (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.'
		if !isLetter && (k == 0 || !isSchemeChar) {
			return false
		}
	}
	rest := raw[i+1:]
	return rest == "" || rest[0] < '0' || rest[0] > '9'
}

func hasLetter(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) {
			return true
		}
	}
	return false
}
