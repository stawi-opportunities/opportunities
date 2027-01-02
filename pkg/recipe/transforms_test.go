package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyTransforms(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		names   []string
		base    string
		want    string
		wantErr bool
	}{
		{name: "trim", in: "  hi  ", names: []string{"trim"}, want: "hi"},
		{name: "lower", in: "HeLLo", names: []string{"lower"}, want: "hello"},
		{name: "collapse_ws", in: "a   b\n\tc", names: []string{"collapse_ws"}, want: "a b c"},
		{name: "parse_date java", in: "Wed Nov 04 02:00:00 UTC 2026", names: []string{"parse_date"}, want: "2026-11-04T02:00:00Z"},
		{name: "parse_date recruitee", in: "2026-11-27 18:00:40 UTC", names: []string{"parse_date"}, want: "2026-11-27T18:00:40Z"},
		{name: "parse_date colon-less offset", in: "2026-12-03T03:00:00+0300", names: []string{"parse_date"}, want: "2026-12-03T00:00:00Z"},
		{name: "country_code bare", in: "ZA", names: []string{"country_code"}, want: "ZA"},
		{name: "country_code trailing code", in: "National, ZA", names: []string{"country_code"}, want: "ZA"},
		{name: "country_code code before a postcode", in: "SOKOTO (SKT), NG, 34269", names: []string{"country_code"}, want: "NG"},
		{name: "country_code name", in: "Kenya", names: []string{"country_code"}, want: "KE"},
		{name: "country_code city", in: "Nairobi", names: []string{"country_code"}, want: "KE"},
		{name: "country_code unknown errors", in: "Ibese Plant", names: []string{"country_code"}, wantErr: true},
		{name: "african_country", in: "National Project Coordinator - NOA Zambia (DC)", names: []string{"african_country"}, want: "ZM"},
		{name: "african_country none errors", in: "Geneva", names: []string{"african_country"}, wantErr: true},
		{name: "title_place", in: "Consultant in Kigali | Careers at Rwanda", names: []string{"title_place"}, want: "Kigali"},
		{name: "title_place last in", in: "Head of Learning in Health in Dar es Salaam | Careers at Tanzania", names: []string{"title_place", "country_code"}, want: "TZ"},
		{name: "title_place code passes", in: "RW", names: []string{"title_place", "country_code"}, want: "RW"},
		{name: "title_place no place errors", in: "Manager, HR | Careers at Jhpiego", names: []string{"title_place"}, wantErr: true},
		{name: "html_to_text", in: "<p>Hi <b>there</b></p>", names: []string{"html_to_text"}, want: "Hi there"},
		{name: "chain trim+lower", in: "  YO ", names: []string{"trim", "lower"}, want: "yo"},
		{name: "absolute_url relative", in: "/jobs/1", names: []string{"absolute_url"}, base: "https://x.io/list", want: "https://x.io/jobs/1"},
		{name: "absolute_url already-absolute", in: "https://y.io/a", names: []string{"absolute_url"}, base: "https://x.io/list", want: "https://y.io/a"},
		{name: "parse_money", in: "USD 1,250.50", names: []string{"parse_money"}, want: "1250.50"},
		{name: "parse_date iso", in: "2026-06-09T10:00:00Z", names: []string{"parse_date"}, want: "2026-06-09T10:00:00Z"},
		{name: "parse_date ymd", in: "2026-06-09", names: []string{"parse_date"}, want: "2026-06-09T00:00:00Z"},
		{name: "unknown transform errors", in: "x", names: []string{"nope"}, wantErr: true},
		{name: "parse_date slash is day-first", in: "01/02/2026", names: []string{"parse_date"}, want: "2026-02-01T00:00:00Z"},
		{name: "parse_date dash is day-first", in: "08-07-2025", names: []string{"parse_date"}, want: "2025-07-08T00:00:00Z"},
		{name: "parse_date iso minutes", in: "2026-12-13T00:00", names: []string{"parse_date"}, want: "2026-12-13T00:00:00Z"},
		{name: "strip_index_suffix", in: "Gender Officer [2]", names: []string{"strip_index_suffix"}, want: "Gender Officer"},
		{name: "strip_index_suffix glued", in: "Driver[12]", names: []string{"strip_index_suffix"}, want: "Driver"},
		{name: "strip_index_suffix keeps a mid-title bracket", in: "Officer [Grade 2] II", names: []string{"strip_index_suffix"}, want: "Officer [Grade 2] II"},
		{name: "parse_date unparseable errors", in: "not a date", names: []string{"parse_date"}, wantErr: true},
		{name: "parse_aspnet_date open", in: "/Date(1796677200000+0300)/", names: []string{"parse_aspnet_date"}, want: "2026-12-07T21:00:00Z"},
		{name: "parse_aspnet_date close", in: "/Date(1799441999000+0300)/", names: []string{"parse_aspnet_date"}, want: "2027-01-08T20:59:59Z"},
		{name: "parse_aspnet_date no offset", in: "/Date(0)/", names: []string{"parse_aspnet_date"}, want: "1970-01-01T00:00:00Z"},
		{name: "parse_aspnet_date unparseable errors", in: "2027-01-08", names: []string{"parse_aspnet_date"}, wantErr: true},
		{name: "infer_country city and country", in: "Lagos, Nigeria", names: []string{"infer_country"}, want: "NG"},
		{name: "infer_country remote in a country", in: "Remote, Kenya", names: []string{"infer_country"}, want: "KE"},
		{name: "infer_country unknown place errors", in: "Remote", names: []string{"infer_country"}, wantErr: true},
		{name: "parse_money multi-dot errors", in: "1.2.3", names: []string{"parse_money"}, wantErr: true},
		{name: "parse_money stray minus errors", in: "5-3", names: []string{"parse_money"}, wantErr: true},
		{name: "absolute_url whitespace passes through", in: "   ", names: []string{"absolute_url"}, base: "https://x.io/list", want: "   "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := applyTransforms(tc.in, tc.names, transformCtx{BaseURL: tc.base})
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestTransformExists(t *testing.T) {
	assert.True(t, transformExists("trim"))
	assert.False(t, transformExists("frobnicate"))
}
