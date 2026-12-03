package whatsappbot

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type fakeSearch struct {
	calls []string
	pages map[string]SearchPage // key: query|town|cursor
	err   error
}

func (f *fakeSearch) Search(_ context.Context, q, town, cursor string, limit int) (SearchPage, error) {
	f.calls = append(f.calls, fmt.Sprintf("%s|%s|%s|%d", q, town, cursor, limit))
	if f.err != nil {
		return SearchPage{}, f.err
	}
	return f.pages[q+"|"+town+"|"+cursor], nil
}

type fakeAccounts struct {
	accounts map[string]Account // by profile id
	set      map[string]bool
	err      error
}

func (f *fakeAccounts) Lookup(_ context.Context, s Sender) (Account, error) {
	if f.err != nil {
		return Account{}, f.err
	}
	if s.ProfileID == "" {
		return Account{}, nil
	}
	return f.accounts[s.ProfileID], nil
}

func (f *fakeAccounts) SetAlerts(_ context.Context, profileID string, on bool) error {
	if f.set == nil {
		f.set = map[string]bool{}
	}
	f.set[profileID] = on
	return nil
}

type fakeMatches struct {
	pages map[string]MatchPage // by cursor
	asked []string
}

func (f *fakeMatches) Page(_ context.Context, profileID, cursor string, _ int) (MatchPage, error) {
	f.asked = append(f.asked, profileID+"|"+cursor)
	return f.pages[cursor], nil
}

type fakeIntake struct {
	got  []PostDraft
	lang []string
	err  error
}

func (f *fakeIntake) Submit(_ context.Context, _ string, _ Sender, lang string, d PostDraft) error {
	if f.err != nil {
		return f.err
	}
	f.got = append(f.got, d)
	f.lang = append(f.lang, lang)
	return nil
}

type harness struct {
	e  *Engine
	st State
	s  Sender
	fs *fakeSearch
	fa *fakeAccounts
	fm *fakeMatches
	fi *fakeIntake
}

func newHarness(s Sender) *harness {
	h := &harness{
		s:  s,
		fs: &fakeSearch{pages: map[string]SearchPage{}},
		fa: &fakeAccounts{accounts: map[string]Account{
			"p-onboarded": {Known: true, ProfileID: "p-onboarded", Onboarded: true},
			"p-new":       {Known: true, ProfileID: "p-new"},
		}},
		fm: &fakeMatches{pages: map[string]MatchPage{}},
		fi: &fakeIntake{},
	}
	h.e = &Engine{Search: h.fs, Accounts: h.fa, Matches: h.fm, Intake: h.fi, SiteURL: "https://site.test/", PostsEnabled: true}
	return h
}

func (h *harness) say(text string) []Reply {
	return h.e.Handle(context.Background(), &h.st, h.s, Input{MessageID: "m", Text: text})
}

func (h *harness) tap(id, title string) []Reply {
	return h.e.Handle(context.Background(), &h.st, h.s, Input{MessageID: "m", Text: title, ReplyID: id})
}

func joined(rs []Reply) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		parts = append(parts, r.Text)
	}
	return strings.Join(parts, "\n---\n")
}

func TestEngine_GreetingShowsMenuInTheUsersLanguage(t *testing.T) {
	cases := []struct {
		in, lang, want string
	}{
		{"Hi", LangEN, "What would you like to do?"},
		{"habari", LangSW, "Ungependa kufanya nini?"},
		{"Mambo!", LangSW, "Tafuta kazi"},
		{"menu", LangEN, "1. Search jobs"},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			h := newHarness(Sender{ContactID: "c1"})
			rs := h.say(tc.in)
			require.Len(t, rs, 1)
			require.Equal(t, tc.lang, h.st.Lang)
			require.Contains(t, rs[0].Text, tc.want)
			require.Equal(t, "list", rs[0].Interactive["type"], "the menu is an interactive list with a numbered text fallback")
		})
	}
}

func TestEngine_MenuHidesPostWhenPostingIsOff(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.e.PostsEnabled = false
	rs := h.say("hi")
	require.NotContains(t, rs[0].Text, "Post a job")
	require.Contains(t, rs[0].Text, "3. Job alerts")
	rs = h.say("3")
	require.Contains(t, rs[0].Text, "sign up", "3 is alerts when posting is off")
}

func TestEngine_SearchFlow_PagesWithMore(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.fs.pages["house help|Kisumu|"] = SearchPage{
		Jobs: []Job{{Title: "House help", Company: "A home", Place: "Kisumu", Slug: "house-help-1"}},
		Next: "cur2",
	}
	h.fs.pages["house help|Kisumu|cur2"] = SearchPage{Jobs: []Job{{Title: "Nanny", Slug: "nanny-2"}}}

	h.say("hi")
	require.Contains(t, joined(h.say("1")), "What job")
	require.Contains(t, joined(h.say("house help")), "Which town")
	rs := h.say("Kisumu")
	require.Contains(t, rs[0].Text, "House help — A home, Kisumu")
	require.Contains(t, rs[0].Text, "https://site.test/jobs/house-help-1/")
	require.Contains(t, rs[0].Text, "Reply MORE")
	require.Equal(t, "button", rs[0].Interactive["type"])

	rs = h.say("more")
	require.Contains(t, rs[0].Text, "https://site.test/jobs/nanny-2/")
	require.NotContains(t, rs[0].Text, "Reply MORE", "the last page offers no MORE")
	require.Equal(t, []string{"house help|Kisumu||5", "house help|Kisumu|cur2|5"}, h.fs.calls)

	rs = h.say("zaidi")
	require.Contains(t, rs[0].Text, "That's all")
}

func TestEngine_SearchAnywhereAndBareJobWord(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.fs.pages["dereva||"] = SearchPage{Jobs: []Job{{Title: "Dereva", Slug: "d"}}}
	h.say("habari")
	rs := h.say("dereva")
	require.Contains(t, rs[0].Text, "Mji gani", "a bare job word at the menu starts a search")
	rs = h.say("popote")
	require.Contains(t, rs[0].Text, "Kazi za \"dereva\":")
	require.Equal(t, []string{"dereva|||5"}, h.fs.calls, "POPOTE searches everywhere")
}

func TestEngine_SearchNoResultsAndFailure(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.say("1")
	h.say("astronaut")
	rs := h.say("Nakuru")
	require.Contains(t, rs[0].Text, `No open jobs found for "astronaut" in Nakuru`)
	require.Equal(t, stepJob, h.st.Step, "the user can type another job straight away")

	h.fs.err = errors.New("down")
	h.say("cook")
	rs = h.say("Nakuru")
	require.Contains(t, rs[0].Text, "search is not working")
}

func TestEngine_MatchesNeedASignedUpProfile(t *testing.T) {
	cases := []struct {
		name   string
		sender Sender
		want   string
	}{
		{"unknown contact gets the sign-up path", Sender{ContactID: "c1"}, "https://site.test/auth/"},
		{"profile without onboarding finishes it", Sender{ContactID: "c2", ProfileID: "p-new"}, "https://site.test/onboarding/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(tc.sender)
			rs := h.tap(idMatches, "My matches")
			require.Contains(t, rs[0].Text, tc.want)
			require.Empty(t, h.fm.asked, "no matches are read for them")
		})
	}
}

func TestEngine_MatchesShowWhatThePlanAllows(t *testing.T) {
	h := newHarness(Sender{ContactID: "c3", ProfileID: "p-onboarded"})
	h.fm.pages[""] = MatchPage{Jobs: []Job{{Title: "Cook", Slug: "cook-1"}}, Locked: 4}
	rs := h.tap(idMatches, "My matches")
	require.Contains(t, rs[0].Text, "Your latest matches:")
	require.Contains(t, rs[0].Text, "https://site.test/jobs/cook-1/")
	require.Contains(t, rs[0].Text, "4 more matches are waiting. Unlock them: https://site.test/pricing/")
	require.Equal(t, []string{"p-onboarded|"}, h.fm.asked)
}

func TestEngine_AlertsToggle(t *testing.T) {
	h := newHarness(Sender{ContactID: "c3", ProfileID: "p-onboarded"})
	rs := h.tap(idAlerts, "Job alerts")
	require.Contains(t, rs[0].Text, "alerts are OFF")
	rs = h.tap(idAlertsOn, "Turn on")
	require.Contains(t, rs[0].Text, "new jobs match your CV")
	require.Equal(t, map[string]bool{"p-onboarded": true}, h.fa.set)

	unknown := newHarness(Sender{ContactID: "c9"})
	rs = unknown.say("4")
	require.Contains(t, rs[0].Text, "sign up on Stawi CV")
	require.Empty(t, unknown.fa.set)
}

func TestEngine_PostAJob_GuidedThenHandedToIntake(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.say("habari")
	rs := h.say("3")
	require.Contains(t, rs[0].Text, "Tutangaze kazi yako bure")
	h.say("Mfanyakazi wa nyumbani")
	rs = h.say("skip")
	require.Contains(t, rs[0].Text, "Kazi iko mji gani", "town cannot be skipped")
	h.say("Kisumu")
	h.say("12,000 kwa mwezi")
	h.say("ruka")
	rs = h.say("Kupika na kufua nguo")
	require.Contains(t, rs[0].Text, "Mshahara: 12,000 kwa mwezi")
	require.Contains(t, rs[0].Text, "Kuanza: haraka iwezekanavyo")
	require.NotContains(t, strings.ToLower(rs[0].Text), "simu", "no contact number is asked for")
	require.Equal(t, "button", rs[0].Interactive["type"])

	rs = h.tap(idSend, "Tuma")
	require.Contains(t, rs[0].Text, "Tutakutumia kiungo")
	require.Equal(t, []PostDraft{{Job: "Mfanyakazi wa nyumbani", Town: "Kisumu", Pay: "12,000 kwa mwezi", Details: "Kupika na kufua nguo"}}, h.fi.got)
	require.Equal(t, []string{LangSW}, h.fi.lang)
	require.Equal(t, flowMenu, h.st.Flow)
}

func TestEngine_PostAJob_CancelBackAndFailure(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.tap(idPost, "Post a job")
	h.say("Cook")
	rs := h.say("0")
	require.Contains(t, rs[0].Text, "What is the job", "0 goes back one question")
	h.say("Cook")
	h.say("Nairobi")
	h.say("skip")
	h.say("skip")
	h.say("Cook lunch for 20 staff")
	h.fi.err = errors.New("queue down")
	rs = h.say("1")
	require.Contains(t, rs[0].Text, "Reply 1 to try again")
	require.Equal(t, stepConfirm, h.st.Step, "the draft is kept for a retry")
	h.fi.err = nil
	rs = h.say("1")
	require.Contains(t, rs[0].Text, "Thank you")
	require.Len(t, h.fi.got, 1)

	h.tap(idPost, "Post a job")
	for _, v := range []string{"Guard", "Thika", "skip", "skip", "Night shift"} {
		h.say(v)
	}
	rs = h.say("3")
	require.Contains(t, rs[0].Text, "cancelled")
	require.Len(t, h.fi.got, 1, "a cancelled draft is not sent")
}

func TestEngine_PostAJob_RejectsOverlongAnswers(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.tap(idPost, "Post a job")
	rs := h.say(strings.Repeat("x", 200))
	require.Contains(t, rs[0].Text, "a bit long")
	require.Equal(t, 0, h.st.PostStep)
}

func TestEngine_PostOffSaysSo(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.e.PostsEnabled = false
	rs := h.tap(idPost, "Post a job")
	require.Contains(t, rs[0].Text, "not open yet")
}

func TestEngine_StopConfirmsAndLeavesAlerts(t *testing.T) {
	h := newHarness(Sender{ContactID: "c3", ProfileID: "p-onboarded"})
	h.fa.accounts["p-onboarded"] = Account{Known: true, ProfileID: "p-onboarded", Onboarded: true, AlertsOn: true}
	h.tap(idSearch, "Search jobs")
	rs := h.say("STOP")
	require.Len(t, rs, 1)
	require.Contains(t, rs[0].Text, "Reply START")
	require.Empty(t, h.fa.set, "STOP is a WhatsApp opt-out in service-notification, not \"no alerts\"")
	require.Equal(t, flowMenu, h.st.Flow)

	rs = h.say("start")
	require.Contains(t, joined(rs), "Welcome back")
	require.Contains(t, joined(rs), "Search jobs")

	sw := newHarness(Sender{ContactID: "c4"})
	sw.say("habari")
	rs = sw.say("Acha")
	require.Contains(t, rs[0].Text, "ENDELEA")
}

func TestEngine_LanguageSwitchAndHelp(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.say("hi")
	rs := h.tap(idLanguage, "Kiswahili")
	require.Equal(t, LangSW, h.st.Lang)
	require.Contains(t, joined(rs), "Kiswahili")
	h.say("english")
	require.Equal(t, LangEN, h.st.Lang)
	rs = h.say("help")
	require.Contains(t, rs[0].Text, "STOP to stop messages")
	require.Contains(t, rs[0].Text, "add this phone number")
}

func TestEngine_StaleMenuTapWinsOverCurrentStep(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.tap(idSearch, "Search jobs")
	rs := h.tap(idPost, "Post a job")
	require.Contains(t, rs[0].Text, "post your job")
	require.Empty(t, h.fs.calls)
}

func TestEngine_MediaWithoutText(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	rs := h.e.Handle(context.Background(), &h.st, h.s, Input{MessageID: "m", Media: true})
	require.Len(t, rs, 2)
	require.Contains(t, rs[0].Text, "only read text")
}

func TestLabelledText_IsWhatTheIntakeReads(t *testing.T) {
	got := LabelledText(LangSW, PostDraft{Job: "Mpishi", Town: "Mombasa", Pay: "10,000 kwa mwezi", Details: "Kupika\nna kusafisha"})
	require.Equal(t, "KAZI: Mpishi\nMJI: Mombasa\nMSHAHARA: 10,000 kwa mwezi\nMAELEZO: Kupika\nna kusafisha", got)
	require.Equal(t, "JOB: Cook\nTOWN: Nairobi\nDETAILS: Lunch", LabelledText("fr", PostDraft{Job: "Cook", Town: "Nairobi", Details: "Lunch"}))
}

func TestDerivedID_StableValidXID(t *testing.T) {
	parent := "d4e5f6a7b8c9d0e1f2a3"
	a, b := DerivedID("ctbq1ggpf2t4c8dc0ft0", "reply", 0), DerivedID("ctbq1ggpf2t4c8dc0ft0", "reply", 0)
	require.Equal(t, a, b)
	require.NotEqual(t, a, DerivedID("ctbq1ggpf2t4c8dc0ft0", "reply", 1))
	require.Len(t, a, 20)
	require.Equal(t, "ctbq1g", a[:6], "the timestamp part is the parent's")
	require.Len(t, DerivedID(parent, "reply", 0), 20)
}

// Mid-flow, greetings and "sasa" are answers, not "back to the menu".
func TestEngine_PostStartDateSasaIsAnAnswer(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.say("habari")
	h.tap(idPost, "Tangaza kazi")
	h.say("Mpishi")
	h.say("Nakuru")
	h.say("ruka")
	rs := h.say("sasa")
	require.Contains(t, rs[0].Text, "Eleza kazi", "sasa answers the start question")
	require.Equal(t, "sasa", h.st.Post.Start)
	rs = h.say("menyu")
	require.Contains(t, rs[0].Text, "Tafuta kazi", "menu still leaves")
}

// A failed MORE keeps the place: the next MORE asks for the same page.
func TestEngine_FailedMoreKeepsTheCursor(t *testing.T) {
	h := newHarness(Sender{ContactID: "c1"})
	h.fs.pages["cook|Nairobi|"] = SearchPage{Jobs: []Job{{Title: "Cook", Slug: "c"}}, Next: "p2"}
	h.fs.pages["cook|Nairobi|p2"] = SearchPage{Jobs: []Job{{Title: "Chef", Slug: "chef"}}}
	h.say("1")
	h.say("cook")
	h.say("Nairobi")
	h.fs.err = errors.New("down")
	h.say("more")
	h.fs.err = nil
	rs := h.say("more")
	require.Contains(t, rs[0].Text, "/jobs/chef/")
	require.Equal(t, "cook|Nairobi|p2|5", h.fs.calls[len(h.fs.calls)-1])
}
