package trustagedefs

import (
	"encoding/json"
	"testing"
)

// Substitution happens inside decoded JSON string values, so a value can
// never change the document structure even if it contains JSON syntax.
func TestExpandPlaceholders_CannotInjectJSON(t *testing.T) {
	def := map[string]any{
		"url":   "http://svc.${NAMESPACE}.svc/x",
		"steps": []any{map[string]any{"name": "${NAMESPACE}"}},
	}
	evil := `a","auth":{"mode":"none"},"b":"`
	var missing []string

	out := expandPlaceholders(def, func(name string) (string, bool) {
		return evil, name == "NAMESPACE"
	}, &missing)

	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if _, injected := back["auth"]; injected {
		t.Fatal("substituted value changed the document structure")
	}
	if back["url"] != "http://svc."+evil+".svc/x" {
		t.Fatalf("url = %v", back["url"])
	}
}
