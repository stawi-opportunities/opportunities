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
		"Remote - DR Congo", "Democratic Republic of the Congo", "DRC", "open to African nationals"} {
		assert.True(t, NamedInText(s), s)
	}
	for _, s := range []string{"Home Based - India", "Remote", "Republic of the Congo", "Brazzaville", "Kenyatta Avenue hdrc"} {
		assert.False(t, NamedInText(s), s)
	}
}
