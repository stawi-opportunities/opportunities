package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmployerKey(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Safaricom PLC", "safaricom"},
		{"  SAFARICOM  plc. ", "safaricom"},
		{"Safaricom", "safaricom"},
		{"The Coca-Cola Company", "coca cola company"},
		{"The Co", "co"},
		{"Acme Ltd.", "acme"},
		{"Acme Limited Ltd", "acme"},
		{"Acme, Inc.", "acme"},
		{"Smith & Sons LLC", "smith and sons"},
		{"Smith &amp; Sons L.L.C", "smith and sons l l c"},
		{"Müller GmbH", "müller"},
		{"Société Générale", "société générale"},
		{"Nestlé S.A.", "nestlé s a"},
		{"Ålands Bank Ltd", "Ålands bank"},
		{"Safaricom\u00a0PLC", "safaricom"},
		{"Acme – Kenya", "acme kenya"},
		{"Ltd", "ltd"},
		{"the", "the"},
		{"", ""},
		{" - ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, EmployerKey(tc.in))
		})
	}
}

func TestPlaceholderEmployer(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"Confidential", true},
		{"CONFIDENTIAL Employer Ltd", true},
		{"Our Client", true},
		{"Undisclosed", true},
		{"Confidential - Banking Sector", true},
		{"Hiring Company", true},
		{"Recruitment Agency", true},
		{"", true},
		{"Safaricom PLC", false},
		{"Client Solutions Ltd", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, PlaceholderEmployer(EmployerKey(tc.name)))
		})
	}
}

// The one-character rule belongs to the cross-source dedupe key only: the
// "more from this company" block still groups "X Corp" (key "x").
func TestPlaceholderEmployer_KeepsSingleCharacterKeys(t *testing.T) {
	require.False(t, PlaceholderEmployer(EmployerKey("X Corp")))
	require.False(t, PlaceholderEmployer(EmployerKey("C++")))
}
