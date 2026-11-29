package opportunity

import (
	"strings"
	"unicode"
)

// CategorySlug is the public key of a category label: lower case, words
// joined by hyphens ("Customer-Support" → "customer-support"). Category
// pages, filters and facets all use it.
func CategorySlug(label string) string {
	words := strings.FieldsFunc(strings.ToLower(label), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
	return strings.Join(words, "-")
}

type categoryRule struct {
	slug    string
	phrases []string
}

// categoryRules classify each kind into the categories its definition
// declares (definitions/opportunity-kinds/*.yaml; a test keeps the two in
// step). Rules are tried in order, most specific first, and match whole
// words or phrases. A listing no rule matches gets no category rather than
// "other", so a better classifier can still fill it later.
var categoryRules = map[string][]categoryRule{
	"job": {
		{"product", []string{"product manager", "product owner", "product lead", "head of product"}},
		{"devops", []string{"devops", "dev ops", "sre", "site reliability", "infrastructure", "platform engineer", "cloud engineer",
			"systems administrator", "system administrator", "network administrator", "database administrator", "dba", "sysadmin",
			"it admin", "it support", "ict support", "it technician", "ict technician", "ict officer",
			"network engineer", "cybersecurity", "security engineer", "security analyst", "soc analyst"}},
		// Before finance, so "Key Accounts Manager" is sales.
		{"sales", []string{"key accounts", "key account", "accounts manager", "account executive", "account manager"}},
		{"finance", []string{"accountant", "accounting", "accounts", "finance", "financial", "audit", "auditor", "tax", "treasury", "bookkeeper", "credit analyst", "financial analyst", "payroll accountant"}},
		{"operations", []string{"procurement analyst", "operations analyst", "supply chain analyst"}},
		{"data", []string{"data scientist", "data engineer", "data analyst", "data analytics", "bi analyst", "reporting analyst", "machine learning", "ai", "statistician", "business intelligence", "bi"}},
		{"programming", []string{"developer", "software", "programmer", "backend", "back end", "frontend", "front end", "full stack", "fullstack", "software engineer", "qa engineer", "test engineer", "qa automation"}},
		{"design", []string{"designer", "ux", "ui", "graphic", "graphics", "illustrator", "creative director"}},
		{"customer-support", []string{"customer support", "customer success", "customer service", "customer care", "customer experience", "help desk", "helpdesk", "call centre", "call center", "contact centre", "contact center", "support agent", "technical support"}},
		{"marketing", []string{"marketing", "growth", "seo", "content", "social media", "brand", "communications"}},
		{"sales", []string{"sales", "business development", "revenue", "salesperson", "telesales"}},
		{"hr", []string{"hr", "human resources", "human resource", "recruiter", "recruitment", "talent acquisition", "people operations", "payroll"}},
		{"legal", []string{"legal", "lawyer", "advocate", "counsel", "paralegal", "compliance"}},
		{"healthcare", []string{"nurse", "nursing", "doctor", "physician", "clinician", "clinical officer", "medical", "pharmacist", "pharmacy", "midwife", "laboratory technologist", "dentist", "nutritionist", "physiotherapist"}},
		{"education", []string{"teacher", "tutor", "lecturer", "instructor", "trainer", "teaching", "headteacher", "early years"}},
		{"operations", []string{"operations", "logistics", "supply chain", "procurement", "warehouse", "administrator", "administration", "admin", "office manager"}},
		{"management", []string{"manager", "director", "vp", "vice president", "head of", "chief", "team lead", "supervisor"}},
	},
	"scholarship": {
		{"medicine", []string{"medicine", "medical", "health", "public health", "nursing", "pharmacy", "dentistry"}},
		{"law", []string{"law", "legal", "llm", "human rights"}},
		{"business", []string{"business", "mba", "management", "economics", "finance", "accounting", "entrepreneurship"}},
		{"humanities", []string{"humanities", "history", "philosophy", "literature", "languages", "linguistics", "social sciences", "social science",
			"political science", "international relations", "development studies", "sociology", "anthropology"}},
		{"arts", []string{"arts", "art", "fine arts", "music", "film", "theatre", "design"}},
		{"stem", []string{"stem", "science", "sciences", "engineering", "technology", "computer", "computing", "mathematics", "physics", "chemistry", "biology", "ict", "data science", "agriculture"}},
	},
	"tender": {
		{"it", []string{"it", "ict", "software", "computer", "computers", "network", "networking", "laptops", "servers", "cctv"}},
		{"healthcare", []string{"medical", "hospital", "hospitals", "health", "pharmaceutical", "pharmaceuticals", "drugs", "laboratory"}},
		{"education", []string{"school", "schools", "textbooks", "education", "university", "training"}},
		{"energy", []string{"solar", "energy", "power", "electricity", "fuel", "generator", "generators"}},
		{"transport", []string{"vehicle", "vehicles", "motor", "transport", "fleet", "logistics", "freight"}},
		{"construction", []string{"construction", "building", "buildings", "works", "renovation", "rehabilitation", "road", "roads", "civil works", "borehole", "wall"}},
		{"consulting", []string{"consultancy", "consulting", "consultant", "consultants", "advisory", "survey", "evaluation", "assessment", "audit"}},
	},
	"deal": {
		{"subscriptions", []string{"subscription", "subscriptions", "saas", "membership", "annual plan", "monthly plan"}},
		{"travel", []string{"flight", "flights", "hotel", "hotels", "travel", "airline", "airfare"}},
		{"education", []string{"course", "courses", "training", "learning", "education", "bootcamp", "certification"}},
		{"hardware", []string{"laptop", "laptops", "phone", "phones", "hardware", "device", "devices", "computer", "tablet"}},
		{"software", []string{"software", "license", "licence", "app", "apps", "tools", "hosting", "cloud"}},
	},
	"funding": {
		{"climate", []string{"climate", "environment", "environmental", "green", "conservation", "renewable", "clean energy"}},
		{"health", []string{"health", "medical", "healthcare"}},
		{"social-enterprise", []string{"social enterprise", "social enterprises", "social impact", "community", "nonprofit", "non profit"}},
		{"education", []string{"education", "schools", "learning", "literacy"}},
		{"arts", []string{"arts", "art", "music", "film", "culture", "creative"}},
		{"tech", []string{"tech", "technology", "startup", "startups", "accelerator", "innovation", "digital", "fintech"}},
	},
}

// ClassifyCategory returns the category slug of a listing of kind from its
// texts (title, plus the kind's own descriptive attributes such as
// field_of_study or procurement_domain), or "" when no rule matches. Texts
// are tried in the order given, so a structured field passed first wins
// over the title.
func ClassifyCategory(kind string, texts ...string) string {
	rules := categoryRules[kind]
	if len(rules) == 0 {
		return ""
	}
	for _, text := range texts {
		words := " " + strings.Join(strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		}), " ") + " "
		if strings.TrimSpace(words) == "" {
			continue
		}
		for _, rule := range rules {
			for _, p := range rule.phrases {
				if strings.Contains(words, " "+p+" ") {
					return rule.slug
				}
			}
		}
	}
	return ""
}

// CategoryTexts returns the texts ClassifyCategory reads for a listing: for
// a job its title, then its industry; for the other kinds the attribute
// naming their subject (field of study, procurement domain, focus area)
// first, then the title.
func CategoryTexts(kind, title string, attrs map[string]any) []string {
	var keys []string
	switch kind {
	case "job":
		// The title says what the role is; the industry describes the
		// employer and only helps when the title says nothing.
		out := []string{title}
		if v, ok := attrs["industry"].(string); ok {
			out = append(out, v)
		}
		return out
	case "scholarship":
		keys = []string{"field_of_study"}
	case "tender":
		keys = []string{"procurement_domain"}
	case "funding":
		keys = []string{"focus_area"}
	}
	out := make([]string, 0, len(keys)+1)
	for _, k := range keys {
		switch v := attrs[k].(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, x := range v {
				if s, ok := x.(string); ok {
					out = append(out, s)
				}
			}
		case []string:
			out = append(out, v...)
		}
	}
	return append(out, title)
}

// NormalizeCategory maps a category label (a board's own, or an extracted
// one) into kind's taxonomy: its slug when that is one of the kind's
// categories, else what ClassifyCategory reads in the label, else "".
func NormalizeCategory(kind, label string) string {
	slug := CategorySlug(label)
	if slug == "" {
		return ""
	}
	if slug == "other" && len(categoryRules[kind]) > 0 {
		return slug
	}
	for _, r := range categoryRules[kind] {
		if r.slug == slug {
			return slug
		}
	}
	return ClassifyCategory(kind, label)
}
