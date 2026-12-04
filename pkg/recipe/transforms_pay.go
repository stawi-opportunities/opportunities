package recipe

import (
	"fmt"
	"regexp"
	"strings"
)

// Pay-period transform (sector sources, 2026-12-04).
func init() {
	transformRegistry["pay_period"] = func(s string, _ transformCtx) (string, error) {
		return payPeriod(s)
	}
}

// payPeriodCodes are the rate codes structured feeds use (USAJOBS
// RateIntervalCode: PA per annum, PH per hour, PD per day, PW per week,
// PM per month).
var payPeriodCodes = map[string]string{
	"pa": "year", "ph": "hour", "pd": "day", "pw": "week", "pm": "month",
}

var payPeriodWords = []struct {
	re     *regexp.Regexp
	period string
}{
	{regexp.MustCompile(`\b(?:year|yearly|annum|annual|annually)\b`), "year"},
	{regexp.MustCompile(`\b(?:month|monthly)\b`), "month"},
	{regexp.MustCompile(`\b(?:hour|hourly)\b`), "hour"},
	{regexp.MustCompile(`\b(?:day|daily)\b`), "day"},
	{regexp.MustCompile(`\b(?:week|weekly)\b`), "week"},
}

// payPeriod reads the period a pay figure is quoted per ("Per Year",
// "PA", "hourly") as year, month, week, day or hour. Anything else
// (bi-weekly, fee basis, without compensation, no text) is an error, so
// the field is left out rather than mislabelled.
func payPeriod(s string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if p, ok := payPeriodCodes[v]; ok {
		return p, nil
	}
	if strings.Contains(v, "bi-week") || strings.Contains(v, "biweek") || strings.Contains(v, "fortnight") {
		return "", fmt.Errorf("pay_period: %q is not a supported period", s)
	}
	for _, w := range payPeriodWords {
		if w.re.MatchString(v) {
			return w.period, nil
		}
	}
	return "", fmt.Errorf("pay_period: no period in %q", s)
}
