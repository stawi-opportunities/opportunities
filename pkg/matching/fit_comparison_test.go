package matching_test

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// recordFit writes the results of the checked-out code as the "before" side:
// go test ./pkg/matching -run TestFitComparison -record-fit
var recordFit = flag.Bool("record-fit", false, "record the fit comparison's before results")

const fitBeforeFile = "testdata/fit_before.txt"

var comparedSeekers = []struct {
	id string
	p  matching.SeekerProfile
}{
	{"ke-cook", matching.SeekerProfile{Titles: []string{"Cook"}, HomeCountry: "KE", AcceptCountries: []string{"KE"}, Languages: []string{"en", "sw"}}},
	{"ke-front-office", matching.SeekerProfile{Titles: []string{"Front Office Officer", "Hotel Receptionist"}, CurrentTitles: []string{"Front Office Officer", "Hotel Receptionist"}, Industry: "Hospitality", HomeCountry: "KE", AcceptCountries: []string{"KE"}}},
	{"ke-support", matching.SeekerProfile{Titles: []string{"Customer Support Agent"}, HomeCountry: "KE", AcceptCountries: []string{"KE", "UG", "TZ"}, Languages: []string{"en"}}},
	{"ug-driver", matching.SeekerProfile{Titles: []string{"Truck Driver"}, HomeCountry: "UG", AcceptCountries: []string{"UG"}}},
	{"tz-teacher", matching.SeekerProfile{Titles: []string{"Teacher"}, HomeCountry: "TZ", AcceptCountries: []string{"TZ"}, Languages: []string{"sw"}}},
	{"ng-developer", matching.SeekerProfile{Titles: []string{"Software Engineer"}, HomeCountry: "NG", AcceptCountries: []string{"NG"}, RemoteOnly: true}},
	{"gh-accountant", matching.SeekerProfile{Titles: []string{"Accountant"}, HomeCountry: "GH", AcceptCountries: []string{"GH"}}},
	{"za-nurse", matching.SeekerProfile{Titles: []string{"Registered Nurse"}, HomeCountry: "ZA", AcceptCountries: []string{"ZA"}, Relocate: true}},
	{"cm-teacher", matching.SeekerProfile{Titles: []string{"Teacher"}, HomeCountry: "CM", AcceptCountries: []string{"CM"}, Languages: []string{"en"}}},
	{"eg-support", matching.SeekerProfile{Titles: []string{"Customer Support Agent"}, HomeCountry: "EG", AcceptCountries: []string{"EG"}, Languages: []string{"en", "ar"}}},
	{"ae-driver", matching.SeekerProfile{Titles: []string{"Driver"}, HomeCountry: "AE", AcceptCountries: []string{"AE"}, Languages: []string{"en", "hi"}}},
	{"sa-cook", matching.SeekerProfile{Titles: []string{"Cook"}, HomeCountry: "SA", AcceptCountries: []string{"SA"}}},
	{"in-developer", matching.SeekerProfile{Titles: []string{"Software Engineer"}, HomeCountry: "IN", AcceptCountries: []string{"IN"}, Languages: []string{"en"}}},
	{"gb-support", matching.SeekerProfile{Titles: []string{"Customer Support Agent"}, HomeCountry: "GB", AcceptCountries: []string{"GB"}}},
	{"de-nurse", matching.SeekerProfile{Titles: []string{"Registered Nurse"}, HomeCountry: "DE", AcceptCountries: []string{"DE"}, Languages: []string{"en", "de"}}},
	{"us-warehouse", matching.SeekerProfile{Titles: []string{"Warehouse Worker"}, HomeCountry: "US", AcceptCountries: []string{"US"}}},
	{"no-home", matching.SeekerProfile{Titles: []string{"Cook"}}},
}

var comparedJobs = []struct {
	id string
	j  matching.JobFacts
}{
	{"cook-nairobi", matching.JobFacts{Title: "Cook", LocationText: "Nairobi, Kenya", Country: "KE"}},
	{"cook-nairobi-swahili", matching.JobFacts{Title: "Cook", LocationText: "Nairobi, Kenya", Language: "sw"}},
	{"cook-riyadh-arabic", matching.JobFacts{Title: "Cook", LocationText: "Riyadh, Saudi Arabia", Language: "ar"}},
	{"cook-riyadh", matching.JobFacts{Title: "Cook", LocationText: "Riyadh, Saudi Arabia"}},
	{"cook-jamaica-ny", matching.JobFacts{Title: "Cook", LocationText: "Jamaica, NY", Country: "US"}},
	{"front-office-terse", matching.JobFacts{Title: "Front Office Officer", LocationText: "Nairobi, Kenya", Employer: "Mwanzo Traders",
		Description: "Front office officer wanted. Good salary. Call today. Two years experience required. Filing, invoices, switchboard, visitors register, petty cash, courier records, stationery orders, boardroom bookings. Nairobi CBD office. Immediate start. Computer packages mandatory."}},
	{"front-office-bank", matching.JobFacts{Title: "Front Office Officer", LocationText: "Nairobi, Kenya", Employer: "Equity Bank"}},
	{"front-office-hotel", matching.JobFacts{Title: "Front Office Officer", LocationText: "Mombasa, Kenya", Employer: "Nyali Beach Hotel"}},
	{"hotel-receptionist", matching.JobFacts{Title: "Hotel Receptionist", LocationText: "Kisumu, Kenya"}},
	{"driver-kampala", matching.JobFacts{Title: "Truck Driver", LocationText: "Kampala, Uganda"}},
	{"driver-dubai", matching.JobFacts{Title: "Driver", LocationText: "Dubai, UAE"}},
	{"driver-dubai-arabic", matching.JobFacts{Title: "Driver", LocationText: "Dubai, UAE", Language: "ar"}},
	{"teacher-douala-french", matching.JobFacts{Title: "Teacher", LocationText: "Douala, Cameroon", Language: "fr"}},
	{"teacher-dar", matching.JobFacts{Title: "Teacher", LocationText: "Dar es Salaam, Tanzania"}},
	{"support-arabic-title", matching.JobFacts{Title: "Arabic-Speaking Customer Support Agent", LocationText: "Dubai, UAE"}},
	{"support-arabic-title-remote", matching.JobFacts{Title: "Arabic Customer Support Agent", Remote: true}},
	{"support-swahili-title", matching.JobFacts{Title: "Swahili Customer Support Agent", LocationText: "Nairobi, Kenya"}},
	{"support-remote-europe", matching.JobFacts{Title: "Customer Support Agent", Remote: true, LocationText: "Europe"}},
	{"support-remote-emea", matching.JobFacts{Title: "Customer Support Agent", Remote: true, LocationText: "EMEA"}},
	{"support-remote-africa", matching.JobFacts{Title: "Customer Support Agent", Remote: true, LocationText: "Africa"}},
	{"support-east-africa", matching.JobFacts{Title: "Customer Support Agent", LocationText: "East Africa"}},
	{"support-london-hindi", matching.JobFacts{Title: "Customer Support Agent", LocationText: "London, UK", Language: "hi"}},
	{"engineer-remote-world", matching.JobFacts{Title: "Software Engineer", Remote: true, LocationText: "Worldwide"}},
	{"engineer-remote-apac", matching.JobFacts{Title: "Software Engineer", Remote: true, LocationText: "APAC"}},
	{"engineer-remote-us", matching.JobFacts{Title: "Software Engineer", Remote: true, LocationText: "US Only"}},
	{"engineer-pune-hindi", matching.JobFacts{Title: "Software Engineer", LocationText: "Pune, India", Language: "hi"}},
	{"engineer-pune-in", matching.JobFacts{Title: "Software Engineer", LocationText: "Pune, IN"}},
	{"accountant-accra", matching.JobFacts{Title: "Accountant", LocationText: "Accra, Ghana"}},
	{"accountant-lebanon-pa", matching.JobFacts{Title: "Accountant", LocationText: "Lebanon, PA", Country: "US"}},
	{"nurse-cape-town", matching.JobFacts{Title: "Registered Nurse", LocationText: "Cape Town, South Africa"}},
	{"nurse-berlin-german", matching.JobFacts{Title: "Registered Nurse", LocationText: "Berlin, Germany", Language: "de"}},
	{"nurse-berlin", matching.JobFacts{Title: "Registered Nurse", LocationText: "Berlin, Germany"}},
	{"warehouse-austin", matching.JobFacts{Title: "Warehouse Worker", LocationText: "Austin, TX"}},
	{"warehouse-cuba-mo", matching.JobFacts{Title: "Warehouse Worker", LocationText: "Cuba, MO"}},
	{"warehouse-ontario", matching.JobFacts{Title: "Warehouse Worker", LocationText: "London, Ontario, CA"}},
}

// widerOnPurpose are the pairs that match now and did not before.
var widerOnPurpose = map[string]string{
	"us-warehouse warehouse-cuba-mo": "Cuba, Missouri is in the seeker's own country",
}

// The worldwide rules must not let more through for the seekers the product
// already had: over a fixed set of seekers and listings, nothing blocked
// before (testdata/fit_before.txt, recorded on the code before them) passes
// now, and nothing scores higher.
func TestFitComparison_NotLooserThanBefore(t *testing.T) {
	now := map[string]matching.FitResult{}
	var order []string
	for _, s := range comparedSeekers {
		for _, j := range comparedJobs {
			p, key := s.p, s.id+" "+j.id
			now[key] = matching.Fit(&p, matching.FitInput{Job: j.j, Semantic: 0.75, Title: 0.85, HasTitle: true}, matching.DefaultFitCalibration())
			order = append(order, key)
		}
	}
	if *recordFit {
		var b strings.Builder
		for _, key := range order {
			fmt.Fprintf(&b, "%s %s %.4f\n", key, outcome(now[key]), now[key].Score)
		}
		require.NoError(t, os.WriteFile(fitBeforeFile, []byte(b.String()), 0o600))
		return
	}
	f, err := os.Open(fitBeforeFile)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	compared := 0
	for sc := bufio.NewScanner(f); sc.Scan(); compared++ {
		parts := strings.Fields(sc.Text())
		require.Len(t, parts, 4)
		key := parts[0] + " " + parts[1]
		before, err := strconv.ParseFloat(parts[3], 64)
		require.NoError(t, err)
		got, ok := now[key]
		require.True(t, ok, key)
		if why := widerOnPurpose[key]; why != "" {
			require.False(t, got.Blocked, "%s no longer differs: %s", key, why)
			continue
		}
		if outcome(got) != parts[2] {
			t.Logf("%s: %s before, %s now", key, parts[2], outcome(got))
		}
		if parts[2] != "fits" {
			require.True(t, got.Blocked, "%s: blocked by %s before, passes now", key, parts[2])
		}
		require.LessOrEqual(t, got.Score, before+0.0001, key)
	}
	require.Equal(t, len(order), compared)
}

func outcome(r matching.FitResult) string {
	if r.Blocked {
		return r.Reason
	}
	return "fits"
}
