package domain

import "testing"

func TestCleanTitle(t *testing.T) {
	cases := []struct{ in, want string }{
		// Entities, including double escaping, decode once to text.
		{"IT OFFICER – SOFTWARE DEVELOPMENT &amp; DIGITAL TRANSFORMATION", "IT Officer – Software Development & Digital Transformation"},
		{"Sales &amp;amp; Marketing Lead", "Sales & Marketing Lead"},
		{"R&amp;D Engineer", "R&D Engineer"},
		{"Chef&nbsp;de&nbsp;Partie", "Chef de Partie"},
		{"Data &#39;Ninja&#39;", "Data 'Ninja'"},
		{"  Spaced\tout   title ", "Spaced out title"},
		// Shouted titles recase; acronyms and small words behave.
		{"ACCOUNTANT", "Accountant"},
		{"HEAD OF HR AND ADMINISTRATION", "Head of HR and Administration"},
		{"SENIOR ICT OFFICER (KRA)", "Senior ICT Officer (KRA)"},
		{"BUS DRIVER", "Bus Driver"},
		{"USAID KENYA PROGRAMME MANAGER", "USAID Kenya Programme Manager"},
		{"MANAGER'S ASSISTANT", "Manager's Assistant"},
		{"FULL-TIME NURSE II", "Full-Time Nurse II"},
		{"OFFICER – THE FINANCE DESK", "Officer – The Finance Desk"},
		{"SECURITY GUARDS(45),Supervisors(02)", "Security Guards(45),Supervisors(02)"},
		{"ÉLECTRICIEN CHANTIER", "Électricien Chantier"},
		{"PROJECT CO-ORDINATOR", "Project Co-Ordinator"},
		{"NON-PROFIT PRE-SALES LEAD", "Non-Profit Pre-Sales Lead"},
		{"RESPONSABLE DES VENTES ET DU MARKETING", "Responsable des Ventes et du Marketing"},
		{"CHEF DE PARTIE", "Chef de Partie"},
		{"TÉCNICO DE VENDAS E MARKETING", "Técnico de Vendas e Marketing"},
		{"CAR WASH ATTENDANT", "Car Wash Attendant"},
		{"SCHOOL MEAL COORDINATOR", "School Meal Coordinator"},
		{"SALES REP", "Sales Rep"},
		{"VET OFFICER", "Vet Officer"},
		{"SR. ACCOUNTANT", "Sr. Accountant"},
		{"HSE-OFFICER", "HSE-Officer"},
		// In a shouted title IT is the acronym only next to a technology noun.
		{"SUPPLY OF GOODS AS IT MAY BE REQUIRED", "Supply of Goods as It May Be Required"},
		{"SUPPLY OF IT EQUIPMENT", "Supply of IT Equipment"},
		{"IT OFFICER", "IT Officer"},
		{"HEAD OF IT", "Head of IT"},
		{"HEAD OF IT AND ADMINISTRATION", "Head of IT and Administration"},
		{"RENOVATION AND PAINTING IT", "Renovation and Painting It"},
		// Normal or acronym-heavy titles are left alone.
		{"Senior QA Engineer (AWS, GCP)", "Senior QA Engineer (AWS, GCP)"},
		{"Head of ICT", "Head of ICT"},
		{"NGO", "NGO"},
		{"iOS Developer", "iOS Developer"},
		{"Marketing Manager - EMEA REGION", "Marketing Manager - EMEA REGION"},
		{"", ""},
	}
	for _, c := range cases {
		if got := CleanTitle(c.in); got != c.want {
			t.Errorf("CleanTitle(%q) = %q, want %q", c.in, got, c.want)
		}
		if again := CleanTitle(CleanTitle(c.in)); again != CleanTitle(c.in) {
			t.Errorf("CleanTitle not idempotent on %q: %q", c.in, again)
		}
	}
}
