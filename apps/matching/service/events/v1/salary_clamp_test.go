package v1

import "testing"

func TestParseSalaryClamped(t *testing.T) {
	cases := map[string]int{
		"":                      0,
		"50000":                 50000,
		"40k":                   40000,
		"60,000":                60000,
		"-5":                    0,
		"abc":                   0,
		"1e30":                  maxSalary,
		"99999999999999999999k": maxSalary,
		"NaN":                   0,
		"Inf":                   0,
	}
	for in, want := range cases {
		if got := parseSalaryClamped(in); got != want {
			t.Errorf("parseSalaryClamped(%q) = %d, want %d", in, got, want)
		}
	}
}
