package opportunity

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stawi-opportunities/opportunities/pkg/roles"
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
		{"job", []string{"Plain text", "Building Guide", "Luxury Retail Assistant"}, "retail"},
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
		// A role noun beats a domain word, wherever it stands.
		{"job", []string{"Medical Sales Representative"}, "sales"},
		{"job", []string{"Pharmaceutical Sales Rep"}, "sales"},
		{"job", []string{"Marketing Data Analyst"}, "data"},
		{"job", []string{"Finance Recruiter"}, "hr"},
		{"job", []string{"Legal Recruiter"}, "hr"},
		{"job", []string{"Software Sales Executive"}, "sales"},
		{"job", []string{"Medical Laboratory Technologist"}, "healthcare"},
		{"job", []string{"Finance Manager"}, "finance"},
		{"job", []string{"Legal Officer"}, "legal"},
		{"job", []string{"Healthcare Data Scientist"}, "data"},
		{"job", []string{"Education Sales Consultant"}, "sales"},
		{"job", []string{"Software Developer, Finance Systems"}, "programming"},
		{"job", []string{"Delivery Driver"}, "driving"},
		{"job", []string{"Medical Officer"}, "healthcare"},
		{"job", []string{"Digital Marketing Executive"}, "marketing"},
		// Title-case acronyms lead a job title; the pronoun mid-title is not one.
		{"job", []string{"It Support Technician"}, "devops"},
		{"job", []string{"Ai Engineer"}, "data"},
		{"job", []string{"Make it work: Office Assistant"}, ""},
		// "/hr" is a pay rate, not human resources: HR is an acronym.
		{"job", []string{"AI Research Specialist | $10/hr Remote"}, "data"},
		{"job", []string{"AI Red-Teaming Specialist | $10/hr Remote"}, "data"},
		{"job", []string{"AI Model Debugging Expert | $10/hr Remote"}, "data"},
		{"job", []string{"Accounting Experts | $12/hr Remote"}, "finance"},
		{"job", []string{"Restaurant Manager | $92/hr Remote"}, "hospitality"},
		{"job", []string{"Video Annotator | $10/hr Remote"}, ""},
		{"job", []string{"Hr Manager"}, "hr"},
		{"job", []string{"HR Business Partner"}, "hr"},
		{"job", []string{"HR OFFICER"}, "hr"},
		// Live titles (regression set).
		{"job", []string{"Enterprise Project Manager"}, "management"},
		{"job", []string{"Business Services Team Manager"}, "management"},
		{"job", []string{"Dairy Microbiologist"}, ""},
		{"job", []string{"QA Automation Engineer"}, "programming"},
		{"job", []string{"Engineering Director - Business Data"}, "management"},
		{"job", []string{"Junior Field Marketing Officer - EV"}, "marketing"},
		{"job", []string{"Sales Agent"}, "sales"},
		{"job", []string{"Field Agent Recruitment & Training Officer"}, "hr"},
		{"job", []string{"Customer Experience Officer"}, "customer-support"},
		{"job", []string{"Early Years Teacher"}, "education"},
		{"job", []string{"Branch Assistant - Katito"}, ""},
		{"job", []string{"IT Officer – Software Development & Digital Transformation"}, "devops"},
		{"job", []string{"Accountant"}, "finance"},
		{"job", []string{"Junior Software Engineer (50k)"}, "programming"},
		{"job", []string{"Security Guards(45),Supervisors(02)"}, "security"},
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
		// An all-capitals title cannot tell IT from "it": the acronym only
		// counts next to a technology noun.
		{"tender", []string{"SUPPLY OF CLEANING SERVICES AS IT MAY BE REQUIRED"}, ""},
		{"tender", []string{"SUPPLY AND DELIVERY OF IT EQUIPMENT"}, "it"},
		{"tender", []string{"PROVISION OF IT SUPPORT SERVICES"}, "it"},
		{"tender", []string{"RENOVATION AND PAINTING IT"}, "construction"},
		{"job", []string{"HEAD OF IT"}, "management"},
		{"job", []string{"HEAD OF IT AND ADMINISTRATION"}, "operations"},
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
		for _, r := range allRules(kind) {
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
		{"job", "Farming", "agriculture"},
		{"job", "Hospitality", "hospitality"},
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

// Informal and frontline jobs, as East African ads title them in English
// and Swahili, get a category of their own instead of none (or an office
// one: a security officer is not a security engineer).
func TestClassifyCategory_InformalJobs(t *testing.T) {
	for _, c := range []struct{ title, want string }{
		{"Tunatafuta mpishi Nairobi, mshahara 15,000, piga 0712345678", "hospitality"},
		{"Watchman needed, night shift, Kisumu", "security"},
		{"Askari wanahitajika Mombasa", "security"},
		{"Security Officer", "security"},
		{"Cyber Security Officer", "devops"},
		{"Food Security Officer", ""},
		{"Food Security Analyst", ""},
		{"Information Security Analyst", "devops"},
		{"Cook", "hospitality"},
		{"Chefs wanted", "hospitality"},
		{"House help needed in Kileleshwa", "domestic-work"},
		{"Housegirl / Nanny (live in)", "domestic-work"},
		{"Live in house manager", "domestic-work"},
		{"Mfanyakazi wa nyumbani anahitajika", "domestic-work"},
		{"Shamba boy needed", "agriculture"},
		{"Farm Manager", "agriculture"},
		{"Farm hands for tea estate", "agriculture"},
		{"Drivers wanted", "driving"},
		{"Dereva wa lori", "driving"},
		{"Boda boda rider", "driving"},
		{"Mason", "construction"},
		{"Construction workers (casuals)", "construction"},
		{"Office Cleaner", "cleaning"},
		{"Shop attendant", "retail"},
		{"Electrician", "trades"},
		// Words other trades share do not pull a title into these.
		{"Pharmacy Technician", "healthcare"},
		{"Shop Steward", ""},
		{"Website Builder", ""},
		{"Transport Manager", "logistics"},
		{"Data Loader Developer", "programming"},
		{"Shop Floor Manager", "management"},
		{"Retail Banking Officer", ""},
		{"Retail Credit Analyst", "finance"},
		{"Retail Sales Assistant", "retail"},
		{"Live in Kenya: Customer Support", "customer-support"},
		{"Casual labourers needed urgently", "casual-labour"},
		{"Vibarua wanahitajika", "casual-labour"},
	} {
		if got := ClassifyCategory("job", c.title); got != c.want {
			t.Errorf("ClassifyCategory(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

// Engineers, architects, beauty workers and the health, teaching and trade
// roles East African ads name get their own categories, while the IT
// engineers and architects, and beauty marketing, stay where they were.
func TestClassifyCategory_OccupationCategories(t *testing.T) {
	for _, c := range []struct{ title, want string }{
		// Engineering and architecture.
		{"Civil Engineer", "engineering"},
		{"Senior Structural Engineer - Nairobi", "engineering"},
		{"Electrical Engineer (Power Distribution)", "engineering"},
		{"Mechanical Engineers wanted", "engineering"},
		{"Biomedical Engineer", "engineering"},
		{"Architect", "engineering"},
		{"Landscape Architect", "engineering"},
		{"Quantity Surveyor", "engineering"},
		{"Land Surveyor", "engineering"},
		{"Draughtsman", "engineering"},
		{"Mhandisi wa ujenzi", "engineering"},
		{"Electrical Engineering Lead", "engineering"},
		// IT engineers and architects stay in IT.
		{"Software Engineer", "programming"},
		{"Senior Software Engineer", "programming"},
		{"Data Architect", "data"},
		{"Senior Data Architect", "data"},
		{"Solutions Architect", "programming"},
		{"Enterprise Architect", "programming"},
		{"Cloud Architect", "devops"},
		{"Network Engineer", "devops"},
		{"Data Engineer", "data"},
		{"Sales Engineer", "sales"},
		{"Engineering Manager", "management"},
		// An architect in IT is never engineering.
		{"DevOps Architect", "devops"},
		{"ML Architect", "data"},
		{"BI Architect", "data"},
		{"Java Architect", "programming"},
		{"Platform Architect", ""},
		{"Data Platform Architect", ""},
		{"System Architect", ""},
		{"ICT Architect", ""},
		{"SAP Architect", ""},
		{"Information Architect", ""},
		{"Software Architect", "programming"},
		{"Senior Architect - Residential Projects", "engineering"},
		// An employer's name is not the role; neither are look-alikes.
		{"Doctors Without Borders Driver", "driving"},
		{"Médecins Sans Frontières Logistician", "logistics"},
		{"Doctors Without Borders Medical Doctor", "healthcare"},
		{"Tree Surgeon", "agriculture"},
		{"Insurance Surveyor", "finance"},
		// Beauty, split out of the trades.
		{"Hairdresser", "beauty"},
		{"Salonist needed in Kahawa", "beauty"},
		{"Barber", "beauty"},
		{"Nail Technician", "beauty"},
		{"Hair braider wanted", "beauty"},
		{"Makeup Artist", "beauty"},
		{"Make-up artist", "beauty"},
		{"Spa Therapist", "beauty"},
		{"Massage Therapist", "beauty"},
		{"Msusi anahitajika", "beauty"},
		{"Kinyozi", "beauty"},
		{"Fundi nywele", "beauty"},
		{"Salon Manager", "beauty"},
		{"Beauty Brand Manager", "marketing"},
		{"Beauty Category Marketing Manager", "marketing"},
		{"Beauty Advisor", ""},
		// Healthcare.
		{"Surgeon", "healthcare"},
		{"Consultant General Surgeon", "healthcare"},
		{"Radiographer", "healthcare"},
		{"Anaesthetist", "healthcare"},
		{"Community Health Promoter", "healthcare"},
		{"CHP - Kibera", "healthcare"},
		{"Clinical Officer", "healthcare"},
		{"Pharmaceutical Technologist", "healthcare"},
		{"Daktari", "healthcare"},
		// Education.
		{"ECDE Teacher", "education"},
		{"Mwalimu wa hisabati", "education"},
		{"Tutor", "education"},
		{"Assistant Lecturer", "education"},
		{"Deputy Principal", "education"},
		{"Principal Software Engineer", "programming"},
		// Trades.
		{"Fundi bomba", "trades"},
		{"Fundi umeme", "trades"},
		{"Solar Technician", "trades"},
		{"AC Technician", "trades"},
		{"Refrigeration Technician", "trades"},
		{"Electrical Technician", "trades"},
		{"Plumber", "trades"},
		{"Fundi wa mjengo", "construction"},
		{"Bricklayer", "construction"},
	} {
		if got := ClassifyCategory("job", c.title); got != c.want {
			t.Errorf("ClassifyCategory(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

// Every name pkg/roles knows for an occupation (English, Swahili, aliases)
// classifies, and into the category of the occupation's English name, so
// search and the classifier read the same vocabulary.
func TestClassifyCategory_RolesVocabularyInSync(t *testing.T) {
	for _, names := range roles.Occupations() {
		want := ClassifyCategory("job", names[0])
		if want == "" {
			t.Errorf("occupation %q has no category", names[0])
			continue
		}
		for _, n := range names[1:] {
			if got := ClassifyCategory("job", n); got != want {
				t.Errorf("%q (a name of %q) = %q, want %q", n, names[0], got, want)
			}
		}
	}
}

// The sector categories (owner, 2026-12-04) hold every level of the
// sector's work, and the look-alikes elsewhere stay where they were.
func TestClassifyCategory_SectorCategories(t *testing.T) {
	for _, c := range []struct{ title, want string }{
		// Security and defence: private security, forces, police,
		// intelligence, prisons, fire services.
		{"Security Guard", "security"},
		{"Soldier - General Duties", "security"},
		{"Kenya Defence Forces Recruitment 2026", "security"},
		{"Police Recruitment", "security"},
		{"Recruitment of Police Constables", "security"},
		{"Police Constable", "security"},
		{"FBI Special Agent", "security"},
		{"Intelligence Officer", "security"},
		{"Intelligence Analyst", "security"},
		{"Officer Cadet Intake", "security"},
		{"Prison Warder", "security"},
		{"Correctional Officer", "security"},
		{"Firefighter", "security"},
		{"Wildlife Ranger", "security"},
		{"Close Protection Officer", "security"},
		{"Ministry of Defence Analyst", "security"},
		{"Wanajeshi wanahitajika", "security"},
		{"Polisi", "security"},
		// Intelligence in business and computing is not an agency's.
		{"Business Intelligence Analyst", "data"},
		{"Market Intelligence Analyst", ""},
		{"Threat Intelligence Analyst", "devops"},
		{"Food Security Officer", ""},
		{"HR Recruitment Officer", "hr"},
		// Aviation, from the ramp to the flight deck.
		{"Airline Pilot", "aviation"},
		{"First Officer - B787", "aviation"},
		{"Cabin Crew", "aviation"},
		{"Flight Attendant (Open Day, Nairobi)", "aviation"},
		{"Aircraft Maintenance Engineer B1", "aviation"},
		{"Licensed Aircraft Engineer", "aviation"},
		{"Air Traffic Controller", "aviation"},
		{"Ramp Agent", "aviation"},
		{"Baggage Handlers", "aviation"},
		{"Aviation Security Officer", "aviation"},
		{"Mhudumu wa ndege", "aviation"},
		{"Airport Operations Supervisor", "aviation"},
		{"Kenya Airways Accountant", "finance"},
		{"Pilot Project Officer", ""},
		{"Pilot Programme Coordinator", ""},
		// Maritime and shipping.
		{"Able Seaman", "maritime"},
		{"Deckhand", "maritime"},
		{"Deck Cadet", "maritime"},
		{"Marine Engineer", "maritime"},
		{"Ship Captain", "maritime"},
		{"Harbour Pilot", "maritime"},
		{"Stevedores", "maritime"},
		{"Naval Architect", "maritime"},
		{"Port Authority Clerk", "maritime"},
		{"Mabaharia wanahitajika", "maritime"},
		{"Accountant - Port Harcourt", "finance"},
		// Oil, gas, energy and mining.
		{"Roustabout", "energy"},
		{"Offshore Driller", "energy"},
		{"Petroleum Engineer", "energy"},
		{"Mining Engineer", "energy"},
		{"Geologist", "energy"},
		{"Underground Miner", "energy"},
		{"Oil and Gas Technician", "energy"},
		{"Oil & Gas Analyst", "energy"},
		{"Geothermal Plant Supervisor", "energy"},
		{"Solar Technician", "trades"},
		{"Pipeline Engineer (Gas)", "energy"},
		{"Data Pipeline Engineer", ""},
		{"CI/CD Pipeline Engineer", ""},
		{"Data Miner", ""},
		{"Data Mining Specialist", ""},
		{"Gold Mine Accountant", "finance"},
		{"Chief Engineer (Marine)", "maritime"},
		// Logistics and trucking.
		{"Warehouse Assistant", "logistics"},
		{"Storekeeper", "logistics"},
		{"Forklift Operator", "logistics"},
		{"Freight Forwarder", "logistics"},
		{"Clearing and Forwarding Agent", "logistics"},
		{"Fleet Manager", "logistics"},
		{"Dispatcher", "logistics"},
		{"Supply Chain Manager", "logistics"},
		{"Loaders needed", "logistics"},
		{"Warehouse Security Guard", "security"},
		{"Warehouse Driver", "driving"},
		{"Warehouse Accountant", "finance"},
		{"Warehouse Coordinator", "logistics"},
		{"Production Operator - Bottling Line", ""},
		{"Oil Production Operator", "energy"},
		{"Sand Blaster", ""},
		{"Backhoe Loader Operator", ""},
		{"Emergency Dispatcher", "security"},
		{"Data Loader Developer", "programming"},
		{"Truck Driver", "driving"},
		{"Long Haul Truck Drivers", "driving"},
		{"Courier", "driving"},
		{"Procurement Officer", "operations"},
		// Hospitality and tourism.
		{"Food and Beverage Supervisor", "hospitality"},
		{"Cruise Ship Waiter", "hospitality"},
		{"Tour Guide", "hospitality"},
		{"Safari Lodge Manager", "hospitality"},
		{"Resort Receptionist", "hospitality"},
		// Health and teaching.
		{"Registered Nurse", "healthcare"},
		{"Medical Doctor", "healthcare"},
		{"Paramedic", "healthcare"},
		{"Caregiver", "healthcare"},
		{"Healthcare Assistant", "healthcare"},
		{"Psychologist", "healthcare"},
		{"Paediatrician", "healthcare"},
		{"Early Childhood Educator", "education"},
		{"Primary School Teacher", "education"},
		// Engineering.
		{"Instrumentation Engineer", "engineering"},
		{"Industrial Engineer", "engineering"},
		{"Site Reliability Engineer", "devops"},
		{"Reliability Engineer", "engineering"},
	} {
		if got := ClassifyCategory("job", c.title); got != c.want {
			t.Errorf("ClassifyCategory(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}
