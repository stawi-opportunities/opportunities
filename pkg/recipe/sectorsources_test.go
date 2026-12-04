package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// An offset-paged API (Amazon Jobs: offset=0,100,200) pages with
// page_param, first_page 0 and step 100; without a step the page index
// itself is sent, as before.
func TestPageValueStep(t *testing.T) {
	assert.Equal(t, "3", pageValue(Pagination{Mode: "page_param"}, 3))
	assert.Equal(t, "3", pageValue(Pagination{Mode: "page_param", Step: 1}, 3))
	assert.Equal(t, "0", pageValue(Pagination{Mode: "page_param", Step: 100}, 0))
	assert.Equal(t, "200", pageValue(Pagination{Mode: "page_param", Step: 100}, 2))

	e := NewExecutor(&Recipe{List: ListRule{
		Mode: "api", Endpoint: "/en/search.json?normalized_country_code[]=KEN&normalized_country_code[]=ZAF",
		Params:     map[string]string{"result_limit": "100"},
		Pagination: Pagination{Mode: "page_param", Param: "offset", Step: 100},
	}}, nil)
	u, err := e.apiURL(domain.Source{BaseURL: "https://www.amazon.jobs"}, 2, "")
	require.NoError(t, err)
	assert.Equal(t, "https://www.amazon.jobs/en/search.json?normalized_country_code%5B%5D=KEN&normalized_country_code%5B%5D=ZAF&offset=200&result_limit=100", u,
		"the endpoint's repeated keys are kept")
}

func TestStepValidation(t *testing.T) {
	base := func(p Pagination) *Recipe {
		return &Recipe{
			Version: 1, Acquisition: "api", Kind: KindRule{Mode: "fixed", Fixed: "job"},
			List: ListRule{Mode: "api", Endpoint: "/x", Pagination: p},
			Detail: DetailRule{
				RecordSource:  "record",
				Title:         FieldExtractor{From: []string{"record"}, JSONPath: "$.t"},
				Description:   FieldExtractor{From: []string{"record"}, JSONPath: "$.d"},
				IssuingEntity: FieldExtractor{From: []string{"const"}, Const: "X"},
				ApplyURL:      FieldExtractor{From: []string{"record"}, JSONPath: "$.u"},
			},
		}
	}
	require.NoError(t, base(Pagination{Mode: "page_param", Param: "offset", Step: 100}).Validate())
	require.Error(t, base(Pagination{Mode: "page_param", Param: "offset", Step: -1}).Validate())
	require.Error(t, base(Pagination{Mode: "cursor", Param: "c", Step: 100}).Validate())
	require.Error(t, base(Pagination{Mode: "none", Step: 100}).Validate())
}

// A json_ld field with join reads a union path's values as one (Aviation
// Job Search splits its address over locality, region and country, any of
// them null); without join a union resolves as before.
func TestJSONLDJoin(t *testing.T) {
	const page = `<html><head><script type="application/ld+json">{"@type":"BreadcrumbList"}</script>
<script type="application/ld+json">{"@type":"JobPosting","title":"SPUR agent","jobLocation":{"@type":"Place","address":{"addressLocality":"Heathrow Airport","addressRegion":null,"addressCountry":"England"}}}</script></head><body></body></html>`
	pc, err := NewPageContext("https://example.test/jobs/1", page, nil)
	require.NoError(t, err)
	fx := FieldExtractor{From: []string{"json_ld"}, JSONPath: `$.jobLocation.address["addressLocality","addressRegion","addressCountry"]`, Join: ", "}
	v, err := Evaluate(fx, pc)
	require.NoError(t, err)
	assert.Equal(t, "Heathrow Airport, England", v)

	fx.Transform = TransformList{"infer_country"}
	v, err = Evaluate(fx, pc)
	require.NoError(t, err)
	assert.Equal(t, "GB", v)
}
