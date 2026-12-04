package opportunity

import (
	"strings"
	"unicode"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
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

// SourceCategoriesAttr is the attribute holding a listing's own category
// labels as the board gave them, beside the taxonomy slugs under
// "categories".
const SourceCategoriesAttr = "source_categories"

type categoryRule struct {
	slug    string
	phrases []string
}

// categoryRules classify each kind into the categories its definition
// declares (definitions/opportunity-kinds/*.yaml; a test keeps the two in
// step). Phrases match whole words, case-insensitively, except words
// written in capitals in a rule (IT, AI, BI, HR), which only match capitals:
// the pronoun "it" is not information technology. The phrase that starts
// earliest in the text wins; equal starts go to the earlier rule. A
// listing no rule matches gets no category rather than "other", so a
// better classifier can still fill it.
//
// For jobs these are the role nouns (what the person does: sales
// representative, recruiter, data analyst, nurse, driver). A role always
// beats a domain word (jobDomainRules: medical, software, finance), so
// "Medical Sales Representative" is sales and "Finance Recruiter" is HR;
// management (jobFallbackRules) only applies when neither matches.
var categoryRules = map[string][]categoryRule{
	"job": {
		{"product", []string{"product manager", "product owner", "product lead", "head of product"}},
		{"devops", []string{"sre", "site reliability", "devops engineer", "platform engineer", "cloud engineer",
			"systems administrator", "system administrator", "network administrator", "database administrator", "dba", "sysadmin",
			"IT admin", "IT support", "IT technician", "IT officer", "ict support", "ict technician", "ict officer",
			"network engineer", "security engineer", "security analyst", "soc analyst",
			"cyber security", "cybersecurity", "information security", "IT security", "network security",
			"threat intelligence analyst", "cyber threat intelligence",
			// Architects in IT, so the engineering rule's bare "architect"
			// does not take them (the earlier-starting phrase wins).
			"cloud architect", "security architect", "infrastructure architect", "network architect", "systems architect",
			"IT architect", "AWS architect", "Azure architect"}},
		{"sales", []string{"sales representative", "sales rep", "sales executive", "sales agent", "sales consultant", "sales manager",
			"sales officer", "sales associate", "salesperson", "telesales", "account executive", "account manager",
			"key accounts", "key account", "accounts manager", "business development"}},
		{"finance", []string{"accountant", "auditor", "bookkeeper", "cashier", "treasurer", "financial analyst", "credit analyst",
			"finance manager", "finance officer", "accounts assistant", "accounts clerk",
			"insurance surveyor", "claims surveyor", "loss adjuster"}},
		{"data", []string{"data scientist", "data engineer", "data analyst", "BI analyst", "reporting analyst", "statistician",
			"machine learning engineer", "AI engineer", "data architect", "AI architect"}},
		{"programming", []string{"developer", "programmer", "software engineer", "backend", "back end", "frontend", "front end",
			"full stack", "fullstack", "qa engineer", "test engineer", "qa automation",
			"software architect", "solutions architect", "solution architect", "technical architect", "enterprise architect",
			"application architect", "applications architect", "integration architect", "salesforce architect"}},
		{"design", []string{"designer", "illustrator", "creative director", "ux", "ui"}},
		{"customer-support", []string{"customer support", "customer success", "customer service", "customer care", "customer experience",
			"help desk", "helpdesk", "call centre", "call center", "contact centre", "contact center", "support agent", "technical support"}},
		{"marketing", []string{"marketer", "marketing manager", "marketing officer", "marketing executive", "marketing specialist",
			"social media", "seo specialist", "brand manager", "content writer", "content creator", "communications officer"}},
		{"hr", []string{"recruiter", "recruitment", "talent acquisition", "HR", "human resources", "human resource", "payroll officer",
			"people operations"}},
		{"legal", []string{"lawyer", "advocate", "counsel", "paralegal", "legal officer", "legal counsel", "legal assistant", "compliance officer"}},
		// Engineers and architects of the physical world. There is no bare
		// "engineer": a software, network or data engineer is IT, and a
		// sales engineer sells. IT architects are named in the IT rules.
		{"engineering", []string{"civil engineer", "civil engineers", "structural engineer", "electrical engineer",
			"electrical engineers", "mechanical engineer", "mechanical engineers", "electromechanical engineer",
			"water engineer", "geotechnical engineer", "highway engineer", "roads engineer",
			"chemical engineer", "process engineer", "biomedical engineer", "agricultural engineer", "telecom engineer",
			"telecommunications engineer", "electronics engineer", "power engineer", "site engineer", "maintenance engineer",
			"project engineer", "building services engineer", "hvac engineer", "plant engineer",
			"automotive engineer", "industrial engineer", "manufacturing engineer", "environmental engineer",
			"instrumentation engineer", "control engineer", "controls engineer", "commissioning engineer",
			"piping engineer", "design engineer", "reliability engineer", "materials engineer", "metallurgical engineer",
			"nuclear engineer", "geomatics engineer",
			"engineering technician", "engineering technologist", "engineering assistant",
			"architect", "architects", "architectural assistant", "architectural technician", "architectural technologist",
			"landscape architect", "quantity surveyor", "quantity surveyors", "land surveyor", "surveyor", "surveyors",
			"draughtsman", "draughtsmen", "draftsman", "draftsmen", "draughtsperson", "cad technician",
			"urban planner", "town planner", "physical planner", "mhandisi", "wahandisi"}},
		{"healthcare", []string{"nurse", "nurses", "doctor", "doctors", "physician", "clinician", "clinical officer", "clinical officers",
			"medical officer", "medical specialist", "surgeon", "surgeons", "anaesthetist", "anesthetist", "anaesthesiologist",
			"anesthesiologist", "radiographer", "radiographers", "radiologist", "sonographer", "optometrist", "pharmacist",
			"pharmaceutical technologist", "pharmacy technologist", "pharmacy technician", "midwife", "midwives",
			"laboratory technologist", "lab technologist", "laboratory technician", "lab technician", "dentist",
			"dental technologist", "nutritionist", "physiotherapist", "occupational therapist", "health records officer",
			"community health promoter", "community health promoters", "community health volunteer", "community health volunteers",
			"community health worker", "community health workers", "CHP", "CHPs", "CHV", "CHVs",
			"health worker", "health workers", "paramedic", "paramedics", "EMT", "EMTs", "emergency medical technician",
			"caregiver", "caregivers", "care giver", "care givers", "care assistant", "care assistants", "care worker",
			"care workers", "healthcare assistant", "health care assistant", "nursing assistant", "nursing aide",
			"ward attendant", "patient attendant", "dental assistant", "dental hygienist", "psychologist", "psychiatrist",
			"pathologist", "epidemiologist", "phlebotomist", "biomedical scientist", "medical laboratory scientist",
			"obstetrician", "gynaecologist", "gynecologist", "paediatrician", "pediatrician", "cardiologist", "oncologist",
			"physician assistant", "medical practitioner", "general practitioner", "GP", "dietitian", "dietician",
			"speech therapist", "audiologist", "public health officer",
			"daktari", "madaktari", "muuguzi", "wauguzi"}},
		{"education", []string{"teacher", "teachers", "tutor", "tutors", "lecturer", "lecturers", "instructor", "trainer",
			"headteacher", "head teacher", "headmaster", "headmistress", "deputy principal", "school principal", "professor",
			"teaching assistant", "ECDE", "ECD teacher", "educator", "educators", "early childhood educator",
			"teaching fellow", "mwalimu", "walimu"}},
		{"operations", []string{"operations manager", "operations officer", "operations analyst", "procurement officer",
			"procurement analyst", "office administrator", "office manager", "administrative assistant", "admin assistant",
			"administrator"}},
		// Sector categories (owner, 2026-12-04: airlines, oil and gas, the
		// sea, trucking and logistics, security services). Each holds every
		// level of its sector's work: the deckhand and the master mariner,
		// the baggage handler and the pilot, the roustabout and the
		// petroleum engineer. A sector role beats the general one starting at
		// the same word because these rules come first ("Mhudumu wa ndege"
		// is cabin crew, not a waiter).
		{"aviation", []string{"pilot", "pilots", "first officer", "co pilot", "copilot", "cabin crew",
			"flight attendant", "flight attendants", "air hostess", "air hostesses", "air steward", "air stewardess",
			"purser", "aircraft engineer", "aircraft engineers", "aircraft maintenance engineer",
			"aircraft maintenance technician", "aircraft technician", "aircraft technicians", "aircraft mechanic",
			"aircraft mechanics", "avionics technician", "avionics engineer", "licensed aircraft engineer",
			"aerospace engineer", "aeronautical engineer", "air traffic controller", "air traffic controllers",
			"flight dispatcher", "flight operations officer", "ground handling agent", "ground handler", "ground handlers",
			"ramp agent", "ramp agents", "ramp officer", "ramp handler", "baggage handler", "baggage handlers",
			"check in agent", "passenger service agent", "passenger service agents", "aviation security officer",
			"aviation security screener", "flight instructor", "loadmaster", "load controller",
			"rubani", "marubani", "mhudumu wa ndege", "wahudumu wa ndege"}},
		{"maritime", []string{"seafarer", "seafarers", "seaman", "seamen", "able seaman", "able seamen",
			"ordinary seaman", "deckhand", "deckhands", "deck hand", "deck hands", "deck officer", "deck officers",
			"deck cadet", "deck cadets", "engine cadet", "engine cadets", "deck rating", "deck ratings", "engine rating",
			"engine ratings", "bosun", "boatswain", "marine engineer", "marine engineers", "ship engineer",
			"master mariner", "ship captain", "ship master", "vessel master", "skipper", "skippers", "boat captain",
			"boat operator", "coxswain", "marine pilot", "harbour pilot", "harbor pilot", "marine surveyor",
			"naval architect", "stevedore", "stevedores", "dock worker", "dock workers", "dockworker", "dockworkers",
			"longshoreman", "longshoremen", "ship chandler", "tally clerk", "tally clerks", "reach stacker operator",
			"straddle carrier operator", "marine technician", "baharia", "mabaharia", "nahodha"}},
		{"energy", []string{"roustabout", "roustabouts", "roughneck", "roughnecks", "driller", "drillers",
			"assistant driller", "derrickman", "derrick hand", "floorman", "floorhand", "toolpusher", "tool pusher",
			"rig manager", "rig supervisor", "offshore installation manager", "drilling engineer", "drilling supervisor",
			"petroleum engineer", "petroleum engineers", "reservoir engineer", "completions engineer", "subsea engineer",
			"pipeline engineer", "pipeline technician", "wellsite geologist", "mud logger", "mudlogger",
			"well test operator", "oil production operator", "gas production operator", "refinery operator", "power plant operator",
			"geologist", "geologists", "geophysicist", "geophysicists", "geoscientist", "geoscientists",
			"miner", "miners", "mine worker", "mine workers", "underground miner", "mining engineer", "mining engineers",
			"mine surveyor", "rock blaster", "mine blaster", "shot firer", "metallurgist", "wind turbine technician",
			"lineman", "linemen", "lineworker", "lineworkers"}},
		{"logistics", []string{"warehouse assistant", "warehouse assistants", "warehouse clerk", "warehouse worker",
			"warehouse workers", "warehouse associate", "warehouse operative", "warehouse operator", "warehouse officer",
			"warehouse supervisor", "warehouse manager", "warehouse hand", "warehouse hands", "storekeeper", "store keeper", "stores clerk", "stores assistant",
			"logistics officer", "logistics coordinator", "logistics assistant", "logistician", "logisticians",
			"supply chain analyst", "freight forwarder", "freight forwarders", "freight agent", "clearing agent",
			"clearing agents", "clearing and forwarding", "customs clerk", "customs broker", "shipping clerk",
			"dispatch clerk", "dispatcher", "dispatchers", "fleet manager", "fleet coordinator", "fleet controller",
			"transport officer", "transport coordinator", "transport manager", "loader", "loaders", "truck loader",
			"order picker", "order pickers", "forklift operator", "forklift operators", "forklift driver",
			"inventory controller", "inventory clerk", "stock controller", "stock clerk"}},
		// Informal and frontline work, in English and Swahili as East
		// African ads write it ("Tunatafuta mpishi", "Askari wanahitajika").
		// Plurals are listed: ads say "Drivers wanted".
		{"agriculture", []string{"farm worker", "farm workers", "farm hand", "farm hands", "farmhand", "farmhands",
			"farm labourer", "farm labourers", "farm laborer", "farm attendant", "farm manager", "farm assistant",
			"shamba boy", "shamba", "gardener", "gardeners", "mtunza bustani", "groundsman", "herdsman", "herdsmen", "herder", "milker",
			"dairy worker", "poultry attendant", "poultry worker", "tea picker", "tea pickers", "fruit picker", "pickers",
			"agronomist", "agricultural officer", "tree surgeon", "tree surgeons", "arborist", "extension officer", "tractor driver", "tractor operator",
			"mkulima", "wakulima", "kibarua wa shamba"}},
		{"domestic-work", []string{"house help", "house helps", "househelp", "househelps", "house girl", "housegirl",
			"house maid", "housemaid", "housemaids", "maid", "maids", "nanny", "nannies", "babysitter", "au pair",
			"domestic worker", "domestic workers", "domestic staff", "domestic manager", "house manager", "housekeeper",
			"mfanyakazi wa nyumbani", "wafanyakazi wa nyumbani", "msichana wa kazi", "dada wa kazi", "yaya"}},
		// Private security, and the uniformed and intelligence services:
		// armed forces, police, prisons, intelligence agencies, fire
		// services.
		{"security", []string{"security guard", "security guards", "security officer", "security officers",
			"security personnel", "security supervisor", "guard", "guards", "night guard", "watchman", "watchmen",
			"gateman", "gatemen", "bouncer", "bouncers", "bodyguard", "bodyguards", "close protection officer",
			"CCTV operator", "CCTV operators", "patrol officer", "patrol officers",
			"soldier", "soldiers", "military officer", "army officer", "naval officer", "officer cadet", "officer cadets",
			"military cadet", "army cadet", "police cadet",
			"police officer", "police officers", "police constable", "police constables", "constable", "constables",
			"policeman", "policemen", "policewoman", "policewomen", "detective", "detectives", "criminal investigator",
			"special agent", "special agents", "intelligence officer", "intelligence officers", "intelligence analyst",
			"intelligence analysts", "counterintelligence", "prison officer", "prison officers", "prison warder",
			"warder", "warders", "corrections officer", "correctional officer", "correctional officers",
			"border patrol agent", "border guard", "emergency dispatcher", "police dispatcher", "firefighter", "firefighters", "fire fighter", "fire fighters",
			"fireman", "firemen", "peacekeeper", "peacekeepers", "ranger", "rangers", "wildlife ranger",
			"askari", "mlinzi", "walinzi", "polisi", "mwanajeshi", "wanajeshi"}},
		{"hospitality", []string{"cook", "cooks", "chef", "chefs", "sous chef", "commis chef", "kitchen staff",
			"kitchen hand", "kitchen assistant", "kitchen porter", "waiter", "waiters", "waitress", "waitresses",
			"waiting staff", "bartender", "bartenders", "barman", "barista", "baristas", "room attendant", "housekeeping", "caterer", "catering assistant", "baker", "bakers",
			"food and beverage", "dishwasher", "dishwashers", "sommelier", "concierge", "bellboy", "bellman",
			"bell attendant", "room steward", "cabin steward", "tour guide", "tour guides", "safari guide",
			"safari guides", "tour leader", "travel consultant", "travel agent",
			"mpishi", "wapishi", "mhudumu", "wahudumu"}},
		{"driving", []string{"driver", "drivers", "dereva", "madereva", "chauffeur", "chauffeurs", "boda boda",
			"boda", "motorcycle rider", "delivery rider", "delivery riders", "turn boy", "matatu conductor", "bus conductor",
			"courier", "couriers", "dispatch rider", "dispatch riders"}},
		{"construction", []string{"mason", "masons", "bricklayer", "bricklayers", "plasterer", "plasterers", "construction worker",
			"construction workers", "carpenter", "carpenters", "painter", "painters", "tiler", "tilers", "steel fixer", "foreman",
			"site foreman", "site supervisor", "mjengo", "fundi wa mjengo", "mwashi", "seremala", "fundi seremala"}},
		{"cleaning", []string{"cleaner", "cleaners", "cleaning staff", "cleaning attendant", "office cleaner", "janitor",
			"janitors", "sweeper", "sweepers", "laundry attendant", "dhobi", "garbage collector", "sanitation worker",
			"msafishaji", "wasafishaji"}},
		{"retail", []string{"shop attendant", "shop attendants", "shop assistant", "shop assistants", "shopkeeper",
			"shop keeper", "sales attendant", "sales attendants", "sales lady", "saleslady", "sales girl", "salesgirl",
			"merchandiser", "merchandisers", "store attendant", "supermarket attendant", "butchery attendant",
			"butcher", "muuzaji", "wauzaji"}},
		// Beauty before trades: "fundi nywele" is a hairdresser, not a fundi
		// of the trades (equal starts go to the earlier rule).
		{"beauty", []string{"hairdresser", "hairdressers", "hair dresser", "hairstylist", "hair stylist", "hair stylists",
			"barber", "barbers", "beautician", "beauticians", "salonist", "salonists", "nail technician", "nail technicians",
			"nail tech", "manicurist", "pedicurist", "braider", "braiders", "hair braider", "makeup artist", "make up artist",
			"makeup artists", "spa therapist", "spa therapists", "massage therapist", "massage therapists", "masseuse", "masseur",
			"beauty therapist", "beauty therapists", "esthetician", "aesthetician", "lash technician",
			"msusi", "wasusi", "kinyozi", "vinyozi", "fundi nywele"}},
		{"trades", []string{"electrician", "electricians", "electrical technician", "electrical technicians", "wireman",
			"plumber", "plumbers", "pipe fitter", "pipefitter", "welder", "welders", "fabricator", "mechanic",
			"mechanics", "auto electrician", "solar technician", "solar technicians", "solar installer", "solar installers",
			"AC technician", "air conditioning technician", "refrigeration technician", "HVAC technician",
			"tailor", "tailors", "fundi", "mafundi", "fundi bomba", "fundi umeme", "fundi wa umeme", "fundi magari",
			"fundi wa magari", "fundi cherehani", "fundi nguo", "machine operator"}},
		{"casual-labour", []string{"casual worker", "casual workers", "casual labourer", "casual labourers",
			"casual laborer", "casuals", "general worker", "general workers", "general labourer", "general labourers",
			"general laborer", "labourer", "labourers", "laborer", "laborers", "porter", "porters", "packer", "packers", "handyman", "kibarua", "vibarua"}},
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
		{"it", []string{"IT", "ict", "software", "computer", "computers", "network", "networking", "laptops", "servers", "cctv"}},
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

// jobDomainRules are the domain words of a job title (the field, not the
// role): they decide only when no role noun matches.
var jobDomainRules = []categoryRule{
	{"devops", []string{"devops", "dev ops", "infrastructure", "cybersecurity", "cloud"}},
	{"data", []string{"AI", "BI", "ML", "machine learning", "data analytics", "business intelligence", "data science"}},
	{"programming", []string{"software", "java"}},
	{"design", []string{"graphic", "graphics"}},
	{"marketing", []string{"marketing", "growth", "seo", "content", "brand", "communications"}},
	{"sales", []string{"sales", "revenue"}},
	{"finance", []string{"finance", "financial", "accounting", "accounts", "audit", "tax", "treasury"}},
	{"hr", []string{"payroll"}},
	{"legal", []string{"legal", "compliance"}},
	{"healthcare", []string{"medical", "nursing", "pharmacy", "health", "healthcare", "clinical"}},
	{"education", []string{"teaching", "early years", "education", "school"}},
	{"operations", []string{"operations", "procurement", "administration", "admin"}},
	{"aviation", []string{"aviation", "airline", "airlines", "airways", "airport", "airports", "aircraft", "aerospace", "flight"}},
	{"maritime", []string{"maritime", "marine", "vessel", "vessels", "ship", "ships", "seafaring", "harbour", "harbor",
		"port authority", "ports authority", "container terminal"}},
	{"energy", []string{"oil and gas", "oil gas", "petroleum", "oilfield", "oil field", "drilling", "offshore", "refinery",
		"petrochemical", "petrochemicals", "LNG", "geothermal", "mining", "mine", "mines", "energy",
		"power generation", "renewable energy", "renewables"}},
	{"logistics", []string{"logistics", "supply chain", "freight", "warehouse", "warehousing", "haulage", "transport"}},
	{"agriculture", []string{"agriculture", "agricultural", "farm", "farming", "agribusiness", "horticulture", "poultry", "livestock"}},
	{"hospitality", []string{"hospitality", "hotel", "restaurant", "catering", "kitchen", "resort", "resorts", "lodge",
		"tourism", "cruise"}},
	{"security", []string{"security", "police", "military", "army", "navy", "air force", "armed forces", "defence forces",
		"defense forces", "defence", "defense", "law enforcement", "peacekeeping", "prisons", "correctional",
		"intelligence service", "jeshi"}},
	{"engineering", []string{"civil engineering", "electrical engineering", "mechanical engineering", "structural engineering"}},
	{"construction", []string{"construction"}},
	{"beauty", []string{"salon", "barbershop", "barber shop", "beauty salon", "beauty parlour", "spa"}},
	{"cleaning", []string{"cleaning", "janitorial"}},
	{"retail", []string{"retail", "supermarket", "duka"}},
}

// jobRuleUnless are phrases that rule a job category out wherever they
// appear: a food security officer runs a nutrition programme, not a gate.
var jobRuleUnless = map[string][]string{
	"security": {"food security", "nutrition security", "water security", "social security", "job security", "income security",
		// Intelligence in business and computing is not an agency's.
		"business intelligence", "market intelligence", "competitive intelligence", "customer intelligence",
		"commercial intelligence", "sales intelligence", "revenue intelligence", "artificial intelligence",
		"threat intelligence"},
	// A recruitment drive of the forces or the police is their job ad, not
	// a recruiter's: "Kenya Defence Forces Recruitment", "Police
	// Recruitment 2026".
	"hr": {"defence forces", "defense forces", "armed forces", "police", "army", "military", "navy", "air force",
		"prisons service", "prisons services", "national youth service"},
	"devops": {"food security", "nutrition security", "water security"},
	"energy": {"data mining", "text mining", "process mining"},
	// Retail banking and credit are a bank's consumer business, not shops.
	"retail": {"retail banking", "retail bank", "retail banker", "retail credit", "retail lending", "retail loans",
		"retail finance", "retail insurance", "retail investor", "retail investors"},
}

// jobFallbackRules apply when a job title has neither a role nor a domain
// word: "Head of Strategy" is management, "Sales Manager" is sales.
var jobFallbackRules = []categoryRule{
	{"management", []string{"manager", "managers", "director", "vp", "vice president", "head of", "chief", "team lead",
		"supervisor", "supervisors"}},
}

// ruleTiers lists a kind's rule sets, the first that matches deciding.
func ruleTiers(kind string) [][]categoryRule {
	tiers := [][]categoryRule{categoryRules[kind]}
	if kind == "job" {
		tiers = append(tiers, jobDomainRules, jobFallbackRules)
	}
	return tiers
}

// allRules is every rule of a kind, in every tier.
func allRules(kind string) []categoryRule {
	var out []categoryRule
	for _, t := range ruleTiers(kind) {
		out = append(out, t...)
	}
	return out
}

// ClassifyCategory returns the category slug of a listing of kind from its
// texts (title, plus the kind's own descriptive attributes such as
// field_of_study or procurement_domain), or "" when no rule matches. Texts
// are tried in the order given, so a structured field passed first wins
// over the title.
func ClassifyCategory(kind string, texts ...string) string {
	if len(categoryRules[kind]) == 0 {
		return ""
	}
	for _, text := range texts {
		words := strings.FieldsFunc(text, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsNumber(r)
		})
		if len(words) == 0 {
			continue
		}
		m := matcher{words: words, shouted: len(words) > 1 && isShouted(text), leadingAcronym: kind == "job"}
		if kind == "job" {
			m.words = blankNames(words, jobIgnoredNames)
			m.phraseUnless = jobPhraseUnless
		}
		for _, tier := range ruleTiers(kind) {
			best, bestPos := "", len(words)
			for _, rule := range tier {
				if kind == "job" && m.first(jobRuleUnless[rule.slug]) >= 0 {
					continue
				}
				if pos := m.first(rule.phrases); pos >= 0 && pos < bestPos {
					best, bestPos = rule.slug, pos
				}
			}
			if best != "" {
				return best
			}
		}
	}
	return ""
}

// jobIgnoredNames are employer names that hold a role noun and appear in
// job titles: "Doctors Without Borders Driver" is a driver.
var jobIgnoredNames = []string{"doctors without borders", "medecins sans frontieres", "médecins sans frontières"}

// itArchitectWords mark an architect in IT ("Java Architect", "Data
// Platform Architect", "SAP Architect"): the bare architect rule of
// engineering does not apply to a title holding one.
var itArchitectWords = []string{"software", "data", "solution", "solutions", "enterprise", "cloud", "devops", "dev ops",
	"security", "network", "networks", "system", "systems", "IT", "ICT", "ict", "information", "platform", "platforms",
	"java", "SAP", "sap", "salesforce", "aws", "azure", "ML", "AI", "BI", "machine learning", "integration",
	"application", "applications", "technical", "infrastructure", "database", "digital", "web", "technology",
	"api", "microsoft", "oracle", "erp", "crm", "analytics", "frontend", "backend", "mobile", "ux", "ui"}

// jobPhraseUnless rules one phrase out (not its whole category) where any
// of the words given appears in the title.
var jobPhraseUnless = map[string][]string{
	"architect":  itArchitectWords,
	"architects": itArchitectWords,
	// A pilot project, programme or study is a trial, not a flight crew.
	"pilot":  pilotTrialWords,
	"pilots": pilotTrialWords,
	// A park or forest ranger is a uniformed service; a "Ranger" product
	// or a "Power Ranger" costume is not.
	"ranger":  {"product", "costume"},
	"rangers": {"product", "costume"},
	// A data or boot loader is software.
	"loader":  loaderNotFreightWords,
	"loaders": loaderNotFreightWords,
	// A data or CI pipeline is software; a data or crypto miner is not
	// underground.
	"pipeline engineer":   softwarePipelineWords,
	"pipeline technician": softwarePipelineWords,
	"miner":               {"data", "crypto", "bitcoin", "text"},
	"miners":              {"data", "crypto", "bitcoin", "text"},
}

// loaderNotFreightWords mark a loader that is software or earth-moving
// plant, not a person loading freight.
var loaderNotFreightWords = []string{"data", "boot", "bulk", "file", "software", "ETL", "backhoe", "wheel", "front",
	"skid", "excavator"}

// softwarePipelineWords mark a pipeline of software or sales, not of oil,
// gas or water.
var softwarePipelineWords = []string{"data", "CI", "CD", "ML", "build", "deployment", "software", "devops", "sales", "ETL"}

// pilotTrialWords mark "pilot" as a trial ("Pilot Project Officer").
var pilotTrialWords = []string{"project", "projects", "programme", "program", "study", "phase", "scheme", "testing",
	"trial", "initiative"}

// blankNames returns words with every occurrence of names blanked (the
// positions kept), so no rule phrase matches inside them.
func blankNames(words []string, names []string) []string {
	out, copied := words, false
	for _, n := range names {
		nw := strings.Fields(n)
		for i := 0; i+len(nw) <= len(out); i++ {
			match := true
			for j, w := range nw {
				if !strings.EqualFold(out[i+j], w) {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			if !copied {
				out, copied = append([]string(nil), words...), true
			}
			for j := range nw {
				out[i+j] = ""
			}
		}
	}
	return out
}

// matcher finds rule phrases in the words of one text.
type matcher struct {
	words []string
	// phraseUnless rules a phrase out where one of its words appears.
	phraseUnless map[string][]string
	// shouted: the text is all capitals, so a capital word is no sign of
	// an acronym; one only counts where it reads as one
	// (domain.AcronymContext: "IT EQUIPMENT", "HEAD OF IT", not "AS IT MAY
	// BE REQUIRED").
	shouted bool
	// leadingAcronym: a title-case first word may be the acronym ("It
	// Support Technician", "Ai Engineer"); never further in.
	leadingAcronym bool
}

// first returns the word index where the earliest of phrases starts, or -1.
func (m matcher) first(phrases []string) int {
	best := -1
	for _, p := range phrases {
		if u := m.phraseUnless[p]; len(u) > 0 {
			plain := m
			plain.phraseUnless = nil
			if plain.first(u) >= 0 {
				continue
			}
		}
		pw := strings.Fields(p)
		for i := 0; i+len(pw) <= len(m.words) && (best < 0 || i < best); i++ {
			if m.at(i, pw) {
				best = i
				break
			}
		}
	}
	return best
}

func (m matcher) at(start int, phrase []string) bool {
	for j, p := range phrase {
		i := start + j
		w := m.words[i]
		if !strings.EqualFold(w, p) {
			return false
		}
		if !isAcronym(p) {
			continue
		}
		switch {
		case m.shouted:
			if !domain.AcronymContext(m.words, i) {
				return false
			}
		case w == strings.ToUpper(w):
		case m.leadingAcronym && i == 0:
		default:
			return false // the lower-case word, not the acronym
		}
	}
	return true
}

// isAcronym: a rule word written in capitals (IT, AI, BI).
func isAcronym(p string) bool {
	return len(p) > 1 && p == strings.ToUpper(p) && p != strings.ToLower(p)
}

// isShouted reports whether text has letters and none in lower case.
func isShouted(text string) bool {
	letters := false
	for _, r := range text {
		if unicode.IsLetter(r) {
			if unicode.IsLower(r) {
				return false
			}
			letters = true
		}
	}
	return letters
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
	for _, r := range allRules(kind) {
		if r.slug == slug {
			return slug
		}
	}
	return ClassifyCategory(kind, label)
}
