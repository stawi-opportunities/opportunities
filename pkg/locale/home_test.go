package locale

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCountryName_EveryCountryHasOne(t *testing.T) {
	for _, cc := range ValidCountryCodes() {
		assert.NotEmpty(t, CountryName(cc), cc)
	}
	assert.Equal(t, "Brazil", CountryName("br"))
	assert.Equal(t, "the United States", CountryName("US"))
	assert.Empty(t, CountryName("XX"))
	assert.Empty(t, CountryName("T1"))
}
