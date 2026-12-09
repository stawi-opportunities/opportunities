package v1

import (
	"context"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/pitabwire/frame/v3"
	frameevents "github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/frametests"

	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// Every domain event matching emits without consuming it must be acked by
// the strict events manager; otherwise Frame nacks "event not found in
// registry" and the queue redelivers the message forever.
func TestDomainEventSinks_AckUnconsumedDomainEventsInStrictMode(t *testing.T) {
	ctx, svc := frame.NewServiceWithContext(context.Background(),
		frame.WithName("matching-sink-test"),
		frametests.WithNoopDriver(),
	)
	defer svc.Stop(ctx)
	// frame.WithRegisterEvents (production wiring) adds handlers in the
	// pre-start phase; add them directly so the real queue handler sees them.
	mgr := svc.EventsManager()
	for _, h := range DomainEventHandlers(&fakeFixesStore{}) {
		mgr.Add(h)
	}
	if !mgr.Strict() {
		t.Fatal("events manager must stay strict so genuinely unknown events still fail loud")
	}
	handler := mgr.Handler()

	for _, topic := range UnconsumedDomainTopics() {
		t.Run(topic, func(t *testing.T) {
			payload, err := json.Marshal(eventsv1.NewEnvelope(topic, map[string]any{"candidate_id": "cand-1"}))
			if err != nil {
				t.Fatal(err)
			}
			if err := handler.Handle(ctx, map[string]string{frameevents.EventHeaderName: topic}, payload); err != nil {
				t.Fatalf("Handle(%s) = %v, want ack (nil) so the message is not redelivered", topic, err)
			}
		})
	}

	t.Run("unknown event still nacks", func(t *testing.T) {
		err := handler.Handle(ctx, map[string]string{frameevents.EventHeaderName: "candidates.unknown.v1"}, []byte(`{}`))
		if !errors.Is(err, frameevents.ErrUnregisteredEvent) {
			t.Fatalf("Handle(unknown) = %v, want ErrUnregisteredEvent", err)
		}
	})
}

// Guard against a new Emit with no consumer: every topic identifier passed
// to EventsManager().Emit in apps/matching must either have a real consumer
// registered in cmd/main.go or be listed as an unconsumed domain topic.
func TestDomainEventSinks_CoverEveryEmittedTopic(t *testing.T) {
	consumed := map[string]bool{
		// preference_match.go consumes it (registered in cmd/main.go).
		eventsv1.TopicCandidatePreferencesUpdated: true,
	}
	// DomainEventHandlers is what cmd/main.go registers: its consumers count.
	for _, h := range DomainEventHandlers(&fakeFixesStore{}) {
		consumed[h.Name()] = true
	}
	sinks := map[string]bool{}
	for _, topic := range UnconsumedDomainTopics() {
		sinks[topic] = true
	}
	topicValues := map[string]string{
		"TopicCandidateMatchesReady":       eventsv1.TopicCandidateMatchesReady,
		"TopicCVImproved":                  eventsv1.TopicCVImproved,
		"TopicCandidateCVStaleNudge":       eventsv1.TopicCandidateCVStaleNudge,
		"TopicCandidateWeeklyJobsDigest":   eventsv1.TopicCandidateWeeklyJobsDigest,
		"TopicCandidatePreferencesUpdated": eventsv1.TopicCandidatePreferencesUpdated,
	}

	emitted := emittedTopicIdents(t, filepath.Join("..", "..", ".."))
	if len(emitted) == 0 {
		t.Fatal("found no EventsManager().Emit calls; the scan is broken")
	}
	for _, ident := range emitted {
		value, known := topicValues[ident]
		if !known {
			t.Errorf("apps/matching emits eventsv1.%s: add a consumer or list it in UnconsumedDomainTopics (and in this test)", ident)
			continue
		}
		if !consumed[value] && !sinks[value] {
			t.Errorf("apps/matching emits %s but nothing consumes it: it would be redelivered forever", value)
		}
	}
}

func emittedTopicIdents(t *testing.T, root string) []string {
	t.Helper()
	seen := map[string]bool{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Emit" {
				return true
			}
			inner, ok := sel.X.(*ast.CallExpr)
			if !ok {
				return true
			}
			if innerSel, ok := inner.Fun.(*ast.SelectorExpr); !ok || innerSel.Sel.Name != "EventsManager" {
				return true
			}
			if topic, ok := call.Args[1].(*ast.SelectorExpr); ok {
				seen[topic.Sel.Name] = true
			} else {
				t.Errorf("%s: Emit topic is not an eventsv1 constant; the guard cannot check it", fset.Position(call.Pos()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
