package matching

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Widening kinds the empty shortlist can offer.
const (
	WidenRemote     = "remote"      // an on-site-only seeker also sees remote roles open to them
	WidenOnsite     = "onsite"      // a remote-only seeker also sees on-site roles at home
	WidenNearby     = "nearby"      // on-site roles in neighbouring countries too
	WidenLevelBelow = "level_below" // roles one level below theirs
	WidenLevelAbove = "level_above" // roles one level above theirs
)

// Widening is one way to see more roles, offered only when it would surface
// matches at or above the show floor that the current preferences hide.
type Widening struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	// Count is how many more matches it would show (at or above the floor).
	Count int `json:"count"`
	// Countries are the countries a WidenNearby adds.
	Countries []string `json:"countries,omitempty"`
}

// neighbours are the countries a seeker in the key country commonly works in
// on-site without a move abroad (East African Community, West African
// neighbours, SACU / SADC).
var neighbours = map[string][]string{
	"KE": {"UG", "TZ", "RW"},
	"UG": {"KE", "RW", "TZ"},
	"TZ": {"KE", "UG", "RW"},
	"RW": {"UG", "KE", "TZ"},
	"NG": {"GH"},
	"GH": {"NG", "CI"},
	"ZA": {"BW", "NA", "LS", "SZ"},
	"ZM": {"ZW", "MW"},
	"ZW": {"ZA", "ZM", "BW"},
}

// WidenInput is what SuggestWidenings ranks with.
type WidenInput struct {
	Seeker    *SeekerProfile
	Embedding []float32
	Kinds     []string
	Since     time.Time
}

// SuggestWidenings ranks the seeker's semantic neighbourhood once under each
// applicable widening and returns those that would add matches at or above
// the show floor, most matches first. Nothing is written.
func SuggestWidenings(ctx context.Context, in WidenInput, knn reverseSearcher, titles TitleSimilarity, cal FitCalibration) ([]Widening, error) {
	p := in.Seeker
	if !p.Known() || len(in.Embedding) == 0 {
		return nil, nil
	}
	hits, err := knn.ReverseKNN(ctx, ReverseKNNParams{
		CandidateEmbedding: in.Embedding, Kinds: in.Kinds, Since: in.Since,
		Limit: SeekerRecall, MaxDistance: DefaultSemanticMaxDistance,
	})
	if err != nil {
		return nil, fmt.Errorf("matching: widen knn: %w", err)
	}
	shown := func(sp *SeekerProfile) map[string]bool {
		ids := map[string]bool{}
		for _, s := range rankForSeeker(ctx, sp, hits, titles, cal) {
			if s.fit.Score >= cal.ShowFloor {
				ids[s.hit.OpportunityID] = true
			}
		}
		return ids
	}
	base := shown(p)
	home := CountryName(p.HomeCountry)
	var out []Widening
	try := func(w Widening, v *SeekerProfile) {
		n := 0
		for id := range shown(v) {
			if !base[id] {
				n++
			}
		}
		if n > 0 {
			w.Count = n
			out = append(out, w)
		}
	}
	if p.OnsiteOnly {
		v := *p
		v.OnsiteOnly = false
		label := "Also show remote roles"
		if home != "" {
			label += " open to " + home
		}
		try(Widening{Kind: WidenRemote, Label: label}, &v)
	}
	if p.RemoteOnly && p.HomeCountry != "" {
		v := *p
		v.RemoteOnly = false
		try(Widening{Kind: WidenOnsite, Label: "Also show on-site roles in " + home}, &v)
	}
	if add := newNeighbours(p); len(add) > 0 && !p.RemoteOnly {
		v := *p
		v.AcceptCountries = append(append([]string{}, p.AcceptCountries...), add...)
		names := make([]string, 0, len(add))
		for _, cc := range add {
			if n := CountryName(cc); n != "" {
				names = append(names, n)
			}
		}
		try(Widening{Kind: WidenNearby, Label: "Include roles in " + joinAnd(names), Countries: add}, &v)
	}
	if p.Band > BandIntern && p.AcceptBelow == 0 {
		v := *p
		v.AcceptBelow = 1
		try(Widening{Kind: WidenLevelBelow, Label: "Include roles one level below yours"}, &v)
	}
	if p.Band != BandUnknown && p.Band < BandExec && p.AcceptAbove == 0 {
		v := *p
		v.AcceptAbove = 1
		try(Widening{Kind: WidenLevelAbove, Label: "Include roles one level above yours"}, &v)
	}
	for i := 1; i < len(out); i++ { // most added matches first (stable)
		for j := i; j > 0 && out[j].Count > out[j-1].Count; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out, nil
}

// NearbyCountries are the neighbours WidenNearby would add for the seeker.
func NearbyCountries(p *SeekerProfile) []string { return newNeighbours(p) }

func newNeighbours(p *SeekerProfile) []string {
	var add []string
	for _, cc := range neighbours[p.HomeCountry] {
		if CountryName(cc) == "" {
			continue
		}
		have := false
		for _, a := range p.AcceptCountries {
			if a == cc {
				have = true
			}
		}
		if !have {
			add = append(add, cc)
		}
	}
	return add
}

func joinAnd(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
