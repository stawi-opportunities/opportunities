package whatsappbot

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/pitabwire/util"
)

// Sender is who wrote: profile-service references, never a number.
type Sender struct {
	ContactID string
	// ProfileID is set when the contact is linked to a profile.
	ProfileID string
}

// Account is what the assistant knows about a sender.
type Account struct {
	// Known: the contact is a verified contact of the profile (the site's
	// phone sign-in verified it by code). Only a known sender sees
	// private data or changes settings.
	Known     bool
	ProfileID string
	// Onboarded: the profile has a job-seeker profile past onboarding.
	Onboarded bool
	// AlertsOn: WhatsApp job alerts (candidate_profiles.comm_whatsapp).
	AlertsOn bool
}

// Accounts resolves senders and changes their WhatsApp alerts.
type Accounts interface {
	Lookup(ctx context.Context, s Sender) (Account, error)
	SetAlerts(ctx context.Context, profileID string, on bool, lang string) error
}

// Job is one job line in a reply.
type Job struct {
	Title, Company, Place, Slug string
}

// SearchPage is a page of public search results.
type SearchPage struct {
	Jobs []Job
	Next string
}

// Searcher runs the public job search.
type Searcher interface {
	Search(ctx context.Context, query, town, cursor string, limit int) (SearchPage, error)
}

// MatchPage is a page of the sender's matches, already cut to their plan.
type MatchPage struct {
	Jobs   []Job
	Next   string
	Locked int
}

// Matches reads a profile's matches through the site's feed code.
type Matches interface {
	Page(ctx context.Context, profileID, cursor string, limit int) (MatchPage, error)
}

// PostDraft is a job post gathered in the conversation.
type PostDraft struct {
	Job     string `json:"job,omitempty"`
	Town    string `json:"town,omitempty"`
	Pay     string `json:"pay,omitempty"`
	Start   string `json:"start,omitempty"`
	Details string `json:"details,omitempty"`
}

// PostIntake hands a finished draft to the ATS post intake.
type PostIntake interface {
	Submit(ctx context.Context, messageID string, s Sender, lang string, d PostDraft) error
}

// Flows and steps.
const (
	flowMenu    = ""
	flowSearch  = "search"
	flowMatches = "matches"
	flowPost    = "post"
	flowAlerts  = "alerts"

	stepJob     = "job"
	stepTown    = "town"
	stepResults = "results"
	stepConfirm = "confirm"
	stepChoose  = "choose"
)

// Reply ids of our own buttons and list rows.
const (
	idSearch    = "menu.search"
	idMatches   = "menu.matches"
	idPost      = "menu.post"
	idAlerts    = "menu.alerts"
	idHelp      = "menu.help"
	idLanguage  = "menu.language"
	idMore      = "act.more"
	idNew       = "act.new"
	idMenu      = "act.menu"
	idSend      = "post.send"
	idRestart   = "post.restart"
	idCancel    = "post.cancel"
	idAlertsOn  = "alerts.on"
	idAlertsOff = "alerts.off"
	idSignUp    = "act.signup"
)

// State is a sender's conversation.
type State struct {
	Lang   string    `json:"lang,omitempty"`
	Flow   string    `json:"flow,omitempty"`
	Step   string    `json:"step,omitempty"`
	Query  string    `json:"query,omitempty"`
	Town   string    `json:"town,omitempty"`
	Cursor string    `json:"cursor,omitempty"`
	Post   PostDraft `json:"post,omitempty"`
	// PostStep indexes postAsk while posting.
	PostStep int `json:"post_step,omitempty"`
}

func (s *State) reset() {
	lang := s.Lang
	*s = State{Lang: lang}
}

// Input is one inbound message.
type Input struct {
	// MessageID is the inbound notification id.
	MessageID string
	Text      string
	// ReplyID is the id of the button or list row tapped, if any.
	ReplyID string
	// Media is true for a message without text (image, audio, sticker...).
	Media bool
}

// Reply is one outbound message: text, and optionally the interactive
// form of it (the text is always a complete fallback).
type Reply struct {
	Text        string
	Interactive map[string]any
}

// Engine runs the conversation. It holds no state of its own.
type Engine struct {
	Search   Searcher
	Matches  Matches
	Accounts Accounts
	Intake   PostIntake
	SiteURL  string
	// PostsEnabled mirrors ATS POSTS_ENABLED (and needs the intake).
	PostsEnabled bool
	// PageSize is how many jobs a reply lists (default 5).
	PageSize int
}

const (
	maxFieldLen   = 80
	maxDetailsLen = 600
)

func (e *Engine) pageSize() int {
	if e.PageSize > 0 {
		return e.PageSize
	}
	return 5
}

func (e *Engine) site(path string) string {
	return strings.TrimRight(e.SiteURL, "/") + path
}

func (e *Engine) jobURL(slug string) string {
	return e.site("/jobs/" + url.PathEscape(slug) + "/")
}

// normalise lower-cases, trims and strips surrounding punctuation.
func normalise(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimFunc(s, func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSpace(r) || unicode.IsSymbol(r) })
	return strings.Join(strings.Fields(s), " ")
}

var (
	menuWords = set("menu", "menyu", "hi", "hello", "hey", "habari", "mambo", "jambo", "hujambo", "sasa", "niaje",
		"anza", "start", "unstop", "resume", "endelea", "rejea", "salaam", "salamu")
	resumeWords = set("start", "unstop", "resume", "endelea", "rejea")
	stopWords   = set("stop", "stop all", "unsubscribe", "opt out", "optout", "acha", "sitisha", "komesha")
	helpWords   = set("help", "msaada", "saidia", "info")
	backWords   = set("0", "back", "rudi", "nyuma")
	moreWords   = set("more", "zaidi", "next", "ingine", "nyingine")
	newWords    = set("new", "mpya", "new search", "tafuta upya")
	skipWords   = set("skip", "ruka", "none", "hakuna", "-")
	anyWords    = set("any", "anywhere", "popote", "kokote", "all", "zote")
	langWords   = set("language", "lugha")
	swWords     = set("kiswahili", "swahili", "sw")
	enWords     = set("english", "kiingereza", "en")
	// swGreeting picks Swahili for a first message.
	swGreeting = set("habari", "mambo", "jambo", "hujambo", "sasa", "niaje", "nataka kazi", "kazi", "menyu",
		"msaada", "salamu", "shikamoo", "tafuta kazi")
)

func set(words ...string) map[string]bool {
	m := make(map[string]bool, len(words))
	for _, w := range words {
		m[w] = true
	}
	return m
}

// Handle answers one message and advances st. It never fails: a port
// error is logged (without the message) and answered with an apology.
func (e *Engine) Handle(ctx context.Context, st *State, s Sender, in Input) []Reply {
	t := normalise(in.Text)
	if st.Lang == "" {
		st.Lang = LangEN
		if swGreeting[t] || strings.HasPrefix(t, "nataka") || strings.HasPrefix(t, "natafuta") {
			st.Lang = LangSW
		}
	}
	id := in.ReplyID

	switch {
	case stopWords[t]:
		// service-notification has recorded the opt-out; this reply is
		// the confirmation it lets through.
		e.turnOffAlerts(ctx, s)
		st.reset()
		return []Reply{{Text: textFor(st.Lang).stopped}}
	case resumeWords[t] && st.Flow == flowMenu:
		st.reset()
		return append([]Reply{{Text: textFor(st.Lang).resumed}}, e.menu(st))
	case id == idLanguage || langWords[t] || (st.Flow == flowMenu && (swWords[t] || enWords[t])):
		switch {
		case swWords[t]:
			st.Lang = LangSW
		case enWords[t]:
			st.Lang = LangEN
		case st.Lang == LangSW:
			st.Lang = LangEN
		default:
			st.Lang = LangSW
		}
		st.reset()
		return append([]Reply{{Text: textFor(st.Lang).languageSet}}, e.menu(st))
	// Mid-flow only "menu" leaves: greetings and "sasa"/"anza"/"start" are
	// ordinary answers there (e.g. the start date "sasa").
	case id == idMenu || (menuWords[t] && (st.Flow == flowMenu || t == "menu" || t == "menyu")):
		st.reset()
		return []Reply{e.menu(st)}
	case helpWords[t] || id == idHelp:
		st.reset()
		return []Reply{{Text: fmt.Sprintf(textFor(st.Lang).help, e.site("/"))}}
	case id == idSignUp:
		return []Reply{{Text: fmt.Sprintf(textFor(st.Lang).signUp, e.site("/auth/"))}}
	case backWords[t] && st.Flow != flowMenu:
		return e.back(ctx, st, s, in)
	case strings.HasPrefix(id, "menu."):
		// A pick from a menu sent earlier wins over the current step.
		st.reset()
		return e.menuChoice(ctx, st, s, in, t)
	}

	if in.Media && t == "" {
		if st.Flow == flowMenu {
			return []Reply{{Text: textFor(st.Lang).mediaIgnored}, e.menu(st)}
		}
		return []Reply{{Text: textFor(st.Lang).mediaIgnored}}
	}

	switch st.Flow {
	case flowSearch:
		return e.search(ctx, st, s, in, t)
	case flowMatches:
		if moreWords[t] || id == idMore {
			return e.matches(ctx, st, s, st.Cursor)
		}
	case flowPost:
		return e.post(ctx, st, s, in, t)
	case flowAlerts:
		return e.alerts(ctx, st, s, id, t)
	}
	return e.menuChoice(ctx, st, s, in, t)
}

// menuChoice reads a menu pick (list id or number); anything else gets the
// menu again.
func (e *Engine) menuChoice(ctx context.Context, st *State, s Sender, in Input, t string) []Reply {
	choice := in.ReplyID
	if choice == "" {
		for i, item := range e.menuIDs() {
			if t == fmt.Sprint(i+1) {
				choice = item
			}
		}
	}
	switch choice {
	case idSearch:
		st.reset()
		st.Flow, st.Step = flowSearch, stepJob
		return []Reply{{Text: textFor(st.Lang).askJob}}
	case idMatches:
		st.reset()
		return e.matches(ctx, st, s, "")
	case idPost:
		st.reset()
		if !e.postsOn() {
			return []Reply{{Text: textFor(st.Lang).postOff}}
		}
		st.Flow, st.PostStep = flowPost, 0
		return []Reply{{Text: textFor(st.Lang).postAsk[0]}}
	case idAlerts:
		st.reset()
		return e.alertsStart(ctx, st, s)
	case idHelp:
		st.reset()
		return []Reply{{Text: fmt.Sprintf(textFor(st.Lang).help, e.site("/"))}}
	}
	// A bare job word at the menu ("dereva") starts a search with it.
	if st.Flow == flowMenu && t != "" && len(t) <= maxFieldLen && !strings.ContainsAny(t, "0123456789") && len(strings.Fields(t)) <= 4 {
		st.reset()
		st.Flow, st.Step, st.Query = flowSearch, stepTown, clip(in.Text, maxFieldLen)
		return []Reply{{Text: textFor(st.Lang).askTown}}
	}
	st.reset()
	return []Reply{e.menu(st)}
}

func (e *Engine) postsOn() bool { return e.PostsEnabled && e.Intake != nil }

func (e *Engine) menuIDs() []string {
	ids := []string{idSearch, idMatches}
	if e.postsOn() {
		ids = append(ids, idPost)
	}
	return append(ids, idAlerts, idHelp)
}

func (e *Engine) menu(st *State) Reply {
	c := textFor(st.Lang)
	titles := map[string][2]string{
		idSearch:  {c.itemSearch, c.itemSearchDesc},
		idMatches: {c.itemMatches, c.itemMatchesDesc},
		idPost:    {c.itemPost, c.itemPostDesc},
		idAlerts:  {c.itemAlerts, c.itemAlertsDesc},
		idHelp:    {c.itemHelp, c.itemHelpDesc},
	}
	var b strings.Builder
	b.WriteString(c.menuBody)
	rows := make([]any, 0, 6)
	for i, id := range e.menuIDs() {
		fmt.Fprintf(&b, "\n%d. %s", i+1, titles[id][0])
		rows = append(rows, map[string]any{"id": id, "title": titles[id][0], "description": titles[id][1]})
	}
	rows = append(rows, map[string]any{"id": idLanguage, "title": c.itemLanguage})
	fmt.Fprintf(&b, "\n\n%s\n%s", c.langHint, c.menuFooter)
	return Reply{
		Text: b.String(),
		Interactive: map[string]any{
			"type": "list", "body": c.menuBody, "footer": c.menuFooter, "button": c.menuButton,
			"sections": []any{map[string]any{"rows": rows}},
		},
	}
}

func buttons(body string, btns ...[2]string) map[string]any {
	list := make([]any, 0, len(btns))
	for _, b := range btns {
		list = append(list, map[string]any{"id": b[0], "title": b[1]})
	}
	return map[string]any{"type": "button", "body": body, "buttons": list}
}

func (e *Engine) back(ctx context.Context, st *State, s Sender, in Input) []Reply {
	switch {
	case st.Flow == flowSearch && st.Step == stepTown:
		st.Step, st.Query = stepJob, ""
		return []Reply{{Text: textFor(st.Lang).askJob}}
	case st.Flow == flowPost && st.Step != stepConfirm && st.PostStep > 0:
		st.PostStep--
		return []Reply{{Text: textFor(st.Lang).postAsk[st.PostStep]}}
	case st.Flow == flowPost && st.Step == stepConfirm:
		st.Step, st.PostStep = "", len(textFor(st.Lang).postAsk)-1
		return []Reply{{Text: textFor(st.Lang).postAsk[st.PostStep]}}
	}
	st.reset()
	return []Reply{e.menu(st)}
}

// --- search ---

func (e *Engine) search(ctx context.Context, st *State, s Sender, in Input, t string) []Reply {
	c := textFor(st.Lang)
	switch st.Step {
	case stepJob:
		if t == "" {
			return []Reply{{Text: c.askJob}}
		}
		if len(in.Text) > maxFieldLen*2 {
			return []Reply{{Text: c.postTooLong}}
		}
		st.Query, st.Step = clip(in.Text, maxFieldLen), stepTown
		return []Reply{{Text: c.askTown}}
	case stepTown:
		if t == "" {
			return []Reply{{Text: c.askTown}}
		}
		st.Town = clip(in.Text, maxFieldLen)
		if anyWords[t] {
			st.Town = ""
		}
		return e.searchPage(ctx, st, "")
	case stepResults:
		switch {
		case moreWords[t] || in.ReplyID == idMore:
			if st.Cursor == "" {
				return []Reply{{Text: c.resultsEnd}}
			}
			return e.searchPage(ctx, st, st.Cursor)
		case newWords[t] || in.ReplyID == idNew:
			st.reset()
			st.Flow, st.Step = flowSearch, stepJob
			return []Reply{{Text: c.askJob}}
		}
		// Anything else is a menu pick, or a new job to look for.
		st.reset()
		return e.menuChoice(ctx, st, s, in, t)
	}
	st.reset()
	return []Reply{e.menu(st)}
}

func (e *Engine) searchPage(ctx context.Context, st *State, cursor string) []Reply {
	c := textFor(st.Lang)
	page, err := e.Search.Search(ctx, st.Query, st.Town, cursor, e.pageSize())
	if err != nil {
		util.Log(ctx).WithError(err).Warn("whatsappbot: search failed")
		// Retry the same page: the first page from the town answer, a
		// later one from MORE (the cursor is kept).
		st.Step = stepTown
		if cursor != "" {
			st.Step = stepResults
		}
		return []Reply{{Text: c.searchFailed}}
	}
	st.Step, st.Cursor = stepResults, page.Next
	where := townSuffix(st.Lang, st.Town)
	if len(page.Jobs) == 0 {
		if cursor != "" {
			return []Reply{{Text: c.resultsEnd}}
		}
		query := st.Query
		st.Step, st.Query, st.Town = stepJob, "", ""
		return []Reply{{Text: fmt.Sprintf(c.noResults, query, where)}}
	}
	var b strings.Builder
	fmt.Fprintf(&b, c.resultsHeader, st.Query, where)
	writeJobs(&b, e, page.Jobs)
	footer := c.resultsEnd
	btns := [][2]string{{idNew, c.newSearch}, {idMenu, c.menuWord}}
	if page.Next != "" {
		footer = c.resultsMore
		btns = append([][2]string{{idMore, c.more}}, btns...)
	}
	b.WriteString("\n\n" + footer)
	return []Reply{{Text: b.String(), Interactive: buttonsWithText(b.String(), btns...)}}
}

func writeJobs(b *strings.Builder, e *Engine, jobs []Job) {
	for i, j := range jobs {
		fmt.Fprintf(b, "\n\n%d. %s", i+1, clip(j.Title, 90))
		var meta []string
		if j.Company != "" {
			meta = append(meta, clip(j.Company, 60))
		}
		if j.Place != "" {
			meta = append(meta, clip(j.Place, 60))
		}
		if len(meta) > 0 {
			b.WriteString(" — " + strings.Join(meta, ", "))
		}
		if j.Slug != "" {
			b.WriteString("\n" + e.jobURL(j.Slug))
		}
	}
}

// buttonsWithText makes a button message whose body is the whole text
// (Meta allows 1024 characters; a longer list is sent as plain text by
// service-notification).
func buttonsWithText(body string, btns ...[2]string) map[string]any {
	if len([]rune(body)) > 1024 {
		return nil
	}
	return buttons(body, btns...)
}

// --- matches ---

func (e *Engine) lookup(ctx context.Context, s Sender) (Account, bool) {
	if e.Accounts == nil || s.ProfileID == "" {
		return Account{}, true
	}
	acc, err := e.Accounts.Lookup(ctx, s)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("contact_id", s.ContactID).Warn("whatsappbot: account lookup failed")
		return Account{}, false
	}
	return acc, true
}

func (e *Engine) signUp(st *State) []Reply {
	c := textFor(st.Lang)
	text := fmt.Sprintf(c.signUp, e.site("/auth/"))
	st.reset()
	return []Reply{{Text: text}}
}

func (e *Engine) matches(ctx context.Context, st *State, s Sender, cursor string) []Reply {
	c := textFor(st.Lang)
	acc, ok := e.lookup(ctx, s)
	if !ok {
		st.reset()
		return []Reply{{Text: c.matchesFailed}}
	}
	if !acc.Known {
		return e.signUp(st)
	}
	if !acc.Onboarded {
		st.reset()
		return []Reply{{Text: fmt.Sprintf(c.notOnboarded, e.site("/onboarding/"))}}
	}
	page, err := e.Matches.Page(ctx, acc.ProfileID, cursor, e.pageSize())
	if err != nil {
		util.Log(ctx).WithError(err).WithField("contact_id", s.ContactID).Warn("whatsappbot: matches failed")
		st.reset()
		return []Reply{{Text: c.matchesFailed}}
	}
	if len(page.Jobs) == 0 && page.Locked == 0 {
		st.reset()
		return []Reply{{Text: fmt.Sprintf(c.matchesNone, e.site("/jobs/"))}}
	}
	st.Flow, st.Step, st.Cursor = flowMatches, stepResults, page.Next
	var b strings.Builder
	b.WriteString(c.matchesHeader)
	writeJobs(&b, e, page.Jobs)
	if page.Locked > 0 {
		b.WriteString("\n\n" + fmt.Sprintf(c.matchesLocked, page.Locked, e.site("/pricing/")))
	}
	b.WriteString("\n\n" + fmt.Sprintf(c.matchesAll, e.site("/dashboard/#matches")))
	btns := [][2]string{{idMenu, c.menuWord}}
	if page.Next != "" {
		b.WriteString("\n\n" + c.resultsMore)
		btns = append([][2]string{{idMore, c.more}}, btns...)
	} else {
		st.reset()
	}
	return []Reply{{Text: b.String(), Interactive: buttonsWithText(b.String(), btns...)}}
}

// --- alerts ---

func (e *Engine) alertsStart(ctx context.Context, st *State, s Sender) []Reply {
	c := textFor(st.Lang)
	acc, ok := e.lookup(ctx, s)
	if !ok {
		return []Reply{{Text: c.alertsFailed}}
	}
	if !acc.Known {
		return e.signUp(st)
	}
	if !acc.Onboarded {
		st.reset()
		return []Reply{{Text: fmt.Sprintf(c.notOnboarded, e.site("/onboarding/"))}}
	}
	st.Flow, st.Step = flowAlerts, stepChoose
	status := c.alertsStatusOff
	btn := [2]string{idAlertsOn, c.alertsOn}
	if acc.AlertsOn {
		status, btn = c.alertsStatusOn, [2]string{idAlertsOff, c.alertsOff}
	}
	text := status + "\n\n1. " + c.alertsOn + "\n2. " + c.alertsOff
	return []Reply{{Text: text, Interactive: buttons(status, btn, [2]string{idMenu, c.menuWord})}}
}

func (e *Engine) alerts(ctx context.Context, st *State, s Sender, id, t string) []Reply {
	c := textFor(st.Lang)
	on, off := id == idAlertsOn || t == "1" || t == "on" || t == "washa", id == idAlertsOff || t == "2" || t == "off" || t == "zima"
	if !on && !off {
		st.reset()
		return []Reply{e.menu(st)}
	}
	acc, ok := e.lookup(ctx, s)
	st.reset()
	if !ok {
		return []Reply{{Text: c.alertsFailed}}
	}
	if !acc.Known {
		return e.signUp(st)
	}
	if !acc.Onboarded {
		return []Reply{{Text: fmt.Sprintf(c.notOnboarded, e.site("/onboarding/"))}}
	}
	if err := e.Accounts.SetAlerts(ctx, acc.ProfileID, on, st.Lang); err != nil {
		util.Log(ctx).WithError(err).WithField("contact_id", s.ContactID).Warn("whatsappbot: set alerts failed")
		return []Reply{{Text: c.alertsFailed}}
	}
	if on {
		return []Reply{{Text: c.alertsTurnedOn}}
	}
	return []Reply{{Text: c.alertsTurnedOff}}
}

// turnOffAlerts follows a STOP: a known profile's WhatsApp alerts go off
// too, so the setting matches what the user asked (service-notification
// already blocks the messages either way).
func (e *Engine) turnOffAlerts(ctx context.Context, s Sender) {
	acc, ok := e.lookup(ctx, s)
	if !ok || !acc.Known || !acc.AlertsOn {
		return
	}
	if err := e.Accounts.SetAlerts(ctx, acc.ProfileID, false, ""); err != nil {
		util.Log(ctx).WithError(err).WithField("contact_id", s.ContactID).Warn("whatsappbot: alerts off after stop failed")
	}
}

// --- post a job ---

func (e *Engine) post(ctx context.Context, st *State, s Sender, in Input, t string) []Reply {
	c := textFor(st.Lang)
	if !e.postsOn() {
		st.reset()
		return []Reply{{Text: c.postOff}}
	}
	if st.Step == stepConfirm {
		switch {
		case in.ReplyID == idSend || t == "1" || t == "send" || t == "tuma":
			if err := e.Intake.Submit(ctx, in.MessageID, s, st.Lang, st.Post); err != nil {
				util.Log(ctx).WithError(err).WithField("contact_id", s.ContactID).Warn("whatsappbot: post intake failed")
				return []Reply{{Text: c.postFailed}}
			}
			st.reset()
			return []Reply{{Text: c.postSent}}
		case in.ReplyID == idRestart || t == "2":
			st.Post, st.PostStep, st.Step = PostDraft{}, 0, ""
			return []Reply{{Text: c.postAsk[0]}}
		case in.ReplyID == idCancel || t == "3" || t == "cancel" || t == "ghairi":
			st.reset()
			return []Reply{{Text: c.postCancelled}}
		}
		return []Reply{e.postSummary(st)}
	}
	if t == "" {
		return []Reply{{Text: c.postAsk[st.PostStep]}}
	}
	value := strings.TrimSpace(in.Text)
	limit := maxFieldLen
	if st.PostStep == 4 {
		limit = maxDetailsLen
	}
	if len([]rune(value)) > limit {
		return []Reply{{Text: c.postTooLong}}
	}
	skip := skipWords[t]
	switch st.PostStep {
	case 0:
		st.Post.Job = oneLine(value)
	case 1:
		st.Post.Town = oneLine(value)
	case 2:
		if !skip {
			st.Post.Pay = oneLine(value)
		}
	case 3:
		if !skip {
			st.Post.Start = oneLine(value)
		}
	case 4:
		st.Post.Details = value
	}
	if (st.PostStep == 0 || st.PostStep == 1 || st.PostStep == 4) && skip {
		return []Reply{{Text: c.postAsk[st.PostStep]}}
	}
	st.PostStep++
	if st.PostStep < len(c.postAsk) {
		return []Reply{{Text: c.postAsk[st.PostStep]}}
	}
	st.Step = stepConfirm
	return []Reply{e.postSummary(st)}
}

func (e *Engine) postSummary(st *State) Reply {
	c := textFor(st.Lang)
	or := func(v, fallback string) string {
		if v == "" {
			return fallback
		}
		return v
	}
	text := fmt.Sprintf(c.postSummary, st.Post.Job, st.Post.Town, or(st.Post.Pay, c.notSet), or(st.Post.Start, c.asap), st.Post.Details)
	return Reply{Text: text, Interactive: buttonsWithText(text,
		[2]string{idSend, c.postSend}, [2]string{idRestart, c.postChange}, [2]string{idCancel, c.postCancel})}
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	s = oneLine(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
