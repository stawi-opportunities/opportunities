package main

import (
	"bytes"
	"context"
	_ "embed"
	"html/template"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"
)

//go:embed embed.css
var embedCSS string

//go:embed embed_jobs.js
var embedScriptSource string

// embedScriptBody is the script employers load, with the scoped stylesheet
// inlined. Built once at startup: the file is static.
var embedScriptBody = strings.Replace(embedScriptSource, `"__STAWI_EMBED_CSS__"`, strconv.Quote(embedCSS), 1)

const (
	// embedJobLimit caps one company list. A careers page that needs more
	// is past what an embed should paint in one response; Truncated says so.
	embedJobLimit = 100
	// defaultEmbedAccent matches ui/data/brand.json themeColor.
	defaultEmbedAccent = "#0f8534"

	embedEmptyCopy   = "No open roles right now"
	embedErrorCopy   = "Open roles are unavailable right now."
	embedInvalidCopy = "This careers embed link is not valid."

	// embedFrameCSP frames the list from any employer site and blocks
	// everything else. style-src allows the inline sheet; there is no script.
	// This policy is set on the iframe document only.
	embedFrameCSP = "default-src 'none'; style-src 'unsafe-inline'; img-src 'none'; script-src 'none'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors *"
)

// companyIDPattern is a single path segment: the workspace partition id
// (an xid, sometimes a uuid). It is a parameter, never interpolated into SQL.
var companyIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,79}$`)

var accentPattern = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)

// employmentLabels are the public names of the canonical employment-type
// keys (the same words the job board uses). Anything else is omitted.
var employmentLabels = map[string]string{
	"full_time": "Full-time", "part_time": "Part-time", "contract": "Contract",
	"temporary": "Temporary", "internship": "Internship", "volunteer": "Volunteer",
	"freelance": "Freelance", "apprenticeship": "Apprenticeship", "per_diem": "Per diem",
	"casual": "Casual", "other": "Other",
}

// companyJobLister is the public catalog read the embed handlers use.
type companyJobLister interface {
	ListCompanyJobs(ctx context.Context, companyID string, limit int) (companyJobPage, error)
}

// storedCompanyJob is one catalog row before it is reduced to public fields.
type storedCompanyJob struct {
	ID             string
	Title          string
	Location       string
	Remote         bool
	EmploymentType string
	PostedAt       time.Time
	ApplyURL       string
}

// companyJobPage is the catalog's answer for one company id.
type companyJobPage struct {
	Company   string
	Jobs      []storedCompanyJob
	Truncated bool
	// Verified is true when the workspace has a live listing carrying the
	// ATS employer verification badge (attributes.employer_verified = true).
	Verified bool
}

// publicCompanyJob is one role as an employer site is allowed to see it.
type publicCompanyJob struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Location string `json:"location,omitempty"`
	Remote   bool   `json:"remote,omitempty"`
	Type     string `json:"type,omitempty"`
	PostedAt string `json:"posted_at,omitempty"`
	URL      string `json:"url"`
}

type companyJobsResponse struct {
	CompanyID string             `json:"company_id"`
	Company   string             `json:"company,omitempty"`
	Verified  bool               `json:"verified,omitempty"`
	Jobs      []publicCompanyJob `json:"jobs"`
	Truncated bool               `json:"truncated,omitempty"`
}

// registerEmbed mounts the public company-job embed. CORS and
// frame-ancestors are set inside these handlers only: the rest of the API
// keeps its existing origin policy and is not frameable from here.
func registerEmbed(mux *http.ServeMux, jobs companyJobLister) {
	mux.HandleFunc("GET /api/companies/{id}/jobs", publicCache(listingCache, companyJobsHandler(jobs)))
	mux.HandleFunc("OPTIONS /api/companies/{id}/jobs", embedPreflight)
	mux.HandleFunc("GET /embed/jobs.js", publicCache(listingCache, embedScriptHandler))
	mux.HandleFunc("OPTIONS /embed/jobs.js", embedPreflight)
	mux.HandleFunc("GET /embed/companies/{id}", publicCache(listingCache, embedFrameHandler(jobs)))
	mux.HandleFunc("OPTIONS /embed/companies/{id}", embedPreflight)
}

// setEmbedReadHeaders lets any employer origin read these responses.
// Credentials are not allowed: the body is public and a wildcard origin
// cannot be paired with cookies.
func setEmbedReadHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func embedPreflight(w http.ResponseWriter, _ *http.Request) {
	setEmbedReadHeaders(w)
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Accept, Content-Type")
	w.Header().Set("Access-Control-Max-Age", "86400")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.WriteHeader(http.StatusNoContent)
}

func companyJobsHandler(jobs companyJobLister) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		setEmbedReadHeaders(w)
		id := req.PathValue("id")
		if !validCompanyID(id) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid company id"})
			return
		}
		page, err := jobs.ListCompanyJobs(req.Context(), id, embedJobLimit)
		if err != nil {
			if req.Context().Err() != nil {
				markUncacheable(w)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			writeUpstreamError(req.Context(), w, "company jobs", err)
			return
		}
		writeJSON(w, http.StatusOK, page.response(id))
	}
}

func embedScriptHandler(w http.ResponseWriter, _ *http.Request) {
	setEmbedReadHeaders(w)
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	_, _ = w.Write([]byte(embedScriptBody))
}

func embedFrameHandler(jobs companyJobLister) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		setEmbedReadHeaders(w)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", embedFrameCSP)
		w.Header().Set("Referrer-Policy", "no-referrer")
		accent := embedAccent(req.URL.Query().Get("accent"))
		id := req.PathValue("id")
		if !validCompanyID(id) {
			writeEmbedPage(req.Context(), w, http.StatusBadRequest, embedDocument(accent, "", nil, embedInvalidCopy, false))
			return
		}
		page, err := jobs.ListCompanyJobs(req.Context(), id, embedJobLimit)
		if err != nil {
			if req.Context().Err() != nil {
				markUncacheable(w)
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			util.Log(req.Context()).WithError(err).Error("api: company embed failed")
			writeEmbedPage(req.Context(), w, http.StatusBadGateway, embedDocument(accent, "", nil, embedErrorCopy, false))
			return
		}
		pub := page.response(id)
		note := ""
		if len(pub.Jobs) == 0 {
			note = embedEmptyCopy
		}
		writeEmbedPage(req.Context(), w, http.StatusOK, embedDocument(accent, pub.Company, pub.Jobs, note, pub.Verified))
	}
}

func validCompanyID(id string) bool {
	return companyIDPattern.MatchString(id)
}

// embedAccent returns a hex colour, or the brand green when raw is empty
// or anything else. The value is later placed in CSS, so it cannot carry
// a declaration.
func embedAccent(raw string) string {
	raw = strings.TrimSpace(raw)
	if accentPattern.MatchString(raw) {
		return strings.ToLower(raw)
	}
	return defaultEmbedAccent
}

func employmentLabel(raw string) string {
	key, ok := canonicalEmploymentType(raw)
	if !ok {
		return ""
	}
	return employmentLabels[key]
}

// safeHTTPURL is an absolute http(s) URL with no userinfo. Anything else
// (javascript, data, a relative path, a credentialed URL) is dropped so a
// listing cannot point the embed at a script or at the employer site itself.
func safeHTTPURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return ""
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return u.String()
}

func (p companyJobPage) response(companyID string) companyJobsResponse {
	out := companyJobsResponse{
		CompanyID: companyID,
		Company:   strings.TrimSpace(p.Company),
		Verified:  p.Verified,
		Jobs:      make([]publicCompanyJob, 0, len(p.Jobs)),
		Truncated: p.Truncated,
	}
	for _, job := range p.Jobs {
		link := safeHTTPURL(job.ApplyURL)
		title := strings.TrimSpace(job.Title)
		if title == "" || link == "" {
			continue
		}
		item := publicCompanyJob{
			ID:       job.ID,
			Title:    title,
			Location: strings.TrimSpace(job.Location),
			Remote:   job.Remote,
			Type:     employmentLabel(job.EmploymentType),
			URL:      link,
		}
		if !job.PostedAt.IsZero() {
			item.PostedAt = job.PostedAt.UTC().Format(time.RFC3339)
		}
		out.Jobs = append(out.Jobs, item)
	}
	return out
}

func embedMeta(job publicCompanyJob) string {
	var parts []string
	if job.Location != "" {
		parts = append(parts, job.Location)
	}
	if job.Remote {
		parts = append(parts, "Remote")
	}
	if job.Type != "" {
		parts = append(parts, job.Type)
	}
	if job.PostedAt != "" {
		if t, err := time.Parse(time.RFC3339, job.PostedAt); err == nil {
			parts = append(parts, t.UTC().Format("2 Jan 2006"))
		}
	}
	return strings.Join(parts, " · ")
}

type embedLink struct {
	Title string
	Meta  string
	URL   string
}

type embedPageData struct {
	Title    string
	Heading  string
	Message  string
	Accent   string
	CSS      template.CSS
	Jobs     []embedLink
	Verified bool
}

func embedDocument(accent, company string, jobs []publicCompanyJob, message string, verified bool) embedPageData {
	heading := "Open roles"
	if company != "" {
		heading = "Open roles at " + company
	}
	links := make([]embedLink, 0, len(jobs))
	for _, job := range jobs {
		links = append(links, embedLink{Title: job.Title, Meta: embedMeta(job), URL: job.URL})
	}
	// Accent is a validated hex colour. template.CSS trusts the sheet, so
	// the colour is concatenated only after embedAccent has checked it.
	sheet := embedCSS + "\n[data-stawi-embed]{--stawi-accent:" + accent + "}" +
		"\nbody{margin:0;padding:1rem;background:#fff;font-family:system-ui,-apple-system,\"Segoe UI\",sans-serif}"
	return embedPageData{
		Title: heading, Heading: heading, Message: message,
		Accent: accent, CSS: template.CSS(sheet), Jobs: links, Verified: verified,
	}
}

const embedPageHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="referrer" content="no-referrer">
<title>{{.Title}}</title>
<style>{{.CSS}}</style>
</head>
<body>
<main data-stawi-embed>
<h1>{{.Heading}}</h1>
{{if .Verified}}<p class="stawi-verified" data-testid="verified-employer-badge">✓ Verified employer</p>{{end}}
{{if .Message}}<p class="stawi-note">{{.Message}}</p>{{end}}
{{if .Jobs}}<ul>
{{range .Jobs}}<li><a href="{{.URL}}" target="_top" rel="noopener noreferrer"><span class="stawi-title">{{.Title}}</span>{{if .Meta}}<span class="stawi-meta">{{.Meta}}</span>{{end}}</a></li>
{{end}}</ul>{{end}}
</main>
</body>
</html>
`

var embedPageTmpl = template.Must(template.New("embed").Parse(embedPageHTML))

func writeEmbedPage(ctx context.Context, w http.ResponseWriter, status int, page embedPageData) {
	var buf bytes.Buffer
	if err := embedPageTmpl.Execute(&buf, page); err != nil {
		util.Log(ctx).WithError(err).Error("api: render company embed")
		http.Error(w, embedErrorCopy, http.StatusInternalServerError)
		return
	}
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}
