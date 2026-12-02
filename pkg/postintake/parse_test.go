package postintake

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var day = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

func TestParse_Swahili(t *testing.T) {
	r := Parse("KAZI: mfanyakazi wa nyumbani\nMJI: Kisumu\nMSHAHARA: 12,000 kwa mwezi\nKUANZA: kesho\nMAWASILIANO: whatsapp\nMAELEZO: Kupika na kufua.\nWatoto wawili.", day)
	require.True(t, r.Complete(), r.Missing)
	assert.Equal(t, Draft{
		Occupation: "House help", Town: "Kisumu", Description: "Kupika na kufua.\nWatoto wawili.",
		PayMax: 12000, PayPeriod: "month", StartDate: "2026-12-03", ContactMethod: "whatsapp", Lang: "sw",
	}, r.Draft)
}

func TestParse_English(t *testing.T) {
	r := Parse("*JOB*: Salonist\r\nTown - Westlands, Nairobi\r\nPay = 800-1k per day\r\nStart: 5/1\r\nContact: call or whatsapp\r\nDetails: Braiding and weaves, Tuesday to Sunday.", day)
	require.True(t, r.Complete(), r.Missing)
	assert.Equal(t, "Hairdresser", r.Draft.Occupation)
	assert.Equal(t, "Westlands, Nairobi", r.Draft.Town)
	assert.Equal(t, int64(800), r.Draft.PayMin)
	assert.Equal(t, int64(1000), r.Draft.PayMax)
	assert.Equal(t, "day", r.Draft.PayPeriod)
	assert.Equal(t, "2027-01-05", r.Draft.StartDate, "5/1 in December is next January")
	assert.Equal(t, "both", r.Draft.ContactMethod)
	assert.Equal(t, "en", r.Draft.Lang)
}

func TestParse_Missing(t *testing.T) {
	r := Parse("Hello, I need a watchman in Thika", day)
	assert.False(t, r.Complete())
	assert.Equal(t, []string{FieldJob, FieldTown, FieldDetails}, r.Missing)

	r = Parse("JOB: Mason\nTOWN: Eldoret", day)
	assert.Equal(t, []string{FieldDetails}, r.Missing)
	assert.Equal(t, "Mason", r.Draft.Occupation)
	assert.Equal(t, "both", r.Draft.ContactMethod, "call and WhatsApp unless said")
}

func TestParse_UnknownOccupationKeptAsWritten(t *testing.T) {
	r := Parse("job: pool cleaner\ntown: Mombasa\ndetails: Clean two pools weekly.", day)
	assert.Equal(t, "Pool cleaner", r.Draft.Occupation)
}

func TestParse_BoundsLongMessages(t *testing.T) {
	r := Parse("DETAILS: "+strings.Repeat("a", 10000), day)
	assert.LessOrEqual(t, len(r.Draft.Description), maxMessage)
}

func TestPay(t *testing.T) {
	cases := []struct {
		in         string
		lo, hi     int64
		wantPeriod string
	}{
		{"12000", 0, 12000, ""},
		{"Ksh 12,000 monthly", 0, 12000, "month"},
		{"12k - 15k pm", 12000, 15000, "month"},
		{"500 kwa siku", 0, 500, "day"},
		{"200/hr", 0, 200, "hour"},
		{"3000 a week", 0, 3000, "week"},
		{"50,000 for the job", 0, 50000, "job"},
		{"negotiable", 0, 0, ""},
		{"12-15k per month", 12000, 15000, "month"},
		{"12000 hadi 15000 kwa mwezi", 12000, 15000, "month"},
		{"500 per day, 6 days a week", 0, 500, "day"},
		{"15000 for 2 children", 0, 15000, ""},
		{"800 from 8 pm", 0, 800, ""},
		{"15000 pm", 0, 15000, "month"},
		{"12,500.50 a month", 0, 12500, "month"},
		{"1.5k a day", 0, 1500, "day"},
		{"", 0, 0, ""},
	}
	for _, tc := range cases {
		lo, hi, p := pay(tc.in)
		assert.Equal(t, tc.lo, lo, tc.in)
		assert.Equal(t, tc.hi, hi, tc.in)
		assert.Equal(t, tc.wantPeriod, p, tc.in)
	}
}

func TestStartDate(t *testing.T) {
	cases := map[string]string{
		"":           "",
		"now":        "",
		"sasa hivi":  "",
		"tomorrow":   "2026-12-03",
		"10/12/2026": "2026-12-10",
		"10.12.26":   "2026-12-10",
		"2026-12-20": "2026-12-20",
		"2026-11-20": "",
		"31/02/2027": "",
		"1/11/2026":  "",
		"next week":  "",
	}
	for in, want := range cases {
		assert.Equal(t, want, startDate(in, day), in)
	}
}

func TestParse_DetailsKeepTheirLines(t *testing.T) {
	r := Parse("JOB: House help\nTOWN: Thika\nDETAILS: Cooking and cleaning.\nWork - Monday to Saturday\nMust be honest.\nJOB: Driver", day)
	assert.Equal(t, "House help", r.Draft.Occupation, "a later label does not overwrite the job")
	assert.Equal(t, "Cooking and cleaning.\nWork - Monday to Saturday\nMust be honest.\nJOB: Driver", r.Draft.Description,
		"a repeated label stays in the details, for the poster to see on the form")
}

func TestContactMethod_SwahiliOfIsNotWhatsApp(t *testing.T) {
	assert.Equal(t, "call", contactMethod("piga simu wakati wa mchana"))
	assert.Equal(t, "whatsapp", contactMethod("WhatsApp tu"))
}

// "kesho" is tomorrow in East Africa, even just after midnight there.
func TestStartDate_EastAfricanDay(t *testing.T) {
	lateUTC := time.Date(2026, 12, 2, 22, 30, 0, 0, time.UTC) // 01:30 on 3 Dec in Nairobi
	assert.Equal(t, "2026-12-04", startDate("kesho", lateUTC))
}
