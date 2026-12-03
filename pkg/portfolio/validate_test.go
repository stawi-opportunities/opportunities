package portfolio_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/portfolio"
)

func TestNormalizeLink(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"https://example.com/my-work", "https://example.com/my-work", true},
		{"HTTP://Example.COM/Path", "http://example.com/Path", true},
		{"instagram.com/salon_amina", "https://instagram.com/salon_amina", true},
		{"javascript:alert(1)", "", false},
		{"JavaScript:alert(1)", "", false},
		{"data:text/html,<script>alert(1)</script>", "", false},
		{"ftp://example.com/file", "", false},
		{"https://user:pass@example.com", "", false},
		{"https://localhost:8080/x", "", false},
		{"http://127.0.0.1/admin", "", false},
		{"http://192.168.1.1/", "", false},
		{"https://intranet/x", "", false},
		{"https://exa mple.com", "", false},
		{"", "", false},
		{"example.com:8080/x", "https://example.com:8080/x", true},
		{"mailto:fundi@example.com", "", false},
		{"https://localhost./x", "", false},
		{"http://0x7f.1/", "", false},
		{"http://127.1/", "", false},
		{"https://" + strings.Repeat("a", 600) + ".com", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := portfolio.NormalizeLink(tc.in, 500)
			if !tc.ok {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCleanText_RemovesControlAndInvisibleCharacters(t *testing.T) {
	require.Equal(t, "Built a wall", portfolio.CleanText("  Built\t a \u200bwall\u202e ", false))
	require.Equal(t, "line one\nline two", portfolio.CleanText("line one  \n\n\n line two", true))
	require.Equal(t, "line one line two", portfolio.CleanText("line one\nline two", false))
	require.Equal(t, "👩\u200d🍳 cook", portfolio.CleanText("👩\u200d🍳 cook", false), "ZWJ emoji sequences survive")
	require.Equal(t, "<b>bold</b>", portfolio.CleanText("<b>bold</b>", false), "kept as plain text; UIs render text, not HTML")
}

func TestCleanWork(t *testing.T) {
	lim := portfolio.DefaultLimits
	out, err := lim.CleanWork([]portfolio.WorkInput{
		{Title: " Cook ", Where: "Hotel Kisumu", When: "2019–2022", Description: "Breakfast and lunch for 40 guests"},
		{}, // empty form row is dropped
	})
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Equal(t, "Cook", out[0].Title)

	_, err = lim.CleanWork([]portfolio.WorkInput{{Where: "Nakuru"}})
	ve, ok := portfolio.IsValidation(err)
	require.True(t, ok)
	require.Equal(t, "invalid_work", ve.Code)
	require.Equal(t, 0, ve.Index)

	_, err = lim.CleanWork([]portfolio.WorkInput{{Title: "x", Description: strings.Repeat("é", lim.DescriptionMax+1)}})
	require.Error(t, err)

	many := make([]portfolio.WorkInput, lim.MaxWork+1)
	_, err = lim.CleanWork(many)
	ve, _ = portfolio.IsValidation(err)
	require.Equal(t, "too_many_work", ve.Code)
}

func TestCleanLinks(t *testing.T) {
	lim := portfolio.DefaultLimits
	out, err := lim.CleanLinks([]portfolio.LinkInput{
		{URL: "facebook.com/mason.otieno", Label: "My Facebook page"},
		{URL: "https://facebook.com/mason.otieno"}, // duplicate dropped
		{},
	})
	require.NoError(t, err)
	require.Equal(t, []portfolio.LinkInput{{URL: "https://facebook.com/mason.otieno", Label: "My Facebook page"}}, out)

	_, err = lim.CleanLinks([]portfolio.LinkInput{{URL: "https://ok.example"}, {URL: "javascript:alert(1)"}})
	ve, ok := portfolio.IsValidation(err)
	require.True(t, ok)
	require.Equal(t, "invalid_link", ve.Code)
	require.Equal(t, 1, ve.Index)
}

const testKey = "test-portfolio-signing-key-0123456789"

func TestSigner(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	s, err := portfolio.NewSigner(testKey, "https://api.example.org/matching/", 15*time.Minute, clock)
	require.NoError(t, err)

	u := s.URL("photo1", portfolio.VariantThumb)
	require.True(t, strings.HasPrefix(u, "https://api.example.org/matching/portfolio/photos/photo1/thumb?"))
	exp, sig := queryOf(t, u)

	require.True(t, s.Verify("photo1", "thumb", exp, sig))
	require.False(t, s.Verify("photo2", "thumb", exp, sig), "signature is bound to the photo")
	require.False(t, s.Verify("photo1", "full", exp, sig), "signature is bound to the variant")
	require.False(t, s.Verify("photo1", "thumb", exp, strings.Repeat("0", 64)))
	require.False(t, s.Verify("photo1", "other", exp, sig))

	other, _ := portfolio.NewSigner(testKey+"-other", "https://x", 15*time.Minute, clock)
	require.False(t, other.Verify("photo1", "thumb", exp, sig), "another key cannot verify")

	now = now.Add(17 * time.Minute)
	require.False(t, s.Verify("photo1", "thumb", exp, sig), "expired URL is refused")

	_, err = portfolio.NewSigner(" ", "https://x", 0, nil)
	require.Error(t, err)
	_, err = portfolio.NewSigner("short-secret", "https://x", 0, nil)
	require.Error(t, err, "a dedicated key of at least 32 bytes is required")
}
