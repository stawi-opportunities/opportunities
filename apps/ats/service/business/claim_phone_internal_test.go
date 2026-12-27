package business

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The free-post keys of posts already made were hashed from these forms.
func TestClaimPhone_NeverChanges(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"+254712345678": "+254712345678", "+254 712-345-678": "+254712345678", "254712345678": "+254712345678",
		"0712345678": "+254712345678", "712345678": "+254712345678", "0512345678": "+254512345678",
		"6591234567": "+6591234567", "+6591234567": "+6591234567", "00491712345678": "+491712345678",
		"+49 (0)171 2345678": "+4901712345678", "+5215512345678": "+5215512345678", "4155552671": "+4155552671",
		"254712345": "+254712345", "+0712345678": "", "call me": "", "1234": "", "": "",
	} {
		got, ok := claimPhone(raw)
		require.Equal(t, want, got, raw)
		require.Equal(t, want != "", ok, raw)
	}
}
