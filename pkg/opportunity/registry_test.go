package opportunity

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/definitions"
)

func writeYAML(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoadFromDir_HappyPath(t *testing.T) {
	dir := t.TempDir()
	writeYAML(t, dir, "job.yaml", `
kind: job
display_name: Job
issuing_entity_label: Company
url_prefix: jobs
universal_required: [title, description, issuing_entity, apply_url, anchor_country]
kind_required: [employment_type]
categories: [Programming, Design]
`)
	writeYAML(t, dir, "scholarship.yaml", `
kind: scholarship
display_name: Scholarship
issuing_entity_label: Institution
url_prefix: scholarships
universal_required: [title, description, issuing_entity]
kind_required: [deadline, field_of_study]
categories: [STEM, Arts]
`)

	reg, err := LoadFromDir(dir)
	if err != nil {
		t.Fatalf("LoadFromDir: %v", err)
	}
	if got := len(reg.Known()); got != 2 {
		t.Errorf("Known()=%d, want 2", got)
	}
	job, ok := reg.Lookup("job")
	if !ok || job.URLPrefix != "jobs" {
		t.Errorf("Lookup(job) = %+v, %v", job, ok)
	}
}

func TestLoadFromDir_DuplicateKindRejected(t *testing.T) {
	dir := t.TempDir()
	body := `
kind: job
display_name: Job
issuing_entity_label: Company
url_prefix: jobs
`
	writeYAML(t, dir, "a.yaml", body)
	writeYAML(t, dir, "b.yaml", body)
	if _, err := LoadFromDir(dir); err == nil {
		t.Fatal("expected duplicate-kind error")
	}
}

func TestLoadFromDir_DuplicateURLPrefixRejected(t *testing.T) {
	dir := t.TempDir()
	writeYAML(t, dir, "a.yaml", `
kind: job
display_name: Job
issuing_entity_label: Company
url_prefix: jobs
`)
	writeYAML(t, dir, "b.yaml", `
kind: opening
display_name: Opening
issuing_entity_label: Company
url_prefix: jobs
`)
	if _, err := LoadFromDir(dir); err == nil {
		t.Fatal("expected duplicate-url_prefix error")
	}
}

func TestLoadFromDir_InvalidYAMLRejected(t *testing.T) {
	dir := t.TempDir()
	writeYAML(t, dir, "broken.yaml", "kind: job\nurl_prefix: [")
	if _, err := LoadFromDir(dir); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestRegistry_ResolveFallback(t *testing.T) {
	reg := &Registry{specs: map[string]Spec{}}
	got := reg.Resolve("unknown")
	if got.Kind != "unknown" {
		t.Errorf("Resolve fallback Kind=%q, want %q", got.Kind, "unknown")
	}
	if got.URLPrefix != "unknown" {
		t.Errorf("Resolve fallback URLPrefix=%q, want %q", got.URLPrefix, "unknown")
	}
}

func TestLoadFromDefinitions_UsesLoader(t *testing.T) {
	loader := definitions.NewMemoryLoader()
	loader.Put(definitions.TypeKind, "job", []byte(`
kind: job
display_name: Job
issuing_entity_label: Company
amount_kind: salary
url_prefix: jobs
universal_required: [title, description, issuing_entity, apply_url]
kind_required: []
kind_optional: []
categories: []
search_facets: []
extraction_prompt: extract jobs
`))
	reg, err := LoadFromDefinitions(context.Background(), loader)
	if err != nil {
		t.Fatalf("LoadFromDefinitions: %v", err)
	}
	if _, ok := reg.Lookup("job"); !ok {
		t.Fatal("job kind not in registry")
	}
}

func TestRegistry_Replace_SwapsContents(t *testing.T) {
	old := NewRegistry()
	if err := old.register(Spec{
		Kind: "old", DisplayName: "Old", IssuingEntityLabel: "X", URLPrefix: "old",
	}); err != nil {
		t.Fatalf("register old: %v", err)
	}

	fresh := NewRegistry()
	if err := fresh.register(Spec{
		Kind: "fresh", DisplayName: "Fresh", IssuingEntityLabel: "X", URLPrefix: "fresh",
	}); err != nil {
		t.Fatalf("register fresh: %v", err)
	}

	old.Replace(fresh)
	if _, ok := old.Lookup("fresh"); !ok {
		t.Fatal("after Replace, fresh kind missing")
	}
	if _, ok := old.Lookup("old"); ok {
		t.Fatal("after Replace, old kind still present")
	}
}

func TestLoadFromDir_FailsClearlyWithoutKinds(t *testing.T) {
	tests := []struct {
		name string
		dir  func(t *testing.T) string
	}{
		{name: "missing directory", dir: func(t *testing.T) string { return filepath.Join(t.TempDir(), "absent") }},
		{name: "directory without kind YAMLs", dir: func(t *testing.T) string {
			d := t.TempDir()
			if err := os.WriteFile(filepath.Join(d, "README.md"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
			return d
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFromDir(tc.dir(t))
			if err == nil || !strings.Contains(err.Error(), "OPPORTUNITY_KINDS_DIR") {
				t.Fatalf("err = %v, want an error naming OPPORTUNITY_KINDS_DIR", err)
			}
		})
	}
}
