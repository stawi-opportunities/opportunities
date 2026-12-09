package v1

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

type savedFixes struct {
	candidateID string
	version     int
	fixes       []candidatestore.CVFix
	model       string
}

type fakeFixesStore struct {
	saved []savedFixes
	err   error
}

func (f *fakeFixesStore) Save(_ context.Context, candidateID string, cvVersion int, fixes []candidatestore.CVFix, modelVersion string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	f.saved = append(f.saved, savedFixes{candidateID, cvVersion, fixes, modelVersion})
	return true, nil
}

func improvedPayload(t *testing.T, p eventsv1.CVImprovedV1) *json.RawMessage {
	t.Helper()
	b, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.TopicCVImproved, p))
	require.NoError(t, err)
	raw := json.RawMessage(b)
	return &raw
}

func TestCVFixesStore_SavesTheImprovedFixes(t *testing.T) {
	store := &fakeFixesStore{}
	h := NewCVFixesStoreHandler(store)
	require.Equal(t, eventsv1.TopicCVImproved, h.Name())

	payload := improvedPayload(t, eventsv1.CVImprovedV1{
		CandidateID: "p-1", CVVersion: 3, ModelVersion: "m-1",
		Fixes: []eventsv1.CVFix{{
			FixID: "add-keywords", Title: "Add missing keywords: triage", ImpactLevel: "medium", Category: "keywords",
			Why: "Employers search for these words.", Rewrite: "Triage nurse.", Suggestions: []string{"triage"},
		}},
	})
	require.NoError(t, h.Validate(context.Background(), payload))
	require.NoError(t, h.Execute(context.Background(), payload))

	require.Equal(t, []savedFixes{{
		candidateID: "p-1", version: 3, model: "m-1",
		fixes: []candidatestore.CVFix{{
			ID: "add-keywords", Title: "Add missing keywords: triage", Impact: "medium", Category: "keywords",
			Why: "Employers search for these words.", Rewrite: "Triage nurse.", Suggestions: []string{"triage"},
		}},
	}}, store.saved)
}

func TestCVFixesStore_Failures(t *testing.T) {
	cases := []struct {
		name    string
		store   *fakeFixesStore
		payload any
		// ack: the event is consumed (nil error) and nothing more happens.
		ack bool
	}{
		{name: "store outage is retried", store: &fakeFixesStore{err: errors.New("db down")}, payload: eventsv1.CVImprovedV1{CandidateID: "p-1", CVVersion: 1}},
		{name: "missing candidate is dropped", store: &fakeFixesStore{}, payload: eventsv1.CVImprovedV1{CVVersion: 1}, ack: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := NewCVFixesStoreHandler(tc.store)
			err := h.Execute(context.Background(), improvedPayload(t, tc.payload.(eventsv1.CVImprovedV1)))
			if tc.ack {
				require.NoError(t, err)
				require.Empty(t, tc.store.saved)
			} else {
				require.Error(t, err)
			}
		})
	}

	store := &fakeFixesStore{}
	bad := json.RawMessage(`{not json`)
	require.NoError(t, NewCVFixesStoreHandler(store).Execute(context.Background(), &bad), "a malformed event is acked, not redelivered forever")
	require.Empty(t, store.saved)
	empty := json.RawMessage(nil)
	require.Error(t, NewCVFixesStoreHandler(&fakeFixesStore{}).Validate(context.Background(), &empty))
}
