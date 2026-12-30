package v1

import (
	"context"

	"encoding/json"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"testing"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

func TestOpportunityFanOutConsumer_EmptyPayload(t *testing.T) {
	c := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{})
	if err := c.Handle(context.Background(), nil, nil); err == nil {
		t.Fatal("expected error on empty payload")
	}
}

func TestOpportunityFanOutConsumer_MissingOpportunityID(t *testing.T) {
	c := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{})
	env := eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
		Embedding: []float32{0.1, 0.2},
	})
	body, _ := json.Marshal(env)
	if err := c.Handle(context.Background(), nil, body); err == nil {
		t.Fatal("expected error when opportunity_id missing")
	}
}

func TestOpportunityFanOutConsumer_EmptyEmbeddingAcks(t *testing.T) {
	c := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{})
	env := eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
		OpportunityID: "opp_1",
	})
	body, _ := json.Marshal(env)
	if err := c.Handle(context.Background(), nil, body); err != nil {
		t.Fatalf("empty embedding should ack (skip), got %v", err)
	}
}

func TestOpportunityFanOutConsumer_Name(t *testing.T) {
	c := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{})
	if c.Name() != eventsv1.SubjectOpportunityFanOut {
		t.Fatalf("Name=%q", c.Name())
	}
}

func TestBestNewMatchByCandidate_KeepsOnlyBestPerCandidateInOrder(t *testing.T) {
	out := bestNewMatchByCandidate([]matching.Match{
		{CandidateID: "b", OpportunityID: "o2", Score: 0.91},
		{CandidateID: "a", OpportunityID: "o1", Score: 0.90},
		{CandidateID: "b", OpportunityID: "o4", Score: 0.97},
		{CandidateID: "a", OpportunityID: "o0", Score: 0.90},
		{CandidateID: "b", OpportunityID: "o3", Score: 0.97},
		{CandidateID: "c", OpportunityID: "o5", Score: 0.86},
	})
	if len(out) != 3 {
		t.Fatalf("got %d matches, want 3: %+v", len(out), out)
	}
	if out[0].CandidateID != "b" || out[0].OpportunityID != "o3" {
		t.Fatalf("candidate b should get its best score, deterministic tie: %+v", out[0])
	}
	if out[1].CandidateID != "a" || out[1].OpportunityID != "o0" {
		t.Fatalf("candidate a should keep best-scoring deterministic match: %+v", out[1])
	}
	if out[2].CandidateID != "c" || out[2].OpportunityID != "o5" {
		t.Fatalf("candidate c must remain once: %+v", out[2])
	}
}
