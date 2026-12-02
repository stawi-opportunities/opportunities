package v1_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

type fakeFeedback struct {
	put      []matching.FeedbackInput
	deleted  [][2]string
	getIDs   []string
	getCand  string
	putErr   error
	delErr   error
	getErr   error
	avoid    []string
	changed  bool
	existing map[string]matching.Feedback
	// delResult, when set, is what Delete reports.
	delResult *matching.FeedbackResult
}

func (f *fakeFeedback) Put(_ context.Context, in matching.FeedbackInput) (matching.FeedbackResult, error) {
	if f.putErr != nil {
		return matching.FeedbackResult{}, f.putErr
	}
	f.put = append(f.put, in)
	return matching.FeedbackResult{
		Feedback:       &matching.Feedback{OpportunityID: in.OpportunityID, Vote: in.Vote, Reason: in.Reason, ReasonText: in.ReasonText, UpdatedAt: time.Unix(0, 0).UTC()},
		AvoidCountries: f.avoid, AvoidChanged: f.changed,
	}, nil
}

func (f *fakeFeedback) Delete(_ context.Context, c, o string) (matching.FeedbackResult, error) {
	if f.delErr != nil {
		return matching.FeedbackResult{}, f.delErr
	}
	f.deleted = append(f.deleted, [2]string{c, o})
	if f.delResult != nil {
		return *f.delResult, nil
	}
	return matching.FeedbackResult{}, nil
}

func (f *fakeFeedback) Get(_ context.Context, c string, ids []string) (map[string]matching.Feedback, error) {
	f.getCand, f.getIDs = c, ids
	if f.getErr != nil {
		return nil, f.getErr
	}
	out := map[string]matching.Feedback{}
	for _, id := range ids {
		if fb, ok := f.existing[id]; ok {
			out[id] = fb
		}
	}
	return out, nil
}

func feedbackMux(store v1.MatchFeedbackStore) http.Handler {
	h := httpmw.NewCandidateAuth(nil)(v1.MatchFeedbackHandler(v1.MatchFeedbackDeps{Store: store}))
	mux := http.NewServeMux()
	mux.Handle("GET /me/match-feedback", h)
	mux.Handle("PUT /me/match-feedback/{opportunity_id}", h)
	mux.Handle("DELETE /me/match-feedback/{opportunity_id}", h)
	return mux
}

func serveFeedback(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	req.Header.Set("X-Candidate-ID", "cand_x")
	h.ServeHTTP(rec, req)
	return rec
}

func TestMatchFeedback_PutRecordsTheVoteForTheSignedInSeeker(t *testing.T) {
	t.Parallel()
	f := &fakeFeedback{avoid: []string{"DE"}, changed: true}
	rec := serveFeedback(feedbackMux(f), http.MethodPut, "/me/match-feedback/opp_1",
		`{"vote":"not_for_me","reason":"wrong_location","source":"shortlist"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, []matching.FeedbackInput{{CandidateID: "cand_x", OpportunityID: "opp_1", Vote: "not_for_me",
		Reason: "wrong_location", Source: "shortlist"}}, f.put)
	var resp struct {
		Feedback       matching.Feedback `json:"feedback"`
		AvoidCountries []string          `json:"avoid_countries"`
		AvoidChanged   bool              `json:"avoid_changed"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "not_for_me", resp.Feedback.Vote)
	require.Equal(t, []string{"DE"}, resp.AvoidCountries)
	require.True(t, resp.AvoidChanged)
}

func TestMatchFeedback_PutRejectsBadInput(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body string
		code int
	}{
		"not json":       {`nope`, http.StatusBadRequest},
		"bad vote":       {`{"vote":"meh"}`, http.StatusBadRequest},
		"bad reason":     {`{"vote":"not_for_me","reason":"ugly"}`, http.StatusBadRequest},
		"good + reason":  {`{"vote":"good","reason":"pay"}`, http.StatusBadRequest},
		"missing vote":   {`{}`, http.StatusBadRequest},
		"valid but long": {`{"vote":"not_for_me","reason":"other","reason_text":"` + string(bytes.Repeat([]byte("x"), 300)) + `"}`, http.StatusOK},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &fakeFeedback{}
			rec := serveFeedback(feedbackMux(f), http.MethodPut, "/me/match-feedback/opp_1", tc.body)
			require.Equal(t, tc.code, rec.Code, rec.Body.String())
			if tc.code != http.StatusOK {
				require.Empty(t, f.put, "nothing is stored for a bad request")
			} else {
				require.Len(t, []rune(f.put[0].ReasonText), matching.FeedbackReasonTextMax)
			}
		})
	}
}

func TestMatchFeedback_StoreErrors(t *testing.T) {
	t.Parallel()
	rec := serveFeedback(feedbackMux(&fakeFeedback{putErr: matching.ErrListingNotFound}), http.MethodPut,
		"/me/match-feedback/opp_1", `{"vote":"good"}`)
	require.Equal(t, http.StatusNotFound, rec.Code)
	rec = serveFeedback(feedbackMux(&fakeFeedback{putErr: errors.New("db down")}), http.MethodPut,
		"/me/match-feedback/opp_1", `{"vote":"good"}`)
	require.Equal(t, http.StatusBadGateway, rec.Code)
	rec = serveFeedback(feedbackMux(&fakeFeedback{delErr: errors.New("db down")}), http.MethodDelete, "/me/match-feedback/opp_1", "")
	require.Equal(t, http.StatusBadGateway, rec.Code)
	rec = serveFeedback(feedbackMux(&fakeFeedback{getErr: errors.New("db down")}), http.MethodGet, "/me/match-feedback?ids=a", "")
	require.Equal(t, http.StatusBadGateway, rec.Code)
	rec = serveFeedback(feedbackMux(nil), http.MethodGet, "/me/match-feedback?ids=a", "")
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestMatchFeedback_DeleteUndoes(t *testing.T) {
	t.Parallel()
	f := &fakeFeedback{}
	rec := serveFeedback(feedbackMux(f), http.MethodDelete, "/me/match-feedback/opp_9", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, [][2]string{{"cand_x", "opp_9"}}, f.deleted)
}

func TestMatchFeedback_GetReadsOnlyTheAskedListings(t *testing.T) {
	t.Parallel()
	f := &fakeFeedback{existing: map[string]matching.Feedback{"a": {OpportunityID: "a", Vote: "good"}}}
	rec := serveFeedback(feedbackMux(f), http.MethodGet, "/me/match-feedback?ids=a,b,%20a,&ids=c", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "cand_x", f.getCand)
	require.Equal(t, []string{"a", "b", "c"}, f.getIDs)
	var resp struct {
		Items map[string]matching.Feedback `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	require.Equal(t, "good", resp.Items["a"].Vote)
	require.Len(t, resp.Items, 1)

	var ids []string
	for i := 0; i <= matching.MaxFeedbackLookup; i++ {
		ids = append(ids, fmt.Sprintf("id%d", i))
	}
	rec = serveFeedback(feedbackMux(f), http.MethodGet, "/me/match-feedback?ids="+strings.Join(ids, ","), "")
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// With no ids the answer is an empty map: the UI uses it to learn the
	// endpoint exists.
	rec = serveFeedback(feedbackMux(&fakeFeedback{}), http.MethodGet, "/me/match-feedback", "")
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"items":{}}`, rec.Body.String())
}

func TestMatchFeedback_RequiresAuth(t *testing.T) {
	t.Parallel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/me/match-feedback/opp_1", bytes.NewBufferString(`{"vote":"good"}`))
	feedbackMux(&fakeFeedback{}).ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnauthorized, rec.Code)
}

// The seeker is told only about countries matching will avoid: one they
// state (home or acceptable) is never reported, nor counted as a change.
func TestMatchFeedback_AvoidListLeavesOutStatedCountries(t *testing.T) {
	t.Parallel()
	seekers := func(context.Context, string) (*matching.SeekerProfile, error) {
		return &matching.SeekerProfile{HomeCountry: "KE", AcceptCountries: []string{"KE", "UG"}}, nil
	}
	serve := func(avoid []string) map[string]any {
		f := &fakeFeedback{avoid: avoid, changed: true}
		h := httpmw.NewCandidateAuth(nil)(v1.MatchFeedbackHandler(v1.MatchFeedbackDeps{Store: f, Seekers: seekers}))
		mux := http.NewServeMux()
		mux.Handle("PUT /me/match-feedback/{opportunity_id}", h)
		rec := serveFeedback(mux, http.MethodPut, "/me/match-feedback/o1", `{"vote":"not_for_me","reason":"wrong_location"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out
	}
	out := serve([]string{"KE"})
	require.Equal(t, []any{}, out["avoid_countries"])
	require.Equal(t, false, out["avoid_changed"])
	out = serve([]string{"KE", "DE"})
	require.Equal(t, []any{"DE"}, out["avoid_countries"])
	require.Equal(t, true, out["avoid_changed"])
}

// A change to the location nudge matches the seeker again; a vote that
// leaves it as it was does not.
func TestMatchFeedback_RematchOnlyWhenTheNudgeChanges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		changed bool
		method  string
		want    int
	}{
		{"put, nudge changed", true, http.MethodPut, 1},
		{"put, nudge unchanged", false, http.MethodPut, 0},
		{"undo, nudge changed", true, http.MethodDelete, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls []string
			f := &fakeFeedback{avoid: []string{"DE"}, changed: tc.changed}
			if tc.method == http.MethodDelete {
				f.delResult = &matching.FeedbackResult{AvoidBefore: []string{"DE"}, AvoidCountries: []string{}, AvoidChanged: tc.changed}
			}
			h := httpmw.NewCandidateAuth(nil)(v1.MatchFeedbackHandler(v1.MatchFeedbackDeps{Store: f,
				Rematch: func(_ context.Context, id string) { calls = append(calls, id) }}))
			mux := http.NewServeMux()
			mux.Handle("PUT /me/match-feedback/{opportunity_id}", h)
			mux.Handle("DELETE /me/match-feedback/{opportunity_id}", h)
			rec := serveFeedback(mux, tc.method, "/me/match-feedback/o1", `{"vote":"not_for_me","reason":"wrong_location"}`)
			require.Equal(t, http.StatusOK, rec.Code)
			require.Len(t, calls, tc.want)
			if tc.want > 0 {
				require.Equal(t, "cand_x", calls[0])
			}
		})
	}
}
