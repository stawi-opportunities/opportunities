package destination

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
)

// atsAPI is a public ATS API that serves one posting.
type atsAPI struct {
	// Name is the platform ("greenhouse").
	Name string
	// URL is the API request; Accept its content type.
	URL, Accept string
	// ID identifies the posting within the API answer.
	ID string
	// Parse reads the answer. found=false: the posting is not (or no
	// longer) on the board.
	Parse func(body []byte, id string) (p *Posting, found bool, err error)
}

var (
	greenhouseHostRe = regexp.MustCompile(`^(boards|job-boards)(\.eu)?\.greenhouse\.io$`)
	workdayHostRe    = regexp.MustCompile(`^([a-z0-9-]+)\.(wd\d+)\.myworkdayjobs\.com$`)
	localeSegRe      = regexp.MustCompile(`^[a-z]{2}(-[A-Za-z]{2})?$`)
	numericPrefixRe  = regexp.MustCompile(`^(\d+)`)
)

// detectATSAPI maps a posting URL on a known ATS to its public API, or
// returns nil. Platforms without a public per-posting API (Teamtailor,
// join.com, Breezy, ...) publish JSON-LD on the page instead.
func detectATSAPI(u *url.URL) *atsAPI {
	host := strings.ToLower(u.Hostname())
	segs := strings.FieldsFunc(u.Path, func(r rune) bool { return r == '/' })
	q := u.Query()
	switch {
	case greenhouseHostRe.MatchString(host):
		board, id := "", ""
		if len(segs) >= 3 && segs[1] == "jobs" {
			board, id = segs[0], numericPrefix(segs[2])
		} else if q.Get("for") != "" && q.Get("token") != "" { // embed/job_app?for=board&token=id
			board, id = q.Get("for"), numericPrefix(q.Get("token"))
		}
		if board == "" || id == "" || strings.Contains(host, ".eu.") {
			// EU boards are served by a separate API; their pages carry JSON-LD.
			return nil
		}
		return &atsAPI{Name: "greenhouse", URL: "https://boards-api.greenhouse.io/v1/boards/" + url.PathEscape(board) + "/jobs/" + id,
			Accept: "application/json", ID: id, Parse: parseGreenhouse}
	case host == "jobs.lever.co" || host == "jobs.eu.lever.co":
		if len(segs) < 2 {
			return nil
		}
		api := "https://api.lever.co/v0/postings/"
		if host == "jobs.eu.lever.co" {
			api = "https://api.eu.lever.co/v0/postings/"
		}
		return &atsAPI{Name: "lever", URL: api + url.PathEscape(segs[0]) + "/" + url.PathEscape(segs[1]),
			Accept: "application/json", ID: segs[1], Parse: parseLever}
	case host == "apply.workable.com":
		// /{account}/j/{shortcode}/
		if len(segs) >= 3 && segs[1] == "j" {
			return &atsAPI{Name: "workable", URL: "https://apply.workable.com/api/v2/accounts/" + url.PathEscape(segs[0]) + "/jobs/" + url.PathEscape(segs[2]),
				Accept: "application/json", ID: segs[2], Parse: parseWorkable}
		}
	case host == "jobs.smartrecruiters.com" || host == "careers.smartrecruiters.com":
		if len(segs) >= 2 {
			if id := numericPrefix(segs[1]); id != "" {
				return &atsAPI{Name: "smartrecruiters", URL: "https://api.smartrecruiters.com/v1/companies/" + url.PathEscape(segs[0]) + "/postings/" + id,
					Accept: "application/json", ID: id, Parse: parseSmartRecruiters}
			}
		}
	case host == "jobs.ashbyhq.com":
		if len(segs) >= 2 {
			return &atsAPI{Name: "ashby", URL: "https://api.ashbyhq.com/posting-api/job-board/" + url.PathEscape(segs[0]) + "?includeCompensation=true",
				Accept: "application/json", ID: segs[1], Parse: parseAshby}
		}
	case strings.HasSuffix(host, ".bamboohr.com"):
		// /careers/{id} or /jobs/view.php?id={id}
		id := ""
		if len(segs) >= 2 && segs[0] == "careers" {
			id = numericPrefix(segs[1])
		} else if q.Get("id") != "" {
			id = numericPrefix(q.Get("id"))
		}
		if id != "" {
			return &atsAPI{Name: "bamboohr", URL: "https://" + host + "/careers/" + id + "/detail",
				Accept: "application/json", ID: id, Parse: parseBambooHR}
		}
	case strings.HasSuffix(host, ".recruitee.com"):
		// /o/{slug}
		if len(segs) >= 2 && segs[0] == "o" {
			return &atsAPI{Name: "recruitee", URL: "https://" + host + "/api/offers/" + url.PathEscape(segs[1]),
				Accept: "application/json", ID: segs[1], Parse: parseRecruitee}
		}
	case strings.HasSuffix(host, ".jobs.personio.de") || strings.HasSuffix(host, ".jobs.personio.com"):
		// /job/{id}
		if len(segs) >= 2 && segs[0] == "job" {
			if id := numericPrefix(segs[1]); id != "" {
				return &atsAPI{Name: "personio", URL: "https://" + host + "/xml?language=en",
					Accept: "application/xml,text/xml", ID: id, Parse: parsePersonio}
			}
		}
	case workdayHostRe.MatchString(host):
		// /{locale?}/{site}/job/{location}/{title_reqid}
		m := workdayHostRe.FindStringSubmatch(host)
		if len(segs) > 0 && localeSegRe.MatchString(segs[0]) {
			segs = segs[1:]
		}
		if len(segs) >= 3 && segs[1] == "job" {
			rest := strings.Join(segs[2:], "/")
			return &atsAPI{Name: "workday", URL: "https://" + host + "/wday/cxs/" + m[1] + "/" + segs[0] + "/job/" + rest,
				Accept: "application/json", ID: rest, Parse: parseWorkday}
		}
	}
	return nil
}

func numericPrefix(s string) string { return numericPrefixRe.FindString(s) }

func decode(body []byte, v any) error {
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("decode ats answer: %w", err)
	}
	return nil
}

// section renders a titled block of an ATS description.
func section(title, body string) string {
	body = strings.TrimSpace(body)
	if body == "" {
		return ""
	}
	if title == "" {
		return body
	}
	return "<h3>" + html.EscapeString(title) + "</h3>" + body
}

func joinSections(parts ...string) string {
	var out []string
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

// splitLocation splits "Nairobi, Kenya" into city and country.
func splitLocation(s string) (city, region, country string) {
	parts := strings.Split(s, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	switch len(parts) {
	case 0:
		return "", "", ""
	case 1:
		if c := normCountry(parts[0]); c != "" {
			return "", "", c
		}
		return parts[0], "", ""
	case 2:
		return parts[0], "", normCountry(parts[1])
	default:
		return parts[0], parts[1], normCountry(parts[len(parts)-1])
	}
}

func parseGreenhouse(body []byte, _ string) (*Posting, bool, error) {
	var v struct {
		Title       string `json:"title"`
		Content     string `json:"content"`
		AbsoluteURL string `json:"absolute_url"`
		CompanyName string `json:"company_name"`
		Location    struct {
			Name string `json:"name"`
		} `json:"location"`
		FirstPublished string `json:"first_published"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	if v.Title == "" {
		return nil, false, nil
	}
	p := &Posting{Method: "ats:greenhouse", Title: v.Title, Company: v.CompanyName,
		DescriptionHTML: cleanDescription(html.UnescapeString(v.Content)), ApplyURL: v.AbsoluteURL,
		PostedAt: parseTime(v.FirstPublished)}
	p.City, p.Region, p.Country = splitLocation(v.Location.Name)
	p.Remote = strings.Contains(strings.ToLower(v.Location.Name), "remote")
	return p, true, nil
}

func parseLever(body []byte, _ string) (*Posting, bool, error) {
	var v struct {
		Text       string `json:"text"`
		Categories struct {
			Location   string `json:"location"`
			Commitment string `json:"commitment"`
		} `json:"categories"`
		Country     string `json:"country"`
		Description string `json:"description"`
		Lists       []struct {
			Text    string `json:"text"`
			Content string `json:"content"`
		} `json:"lists"`
		Additional    string `json:"additional"`
		HostedURL     string `json:"hostedUrl"`
		ApplyURL      string `json:"applyUrl"`
		WorkplaceType string `json:"workplaceType"`
		CreatedAt     int64  `json:"createdAt"`
		SalaryRange   *struct {
			Min      float64 `json:"min"`
			Max      float64 `json:"max"`
			Currency string  `json:"currency"`
		} `json:"salaryRange"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	if v.Text == "" {
		return nil, false, nil
	}
	parts := []string{v.Description}
	for _, l := range v.Lists {
		parts = append(parts, section(l.Text, "<ul>"+l.Content+"</ul>"))
	}
	parts = append(parts, v.Additional)
	p := &Posting{Method: "ats:lever", Title: v.Text, DescriptionHTML: cleanDescription(joinSections(parts...)),
		ApplyURL: v.HostedURL, Remote: strings.EqualFold(v.WorkplaceType, "remote")}
	p.City, p.Region, p.Country = splitLocation(v.Categories.Location)
	if c := normCountry(v.Country); c != "" {
		p.Country = c
	}
	if v.SalaryRange != nil {
		p.SalaryMin, p.SalaryMax, p.Currency = v.SalaryRange.Min, v.SalaryRange.Max, strings.ToUpper(v.SalaryRange.Currency)
	}
	return p, true, nil
}

func parseWorkable(body []byte, _ string) (*Posting, bool, error) {
	var v struct {
		Title        string `json:"title"`
		Description  string `json:"description"`
		Requirements string `json:"requirements"`
		Benefits     string `json:"benefits"`
		Remote       bool   `json:"remote"`
		State        string `json:"state"`
		Location     struct {
			City        string `json:"city"`
			Region      string `json:"region"`
			CountryCode string `json:"countryCode"`
		} `json:"location"`
		Published string `json:"published"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	if v.Title == "" {
		return nil, false, nil
	}
	p := &Posting{Method: "ats:workable", Title: v.Title, Remote: v.Remote,
		DescriptionHTML: cleanDescription(joinSections(v.Description, section("Requirements", v.Requirements), section("Benefits", v.Benefits))),
		City:            v.Location.City, Region: v.Location.Region, Country: normCountry(v.Location.CountryCode),
		PostedAt: parseTime(v.Published)}
	if s := strings.ToLower(v.State); s != "" && s != "published" {
		p.Closed, p.ClosedReason = true, "workable state "+s
	}
	return p, true, nil
}

func parseSmartRecruiters(body []byte, _ string) (*Posting, bool, error) {
	type sec struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	var v struct {
		Name    string `json:"name"`
		Active  *bool  `json:"active"`
		Company struct {
			Name string `json:"name"`
		} `json:"company"`
		Location struct {
			City    string `json:"city"`
			Region  string `json:"region"`
			Country string `json:"country"`
			Remote  bool   `json:"remote"`
		} `json:"location"`
		JobAd struct {
			Sections struct {
				CompanyDescription    sec `json:"companyDescription"`
				JobDescription        sec `json:"jobDescription"`
				Qualifications        sec `json:"qualifications"`
				AdditionalInformation sec `json:"additionalInformation"`
			} `json:"sections"`
		} `json:"jobAd"`
		ReleasedDate string `json:"releasedDate"`
		PostingURL   string `json:"postingUrl"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	if v.Name == "" {
		return nil, false, nil
	}
	s := v.JobAd.Sections
	p := &Posting{Method: "ats:smartrecruiters", Title: v.Name, Company: v.Company.Name,
		DescriptionHTML: cleanDescription(joinSections(section(s.JobDescription.Title, s.JobDescription.Text),
			section(s.Qualifications.Title, s.Qualifications.Text), section(s.AdditionalInformation.Title, s.AdditionalInformation.Text),
			section(s.CompanyDescription.Title, s.CompanyDescription.Text))),
		City: v.Location.City, Region: v.Location.Region, Country: normCountry(v.Location.Country), Remote: v.Location.Remote,
		PostedAt: parseTime(v.ReleasedDate), ApplyURL: v.PostingURL}
	if v.Active != nil && !*v.Active {
		p.Closed, p.ClosedReason = true, "smartrecruiters posting inactive"
	}
	return p, true, nil
}

func parseAshby(body []byte, id string) (*Posting, bool, error) {
	var v struct {
		Jobs []struct {
			ID              string `json:"id"`
			Title           string `json:"title"`
			Location        string `json:"location"`
			DescriptionHTML string `json:"descriptionHtml"`
			IsRemote        bool   `json:"isRemote"`
			IsListed        *bool  `json:"isListed"`
			PublishedAt     string `json:"publishedAt"`
			JobURL          string `json:"jobUrl"`
			Address         struct {
				PostalAddress struct {
					AddressLocality string `json:"addressLocality"`
					AddressRegion   string `json:"addressRegion"`
					AddressCountry  string `json:"addressCountry"`
				} `json:"postalAddress"`
			} `json:"address"`
		} `json:"jobs"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	for _, j := range v.Jobs {
		if !strings.EqualFold(j.ID, id) {
			continue
		}
		a := j.Address.PostalAddress
		p := &Posting{Method: "ats:ashby", Title: j.Title, DescriptionHTML: cleanDescription(j.DescriptionHTML),
			City: a.AddressLocality, Region: a.AddressRegion, Country: normCountry(a.AddressCountry), Remote: j.IsRemote,
			PostedAt: parseTime(j.PublishedAt), ApplyURL: j.JobURL}
		if p.City == "" && p.Country == "" {
			p.City, p.Region, p.Country = splitLocation(j.Location)
		}
		if j.IsListed != nil && !*j.IsListed {
			p.Closed, p.ClosedReason = true, "ashby posting unlisted"
		}
		return p, true, nil
	}
	return nil, false, nil
}

func parseBambooHR(body []byte, _ string) (*Posting, bool, error) {
	var v struct {
		Result struct {
			JobOpening struct {
				JobOpeningName   string `json:"jobOpeningName"`
				Description      string `json:"description"`
				JobOpeningStatus string `json:"jobOpeningStatus"`
				DatePosted       string `json:"datePosted"`
				Location         struct {
					City           string `json:"city"`
					State          string `json:"state"`
					AddressCountry string `json:"addressCountry"`
				} `json:"location"`
				IsRemote *bool `json:"isRemote"`
			} `json:"jobOpening"`
		} `json:"result"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	j := v.Result.JobOpening
	if j.JobOpeningName == "" {
		return nil, false, nil
	}
	p := &Posting{Method: "ats:bamboohr", Title: j.JobOpeningName, DescriptionHTML: cleanDescription(j.Description),
		City: j.Location.City, Region: j.Location.State, Country: normCountry(j.Location.AddressCountry), PostedAt: parseTime(j.DatePosted)}
	if j.IsRemote != nil {
		p.Remote = *j.IsRemote
	}
	if s := strings.ToLower(j.JobOpeningStatus); s != "" && s != "open" {
		p.Closed, p.ClosedReason = true, "bamboohr status "+s
	}
	return p, true, nil
}

func parseRecruitee(body []byte, _ string) (*Posting, bool, error) {
	var v struct {
		Offer struct {
			Title        string `json:"title"`
			Description  string `json:"description"`
			Requirements string `json:"requirements"`
			City         string `json:"city"`
			StateName    string `json:"state_name"`
			CountryCode  string `json:"country_code"`
			Remote       bool   `json:"remote"`
			CompanyName  string `json:"company_name"`
			Status       string `json:"status"`
			CareersURL   string `json:"careers_url"`
			PublishedAt  string `json:"published_at"`
			CloseAt      string `json:"close_at"`
		} `json:"offer"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	o := v.Offer
	if o.Title == "" {
		return nil, false, nil
	}
	p := &Posting{Method: "ats:recruitee", Title: o.Title, Company: o.CompanyName,
		DescriptionHTML: cleanDescription(joinSections(o.Description, section("Requirements", o.Requirements))),
		City:            o.City, Region: o.StateName, Country: normCountry(o.CountryCode), Remote: o.Remote,
		ApplyURL: o.CareersURL, PostedAt: parseTime(o.PublishedAt), Deadline: parseTime(o.CloseAt)}
	if s := strings.ToLower(o.Status); s != "" && s != "published" {
		p.Closed, p.ClosedReason = true, "recruitee status "+s
	}
	return p, true, nil
}

func parsePersonio(body []byte, id string) (*Posting, bool, error) {
	var v struct {
		Positions []struct {
			ID             string `xml:"id"`
			Name           string `xml:"name"`
			Office         string `xml:"office"`
			Subcompany     string `xml:"subcompany"`
			CreatedAt      string `xml:"createdAt"`
			JobDescription []struct {
				Name  string `xml:"name"`
				Value string `xml:"value"`
			} `xml:"jobDescriptions>jobDescription"`
		} `xml:"position"`
	}
	if err := xml.Unmarshal(body, &v); err != nil {
		return nil, false, fmt.Errorf("decode personio feed: %w", err)
	}
	for _, pos := range v.Positions {
		if strings.TrimSpace(pos.ID) != id {
			continue
		}
		var parts []string
		for _, jd := range pos.JobDescription {
			parts = append(parts, section(jd.Name, jd.Value))
		}
		p := &Posting{Method: "ats:personio", Title: strings.TrimSpace(pos.Name), Company: strings.TrimSpace(pos.Subcompany),
			DescriptionHTML: cleanDescription(joinSections(parts...)), City: strings.TrimSpace(pos.Office), PostedAt: parseTime(pos.CreatedAt)}
		return p, true, nil
	}
	return nil, false, nil
}

func parseWorkday(body []byte, _ string) (*Posting, bool, error) {
	var v struct {
		JobPostingInfo struct {
			Title          string `json:"title"`
			JobDescription string `json:"jobDescription"`
			Location       string `json:"location"`
			StartDate      string `json:"startDate"`
			EndDate        string `json:"endDate"`
			ExternalURL    string `json:"externalUrl"`
			CanApply       *bool  `json:"canApply"`
			Country        struct {
				Descriptor string `json:"descriptor"`
			} `json:"country"`
		} `json:"jobPostingInfo"`
		HiringOrganization struct {
			Name string `json:"name"`
		} `json:"hiringOrganization"`
	}
	if err := decode(body, &v); err != nil {
		return nil, false, err
	}
	j := v.JobPostingInfo
	if j.Title == "" {
		return nil, false, nil
	}
	p := &Posting{Method: "ats:workday", Title: j.Title, Company: v.HiringOrganization.Name,
		DescriptionHTML: cleanDescription(j.JobDescription), ApplyURL: j.ExternalURL,
		PostedAt: parseTime(j.StartDate), Deadline: parseTime(j.EndDate)}
	p.City, p.Region, p.Country = splitLocation(j.Location)
	if c := normCountry(j.Country.Descriptor); c != "" {
		p.Country = c
	}
	if j.CanApply != nil && !*j.CanApply {
		p.Closed, p.ClosedReason = true, "workday posting cannot be applied to"
	}
	return p, true, nil
}
