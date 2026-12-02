package repository

import (
	"encoding/json"
	"fmt"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// encodeSourceColumns prepares a column map for a gorm Updates on sources.
//
// gorm applies the model's json serializer only when it writes a struct, not
// a map, and Frame's pool runs pgx in simple protocol, which cannot encode a
// Go map or struct parameter (no type OID). So the jsonb columns are sent as
// JSON text. A plain []string is turned into a Postgres array: gorm would
// otherwise expand it into a tuple. The input map is not modified.
func encodeSourceColumns(fields map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(fields))
	for col, v := range fields {
		enc, err := encodeSourceColumn(col, v)
		if err != nil {
			return nil, fmt.Errorf("sources.%s: %w", col, err)
		}
		out[col] = enc
	}
	return out, nil
}

func encodeSourceColumn(col string, v any) (any, error) {
	switch col {
	case "kinds":
		if kinds, ok := v.([]string); ok {
			return pq.StringArray(kinds), nil
		}
	case "required_attributes_by_kind":
		if m, ok := v.(map[string][]string); ok {
			if m == nil {
				return "{}", nil
			}
			return jsonText(m)
		}
	case "discovery_evidence":
		// Only http(s) URLs are stored (domain.SafeHTTPURL): the admin UI
		// renders the evidence's URLs as links.
		switch e := v.(type) {
		case *domain.DiscoveryEvidence:
			if e == nil {
				return nil, nil
			}
			cp := *e
			cp.SampleURLs = append([]string(nil), e.SampleURLs...)
			cp.Sanitize()
			return jsonText(cp)
		case domain.DiscoveryEvidence:
			e.SampleURLs = append([]string(nil), e.SampleURLs...)
			e.Sanitize()
			return jsonText(e)
		}
	case "verification_report":
		switch r := v.(type) {
		case *domain.VerificationReport:
			if r == nil {
				return nil, nil
			}
			return jsonText(r)
		case domain.VerificationReport:
			return jsonText(r)
		}
	}
	return v, nil
}

func jsonText(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
