package opportunity

import (
	"path/filepath"
	"runtime"
	"testing"
)

func kindsRegistry(t *testing.T) *Registry {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller")
	}
	reg, err := LoadFromDir(filepath.Join(filepath.Dir(file), "..", "..", "definitions", "opportunity-kinds"))
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestClassifyCategory(t *testing.T) {
	cases := []struct {
		kind  string
		texts []string
		want  string
	}{
		// Jobs.
		{"job", []string{"Senior Backend Engineer"}, "programming"},
		{"job", []string{"Graphic Designer"}, "design"},
		{"job", []string{"UX Researcher"}, "design"},
		{"job", []string{"Customer Experience Officer"}, "customer-support"},
		{"job", []string{"Digital Marketing Executive"}, "marketing"},
		{"job", []string{"Clinical Account Executive, Oncology"}, "sales"},
		{"job", []string{"Site Reliability Engineer"}, "devops"},
		{"job", []string{"Engineering Manager- Data infrastructure"}, "devops"},
		{"job", []string{"Product Manager"}, "product"},
		{"job", []string{"Data Analyst"}, "data"},
		{"job", []string{"Machine Learning Engineer"}, "data"},
		{"job", []string{"Senior Accountant"}, "finance"},
		{"job", []string{"HR Business Partner"}, "hr"},
		{"job", []string{"Legal Counsel"}, "legal"},
		{"job", []string{"Operations Manager"}, "operations"},
		{"job", []string{"Head of Strategy"}, "management"},
		{"job", []string{"Registered Nurse"}, "healthcare"},
		{"job", []string{"Early Years Teacher"}, "education"},
		{"job", []string{"Sales Manager"}, "sales"},
		{"job", []string{"Lead Generation Specialist"}, ""},
		{"job", []string{"Plain text", "Building Guide", "Luxury Retail Assistant"}, ""},
		{"job", []string{"Boiler Operator", "Manufacturing"}, ""},
		// Scholarships read the field of study first.
		{"scholarship", []string{"Computer Science", "DAAD Masters Scholarship"}, "stem"},
		{"scholarship", []string{"Masters in Public Health Scholarship"}, "medicine"},
		{"scholarship", []string{"LLM International Law Fellowship"}, "law"},
		{"scholarship", []string{"MBA Scholarship for African Leaders"}, "business"},
		{"scholarship", []string{"History and Philosophy PhD Scholarship"}, "humanities"},
		{"scholarship", []string{"Fine Arts Residency Grant"}, "arts"},
		// Tenders.
		{"tender", []string{"Construction of a perimeter wall"}, "construction"},
		{"tender", []string{"Supply of ICT equipment"}, "it"},
		{"tender", []string{"Consultancy services for a baseline survey"}, "consulting"},
		{"tender", []string{"Supply of medical supplies to county hospitals"}, "healthcare"},
		{"tender", []string{"Provision of motor vehicle hire"}, "transport"},
		{"tender", []string{"Solar power installation"}, "energy"},
		{"tender", []string{"Supply of textbooks to schools"}, "education"},
		// Deals.
		{"deal", []string{"50% off annual SaaS subscription"}, "subscriptions"},
		{"deal", []string{"Laptop discount for students"}, "hardware"},
		{"deal", []string{"Cheap flights to Nairobi"}, "travel"},
		{"deal", []string{"Free online course on Python"}, "education"},
		{"deal", []string{"Developer tools software license"}, "software"},
		// Funding.
		{"funding", []string{"Climate adaptation grant"}, "climate"},
		{"funding", []string{"Global Health innovation fund"}, "health"},
		{"funding", []string{"Startup accelerator for tech founders"}, "tech"},
		{"funding", []string{"Social enterprise seed grant"}, "social-enterprise"},
		{"funding", []string{"Girls' education fund"}, "education"},
		{"funding", []string{"Film and music arts grant"}, "arts"},
		// Unknown kind: nothing.
		{"widget", []string{"Software engineer"}, ""},
	}
	for _, c := range cases {
		if got := ClassifyCategory(c.kind, c.texts...); got != c.want {
			t.Errorf("ClassifyCategory(%q, %q) = %q, want %q", c.kind, c.texts, got, c.want)
		}
	}
}

// The rules classify into the categories each kind's definition declares,
// and cover every declared category except Other.
func TestClassifyRulesMatchKindDefinitions(t *testing.T) {
	reg := kindsRegistry(t)
	for _, kind := range reg.Known() {
		spec, _ := reg.Lookup(kind)
		declared := map[string]bool{}
		for _, c := range spec.Categories {
			declared[CategorySlug(c)] = true
		}
		ruled := map[string]bool{}
		for _, r := range categoryRules[kind] {
			if !declared[r.slug] {
				t.Errorf("kind %s: rule category %q is not in its definition %v", kind, r.slug, spec.Categories)
			}
			ruled[r.slug] = true
		}
		for _, c := range spec.Categories {
			if s := CategorySlug(c); s != "other" && !ruled[s] {
				t.Errorf("kind %s: declared category %q has no rule", kind, c)
			}
		}
	}
	for kind := range categoryRules {
		if _, ok := reg.Lookup(kind); !ok {
			t.Errorf("rules for unknown kind %q", kind)
		}
	}
}

func TestCategorySlug(t *testing.T) {
	for in, want := range map[string]string{
		"Customer-Support": "customer-support", " Social Enterprise ": "social-enterprise",
		"STEM": "stem", "Health & Care": "health-care", "": "",
	} {
		if got := CategorySlug(in); got != want {
			t.Errorf("CategorySlug(%q) = %q, want %q", in, got, want)
		}
	}
}
