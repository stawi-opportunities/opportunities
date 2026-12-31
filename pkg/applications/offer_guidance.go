package applications

import "strings"

// OfferInput holds the offer components the candidate recorded. Empty fields
// mean the candidate did not provide them; nothing is inferred.
type OfferInput struct {
	JobTitle   string
	Employer   string
	BaseSalary string
	Bonus      string
	Equity     string
	Benefits   string
	Location   string
	StartDate  string
	Currency   string
	Notes      string
}

// OfferGuidance is deterministic negotiation guidance grounded only in the
// candidate's recorded offer and application facts.
type OfferGuidance struct {
	Disclaimer          string          `json:"disclaimer"`
	Facts               []BriefFact     `json:"facts"`
	Missing             []string        `json:"missing"`
	TypicallyNegotiable []string        `json:"typically_negotiable"`
	UsuallyFixed        []string        `json:"usually_fixed"`
	QuestionsToAsk      []QuestionToAsk `json:"questions_to_ask"`
	Script              string          `json:"script"`
	MarketDataNote      string          `json:"market_data_note"`
}

// GenerateOfferGuidance explains what is usually negotiable and gives a
// short script. It is guidance, not legal or financial advice, and it never
// invents market salary figures.
func GenerateOfferGuidance(in OfferInput) OfferGuidance {
	out := OfferGuidance{
		Disclaimer: "General guidance only — not legal or financial advice. It uses only the offer details you entered; Stawi has not verified them and does not guarantee any negotiation outcome.",
		Facts:      []BriefFact{},
		Missing:    []string{},
		TypicallyNegotiable: []string{
			"Base salary, where the employer has room within its salary band.",
			"Start date, especially if you need to give notice or relocate.",
			"Sign-on bonus or a one-off payment, where the employer offers them.",
			"Equity or bonus terms, where they are part of the offer.",
			"Benefits and flexible working arrangements, where the employer allows a choice.",
		},
		UsuallyFixed: []string{
			"Pay scales set by a published grade or collective agreement.",
			"Statutory benefits and legally required contributions.",
			"Standard probation or notice terms set for everyone in the role.",
		},
		MarketDataNote: "No market salary estimate is shown: no reliable salary source is available for this role, so Stawi does not invent a range. Compare with your own research and any figures the employer shared.",
		QuestionsToAsk: []QuestionToAsk{
			{Question: "Could you send the full offer — base salary, bonus, equity, benefits and start date — in writing?", Why: "Written terms let you check the details before deciding.", Basis: "inference"},
			{Question: "Which parts of the offer are fixed by the role's salary band, and which are open to discussion?", Why: "Helps you focus a negotiation on things that can actually change.", Basis: "inference"},
			{Question: "How and when are bonuses reviewed, and what are the conditions?", Why: "Bonus figures can depend on performance or company results.", Basis: "inference"},
			{Question: "When would you like a decision, and can the start date be adjusted?", Why: "Clarifies timing without pressure.", Basis: "inference"},
		},
	}
	if title := strings.TrimSpace(in.JobTitle); title != "" {
		out.Facts = append(out.Facts, BriefFact{Label: "Role", Value: title, Source: "application_record"})
	} else {
		out.Missing = append(out.Missing, "Job title is not recorded; the script refers to the role without naming it.")
	}
	if emp := strings.TrimSpace(in.Employer); emp != "" {
		out.Facts = append(out.Facts, BriefFact{Label: "Employer", Value: emp, Source: "application_record"})
	} else {
		out.Missing = append(out.Missing, "Employer name is not recorded.")
	}
	addField := func(label, value, missing string) {
		if value = strings.TrimSpace(value); value != "" {
			out.Facts = append(out.Facts, BriefFact{Label: label, Value: value, Source: "candidate_entered_offer"})
		} else {
			out.Missing = append(out.Missing, missing)
		}
	}
	base := strings.TrimSpace(in.BaseSalary)
	currency := strings.TrimSpace(in.Currency)
	baseWithCurrency := base
	if baseWithCurrency != "" && currency != "" && !strings.Contains(strings.ToLower(base), strings.ToLower(currency)) {
		baseWithCurrency = currency + " " + baseWithCurrency
	}
	addField("Base salary", baseWithCurrency, "Base salary was not entered.")
	addField("Bonus", in.Bonus, "Bonus was not entered.")
	addField("Equity", in.Equity, "Equity was not entered.")
	addField("Benefits", in.Benefits, "Benefits were not entered.")
	addField("Location", in.Location, "Work location was not entered.")
	addField("Start date", in.StartDate, "Start date was not entered.")
	if strings.TrimSpace(in.Notes) != "" {
		out.Facts = append(out.Facts, BriefFact{Label: "Your notes", Value: strings.TrimSpace(in.Notes), Source: "candidate_entered_offer"})
	}

	var b strings.Builder
	b.WriteString("Thank you for offering me ")
	if title := strings.TrimSpace(in.JobTitle); title != "" {
		b.WriteString("the " + title + " role")
		if emp := strings.TrimSpace(in.Employer); emp != "" {
			b.WriteString(" at " + emp)
		}
	} else if emp := strings.TrimSpace(in.Employer); emp != "" {
		b.WriteString("the role at " + emp)
	} else {
		b.WriteString("the role")
	}
	b.WriteString(". I am very interested in the opportunity and appreciate the time your team has taken.")
	if baseWithCurrency != "" {
		b.WriteString(" The offer I have records a base salary of " + baseWithCurrency + ".")
	} else {
		b.WriteString(" I would like to confirm the full compensation details in writing before responding.")
	}
	if start := strings.TrimSpace(in.StartDate); start != "" {
		b.WriteString(" I have noted the proposed start date of " + start + ".")
	}
	b.WriteString(" I would like to discuss [the part of the offer you want to negotiate] and understand what is possible. Would you be open to a short conversation?\n\nThank you again for your time.\n\nKind regards,\n[Your name]")
	out.Script = b.String()
	return out
}

// OfferDraft is a grounded acceptance, negotiation or decline message draft.
type OfferDraft struct {
	Kind    string   `json:"kind"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
	Facts   []string `json:"facts"`
	Missing []string `json:"missing"`
}

// GenerateOfferDraft builds an acceptance, negotiation or decline message
// from the application and recorded offer facts. Every unknown stays as a
// clear placeholder; nothing is invented or sent.
func GenerateOfferDraft(kind string, in OfferInput) OfferDraft {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		kind = "negotiate"
	}
	title := strings.TrimSpace(in.JobTitle)
	employer := strings.TrimSpace(in.Employer)
	rolePhrase := "the role"
	if title != "" {
		rolePhrase = "the " + title + " role"
	}
	if employer != "" {
		rolePhrase += " at " + employer
	}
	out := OfferDraft{Kind: "offer_" + kind, Facts: []string{}, Missing: []string{}}
	if title != "" {
		out.Facts = append(out.Facts, "Role: "+title)
	} else {
		out.Missing = append(out.Missing, "Job title was not recorded.")
	}
	if employer != "" {
		out.Facts = append(out.Facts, "Employer: "+employer)
	} else {
		out.Missing = append(out.Missing, "Employer name was not recorded.")
	}
	base := strings.TrimSpace(in.BaseSalary)
	currency := strings.TrimSpace(in.Currency)
	baseWithCurrency := base
	if base != "" && currency != "" && !strings.Contains(strings.ToLower(base), strings.ToLower(currency)) {
		baseWithCurrency = currency + " " + base
	}
	if baseWithCurrency != "" {
		out.Facts = append(out.Facts, "Base salary on record: "+baseWithCurrency)
	}
	start := strings.TrimSpace(in.StartDate)
	if start != "" {
		out.Facts = append(out.Facts, "Start date on record: "+start)
	}
	out.Missing = append(out.Missing, "Your name and contact details are not added automatically; add them before sending.")

	switch kind {
	case "accept":
		out.Subject = "Accepting " + rolePhrase
		out.Missing = append(out.Missing, "Confirm the start date and any remaining conditions in writing before sending.")
		body := "Hello" + employerGreeting(employer) + ",\n\nThank you for offering me " + rolePhrase + ". I am pleased to accept the offer"
		if start != "" {
			body += " with the recorded start date of " + start
		} else {
			body += " with the start date of [your confirmed start date]"
			out.Missing = append(out.Missing, "Start date was not entered; the draft uses a placeholder.")
		}
		body += "."
		if baseWithCurrency != "" {
			body += " I understand the base salary to be " + baseWithCurrency + "; please let me know if that needs correcting."
		} else {
			body += " Please send the full written terms so I can check the details before signing."
		}
		body += "\n\nThank you for the opportunity. I look forward to the next steps.\n\nKind regards,\n[Your name]"
		out.Body = body
	case "decline":
		out.Subject = "Declining " + rolePhrase
		out.Body = "Hello" + employerGreeting(employer) + ",\n\nThank you for offering me " + rolePhrase + ". After careful thought I have decided to decline the offer.\n\nI appreciate the time you and your team spent with me and wish you well in filling the role.\n\nKind regards,\n[Your name]"
		out.Missing = append(out.Missing, "The draft does not invent a reason for declining; add one only if you want to.")
	default:
		out.Kind = "offer_negotiate"
		out.Subject = "Regarding " + rolePhrase + " offer"
		out.Missing = append(out.Missing, "Replace [your proposed figure] and any other placeholders with details you decide to share; no counter-offer is invented.")
		body := "Hello" + employerGreeting(employer) + ",\n\nThank you for offering me " + rolePhrase + ". I am very interested in the role and would like to discuss one part of the offer.\n\n"
		if baseWithCurrency != "" {
			body += "The offer I received lists a base salary of " + baseWithCurrency + ". I would like to discuss whether this could be reviewed to [your proposed figure].\n\n"
		} else {
			body += "I would like to discuss [the item you want to negotiate] and whether [your proposed figure] is possible.\n\n"
		}
		if start != "" {
			body += "I have noted the proposed start date of " + start + "; I would also like to confirm that date works.\n\n"
		}
		body += "I remain excited about the opportunity and would appreciate the chance to talk this through.\n\nKind regards,\n[Your name]"
		out.Body = body
	}
	return out
}

func employerGreeting(employer string) string {
	if strings.TrimSpace(employer) == "" {
		return ""
	}
	return " " + strings.TrimSpace(employer) + " team"
}
