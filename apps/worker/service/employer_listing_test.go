package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type clearedEmbed struct {
	jobID    string
	revision int64
}

type fakeEmployerStore struct {
	result  jobqueue.EmployerListingResult
	err     error
	pending []jobqueue.PendingEmployerEmbed
	cleared []clearedEmbed
}

func (f *fakeEmployerStore) ApplyEmployerListing(context.Context, eventsv1.EmployerListingV1) (jobqueue.EmployerListingResult, error) {
	return f.result, f.err
}

func (f *fakeEmployerStore) ClearEmployerEmbedPending(_ context.Context, jobID string, revision int64) error {
	f.cleared = append(f.cleared, clearedEmbed{jobID, revision})
	return nil
}

func (f *fakeEmployerStore) ClaimPendingEmployerEmbeds(_ context.Context, limit int) ([]jobqueue.PendingEmployerEmbed, error) {
	return f.pending[:min(limit, len(f.pending))], f.err
}

type fakeEmbedPublisher struct {
	jobs []eventsv1.OpportunityEmbedV1
	err  error
}

func (f *fakeEmbedPublisher) PublishEmbed(_ context.Context, job eventsv1.OpportunityEmbedV1) error {
	if f.err != nil {
		return f.err
	}
	f.jobs = append(f.jobs, job)
	return nil
}

func listingPayload(t *testing.T, l eventsv1.EmployerListingV1) []byte {
	t.Helper()
	b, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectEmployerListing, l))
	require.NoError(t, err)
	return b
}

func TestEmployerListingHandler_EmbedsOnlyVisibleListings(t *testing.T) {
	post := &eventsv1.PostListingV1{Country: "KE", PayMax: 15000}
	cases := []struct {
		name        string
		listed      bool
		post        *eventsv1.PostListingV1
		result      jobqueue.EmployerListingResult
		publishErr  error
		wantEmbeds  int
		wantCleared int
	}{
		{name: "visible hire job", listed: true, result: jobqueue.EmployerListingResult{Applied: true, Visible: true}, wantEmbeds: 1, wantCleared: 1},
		{name: "visible post carries its country", listed: true, post: post, result: jobqueue.EmployerListingResult{Applied: true, Visible: true}, wantEmbeds: 1, wantCleared: 1},
		{name: "held or moderator-hidden listing", listed: true, post: post, result: jobqueue.EmployerListingResult{Applied: true}},
		{name: "skipped revision", listed: true, result: jobqueue.EmployerListingResult{}},
		{name: "unlisted", listed: false, result: jobqueue.EmployerListingResult{Applied: true}},
		{name: "publish failure stays pending", listed: true, result: jobqueue.EmployerListingResult{Applied: true, Visible: true}, publishErr: errors.New("queue down")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &fakeEmployerStore{result: tc.result}
			pub := &fakeEmbedPublisher{err: tc.publishErr}
			l := eventsv1.EmployerListingV1{JobID: "j1", Revision: 3, Listed: tc.listed, Title: "Cook", Post: tc.post}

			err := NewEmployerListingHandler(store, pub).Handle(context.Background(), nil, listingPayload(t, l))

			require.NoError(t, err)
			require.Len(t, pub.jobs, tc.wantEmbeds)
			require.Len(t, store.cleared, tc.wantCleared)
			if tc.wantCleared > 0 {
				require.Equal(t, clearedEmbed{"j1", 3}, store.cleared[0])
			}
			if tc.wantEmbeds > 0 && tc.post != nil {
				require.Equal(t, "KE", pub.jobs[0].Country)
				require.NotNil(t, pub.jobs[0].AmountMax)
			}
		})
	}
}

func TestEmployerListingHandler_ErrorHandling(t *testing.T) {
	t.Run("invalid message is acknowledged", func(t *testing.T) {
		store := &fakeEmployerStore{err: jobqueue.ErrInvalidEmployerListing}
		require.NoError(t, NewEmployerListingHandler(store, nil).Handle(context.Background(), nil,
			listingPayload(t, eventsv1.EmployerListingV1{JobID: "x"})))
	})
	t.Run("store failure is redelivered", func(t *testing.T) {
		store := &fakeEmployerStore{err: errors.New("db down")}
		require.Error(t, NewEmployerListingHandler(store, nil).Handle(context.Background(), nil,
			listingPayload(t, eventsv1.EmployerListingV1{JobID: "x", Listed: true})))
	})
	t.Run("no embed publisher still applies", func(t *testing.T) {
		store := &fakeEmployerStore{result: jobqueue.EmployerListingResult{Applied: true, Visible: true}}
		require.NoError(t, NewEmployerListingHandler(store, nil).Handle(context.Background(), nil,
			listingPayload(t, eventsv1.EmployerListingV1{JobID: "x", Listed: true})))
		require.Empty(t, store.cleared)
	})
}

func TestEmployerEmbedSweep_Step(t *testing.T) {
	pending := []jobqueue.PendingEmployerEmbed{
		{Revision: 1, Embed: eventsv1.OpportunityEmbedV1{OpportunityID: "a"}},
		{Revision: 4, Embed: eventsv1.OpportunityEmbedV1{OpportunityID: "b"}},
		{Revision: 2, Embed: eventsv1.OpportunityEmbedV1{OpportunityID: "c"}},
	}
	t.Run("publishes and clears each pending listing", func(t *testing.T) {
		store := &fakeEmployerStore{pending: pending}
		pub := &fakeEmbedPublisher{}
		n, err := NewEmployerEmbedSweep(store, pub, 2, 0).Step(context.Background())
		require.NoError(t, err)
		require.Equal(t, 2, n, "batch bounds the tick")
		require.Equal(t, []clearedEmbed{{"a", 1}, {"b", 4}}, store.cleared)
		require.Len(t, pub.jobs, 2)
	})
	t.Run("a publish failure leaves the listings pending", func(t *testing.T) {
		store := &fakeEmployerStore{pending: pending}
		n, err := NewEmployerEmbedSweep(store, &fakeEmbedPublisher{err: errors.New("down")}, 50, 0).Step(context.Background())
		require.Error(t, err)
		require.Zero(t, n)
		require.Empty(t, store.cleared)
	})
	t.Run("a read failure aborts the tick", func(t *testing.T) {
		store := &fakeEmployerStore{err: errors.New("db down")}
		_, err := NewEmployerEmbedSweep(store, &fakeEmbedPublisher{}, 50, 0).Step(context.Background())
		require.Error(t, err)
	})
	t.Run("run stops with its context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		require.NoError(t, NewEmployerEmbedSweep(&fakeEmployerStore{}, &fakeEmbedPublisher{}, 0, 0).Run(ctx))
	})
}
