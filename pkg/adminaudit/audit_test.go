package adminaudit

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestNewEntry(t *testing.T) {
	if _, err := NewEntry(Change{Action: "a", ResourceType: "r"}); !errors.Is(err, ErrNoActor) {
		t.Fatalf("an entry without an operator must be refused, got %v", err)
	}
	if _, err := NewEntry(Change{ActorID: "p1"}); err == nil {
		t.Fatal("action and resource type are required")
	}
	e, err := NewEntry(Change{ActorID: "p1", Action: "setting.update", ResourceType: "setting", ResourceID: "k",
		Before: nil, After: map[string]string{"value": "x"}, Reason: strings.Repeat("r", 2000)})
	if err != nil {
		t.Fatal(err)
	}
	if e.Before != nil || !json.Valid(e.After) || len(e.Reason) != maxReasonLen {
		t.Fatalf("entry %+v", e)
	}
	e, _ = NewEntry(Change{ActorID: "p1", Action: "a", ResourceType: "r", Before: json.RawMessage(`{"a":1}`), After: (*int)(nil)})
	if string(e.Before) != `{"a":1}` || e.After != nil {
		t.Fatalf("raw and typed-nil values: %s %s", e.Before, e.After)
	}
}
