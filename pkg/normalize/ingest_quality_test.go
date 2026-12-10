package normalize

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func ptrTime(t time.Time) *time.Time { return &t }

// A listing cannot be posted after it was read: a future posting date (one
// live listing said 2027-11-30 and sorted first) becomes the time it was
// read.
func TestClampPostedAt(t *testing.T) {
	scraped := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	tests := []struct {
		name        string
		posted      *time.Time
		want        *time.Time
		wantClamped bool
	}{
		{"absent", nil, nil, false},
		{"past", ptrTime(scraped.AddDate(0, 0, -3)), ptrTime(scraped.AddDate(0, 0, -3)), false},
		{"at scrape time", ptrTime(scraped), ptrTime(scraped), false},
		{"a year ahead", ptrTime(time.Date(2027, 11, 30, 0, 0, 0, 0, time.UTC)), ptrTime(scraped), true},
		{"a minute ahead", ptrTime(scraped.Add(time.Minute)), ptrTime(scraped), true},
		{"other zone, ahead", ptrTime(time.Date(2026, 12, 10, 13, 0, 0, 0, time.FixedZone("EAT", 3*3600))), ptrTime(scraped), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, clamped := ClampPostedAt(tc.posted, scraped)
			require.Equal(t, tc.wantClamped, clamped)
			if tc.want == nil {
				require.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			require.True(t, tc.want.Equal(*got), "got %s, want %s", got, tc.want)
		})
	}
}

// A zero read time (an old payload) falls back to the current time, so a
// future date is still clamped.
func TestClampPostedAt_ZeroReadTimeUsesNow(t *testing.T) {
	future := time.Now().Add(365 * 24 * time.Hour)
	got, clamped := ClampPostedAt(&future, time.Time{})
	require.True(t, clamped)
	require.False(t, got.After(time.Now()))
}

func TestExternalToVariant_IngestQuality(t *testing.T) {
	scraped := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	base := func() domain.ExternalOpportunity {
		return domain.ExternalOpportunity{
			Kind: "job", Title: "Housemaid - Saudi Arabia", IssuingEntity: "Agency",
			ApplyURL: "https://neaims.go.ke/home/job-info?jobId=1", LocationText: "Riyadh, Saudi Arabia",
			AnchorLocation: &domain.Location{Country: "SA"},
		}
	}

	t.Run("future posted date reaches the merge unclamped", func(t *testing.T) {
		ext := base()
		future := time.Date(2027, 11, 30, 0, 0, 0, 0, time.UTC)
		ext.PostedAt = ptrTime(future)
		v := ExternalToVariant(ext, "src", "KE", "api", "en", scraped)
		require.NotNil(t, v.PostedAt)
		require.True(t, future.Equal(*v.PostedAt), "the worker clamps and records that it did")
	})

	t.Run("employment type spelling is the stored key", func(t *testing.T) {
		ext := base()
		ext.Attributes = map[string]any{"employment_type": "Full-Time"}
		require.Equal(t, "full_time", ExternalToVariant(ext, "src", "KE", "api", "en", scraped).EmploymentType)
	})

	t.Run("on-site occupation flagged remote is not remote", func(t *testing.T) {
		ext := base()
		ext.Remote = true
		require.Empty(t, ExternalToVariant(ext, "src", "KE", "api", "en", scraped).RemoteType)
		ext = base()
		ext.Attributes = map[string]any{"remote_type": "Remote"}
		require.Empty(t, ExternalToVariant(ext, "src", "KE", "api", "en", scraped).RemoteType)
	})

	t.Run("remote job stays remote", func(t *testing.T) {
		ext := base()
		ext.Title = "Customer Support Agent"
		ext.Remote = true
		require.Equal(t, "remote", ExternalToVariant(ext, "src", "KE", "api", "en", scraped).RemoteType)
	})

	t.Run("reserved country code is not stored", func(t *testing.T) {
		ext := base()
		ext.LocationText = ""
		ext.AnchorLocation = &domain.Location{Country: "AC"}
		v := ExternalToVariant(ext, "src", "", "api", "en", scraped)
		require.Empty(t, v.Country)
	})
}
