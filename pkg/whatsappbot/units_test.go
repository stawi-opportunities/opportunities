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
