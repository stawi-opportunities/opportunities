package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Mabumbe appends "at <employer> <Month> <Year>" to its titles; the role
// alone is the title.
func TestStripTitleByline(t *testing.T) {
	for in, want := range map[string]string{
		"WASH Officer-Wajir at Save the Children International December 2026":     "WASH Officer-Wajir",
		"Housekeeper / Hotel Attendant at Global Hotels - Giwost December 2026":   "Housekeeper / Hotel Attendant",
		"Year 4 Class Teacher at Royal Resource Management Company November 2026": "Year 4 Class Teacher",
		"SafetySA Digital and Content Marketing Manager, Midrand December 2026":   "SafetySA Digital and Content Marketing Manager, Midrand",
		"Cook Assistant / Cook (L'Aventure du Sucre) at Terra December 2026":      "Cook Assistant / Cook (L'Aventure du Sucre)",
		"  Data   Analyst ": "Data Analyst",
		"Officer at Large":  "Officer at Large",
		"December 2026":     "December 2026",
		"Project Coordinator at Adventist Development and Relief Agency (ADRA) December 2026": "Project Coordinator",
	} {
		assert.Equal(t, want, stripTitleByline(in), in)
	}
}

func TestParseDateMDY(t *testing.T) {
	for in, want := range map[string]string{
		"12/06/26 12:00:00 PM":  "2026-12-06T12:00:00Z",
		"12/06/26:12:00:00 PM":  "2026-12-06T12:00:00Z",
		"12/12/26: 5:00:00 PM":  "2026-12-12T17:00:00Z",
		"11/16/26":              "2026-11-16T00:00:00Z",
		" 01/02/2026 ":          "2026-01-02T00:00:00Z",
		"01/02/2026 9:30:00 AM": "2026-01-02T09:30:00Z",
	} {
		got, err := parseDateMDY(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, bad := range []string{"", "16/11/26", "2026-12-01", "soon"} {
		_, err := parseDateMDY(bad)
		assert.Error(t, err, bad)
	}
}

func TestBase64Decode(t *testing.T) {
	got, err := base64Decode(" PHA+SGk8L3A+ ")
	require.NoError(t, err)
	assert.Equal(t, "<p>Hi</p>", got)
	_, err = base64Decode("not base64!")
	assert.Error(t, err)
}
