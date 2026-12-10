package service

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

func TestNormalizePreservesKindAttributes(t *testing.T) {
	out := Normalize(eventsv1.VariantIngestedV1{Kind: "scholarship", Title: " MSc Climate ", ApplyURL: " https://example.test/apply ", AnchorCountry: "ke", Attributes: map[string]any{"field_of_study": "Climate", "language": " EN ", "location_text": "Worldwide"}})
	if out.Attributes["field_of_study"] != "Climate" || out.Attributes["language"] != "en" || out.Attributes["country"] != "KE" || out.Attributes["remote_type"] != "remote" {
		t.Fatalf("unexpected normalized attributes: %#v", out.Attributes)
	}
	if out.ApplyURL != "https://example.test/apply" {
		t.Fatalf("ApplyURL = %q", out.ApplyURL)
	}
}

// The worker's merge is the last stop before the catalog row: whatever a
// producer (or an old queued payload) sent, the row gets a posting date no
// later than the read, the employment type's stored key, no remote flag on
// an on-site occupation and only a real country code.
func TestNormalize_IngestQuality(t *testing.T) {
	scraped := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	base := func() eventsv1.VariantIngestedV1 {
		return eventsv1.VariantIngestedV1{
			VariantID: "v1", HardKey: "hk", Kind: "job", Title: "Housemaid - Saudi Arabia",
			ApplyURL: "https://neaims.go.ke/home/job-info?jobId=1", AnchorCountry: "SA", ScrapedAt: scraped,
			Attributes: map[string]any{"location_text": "Riyadh, Saudi Arabia"},
		}
	}

	t.Run("future posted_at becomes the read time", func(t *testing.T) {
		in := base()
		in.Attributes["posted_at"] = "2027-11-30T00:00:00Z"
		n := Normalize(in)
		require.True(t, n.PostedAtClamped)
		require.NotNil(t, n.PostedAt)
		require.True(t, scraped.Equal(*n.PostedAt))
		require.Equal(t, scraped.Format(time.RFC3339), n.Attributes["posted_at"])
	})

	t.Run("past posted_at is kept", func(t *testing.T) {
		in := base()
		in.Attributes["posted_at"] = "2026-12-01T00:00:00Z"
		n := Normalize(in)
		require.False(t, n.PostedAtClamped)
		require.Equal(t, "2026-12-01T00:00:00Z", n.PostedAt.Format(time.RFC3339))
		require.Equal(t, "2026-12-01T00:00:00Z", n.Attributes["posted_at"])
	})

	for _, spelling := range []string{"full time", "full_time", "full-time", "Full-Time", "FULL_TIME"} {
		t.Run("employment "+spelling, func(t *testing.T) {
			in := base()
			in.Attributes["employment_type"] = spelling
			require.Equal(t, "full_time", Normalize(in).Attributes["employment_type"])
		})
	}

	t.Run("on-site occupation flagged remote is not remote", func(t *testing.T) {
		in := base()
		in.Remote = true
		in.Attributes["remote_type"] = "remote"
		in.Attributes["geo_scope"] = "remote"
		n := Normalize(in)
		require.False(t, n.Remote)
		require.Equal(t, "", n.Attributes["remote_type"])
		require.NotContains(t, n.Attributes, "geo_scope")
	})

	t.Run("on-site occupation with a vague location is not remote", func(t *testing.T) {
		in := base()
		in.Attributes["location_text"] = "Anywhere in the Gulf"
		n := Normalize(in)
		require.False(t, n.Remote)
		require.Equal(t, "", n.Attributes["remote_type"])
	})

	t.Run("remote job stays remote", func(t *testing.T) {
		in := base()
		in.Title = "Customer Support Agent"
		in.Remote = true
		in.Attributes["remote_type"] = "remote"
		n := Normalize(in)
		require.True(t, n.Remote)
		require.False(t, n.RemoteDropped)
		require.Equal(t, "remote", n.Attributes["remote_type"])
	})

	t.Run("remote place in location text is not remote work", func(t *testing.T) {
		in := base()
		in.Title = "Field Officer"
		in.Attributes["location_text"] = "Remote areas, Turkana"
		n := Normalize(in)
		require.False(t, n.Remote)
		require.Equal(t, "", n.Attributes["remote_type"])
	})

	t.Run("remote by location text", func(t *testing.T) {
		in := base()
		in.Title = "Content Writer"
		in.Attributes["location_text"] = "Remote"
		require.True(t, Normalize(in).Remote)
	})

	for _, code := range []string{"AC", "XX", "ac", ""} {
		t.Run("invalid country "+code, func(t *testing.T) {
			in := base()
			in.AnchorCountry = code
			n := Normalize(in)
			require.Equal(t, "", n.Country)
			require.Equal(t, "", n.Attributes["country"])
		})
	}

	t.Run("valid country is kept upper case", func(t *testing.T) {
		in := base()
		in.AnchorCountry = "sa"
		require.Equal(t, "SA", Normalize(in).Country)
	})
}
