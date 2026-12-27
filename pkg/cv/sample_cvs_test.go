package cv

import "github.com/stawi-opportunities/opportunities/pkg/extraction"

// sampleCV is one person's CV and the job they want.
type sampleCV struct {
	name   string
	role   string
	text   string
	fields *extraction.CVFields
}

type job = extraction.WorkHistoryEntry

var nurseCV = sampleCV{
	name: "nurse", role: "Registered nurse",
	text: `Amina Yusuf
Profile
Registered nurse with seven years of ward and community health work.
Skills
Triage, wound care, infection control, patient records, immunisation, team leadership, basic life support
Work experience
Registered nurse, City General Hospital, 2021 to present
Care for 24 patients a shift on a surgical ward.
Lead a team of 5 nurses on night duty.
Keep patient records up to date for every admission.
Community health nurse, Hillside Health Centre, 2018 to 2021
Vaccinated 60 children a week at outreach clinics.
Treated wounds and checked blood pressure for walk-in patients.
Education
Diploma in Nursing, National School of Nursing, 2018`,
	fields: &extraction.CVFields{
		CurrentTitle: "Registered nurse",
		StrongSkills: []string{"triage", "wound care", "infection control", "patient records", "immunisation", "team leadership", "basic life support"},
		WorkHistory: []job{
			{Title: "Registered nurse", Company: "City General Hospital", StartDate: "2021", EndDate: "present",
				Summary: "Care for 24 patients a shift on a surgical ward.\nLead a team of 5 nurses on night duty.\nKeep patient records up to date for every admission."},
			{Title: "Community health nurse", Company: "Hillside Health Centre", StartDate: "2018", EndDate: "2021",
				Summary: "Vaccinated 60 children a week at outreach clinics.\nTreated wounds and checked blood pressure for walk-in patients."},
		},
		EducationHistory: []extraction.EducationEntry{{School: "National School of Nursing", Degree: "Diploma", Field: "Nursing", EndDate: "2018"}},
	},
}

var sampleCVs = []sampleCV{
	nurseCV,
	{
		name: "software engineer", role: "Software Engineer",
		text: `Mateo Silva
Summary
Backend engineer with six years building payment services.
Skills
Go, PostgreSQL, Redis, Docker, AWS, REST APIs, Git, automated testing
Experience
Software engineer, Pagos SA, 2021 to present
Built a payments API that handles 2 million requests a day.
Reduced failed payments by 30% by rewriting the retry logic.
Set up automatic releases with GitHub Actions for 12 services.
Junior developer, WebShop, 2018 to 2021
Developed order screens in React for 40 shops.
Education
BSc Computer Science, 2018`,
		fields: &extraction.CVFields{
			CurrentTitle: "Software engineer", StrongSkills: []string{"Go", "PostgreSQL", "Docker", "AWS"},
			WorkHistory: []job{
				{Title: "Software engineer", Company: "Pagos SA", StartDate: "2021", EndDate: "present",
					Summary: "Built a payments API that handles 2 million requests a day.\nReduced failed payments by 30% by rewriting the retry logic.\nSet up automatic releases with GitHub Actions for 12 services."},
				{Title: "Junior developer", Company: "WebShop", StartDate: "2018", EndDate: "2021",
					Summary: "Developed order screens in React for 40 shops."},
			},
		},
	},
	{
		name: "driver", role: "Truck driver",
		text: `Joseph Okello
About me
Truck driver with nine years on long distance and city routes. No accidents.
Skills
Heavy trucks and trailers, defensive driving, daily vehicle checks, small repairs, GPS
Work experience
Truck driver, Lake Haulage, 2019 to present
Drive a 30-tonne trailer on cross border routes, 4 trips a month.
Check tyres, oil and brakes before each trip.
Keep the log book and delivery notes.
Delivery driver, Town Dairy, 2015 to 2019
Delivered milk to 45 shops every morning.
Education
Secondary school certificate, 2012
Driving licence class C and CE, valid to 2029`,
		fields: &extraction.CVFields{
			CurrentTitle: "Truck driver", StrongSkills: []string{"heavy trucks", "defensive driving"},
			WorkHistory: []job{
				{Title: "Truck driver", Company: "Lake Haulage", StartDate: "2019", EndDate: "present",
					Summary: "Drive a 30-tonne trailer on cross border routes, 4 trips a month.\nCheck tyres, oil and brakes before each trip.\nKeep the log book and delivery notes."},
				{Title: "Delivery driver", Company: "Town Dairy", StartDate: "2015", EndDate: "2019", Summary: "Delivered milk to 45 shops every morning."},
			},
		},
	},
	{
		name: "cook", role: "Mpishi",
		text: `Grace Achieng
Profile
Cook with eight years in hotel and school kitchens.
Skills
Local and Indian dishes, baking bread and cakes, food hygiene, menu planning, buying fresh food at the market
Work experience
Head cook, Lakeside Hotel, 2019 to present
Cook lunch and dinner for 120 guests a day.
Trained 4 junior cooks on food safety and kitchen equipment.
Plan the weekly menu and keep food waste low.
School cook, Hope Primary School, 2016 to 2019
Cooked lunch for 400 children every school day.
Education
Certificate in catering, 2015`,
		fields: &extraction.CVFields{
			CurrentTitle: "Head cook", StrongSkills: []string{"baking", "menu planning", "food hygiene"},
			WorkHistory: []job{
				{Title: "Head cook", Company: "Lakeside Hotel", StartDate: "2019", EndDate: "present",
					Summary: "Cook lunch and dinner for 120 guests a day.\nTrained 4 junior cooks on food safety and kitchen equipment.\nPlan the weekly menu and keep food waste low."},
				{Title: "School cook", Company: "Hope Primary School", StartDate: "2016", EndDate: "2019", Summary: "Cooked lunch for 400 children every school day."},
			},
		},
	},
	{
		name: "farm worker", role: "Farm worker",
		text: `Suresh Kumar
About me
Farm worker with ten years on vegetable and dairy farms.
Skills
Planting, weeding, harvesting, spraying, drip irrigation, milking, driving a tractor
Work experience
Farm worker, Green Valley Farm, 2018 to present
Plant and harvest 6 acres of tomatoes and beans each season.
Spray crops against pests and wear protective clothing.
Milk 12 cows twice a day.
Farm hand, Patel Dairy, 2014 to 2018
Fed and cleaned 40 cows.
Education
Primary school, 2005`,
		fields: &extraction.CVFields{
			CurrentTitle: "Farm worker", StrongSkills: []string{"planting", "harvesting", "milking"},
			WorkHistory: []job{
				{Title: "Farm worker", Company: "Green Valley Farm", StartDate: "2018", EndDate: "present",
					Summary: "Plant and harvest 6 acres of tomatoes and beans each season.\nSpray crops against pests and wear protective clothing.\nMilk 12 cows twice a day."},
				{Title: "Farm hand", Company: "Patel Dairy", StartDate: "2014", EndDate: "2018", Summary: "Fed and cleaned 40 cows."},
			},
		},
	},
	{
		name: "teacher", role: "Primary school teacher",
		text: `Linh Tran
Profile
Primary school teacher with six years in public and private schools.
Skills
Lesson planning, classroom management, reading and mathematics, talking with parents
Work experience
Class teacher, Sunrise Primary School, 2020 to present
Teach English and mathematics to 38 pupils in year 4.
Raised the reading pass rate from 60% to 85% in two years.
Run the school drama club.
Assistant teacher, Little Stars School, 2018 to 2020
Marked tests and gave extra lessons to 10 pupils who were behind.
Education
Bachelor of Education, 2018`,
		fields: &extraction.CVFields{
			CurrentTitle: "Class teacher", StrongSkills: []string{"lesson planning", "classroom management"},
			WorkHistory: []job{
				{Title: "Class teacher", Company: "Sunrise Primary School", StartDate: "2020", EndDate: "present",
					Summary: "Teach English and mathematics to 38 pupils in year 4.\nRaised the reading pass rate from 60% to 85% in two years.\nRun the school drama club."},
				{Title: "Assistant teacher", Company: "Little Stars School", StartDate: "2018", EndDate: "2020", Summary: "Marked tests and gave extra lessons to 10 pupils who were behind."},
			},
		},
	},
	{
		name: "unknown role", role: "Falconer",
		text: `Omar Haddad
Profile
Falconer with twelve years training birds of prey for shows and for keeping airfields clear.
Skills
Training falcons, bird health, flying displays, guiding visitors
Work experience
Falconer, Desert Sky Centre, 2016 to present
Trained 14 falcons and flew two shows a day for 200 visitors.
Cleared birds from a runway every morning.
Assistant falconer, Royal Mews, 2012 to 2016
Fed and weighed 30 birds each day.
Education
Secondary school, 2010`,
		fields: &extraction.CVFields{
			CurrentTitle: "Falconer", StrongSkills: []string{"training falcons", "bird health"},
			WorkHistory: []job{
				{Title: "Falconer", Company: "Desert Sky Centre", StartDate: "2016", EndDate: "present",
					Summary: "Trained 14 falcons and flew two shows a day for 200 visitors.\nCleared birds from a runway every morning."},
				{Title: "Assistant falconer", Company: "Royal Mews", StartDate: "2012", EndDate: "2016", Summary: "Fed and weighed 30 birds each day."},
			},
		},
	},
}

// weakCVs must keep a low score: they say next to nothing about the job.
var weakCVs = []sampleCV{
	{
		name: "weak nurse", role: "Registered nurse",
		text: "Peter. I am a hardworking and honest person looking for a job. I can work under pressure. Responsible for many duties.",
		fields: &extraction.CVFields{
			CurrentTitle: "Nurse",
			WorkHistory:  []job{{Title: "Shop attendant", Company: "Corner shop", Summary: "Responsible for duties given.\nHelped the boss."}},
		},
	},
	{
		name: "weak driver", role: "Driver",
		text:   "John. I want any job. I am honest and I learn fast.",
		fields: &extraction.CVFields{},
	},
	{
		name: "software engineer who wants to be a nurse", role: "Registered nurse",
		text: sampleCVText("software engineer"), fields: sampleFields("software engineer"),
	},
}

func sampleCVText(name string) string { return sampleNamed(name).text }

func sampleFields(name string) *extraction.CVFields { return sampleNamed(name).fields }

func sampleNamed(name string) sampleCV {
	for _, c := range sampleCVs {
		if c.name == name {
			return c
		}
	}
	panic("no sample CV " + name)
}
