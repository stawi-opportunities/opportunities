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
	// CountCapped: Count is a floor ("3+"), capped for the free tier.
	CountCapped bool `json:"count_capped,omitempty"`
}

// neighbours are the countries a seeker in the key country commonly works in
// on-site without a move abroad: next door, with free movement or a common
// labour market (East African Community, ECOWAS, SACU, the EU and EEA, the
// UK and Ireland, Australia and New Zealand, Mercosur).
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
	"GB": {"IE"}, "IE": {"GB"},
	"DE": {"AT", "NL", "LU"}, "AT": {"DE"}, "CH": {"DE", "AT", "FR"},
	"FR": {"BE", "LU"}, "BE": {"NL", "LU", "FR"}, "NL": {"BE", "DE"}, "LU": {"BE", "FR", "DE"},
	"ES": {"PT"}, "PT": {"ES"}, "IT": {"SI", "AT"}, "SI": {"AT", "IT", "HR"}, "HR": {"SI"},
	"DK": {"SE"}, "SE": {"DK", "NO", "FI"}, "NO": {"SE"}, "FI": {"SE", "EE"}, "EE": {"FI", "LV"},
	"LV": {"EE", "LT"}, "LT": {"LV", "PL"}, "PL": {"DE", "CZ"}, "CZ": {"SK", "DE"}, "SK": {"CZ", "AT"},
	"HU": {"AT", "SK"}, "RO": {"HU"}, "BG": {"RO"},
	"AU": {"NZ"}, "NZ": {"AU"},
	"AR": {"UY"}, "UY": {"AR"}, "PY": {"AR"},
}

// WidenInput is what SuggestWidenings ranks with.
type WidenInput struct {
	Seeker    *SeekerProfile
	Embedding []float32
	Kinds     []string
	Since     time.Time
	// Countries / HardCountries / Recall / MaxDistance mirror the MatchInvoke
	// retrieval (zero values: package defaults).
	Countries     []string
	HardCountries bool
	Recall        int
	MaxDistance   float64
	// Floor is the score a match must reach to be shown (0: cal.ShowFloor).
	Floor float64
}

// SuggestWidenings ranks the seeker's semantic neighbourhood once under each
// applicable widening and returns those that would add matches at or above
// the show floor, most matches first. Nothing is written.
func SuggestWidenings(ctx context.Context, in WidenInput, knn reverseSearcher, titles TitleSimilarity, cal FitCalibration) ([]Widening, error) {
	p := in.Seeker
	if !p.Known() || len(in.Embedding) == 0 {
		return nil, nil
	}
	maxDist := in.MaxDistance
	switch {
	case maxDist == 0:
		maxDist = DefaultSemanticMaxDistance
	case maxDist < 0:
		maxDist = 0
	}
	hits, err := knn.ReverseKNN(ctx, ReverseKNNParams{
		CandidateEmbedding: in.Embedding, Kinds: in.Kinds, Countries: in.Countries, HardCountries: in.HardCountries,
		Since: in.Since, Limit: max(in.Recall, SeekerRecall), MaxDistance: maxDist,
	})
	if err != nil {
		return nil, fmt.Errorf("matching: widen knn: %w", err)
	}
	floor := max(in.Floor, cal.ShowFloor)
	// Every variant has the same seeker titles: score each listing title once.
	if titles != nil {
		titles = &memoTitles{inner: titles}
	}
	shown := func(sp *SeekerProfile) map[string]bool {
		ids := map[string]bool{}
		for _, s := range rankForSeeker(ctx, sp, hits, titles, cal) {
			if s.fit.Score >= floor {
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

// memoTitles caches title scores across the variants of one seeker (the
// seeker titles do not change between them).
type memoTitles struct {
	inner TitleSimilarity
	seen  map[string]TitleMatch
}

func (m *memoTitles) TitleSimilarity(ctx context.Context, seekerTitles, jobTitles []string) ([]float64, error) {
	best, err := m.BestTitles(ctx, seekerTitles, jobTitles)
	if err != nil || best == nil {
		return nil, err
	}
	out := make([]float64, len(best))
	for i, b := range best {
		out[i] = b.Sim
	}
	return out, nil
}

func (m *memoTitles) BestTitles(ctx context.Context, seekerTitles, jobTitles []string) ([]TitleMatch, error) {
	if m.seen == nil {
		m.seen = map[string]TitleMatch{}
	}
	var missing []string
	for _, t := range jobTitles {
		if _, ok := m.seen[t]; !ok {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		got, err := titleMatches(ctx, m.inner, seekerTitles, missing)
		if err != nil {
			return nil, err
		}
		if got == nil {
			return nil, nil
		}
		for i, t := range missing {
			m.seen[t] = got[i]
		}
	}
	out := make([]TitleMatch, len(jobTitles))
	for i, t := range jobTitles {
		out[i] = m.seen[t]
	}
	return out, nil
}
