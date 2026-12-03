package whatsappbot

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/postintake"
)

func TestAlerts_NextSendTime(t *testing.T) {
	a := &Alerts{}
	nbo := a.loc()
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, nbo) }
	cases := []struct {
		name string
		in   time.Time
		want time.Time
	}{
		{"daytime goes now", at(3, 12, 0), at(3, 12, 0)},
		{"just before quiet", at(3, 20, 59), at(3, 20, 59)},
		{"evening waits for the morning", at(3, 21, 0), at(4, 7, 0)},
		{"after midnight waits for the morning", at(4, 2, 30), at(4, 7, 0)},
		{"quiet ends at 7", at(4, 7, 0), at(4, 7, 0)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.True(t, a.NextSendTime(tc.in).Equal(tc.want), "got %s", a.NextSendTime(tc.in))
		})
	}
	day := &Alerts{QuietStart: 1, QuietEnd: 5, Location: nbo}
	require.True(t, day.NextSendTime(at(3, 2, 0)).Equal(at(3, 5, 0)), "a same-day window")
}

func TestSearchAPI_ErrorsAndPaging(t *testing.T) {
	status := http.StatusOK
	body := `{"results":[{"slug":"s","title":"Cook","company":"C","location_text":"Nairobi"}],"has_more":true,"cursor_next":"k2"}`
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer hs.Close()
	api := SearchAPI{BaseURL: hs.URL + "/", HTTP: hs.Client()}
	page, err := api.Search(context.Background(), "cook", "", "", 5)
	require.NoError(t, err)
	require.Equal(t, SearchPage{Jobs: []Job{{Title: "Cook", Company: "C", Place: "Nairobi", Slug: "s"}}, Next: "k2"}, page)

	body = `{"results":[],"has_more":false,"cursor_next":"ignored"}`
	page, err = api.Search(context.Background(), "cook", "", "", 5)
	require.NoError(t, err)
	require.Empty(t, page.Next, "no cursor without more")

	status, body = http.StatusBadGateway, `{"error":"x"}`
	_, err = api.Search(context.Background(), "cook", "", "", 5)
	require.ErrorContains(t, err, "status 502")

	status, body = http.StatusOK, `not json`
	_, err = api.Search(context.Background(), "cook", "", "", 5)
	require.ErrorContains(t, err, "decode")
}

func TestLabelledText_ParsesComplete(t *testing.T) {
	for _, lang := range []string{LangEN, LangSW} {
		d := PostDraft{Job: "Watchman", Town: "Eldoret", Pay: "9,000 a month", Start: "now", Details: "Night shift guarding a home.\nSix nights a week."}
		r := postintake.Parse(LabelledText(lang, d), time.Now())
		require.True(t, r.Complete(), lang)
		require.Equal(t, "Eldoret", r.Draft.Town, lang)
		require.Equal(t, lang, r.Draft.Lang, "the intake replies in the language used")
		require.Contains(t, r.Draft.Description, "Six nights", lang)
	}
}
