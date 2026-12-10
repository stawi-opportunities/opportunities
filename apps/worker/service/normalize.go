package service

import (
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/normalize"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
)

type Normalized struct {
	VariantID, SourceID, HardKey, Kind, ApplyURL string
	NormalizedAt                                 time.Time
	Attributes                                   map[string]any
	// Remote is the listing's remote flag: the producer's, or the location
	// text's, unless the job is an on-site occupation
	// (opportunity.RemoteImplausible).
	Remote bool
	// RemoteDropped: a remote claim was not believed for an on-site job.
	RemoteDropped bool
	// PostedAt is the posting date, never later than the read
	// (normalize.ClampPostedAt); PostedAtClamped reports a future date was
	// replaced.
	PostedAt        *time.Time
	PostedAtClamped bool
	// Country is the anchor country as an ISO-3166 alpha-2 code, or empty
	// when the producer sent no real country ("AC", "XX").
	Country string
}

// Normalize performs deterministic cleanup without network or broker I/O.
func Normalize(in eventsv1.VariantIngestedV1) Normalized {
	attrs := make(map[string]any, len(in.Attributes)+6)
	for k, v := range in.Attributes {
		attrs[k] = v
	}
	trim := func(key string) string {
		s, _ := attrs[key].(string)
		s = strings.TrimSpace(s)
		attrs[key] = s
		return s
	}
	kind := in.Kind
	if kind == "" {
		kind = "job"
	}
	trim("location_text")
	attrs["language"] = strings.ToLower(trim("language"))
	attrs["employment_type"] = domain.NormalizeEmploymentType(trim("employment_type"))
	rt := strings.ToLower(trim("remote_type"))
	if rt == "" {
		loc, _ := attrs["location_text"].(string)
		switch {
		// "Remote" as remote work, not a remote place ("Remote areas, Turkana").
		case opportunity.ExplicitRemote(loc), strings.Contains(strings.ToLower(loc), "anywhere"), strings.Contains(strings.ToLower(loc), "worldwide"):
			rt = "remote"
		case strings.Contains(strings.ToLower(loc), "hybrid"):
			rt = "hybrid"
		}
	}
	remote := in.Remote || rt == "remote"
	geoRemote := strings.EqualFold(strings.TrimSpace(attrString(attrs, "geo_scope")), "remote")
	dropped := false
	if (remote || geoRemote) && opportunity.RemoteImplausible(kind, in.Title, attrs) {
		remote, dropped = false, true
		if rt == "remote" {
			rt = ""
		}
		if geoRemote {
			delete(attrs, "geo_scope")
		}
	}
	attrs["remote_type"] = rt
	trim("description")
	attrs["title"] = strings.TrimSpace(in.Title)
	attrs["issuing_entity"] = strings.TrimSpace(in.IssuingEntity)
	country := locale.CountryCode(strings.TrimSpace(in.AnchorCountry))
	if len(strings.TrimSpace(in.AnchorCountry)) != 2 {
		// Producers send alpha-2 codes; anything else is not a code this
		// merge reads (names are resolved at the crawler).
		country = ""
	}
	attrs["country"] = country
	attrs["currency"] = strings.ToUpper(strings.TrimSpace(in.Currency))
	attrs["amount_min"] = in.AmountMin
	attrs["amount_max"] = in.AmountMax
	postedAt, clamped := normalize.ClampPostedAt(attrTime(attrs, "posted_at"), in.ScrapedAt)
	if clamped {
		attrs["posted_at"] = postedAt.Format(time.RFC3339)
	}
	return Normalized{
		VariantID: in.VariantID, SourceID: in.SourceID, HardKey: in.HardKey, Kind: in.Kind,
		ApplyURL: strings.TrimSpace(in.ApplyURL), NormalizedAt: time.Now().UTC(), Attributes: attrs,
		Remote: remote, RemoteDropped: dropped, PostedAt: postedAt, PostedAtClamped: clamped, Country: country,
	}
}
