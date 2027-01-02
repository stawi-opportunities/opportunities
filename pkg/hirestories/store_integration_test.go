//go:build integration

package hirestories_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/hirestories"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type testEnv struct {
	ctx   context.Context
	gdb   *gorm.DB
	store *hirestories.Store
	now   time.Time
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	gdb, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	env := &testEnv{ctx: ctx, gdb: gdb, now: time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)}
	env.store = hirestories.NewStore(func(ctx context.Context, _ bool) *gorm.DB { return gdb.WithContext(ctx) })
	env.store.Now = func() time.Time { return env.now }
	return env
}

func (e *testEnv) seedSeeker(t *testing.T, profileID, candidateID, name string) {
	t.Helper()
	require.NoError(t, e.gdb.Create(&domain.CandidateProfile{
		BaseModel: domain.BaseModel{ID: candidateID}, ProfileID: profileID, Name: name,
		EmailDigest: "weekly", Subscription: domain.SubscriptionFree, ActiveJobLimit: 1,
	}).Error)
}

func (e *testEnv) seedApplication(t *testing.T, profileID, applicationID, jobTitle, employer, verification string) {
	t.Helper()
	app := &applications.ApplicationRecord{
		ApplicationID: applicationID, CandidateID: profileID, OpportunityID: "stawi_hire:job_" + applicationID,
		MatchID: "hire_" + applicationID, Status: string(applications.StatusAccepted),
		CurrentStage: ptr("hired"), SeekerStage: ptr("hired"), Source: string(applications.SourceStawiHire),
		SourceRef: applicationID, JobTitle: jobTitle, EmployerName: employer,
		Metadata:  json.RawMessage(`{"employer_note":"SECRET_EMPLOYER_NOTE","score":99}`),
		CreatedAt: e.now, UpdatedAt: e.now,
	}
	require.NoError(t, e.gdb.Create(app).Error)
	st := &applications.OutcomeStateRecord{
		ApplicationID: applicationID, CandidateID: profileID, Source: string(applications.SourceStawiHire),
		CurrentOutcome: string(applications.OutcomeHired), Verification: verification,
		TerminalOutcome: string(applications.OutcomeHired), TerminalAt: &e.now,
		LastEventID: "evt_" + applicationID, LastEventAt: e.now, CreatedAt: e.now, UpdatedAt: e.now,
	}
	require.NoError(t, e.gdb.Create(st).Error)
}

func ptr[T any](v T) *T { return &v }

func TestHireStoriesConsentLifecycleAndPublicRevocation(t *testing.T) {
	env := newEnv(t)
	env.seedSeeker(t, "prof_amina", "cand_amina", "Amina Wanjiku")
	env.seedApplication(t, "prof_amina", "app_amina", "Operations Supervisor", "Acme Logistics", string(applications.VerificationATSReported))

	// No consent -> no public story, and no story can exist without its consent record.
	stories, err := env.store.PublicStories(env.ctx, 0)
	require.NoError(t, err)
	require.Empty(t, stories)

	_, err = env.store.PublishStory(env.ctx, "", "admin_1")
	require.ErrorIs(t, err, hirestories.ErrInvalidInput)
	_, err = env.store.PublishStory(env.ctx, "consent_missing", "admin_1")
	require.ErrorIs(t, err, hirestories.ErrNotFound)

	// The database foreign key refuses a story with no consent record.
	bad := &hirestories.StoryRecord{
		BaseModel: domain.BaseModel{ID: domain.NewID(), CreatedAt: env.now, UpdatedAt: env.now},
		ConsentID: "missing_consent", ProfileID: "prof_amina", CandidateID: "prof_amina",
		ApplicationID: "app_amina", Outcome: "hired", DisplayName: "Amina", DisplayMode: hirestories.DisplayFirstName,
		AllowedFields: []string{"job_title"}, JobTitle: "Operations Supervisor", PublishedAt: env.now, PublishedBy: "admin",
	}
	require.Error(t, env.gdb.Create(bad).Error, "a story cannot be inserted without its consent record")

	state, err := env.store.ConsentState(env.ctx, "prof_amina")
	require.NoError(t, err)
	require.Equal(t, hirestories.ConsentVersion, state.ConsentVersion)
	require.Equal(t, hirestories.ConsentText, state.ConsentText)
	require.Len(t, state.Outcomes, 1)
	require.Equal(t, "app_amina", state.Outcomes[0].ApplicationID)
	require.Equal(t, "hired", state.Outcomes[0].Outcome)
	require.Nil(t, state.Outcomes[0].Consent)

	// Explicit consent submission records the exact text/version and is idempotent.
	in := hirestories.GrantInput{
		ProfileID: "prof_amina", ApplicationID: "app_amina",
		DisplayMode: hirestories.DisplayInitials, AllowedFields: []string{"job_title"},
	}
	first, err := env.store.GrantConsent(env.ctx, in)
	require.NoError(t, err)
	require.Equal(t, 1, first.Version)
	require.Equal(t, hirestories.ConsentVersion, first.ConsentVersion)
	require.Equal(t, hirestories.ConsentText, first.ConsentText)
	require.Equal(t, env.now, first.ConsentAt.UTC())
	require.Equal(t, "prof_amina", first.Actor)
	require.Equal(t, hirestories.DisplayInitials, first.DisplayMode)
	require.Equal(t, []string{"job_title"}, []string(first.AllowedFields))

	again, err := env.store.GrantConsent(env.ctx, in)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID, "the same consent version and preferences must be idempotent")
	require.Equal(t, 1, again.Version)
	var consentCount int64
	require.NoError(t, env.gdb.Model(&hirestories.ConsentRecord{}).Count(&consentCount).Error)
	require.Equal(t, int64(1), consentCount)

	// A changed preference appends a new consent version and withdraws the old one.
	second, err := env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_amina", ApplicationID: "app_amina",
		DisplayMode: hirestories.DisplayFirstName, AllowedFields: []string{"job_title", "employer"},
	})
	require.NoError(t, err)
	require.Equal(t, 2, second.Version)
	require.NotEqual(t, first.ID, second.ID)
	var old hirestories.ConsentRecord
	require.NoError(t, env.gdb.Where("id = ?", first.ID).Take(&old).Error)
	require.NotNil(t, old.WithdrawnAt)
	require.Equal(t, "superseded", old.WithdrawalReason)
	require.NoError(t, env.gdb.Model(&hirestories.ConsentRecord{}).Count(&consentCount).Error)
	require.Equal(t, int64(2), consentCount)

	// The superseded consent cannot publish a story.
	_, err = env.store.PublishStory(env.ctx, first.ID, "admin_1")
	require.ErrorIs(t, err, hirestories.ErrNotActive)

	// Publish from the active consent. Only allowed fields and the chosen safe name are stored.
	story, err := env.store.PublishStory(env.ctx, second.ID, "admin_1")
	require.NoError(t, err)
	require.Equal(t, second.ID, story.ConsentID)
	require.Equal(t, "Amina", story.DisplayName)
	require.Equal(t, "Operations Supervisor", story.JobTitle)
	require.Equal(t, "Acme Logistics", story.Employer)
	require.Equal(t, "admin_1", story.PublishedBy)

	// Publishing the same consent is idempotent.
	sameStory, err := env.store.PublishStory(env.ctx, second.ID, "admin_2")
	require.NoError(t, err)
	require.Equal(t, story.ID, sameStory.ID)
	var storyCount int64
	require.NoError(t, env.gdb.Model(&hirestories.StoryRecord{}).Count(&storyCount).Error)
	require.Equal(t, int64(1), storyCount)

	stories, err = env.store.PublicStories(env.ctx, 0)
	require.NoError(t, err)
	require.Len(t, stories, 1)
	require.Equal(t, hirestories.PublicStory{
		DisplayName: "Amina", JobTitle: "Operations Supervisor", Employer: "Acme Logistics",
		Outcome: "hired", PublishedAt: env.now,
	}, stories[0])

	// Withdrawal removes the public story immediately while keeping the consent record.
	env.now = env.now.Add(2 * time.Hour)
	withdrawn, changed, err := env.store.WithdrawConsent(env.ctx, "prof_amina", "app_amina", "prof_amina")
	require.NoError(t, err)
	require.True(t, changed)
	require.NotNil(t, withdrawn.WithdrawnAt)
	require.Equal(t, env.now, withdrawn.WithdrawnAt.UTC())
	require.Equal(t, "candidate_withdrawn", withdrawn.WithdrawalReason)
	stories, err = env.store.PublicStories(env.ctx, 0)
	require.NoError(t, err)
	require.Empty(t, stories, "withdrawal must remove the public story immediately")

	var revoked hirestories.StoryRecord
	require.NoError(t, env.gdb.Where("id = ?", story.ID).Take(&revoked).Error)
	require.NotNil(t, revoked.RevokedAt)
	require.Equal(t, "consent_withdrawn", revoked.RevokeReason)

	// Withdrawal is idempotent and still keeps the record.
	withdrawnAgain, changed, err := env.store.WithdrawConsent(env.ctx, "prof_amina", "app_amina", "prof_amina")
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, withdrawn.ID, withdrawnAgain.ID)
	require.NotNil(t, withdrawnAgain.WithdrawnAt)

	// A withdrawn consent cannot publish, and a fresh consent creates a new version.
	_, err = env.store.PublishStory(env.ctx, second.ID, "admin_1")
	require.ErrorIs(t, err, hirestories.ErrNotActive)
	third, err := env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_amina", ApplicationID: "app_amina",
		DisplayMode: hirestories.DisplayAnonymous, AllowedFields: []string{"employer"},
	})
	require.NoError(t, err)
	require.Equal(t, 3, third.Version)
	require.NotEqual(t, second.ID, third.ID)
	stories, err = env.store.PublicStories(env.ctx, 0)
	require.NoError(t, err)
	require.Empty(t, stories, "re-consent alone must not republish a revoked story")

	published, err := env.store.PublishStory(env.ctx, third.ID, "admin_1")
	require.NoError(t, err)
	require.Equal(t, "A Stawi CV seeker", published.DisplayName)
	require.Empty(t, published.JobTitle, "job title was not in the allowed fields")
	require.Equal(t, "Acme Logistics", published.Employer)
	stories, err = env.store.PublicStories(env.ctx, 0)
	require.NoError(t, err)
	require.Len(t, stories, 1)
	require.Equal(t, "A Stawi CV seeker", stories[0].DisplayName)
	require.Empty(t, stories[0].JobTitle)
	require.Equal(t, "Acme Logistics", stories[0].Employer)

	// No public response has ever carried private identifiers or employer-private data.
	body, err := json.Marshal(stories)
	require.NoError(t, err)
	for _, secret := range []string{"prof_amina", "cand_amina", "app_amina", "SECRET_EMPLOYER_NOTE", "score", second.ID} {
		require.NotContains(t, string(body), secret)
	}
}

func TestHireStoriesOwnershipEligibilityAndNoLeak(t *testing.T) {
	env := newEnv(t)
	env.seedSeeker(t, "prof_amina", "cand_amina", "Amina Wanjiku")
	env.seedSeeker(t, "prof_baraka", "cand_baraka", "Baraka Otieno")
	env.seedApplication(t, "prof_amina", "app_amina", "Head Cook", "Serena Hotel", string(applications.VerificationATSReported))
	env.seedApplication(t, "prof_baraka", "app_baraka", "Watchman", "Gate Co", string(applications.VerificationCorroborated))

	// Candidate-reported (self-reported) hires are not eligible for a public story.
	env.seedApplication(t, "prof_amina", "app_unverified", "Driver", "Private", string(applications.VerificationCandidateReported))

	aminaState, err := env.store.ConsentState(env.ctx, "prof_amina")
	require.NoError(t, err)
	require.Len(t, aminaState.Outcomes, 1, "unverified hires are not offered for consent")
	require.Equal(t, "app_amina", aminaState.Outcomes[0].ApplicationID)

	// A different seeker cannot consent to or withdraw another seeker's application.
	_, err = env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_baraka", ApplicationID: "app_amina",
		DisplayMode: hirestories.DisplayAnonymous, AllowedFields: []string{"job_title"},
	})
	require.ErrorIs(t, err, hirestories.ErrNotFound)
	_, _, err = env.store.WithdrawConsent(env.ctx, "prof_baraka", "app_amina", "prof_baraka")
	require.ErrorIs(t, err, hirestories.ErrNotFound)

	// Consent cannot be recorded for an ineligible outcome even on the seeker's own row.
	_, err = env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_amina", ApplicationID: "app_unverified",
		DisplayMode: hirestories.DisplayAnonymous, AllowedFields: []string{"job_title"},
	})
	require.ErrorIs(t, err, hirestories.ErrNotEligible)

	// Invalid preferences and stale consent versions are rejected.
	_, err = env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_amina", ApplicationID: "app_amina",
		DisplayMode: "public_full_name", AllowedFields: []string{"job_title"},
	})
	require.ErrorIs(t, err, hirestories.ErrInvalidInput)
	_, err = env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_amina", ApplicationID: "app_amina",
		DisplayMode: hirestories.DisplayAnonymous, AllowedFields: []string{"email"},
	})
	require.ErrorIs(t, err, hirestories.ErrInvalidInput)

	barakaState, err := env.store.ConsentState(env.ctx, "prof_baraka")
	require.NoError(t, err)
	require.Len(t, barakaState.Outcomes, 1)
	require.Equal(t, "app_baraka", barakaState.Outcomes[0].ApplicationID)

	// Grant for Baraka and check the public story is anonymised and leaks no owner keys.
	consent, err := env.store.GrantConsent(env.ctx, hirestories.GrantInput{
		ProfileID: "prof_baraka", ApplicationID: "app_baraka",
		DisplayMode: hirestories.DisplayAnonymous, AllowedFields: []string{"job_title"},
	})
	require.NoError(t, err)
	story, err := env.store.PublishStory(env.ctx, consent.ID, "admin_1")
	require.NoError(t, err)
	require.Equal(t, "A Stawi CV seeker", story.DisplayName)
	require.Equal(t, "Watchman", story.JobTitle)
	require.Empty(t, story.Employer)

	// Only Baraka's story is public, and no public shape leaks owner keys or
	// the candidate's name. Amina's state still has no consent from Baraka's activity.
	stories, err := env.store.PublicStories(env.ctx, 0)
	require.NoError(t, err)
	require.Len(t, stories, 1)
	require.Equal(t, "Watchman", stories[0].JobTitle)
	body, err := json.Marshal(stories)
	require.NoError(t, err)
	for _, secret := range []string{"Baraka", "prof_baraka", "cand_baraka", "app_baraka", consent.ID} {
		require.False(t, strings.Contains(string(body), secret), string(body))
	}
	aminaState, err = env.store.ConsentState(env.ctx, "prof_amina")
	require.NoError(t, err)
	require.Nil(t, aminaState.Outcomes[0].Consent)
}

func TestHireStoriesConcurrentIdenticalConsentIsIdempotent(t *testing.T) {
	env := newEnv(t)
	env.seedSeeker(t, "prof_amina", "cand_amina", "Amina Wanjiku")
	env.seedApplication(t, "prof_amina", "app_amina", "Operations Supervisor", "Acme Logistics", string(applications.VerificationATSReported))

	const workers = 8
	start := make(chan struct{})
	type result struct {
		rec *hirestories.ConsentRecord
		err error
	}
	results := make(chan result, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec, err := env.store.GrantConsent(env.ctx, hirestories.GrantInput{
				ProfileID: "prof_amina", ApplicationID: "app_amina",
				DisplayMode: hirestories.DisplayInitials, AllowedFields: []string{"job_title"},
			})
			results <- result{rec: rec, err: err}
		}()
	}
	close(start)
	wg.Wait()
	close(results)

	var id string
	for r := range results {
		require.NoError(t, r.err)
		require.NotNil(t, r.rec)
		require.Equal(t, 1, r.rec.Version)
		if id == "" {
			id = r.rec.ID
		}
		require.Equal(t, id, r.rec.ID, "concurrent identical consent must return one record")
	}
	var count int64
	require.NoError(t, env.gdb.Model(&hirestories.ConsentRecord{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
}
