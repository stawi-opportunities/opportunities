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
		{"job", []string{"ICT System Administrator"}, "devops"},
		{"job", []string{"Database Administrator"}, "devops"},
		{"job", []string{"Network Administrator"}, "devops"},
		{"job", []string{"IT Admin"}, "devops"},
		{"job", []string{"Security Analyst"}, "devops"},
		{"job", []string{"Procurement Analyst"}, "operations"},
		{"job", []string{"M&E Analyst"}, ""},
		{"job", []string{"Key Accounts Manager"}, "sales"},
		{"job", []string{"Sales Executive - AI Products"}, "sales"},
		{"job", []string{"AI Engineer"}, "data"},
		{"job", []string{"Social Media Accounts Manager"}, "marketing"},
		{"job", []string{"Social Media Manager"}, "marketing"},
		{"job", []string{"IT Support Officer"}, "devops"},
		{"job", []string{"Office Administrator"}, "operations"},
		// Scholarships read the field of study first.
		{"scholarship", []string{"Computer Science", "DAAD Masters Scholarship"}, "stem"},
		{"scholarship", []string{"Masters in Public Health Scholarship"}, "medicine"},
		{"scholarship", []string{"LLM International Law Fellowship"}, "law"},
		{"scholarship", []string{"MBA Scholarship for African Leaders"}, "business"},
		{"scholarship", []string{"History and Philosophy PhD Scholarship"}, "humanities"},
		{"scholarship", []string{"Fine Arts Residency Grant"}, "arts"},
		{"scholarship", []string{"Political Science"}, "humanities"},
		{"scholarship", []string{"Social Science Masters"}, "humanities"},
		{"scholarship", []string{"International Relations Fellowship"}, "humanities"},
		// Tenders.
		{"tender", []string{"Construction of a perimeter wall"}, "construction"},
		{"tender", []string{"Supply of ICT equipment"}, "it"},
		{"tender", []string{"Supply of IT equipment"}, "it"},
		{"tender", []string{"IT"}, "it"},
		// The pronoun "it" is not the IT category.
		{"tender", []string{"Renovation of the hall and painting it"}, "construction"},
		{"tender", []string{"Make it happen: event services"}, ""},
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

// For a job the title says what the role is; the industry describes the
// employer and only helps when the title says nothing.
func TestCategoryTexts_JobTitleBeforeIndustry(t *testing.T) {
	for _, c := range []struct {
		title, industry, want string
	}{
		{"Software Engineer", "Banking & Financial Services", "programming"},
		{"Registered Nurse", "Marketing and Advertising", "healthcare"},
		{"Associate", "Banking & Financial Services", "finance"},
	} {
		texts := CategoryTexts("job", c.title, map[string]any{"industry": c.industry})
		if got := ClassifyCategory("job", texts...); got != c.want {
			t.Errorf("%q at %q = %q, want %q", c.title, c.industry, got, c.want)
		}
	}
	// Other kinds read their subject attribute first.
	texts := CategoryTexts("scholarship", "Masters Scholarship in Germany", map[string]any{"field_of_study": "Public Health"})
	if got := ClassifyCategory("scholarship", texts...); got != "medicine" {
		t.Errorf("scholarship = %q, want medicine", got)
	}
}

// A board's own label is mapped into the kind's taxonomy: kept when it is
// a category of the kind, classified otherwise, dropped when nothing fits.
func TestNormalizeCategory(t *testing.T) {
	for _, c := range []struct{ kind, label, want string }{
		{"job", "Customer Support", "customer-support"},
		{"job", "customer-support", "customer-support"},
		{"job", "Accounting/Finance", "finance"},
		{"job", "ICT/Computer", ""},
		{"job", "Software & Data", "programming"},
		{"job", "Other", "other"},
		{"job", "Farming", ""},
		{"scholarship", "STEM", "stem"},
		{"scholarship", "Engineering", "stem"},
		{"tender", "IT", "it"},
		{"widget", "Anything", ""},
	} {
		if got := NormalizeCategory(c.kind, c.label); got != c.want {
			t.Errorf("NormalizeCategory(%q, %q) = %q, want %q", c.kind, c.label, got, c.want)
		}
	}
}
