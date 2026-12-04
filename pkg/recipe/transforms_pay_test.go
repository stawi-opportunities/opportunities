package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPayPeriod(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"Per Year", "year"},
		{"PA", "year"},
		{"per annum", "year"},
		{"Per Hour", "hour"},
		{"ph", "hour"},
		{"Per Day", "day"},
		{"Per Week", "week"},
		{"Monthly", "month"},
		{"Bi-weekly", ""},
		{"Fee Basis", ""},
		{"Without Compensation", ""},
		{"", ""},
		{"Holiday pay", ""},
	}
	for _, tc := range cases {
		got, err := payPeriod(tc.in)
		assert.Equal(t, tc.want, got, tc.in)
		assert.Equal(t, tc.want == "", err != nil, tc.in)
	}
}
