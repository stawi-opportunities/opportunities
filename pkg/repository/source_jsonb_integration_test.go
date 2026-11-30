//go:build integration

package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// These run through a Frame pool (pgx simple protocol), where a Go map,
// struct or []string handed to Updates cannot be encoded for a jsonb or
// text[] column unless it is serialised first.

func TestSourceInsertIfAbsent_InsertsJSONBMetadataAndKeepsExistingRow(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	src := &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://upsert.example.com",
		Status: domain.SourceActive, Kinds: pq.StringArray{"job"},
		RequiredAttributesByKind: map[string][]string{"job": {"title"}}}
	inserted, err := repo.InsertIfAbsent(ctx, src)
	require.NoError(t, err, "insert")
	require.True(t, inserted)

	inserted, err = repo.InsertIfAbsent(ctx, &domain.Source{Type: domain.SourceGenericHTML,
		BaseURL: "https://upsert.example.com", Status: domain.SourceActive,
		Kinds:                    pq.StringArray{"job", "scholarship"},
		RequiredAttributesByKind: map[string][]string{"job": {"title", "company"}}})
	require.NoError(t, err, "existing row")
	require.False(t, inserted)

	got, err := repo.GetByTypeAndURL(ctx, domain.SourceGenericHTML, "https://upsert.example.com")
	require.NoError(t, err)
	require.Equal(t, src.ID, got.ID)
	require.Equal(t, []string{"job"}, []string(got.Kinds))
	require.Equal(t, map[string][]string{"job": {"title"}}, got.RequiredAttributesByKind)
}

func TestSourceSaveVerificationReport_PersistsReport(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	src := &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://verify.example.com",
		Status: domain.SourceVerifying, Kinds: pq.StringArray{"job"}}
	require.NoError(t, repo.Create(ctx, src))

	report := &domain.VerificationReport{URLValid: true}
	require.NoError(t, repo.SaveVerificationReport(ctx, src.ID, report, domain.SourceVerified, time.Now()))

	got, err := repo.GetByID(ctx, src.ID)
	require.NoError(t, err)
	require.Equal(t, domain.SourceVerified, got.Status)
	require.NotNil(t, got.VerificationReport)
	require.True(t, got.VerificationReport.URLValid)
	require.NotNil(t, got.LastVerifiedAt)
}

// The admin PATCH passes request values straight to Update: kinds as a plain
// []string (gorm would expand it into a tuple) and the required-attributes map.
func TestSourceUpdate_AdminPatchKindsAndRequiredAttributes(t *testing.T) {
	g, _, ctx := setupCandidateDB(t)
	repo := repository.NewSourceRepository(func(context.Context, bool) *gorm.DB { return g })
	src := &domain.Source{Type: domain.SourceGenericHTML, BaseURL: "https://patch.example.com",
		Status: domain.SourceActive, Kinds: pq.StringArray{"job"}}
	require.NoError(t, repo.Create(ctx, src))

	require.NoError(t, repo.Update(ctx, src.ID, map[string]any{
		"kinds":                       []string{"job", "scholarship"},
		"required_attributes_by_kind": map[string][]string{"job": {"title"}},
	}))
	got, err := repo.GetByID(ctx, src.ID)
	require.NoError(t, err)
	require.Equal(t, []string{"job", "scholarship"}, []string(got.Kinds))
	require.Equal(t, map[string][]string{"job": {"title"}}, got.RequiredAttributesByKind)

	// A nil map clears the requirements to the column default, not JSON null.
	require.NoError(t, repo.Update(ctx, src.ID, map[string]any{
		"required_attributes_by_kind": map[string][]string(nil),
	}))
	got, err = repo.GetByID(ctx, src.ID)
	require.NoError(t, err)
	require.Empty(t, got.RequiredAttributesByKind)
	var raw string
	require.NoError(t, g.Raw(`SELECT required_attributes_by_kind::text FROM sources WHERE id = ?`, src.ID).Scan(&raw).Error)
	require.Equal(t, "{}", raw)
}
