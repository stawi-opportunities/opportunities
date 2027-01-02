package account

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	frameclient "github.com/pitabwire/frame/v3/client"
	"github.com/pitabwire/frame/v3/security"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
)

// maxOnSite bounds the applications to employers in an export.
const maxOnSite = 2000

// onSitePage is the ATS page size used to read them.
const onSitePage = 200

// atsTimeout bounds one ATS call (a delete is one transaction per seeker).
const atsTimeout = 20 * time.Second

// NewATSApplications dials the ATS at uri: no service credentials and no
// tenancy headers on the client, each call carries the seeker's own token.
// nil for an empty uri.
func NewATSApplications(ctx context.Context, uri string) *ATSApplications {
	if uri == "" {
		return nil
	}
	httpClient := frameclient.NewHTTPClient(ctx, frameclient.WithHTTPTimeout(atsTimeout), frameclient.WithHTTPNoAuth())
	return &ATSApplications{Client: atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(httpClient, uri)))}
}

// ATSApplications reads and deletes the seeker's applications to employers
// through the ATS's candidate API. Every call carries the seeker's own bearer
// token, so the ATS acts on the caller's applications only and this service
// needs no permission there.
type ATSApplications struct {
	Client atsv1connect.AtsServiceClient
}

// errNotSelf refuses a call for anyone but the signed-in seeker.
var errNotSelf = errors.New("account: only the signed-in seeker's applications")

// selfCall is ctx carrying the caller's bearer token, when the caller is
// profileID.
func (a ATSApplications) selfCall(ctx context.Context, profileID string) (context.Context, error) {
	if a.Client == nil {
		return nil, errors.New("account: no ATS client")
	}
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || profileID == "" {
		return nil, errNotSelf
	}
	if subject, _ := claims.GetSubject(); claims.GetProfileID() != profileID && subject != profileID {
		return nil, errNotSelf
	}
	token := security.JwtFromContext(ctx)
	if token == "" {
		return nil, errors.New("account: no caller token for the ATS")
	}
	callCtx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+token)
	return callCtx, nil
}

// List returns the seeker's applications to employers, newest first.
func (a ATSApplications) List(ctx context.Context, profileID string) ([]OnSiteApplication, bool, error) {
	callCtx, err := a.selfCall(ctx, profileID)
	if err != nil {
		return nil, false, err
	}
	out := []OnSiteApplication{}
	token := ""
	for {
		resp, err := a.Client.ListMyApplications(callCtx, &atsv1.ListMyApplicationsRequest{PageSize: onSitePage, PageToken: token})
		if err != nil {
			return nil, false, fmt.Errorf("ats: list my applications: %w", err)
		}
		for _, app := range resp.GetApplications() {
			if len(out) == maxOnSite {
				return out, true, nil
			}
			out = append(out, onSiteOf(app))
		}
		token = resp.GetNextPageToken()
		if token == "" {
			return out, false, nil
		}
	}
}

// ApplyToJob applies to a Stawi Hire job or free post through the ATS's
// candidate apply contract, carrying the seeker's own bearer token. The ATS
// is idempotent for an active application and returns created=false then.
func (a ATSApplications) ApplyToJob(ctx context.Context, profileID, jobID, coverNote string, consent bool) (OnSiteApplication, bool, error) {
	callCtx, err := a.selfCall(ctx, profileID)
	if err != nil {
		return OnSiteApplication{}, false, err
	}
	resp, err := a.Client.ApplyToJob(callCtx, &atsv1.ApplyToJobRequest{
		JobId: jobID, Consent: consent, CoverNote: coverNote,
	})
	if err != nil {
		return OnSiteApplication{}, false, fmt.Errorf("ats: apply to job: %w", err)
	}
	return onSiteOf(resp.GetApplication()), resp.GetCreated(), nil
}

// Delete withdraws and anonymises the seeker's applications at every
// employer.
func (a ATSApplications) Delete(ctx context.Context, profileID string) (int64, error) {
	callCtx, err := a.selfCall(ctx, profileID)
	if err != nil {
		return 0, err
	}
	resp, err := a.Client.DeleteMyApplications(callCtx, &atsv1.DeleteMyApplicationsRequest{})
	if err != nil {
		return 0, fmt.Errorf("ats: delete my applications: %w", err)
	}
	return int64(resp.GetApplications()), nil
}

func onSiteOf(app *atsv1.Application) OnSiteApplication {
	return OnSiteApplication{
		ID: app.GetId(), JobID: app.GetJobId(), JobTitle: app.GetJobTitle(), Employer: app.GetEmployerName(),
		Stage: app.GetStage(), Status: app.GetStatus(), CoverNote: app.GetCoverNote(),
		ConsentAt: parseTime(app.GetConsentAt()), AppliedAt: parseTime(app.GetCreatedAt()),
		LastChangeAt: parseTime(app.GetUpdatedAt()), StageRevision: app.GetStageRevision(),
	}
}

func parseTime(v string) *time.Time {
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return nil
	}
	return &t
}
