package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/antinvestor/service-trustage/client/workflows"
	workflowv1 "github.com/antinvestor/service-trustage/gen/go/workflow/v1"
	"github.com/pitabwire/util"
)

// SyncWorkflowDefinitions registers every workflow document in dir with
// Trustage (workflows.SyncFromDir), then leaves exactly one ACTIVE version of
// each synced workflow: the newest.
//
// Trustage's ActivateWorkflow switches schedules and trigger bindings to the
// new version but leaves older versions ACTIVE, so every changed definition
// would add another ACTIVE version. The older ones are archived here.
// ArchiveWorkflow turns off every schedule of the workflow name, not only the
// archived version's, so the kept version is activated again afterwards
// (idempotent on an ACTIVE version) to put its schedules back. Between the two
// calls the workflow has no live schedule for a moment; a fire due in that
// window is computed again by the re-activation.
func SyncWorkflowDefinitions(ctx context.Context, client WorkflowClient, dir string) error {
	if err := workflows.SyncFromDir(ctx, client, dir); err != nil {
		return err
	}
	names, err := workflowNames(dir)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := archiveSupersededVersions(ctx, client, name); err != nil {
			return err
		}
	}
	return nil
}

// workflowNames returns the DSL name of every *.json document directly in
// dir, sorted. A missing directory has none.
func workflowNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workflows: read dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
		if readErr != nil {
			return nil, fmt.Errorf("workflows: read %s: %w", e.Name(), readErr)
		}
		var doc struct {
			Name string `json:"name"`
		}
		if jsonErr := json.Unmarshal(raw, &doc); jsonErr != nil {
			return nil, fmt.Errorf("workflows: parse %s: %w", e.Name(), jsonErr)
		}
		if doc.Name != "" {
			names = append(names, doc.Name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// archiveSupersededVersions archives every ACTIVE version of name except the
// newest, then re-activates the newest (see SyncWorkflowDefinitions).
func archiveSupersededVersions(ctx context.Context, client WorkflowClient, name string) error {
	resp, err := client.ListWorkflows(ctx, &workflowv1.ListWorkflowsRequest{Name: name})
	if err != nil {
		return fmt.Errorf("workflows: list %s: %w", name, err)
	}
	var active []*workflowv1.WorkflowDefinition
	for _, it := range resp.GetItems() {
		if it.GetName() == name && it.GetStatus() == workflowv1.WorkflowStatus_WORKFLOW_STATUS_ACTIVE {
			active = append(active, it)
		}
	}
	if len(active) < 2 {
		return nil
	}
	sort.Slice(active, func(i, j int) bool { return active[i].GetVersion() > active[j].GetVersion() })
	keep := active[0]
	for _, old := range active[1:] {
		if _, err := client.ArchiveWorkflow(ctx, &workflowv1.ArchiveWorkflowRequest{Id: old.GetId()}); err != nil {
			return fmt.Errorf("workflows: archive %s v%d (id=%s): %w", name, old.GetVersion(), old.GetId(), err)
		}
		util.Log(ctx).WithField("workflow", name).WithField("version", old.GetVersion()).
			Info("workflows: archived superseded version")
	}
	if _, err := client.ActivateWorkflow(ctx, &workflowv1.ActivateWorkflowRequest{Id: keep.GetId()}); err != nil {
		return fmt.Errorf("workflows: re-activate %s v%d (id=%s): %w", name, keep.GetVersion(), keep.GetId(), err)
	}
	return nil
}
