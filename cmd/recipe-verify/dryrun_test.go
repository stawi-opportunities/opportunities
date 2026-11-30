package main

import (
	"testing"
	"time"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

func TestListEndpoint(t *testing.T) {
	cases := []struct {
		name, base, endpoint string
		tenants              []string
		want                 string
	}{
		{"empty endpoint is the base", "https://reliefweb.int/jobs?advanced-search=%28C131%29", "", nil,
			"https://reliefweb.int/jobs?advanced-search=%28C131%29"},
		{"relative endpoint", "https://www.careers24.com", "/jobs", nil, "https://www.careers24.com/jobs"},
		{"absolute sitemap", "https://www.myjobmag.co.ke", "https://www.myjobmag.co.ke/sitemap-sub-jobs.xml", nil,
			"https://www.myjobmag.co.ke/sitemap-sub-jobs.xml"},
		{"first tenant substituted", "https://boards-api.greenhouse.io",
			"https://boards-api.greenhouse.io/v1/boards/{tenant}/jobs?content=true", []string{"moniepoint", "branch"},
			"https://boards-api.greenhouse.io/v1/boards/moniepoint/jobs?content=true"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &recipe.Recipe{List: recipe.ListRule{Endpoint: tc.endpoint, Tenants: tc.tenants}}
			if got := listEndpoint(rec, tc.base); got != tc.want {
				t.Errorf("listEndpoint = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestToSampleReadsAttributes(t *testing.T) {
	deadline := time.Date(2026, 12, 10, 23, 59, 59, 0, time.UTC)
	v := &eventsv1.VariantIngestedV1{
		Kind: "job", Title: "Accountant", IssuingEntity: "Kibwezi Water", ApplyURL: "https://x/job/1",
		Attributes: map[string]any{
			"description": "Prepare accounts", "location_text": "Nairobi", "country": "KE",
			"deadline": deadline, "posted_at": "2026-11-28T14:34:23Z",
		},
	}
	got := toSample(v)
	if got.Country != "KE" || got.Location != "Nairobi" || got.Description != "Prepare accounts" {
		t.Fatalf("toSample = %+v", got)
	}
	if got.Deadline != "2026-12-10T23:59:59Z" || got.PostedAt != "2026-11-28T14:34:23Z" {
		t.Fatalf("dates = %q / %q", got.Deadline, got.PostedAt)
	}
}
