package market

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCountriesEastAfricaFirst(t *testing.T) {
	assert.Equal(t, []string{"KE", "UG", "TZ", "RW", "ET", "SS", "SO", "BI", "CD", "NG", "GH", "ZA"}, Countries())
	c := Countries()
	c[0] = "XX"
	assert.Equal(t, "KE", Countries()[0], "callers get a copy")
}

func TestContains(t *testing.T) {
	for _, cc := range []string{"KE", "ug", " TZ ", "RW", "ET", "SS", "SO", "BI", "CD", "NG", "GH", "ZA"} {
		assert.True(t, Contains(cc), cc)
	}
	for _, cc := range []string{"", "TD", "CG", "GB", "U2", "KEN"} {
		assert.False(t, Contains(cc), cc)
	}
	assert.True(t, IsEastAfrica("cd"))
	assert.False(t, IsEastAfrica("NG"))
}

func TestNamedInText(t *testing.T) {
	for _, s := range []string{"Home Based - East and Southern Africa", "Remote (Kenya nationals)", "Juba, South Sudan",
		"Remote - DR Congo", "Democratic Republic of the Congo", "DRC", "open to African nationals",
		"Kenyan nationals only", "Ugandan", "Tanzanian citizens", "Rwandans", "Ethiopian national",
		"South Sudanese nationals", "Somali speaker", "Somaliland", "Burundian", "Congolese nationals",
		"Nigerian", "Ghanaians", "South African citizens"} {
		assert.True(t, NamedInText(s), s)
	}
	for _, s := range []string{"Home Based - India", "Remote", "Republic of the Congo", "Brazzaville", "Kenyatta Avenue hdrc",
		"Sudanese nationals", "Somalian Street", "Kenyanised", "Ghanaianx"} {
		assert.False(t, NamedInText(s), s)
	}
}

func TestAfrica(t *testing.T) {
	assert.Len(t, AfricaCountries(), 58)
	for _, cc := range []string{"KE", "sc", " RE ", "EH", "EG", "ZA"} {
		assert.True(t, IsAfrica(cc), cc)
	}
	for _, cc := range []string{"", "US", "SA", "YE", "AE"} {
		assert.False(t, IsAfrica(cc), cc)
	}
	for _, cc := range Countries() {
		assert.True(t, IsAfrica(cc), "the launch market is African: %s", cc)
	}
}
