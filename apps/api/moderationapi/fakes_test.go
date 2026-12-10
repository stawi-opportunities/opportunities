//go:build integration

package moderationapi_test

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
)

// fakeKeto is a Keto stand-in that evaluates the service_opportunities OPL
// (opl/opportunities/service_opportunities.opl.ts) and tenancy_access#member
// over an in-memory tuple set.
type fakeKeto struct {
	mu      sync.Mutex
	tuples  []security.RelationTuple
	listErr error
}

// permits mirrors the generated OPL permits.
var permits = map[string][]string{
	"crawl_operate":     {"owner", "admin"},
	"moderation_manage": {"owner", "admin", "moderator"},
}

func (k *fakeKeto) add(ns, obj, rel, subject string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.tuples = append(k.tuples, security.RelationTuple{
		Object:   security.ObjectRef{Namespace: ns, ID: obj},
		Relation: rel,
		Subject:  security.SubjectRef{Namespace: security.NamespaceProfile, ID: subject},
	})
}

// grantRole gives profile a partition role the way tenancy does: Plane-1
// membership plus the role tuple in service_opportunities.
func (k *fakeKeto) grantRole(tenant, partition, profile, role string) {
	path := tenant + "/" + partition
	k.add("tenancy_access", path, "member", profile)
	k.add("service_opportunities", path, role, profile)
}

func (k *fakeKeto) has(ns, obj, rel, subject string) bool {
	for _, t := range k.tuples {
		if t.Object.Namespace == ns && t.Object.ID == obj && t.Relation == rel && t.Subject.ID == subject {
			return true
		}
	}
	return false
}

func (k *fakeKeto) Check(_ context.Context, req security.CheckRequest) (security.CheckResult, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	rels, ok := permits[req.Permission]
	if req.Object.Namespace != "service_opportunities" || !ok {
		rels = []string{req.Permission}
	} else {
		rels = append(append([]string{}, rels...), "granted_"+req.Permission)
	}
	for _, r := range rels {
		if k.has(req.Object.Namespace, req.Object.ID, r, req.Subject.ID) {
			return security.CheckResult{Allowed: true}, nil
		}
	}
	return security.CheckResult{Allowed: false, Reason: "no tuple"}, nil
}

func (k *fakeKeto) BatchCheck(ctx context.Context, reqs []security.CheckRequest) ([]security.CheckResult, error) {
	out := make([]security.CheckResult, 0, len(reqs))
	for _, r := range reqs {
		res, err := k.Check(ctx, r)
		if err != nil {
			return nil, err
		}
		out = append(out, res)
	}
	return out, nil
}

func (k *fakeKeto) ListRelations(_ context.Context, obj security.ObjectRef) ([]security.RelationTuple, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.listErr != nil {
		return nil, k.listErr
	}
	var out []security.RelationTuple
	for _, t := range k.tuples {
		if t.Object == obj {
			out = append(out, t)
		}
	}
	return out, nil
}

var errReadOnly = errors.New("fake keto: read only")

func (k *fakeKeto) WriteTuple(context.Context, security.RelationTuple) error    { return errReadOnly }
func (k *fakeKeto) WriteTuples(context.Context, []security.RelationTuple) error { return errReadOnly }
func (k *fakeKeto) DeleteTuple(context.Context, security.RelationTuple) error   { return errReadOnly }
func (k *fakeKeto) DeleteTuples(context.Context, []security.RelationTuple) error {
	return errReadOnly
}
func (k *fakeKeto) ListSubjectRelations(context.Context, security.SubjectRef, string) ([]security.RelationTuple, error) {
	return nil, nil
}
func (k *fakeKeto) Expand(context.Context, security.ObjectRef, string) ([]security.SubjectRef, error) {
	return nil, nil
}

// fakeAuthn accepts tokens of the form "<tenant>|<partition>|<profile>|<roles,...>".
type fakeAuthn struct{}

func (fakeAuthn) Authenticate(ctx context.Context, token string, _ ...security.AuthOption) (context.Context, error) {
	parts := strings.Split(token, "|")
	if len(parts) != 4 {
		return ctx, errors.New("bad token")
	}
	c := &security.AuthenticationClaims{
		TenantID: parts[0], PartitionID: parts[1], ProfileID: parts[2],
		Roles:            strings.Split(parts[3], ","),
		RegisteredClaims: jwt.RegisteredClaims{Subject: parts[2]},
	}
	return c.ClaimsToContext(ctx), nil
}

func token(tenant, partition, profile, roles string) string {
	return strings.Join([]string{tenant, partition, profile, roles}, "|")
}
