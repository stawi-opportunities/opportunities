package notify_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func TestRequiredTemplateNames_Complete(t *testing.T) {
	t.Parallel()
	names := notify.RequiredTemplateNames()
	require.Len(t, names, 20)
	want := map[string]bool{
		notify.DefaultTemplateMatchesReady:          true,
		notify.DefaultTemplateMatchesFree:           true,
		notify.DefaultTemplateMatchesDigest:         true,
		notify.DefaultTemplateWeeklyJobsDigest:      true,
		notify.DefaultTemplateCVStaleNudge:          true,
		notify.DefaultTemplateATSReport:             true,
		notify.DefaultTemplateATSInterviewScheduled: true,
		notify.DefaultTemplatePassEndingSoon:        true,
		notify.DefaultTemplatePassEnded:             true,
		notify.DefaultTemplateRenewalDue:            true,
		notify.DefaultTemplateATSApplicationUpdated: true,
		notify.DefaultTemplateATSWorkspaceInvite:    true,
		notify.DefaultTemplateATSInterviewProposed:  true,
		notify.DefaultTemplateATSApplicantNew:       true,
		notify.DefaultTemplateReminderDue:           true,
		notify.DefaultTemplateInterviewReminder:     true,
		notify.DefaultTemplateInterviewInvite:       true,
		notify.DefaultTemplateJobClosed:             true,
		notify.DefaultTemplateDeadlineReminder:      true,
		notify.DefaultTemplateHearBackPrompt:        true,
	}
	for _, n := range names {
		require.True(t, want[n], "unexpected or missing default: %s", n)
		delete(want, n)
	}
	require.Empty(t, want)
}

func TestCatalog_EnvOverrideNames(t *testing.T) {
	t.Parallel()
	cfg := notify.Templates{
		MatchesReady:  "template.custom.ready",
		MatchesDigest: "template.custom.digest",
	}
	cat := notify.Catalog(cfg)
	var foundReady, foundDigest bool
	for _, d := range cat {
		require.NotEmpty(t, d.Data["subject"], d.Name)
		require.NotEmpty(t, d.Data["html"], d.Name)
		require.NotEmpty(t, d.Data["text"], d.Name)
		if d.Name == "template.custom.ready" {
			foundReady = true
		}
		if d.Name == "template.custom.digest" {
			foundDigest = true
		}
	}
	require.True(t, foundReady)
	require.True(t, foundDigest)
}

// ensureAdmin forces TemplateSearch to fail so EnsureAll falls through to TemplateSave.
type ensureAdmin struct {
	saved []string
}

func (a *ensureAdmin) TemplateSearch(
	context.Context, *notificationv1.TemplateSearchRequest,
) (notificationv1connect.NotificationServiceTemplateSearchClientStream, error) {
	return notificationv1connect.NotificationServiceTemplateSearchClientStream{}, io.EOF
}

func (a *ensureAdmin) TemplateSave(
	_ context.Context,
	req *notificationv1.TemplateSaveRequest,
) (*notificationv1.TemplateSaveResponse, error) {
	name := req.GetName()
	if name == "" {
		return nil, errors.New("empty name")
	}
	if req.GetData() == nil || len(req.GetData().GetFields()) == 0 {
		return nil, errors.New("empty data")
	}
	a.saved = append(a.saved, name)
	return &notificationv1.TemplateSaveResponse{
		Data: &notificationv1.Template{Name: name},
	}, nil
}

func TestEnsureAll_SavesMissingTemplates(t *testing.T) {
	t.Parallel()
	admin := &ensureAdmin{}
	err := notify.EnsureAll(context.Background(), admin, notify.Templates{})
	require.NoError(t, err)
	require.Len(t, admin.saved, 20)
}

func TestEnsureAll_NilClient(t *testing.T) {
	t.Parallel()
	err := notify.EnsureAll(context.Background(), nil, notify.Templates{})
	require.Error(t, err)
}

type failSaveAdmin struct{}

func (f *failSaveAdmin) TemplateSearch(
	context.Context, *notificationv1.TemplateSearchRequest,
) (notificationv1connect.NotificationServiceTemplateSearchClientStream, error) {
	return notificationv1connect.NotificationServiceTemplateSearchClientStream{}, errors.New("no search")
}

func (f *failSaveAdmin) TemplateSave(
	context.Context, *notificationv1.TemplateSaveRequest,
) (*notificationv1.TemplateSaveResponse, error) {
	return nil, errors.New("save denied")
}

func TestEnsureAll_SaveError(t *testing.T) {
	t.Parallel()
	err := notify.EnsureAll(context.Background(), &failSaveAdmin{}, notify.Templates{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "failed to ensure")
}

// searchCountingAdmin records searches and saves; its search would report
// nothing, so only SyncAll's own decision decides what is saved.
type searchCountingAdmin struct {
	ensureAdmin
	searches int
	bodies   map[string]string
}

func (a *searchCountingAdmin) TemplateSearch(
	ctx context.Context, req *notificationv1.TemplateSearchRequest,
) (notificationv1connect.NotificationServiceTemplateSearchClientStream, error) {
	a.searches++
	return a.ensureAdmin.TemplateSearch(ctx, req)
}

func (a *searchCountingAdmin) TemplateSave(
	ctx context.Context, req *notificationv1.TemplateSaveRequest,
) (*notificationv1.TemplateSaveResponse, error) {
	if a.bodies == nil {
		a.bodies = map[string]string{}
	}
	a.bodies[req.GetName()] = req.GetData().GetFields()["html"].GetStringValue()
	return a.ensureAdmin.TemplateSave(ctx, req)
}

func TestSyncAll_SavesEveryTemplateWithoutLookingForExistingOnes(t *testing.T) {
	t.Parallel()
	admin := &searchCountingAdmin{}
	require.NoError(t, notify.SyncAll(context.Background(), admin, notify.Templates{}))
	want := make([]string, 0, len(notify.SyncCatalog(notify.Templates{})))
	for _, d := range notify.SyncCatalog(notify.Templates{}) {
		want = append(want, d.Name)
	}
	require.Len(t, want, len(notify.RequiredTemplateNames())+10, "the catalog plus 7 job posting templates (name/language) and the 3 post review notices")
	require.ElementsMatch(t, want, admin.saved)
	require.Subset(t, admin.saved, notify.RequiredTemplateNames())
	require.Zero(t, admin.searches, "sync replaces stored copies; it must not skip existing names")
}

func TestEnsureAll_LooksForExistingTemplatesFirst(t *testing.T) {
	t.Parallel()
	admin := &searchCountingAdmin{}
	require.NoError(t, notify.EnsureAll(context.Background(), admin, notify.Templates{}))
	require.Equal(t, len(notify.RequiredTemplateNames()), admin.searches)
}

func TestSyncAll_NilClientAndSaveError(t *testing.T) {
	t.Parallel()
	require.Error(t, notify.SyncAll(context.Background(), nil, notify.Templates{}))
	err := notify.SyncAll(context.Background(), &failSaveAdmin{}, notify.Templates{})
	require.ErrorContains(t, err, "failed to ensure")
}
