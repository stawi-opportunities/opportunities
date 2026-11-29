package service

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	workflowv1 "github.com/antinvestor/service-trustage/gen/go/workflow/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"
)

// fakeTrustage models the Trustage workflow API as the server behaves:
//   - CreateWorkflow returns an identical non-archived version as is, else
//     creates the next version as DRAFT;
//   - ActivateWorkflow makes a version ACTIVE and moves the name's schedule to
//     it, without archiving older ACTIVE versions;
//   - ArchiveWorkflow archives one version and turns off every schedule of the
//     workflow NAME (scheduleRepo.DeactivateByWorkflow), not just its own.
type fakeTrustage struct {
	mu        sync.Mutex
	defs      []*workflowv1.WorkflowDefinition
	scheduled map[string]int32 // name -> version whose schedule is live (0: none)
}

func newFakeTrustage() *fakeTrustage { return &fakeTrustage{scheduled: map[string]int32{}} }

func (f *fakeTrustage) ListWorkflows(_ context.Context, req *workflowv1.ListWorkflowsRequest) (*workflowv1.ListWorkflowsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*workflowv1.WorkflowDefinition
	for _, d := range f.defs {
		if req.GetName() == "" || d.GetName() == req.GetName() {
			out = append(out, d)
		}
	}
	return &workflowv1.ListWorkflowsResponse{Items: out}, nil
}

func (f *fakeTrustage) CreateWorkflow(_ context.Context, req *workflowv1.CreateWorkflowRequest) (*workflowv1.CreateWorkflowResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := req.GetDsl().GetFields()["name"].GetStringValue()
	blob, _ := protojson.Marshal(req.GetDsl())
	var next int32 = 1
	for _, d := range f.defs {
		if d.GetName() != name {
			continue
		}
		existing, _ := protojson.Marshal(d.GetDsl())
		if d.GetStatus() != workflowv1.WorkflowStatus_WORKFLOW_STATUS_ARCHIVED && string(existing) == string(blob) {
			return &workflowv1.CreateWorkflowResponse{Workflow: d}, nil
		}
		if d.GetVersion() >= next {
			next = d.GetVersion() + 1
		}
	}
	d := &workflowv1.WorkflowDefinition{
		Id: name + "-v" + string(rune('0'+next)), Name: name, Version: next,
		Status: workflowv1.WorkflowStatus_WORKFLOW_STATUS_DRAFT, Dsl: req.GetDsl(),
	}
	f.defs = append(f.defs, d)
	return &workflowv1.CreateWorkflowResponse{Workflow: d}, nil
}

func (f *fakeTrustage) find(id string) *workflowv1.WorkflowDefinition {
	for _, d := range f.defs {
		if d.GetId() == id {
			return d
		}
	}
	return nil
}

func (f *fakeTrustage) ActivateWorkflow(_ context.Context, req *workflowv1.ActivateWorkflowRequest) (*workflowv1.ActivateWorkflowResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.find(req.GetId())
	if d == nil {
		return nil, connect.NewError(connect.CodeNotFound, "not found")
	}
	if d.GetStatus() == workflowv1.WorkflowStatus_WORKFLOW_STATUS_ARCHIVED {
		return nil, connect.NewError(connect.CodeFailedPrecondition, "archived")
	}
	d.Status = workflowv1.WorkflowStatus_WORKFLOW_STATUS_ACTIVE
	f.scheduled[d.GetName()] = d.GetVersion()
	return &workflowv1.ActivateWorkflowResponse{}, nil
}

func (f *fakeTrustage) ArchiveWorkflow(_ context.Context, req *workflowv1.ArchiveWorkflowRequest) (*workflowv1.ArchiveWorkflowResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d := f.find(req.GetId())
	if d == nil {
		return nil, connect.NewError(connect.CodeNotFound, "not found")
	}
	d.Status = workflowv1.WorkflowStatus_WORKFLOW_STATUS_ARCHIVED
	f.scheduled[d.GetName()] = 0
	return &workflowv1.ArchiveWorkflowResponse{}, nil
}

// active returns the versions of name that are ACTIVE, ascending.
func (f *fakeTrustage) active(name string) []int32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []int32
	for _, d := range f.defs {
		if d.GetName() == name && d.GetStatus() == workflowv1.WorkflowStatus_WORKFLOW_STATUS_ACTIVE {
			out = append(out, d.GetVersion())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func writeWorkflow(t *testing.T, dir, file, name, cron string) {
	t.Helper()
	doc := `{"name":"` + name + `","schedules":[{"name":"tick","cron_expr":"` + cron + `"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(doc), 0o600))
}

// Changing a workflow definition twice leaves exactly one ACTIVE version, the
// newest, and its schedule is the live one.
func TestSyncWorkflowDefinitions_ChangedDefinitionLeavesOneActiveVersion(t *testing.T) {
	ctx := context.Background()
	fake := newFakeTrustage()
	dir := t.TempDir()
	const name = "opportunities.scheduler.tick"

	for i, cron := range []string{"*/5 * * * *", "*/10 * * * *", "*/15 * * * *"} {
		writeWorkflow(t, dir, "scheduler-tick.json", name, cron)
		require.NoError(t, SyncWorkflowDefinitions(ctx, fake, dir))
		require.Equal(t, []int32{int32(i + 1)}, fake.active(name), "after sync %d", i+1)
		require.Equal(t, int32(i+1), fake.scheduled[name], "the newest version's schedule is live")
	}

	// An unchanged re-sync keeps that single version and its schedule.
	require.NoError(t, SyncWorkflowDefinitions(ctx, fake, dir))
	require.Equal(t, []int32{3}, fake.active(name))
	require.Equal(t, int32(3), fake.scheduled[name])
}

// A Trustage already left with two ACTIVE versions (the stuck v8.1.8 rollout)
// is repaired by the next sync, even when the definition did not change.
func TestSyncWorkflowDefinitions_RepairsExistingDuplicateActiveVersions(t *testing.T) {
	ctx := context.Background()
	fake := newFakeTrustage()
	dir := t.TempDir()
	const name = "opportunities.crawl.watchdog"

	writeWorkflow(t, dir, "crawl-watchdog.json", name, "*/5 * * * *")
	require.NoError(t, SyncWorkflowDefinitions(ctx, fake, dir))
	// Simulate the old loader: a changed definition created and activated
	// without archiving version 1.
	dsl, err := structpb.NewStruct(map[string]any{"name": name, "schedules": []any{map[string]any{"name": "tick", "cron_expr": "*/7 * * * *"}}})
	require.NoError(t, err)
	created, err := fake.CreateWorkflow(ctx, &workflowv1.CreateWorkflowRequest{Dsl: dsl})
	require.NoError(t, err)
	_, err = fake.ActivateWorkflow(ctx, &workflowv1.ActivateWorkflowRequest{Id: created.GetWorkflow().GetId()})
	require.NoError(t, err)
	require.Equal(t, []int32{1, 2}, fake.active(name))

	writeWorkflow(t, dir, "crawl-watchdog.json", name, "*/7 * * * *")
	require.NoError(t, SyncWorkflowDefinitions(ctx, fake, dir))
	require.Equal(t, []int32{2}, fake.active(name))
	require.Equal(t, int32(2), fake.scheduled[name], "archiving version 1 must not leave version 2 without its schedule")
}

func TestSyncWorkflowDefinitions_MissingDirectoryIsANoOp(t *testing.T) {
	require.NoError(t, SyncWorkflowDefinitions(context.Background(), newFakeTrustage(), filepath.Join(t.TempDir(), "absent")))
}
