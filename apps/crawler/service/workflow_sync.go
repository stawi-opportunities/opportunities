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
// Trustage (workflows.SyncFromDir: create, then activate a new version), then
// checks that each synced workflow has exactly one ACTIVE version.
//
// Trustage keeps a single ACTIVE version per name: activating a version
// archives the others in the same transaction, and archiving a version stops
// only that version's schedules. The check is read-only. It logs an error
// naming the versions to archive when a Trustage release without that
// guarantee left duplicates; the setup Job's verify-workflows step fails on
// the same condition. Fixing duplicates from here would race Trustage (replica
// reads, a crash between archive and re-activation), so this does not try.
func SyncWorkflowDefinitions(ctx context.Context, client WorkflowClient, dir string) error {
	if err := workflows.SyncFromDir(ctx, client, dir); err != nil {
		return err
	}
	names, err := workflowNames(dir)
	if err != nil {
		return err
	}
	dups, err := DuplicateActiveVersions(ctx, client, names)
	if err != nil {
		return err
	}
	for _, d := range dups {
		util.Log(ctx).
			WithField("workflow", d.Name).
			WithField("keep_version", d.Keep.GetVersion()).
			WithField("keep_id", d.Keep.GetId()).
			WithField("archive", d.archiveList()).
			Error("workflows: more than one ACTIVE version; archive the older ones (WorkflowService/ArchiveWorkflow) " +
				"or upgrade Trustage to a release whose activation archives superseded versions")
	}
	return nil
}

// DuplicateActive is a workflow name with more than one ACTIVE version: the
// newest is the one to keep, the rest are to be archived.
type DuplicateActive struct {
	Name    string
	Keep    *workflowv1.WorkflowDefinition
	Archive []*workflowv1.WorkflowDefinition
}

func (d DuplicateActive) archiveList() []string {
	out := make([]string, 0, len(d.Archive))
	for _, w := range d.Archive {
		out = append(out, fmt.Sprintf("v%d=%s", w.GetVersion(), w.GetId()))
	}
	return out
}

// DuplicateActiveVersions lists the names that have more than one ACTIVE
// version. It only reads.
func DuplicateActiveVersions(ctx context.Context, client WorkflowClient, names []string) ([]DuplicateActive, error) {
	var out []DuplicateActive
	for _, name := range names {
		resp, err := client.ListWorkflows(ctx, &workflowv1.ListWorkflowsRequest{Name: name})
		if err != nil {
			return nil, fmt.Errorf("workflows: list %s: %w", name, err)
		}
		var active []*workflowv1.WorkflowDefinition
		for _, it := range resp.GetItems() {
			if it.GetName() == name && it.GetStatus() == workflowv1.WorkflowStatus_WORKFLOW_STATUS_ACTIVE {
				active = append(active, it)
			}
		}
		if len(active) < 2 {
			continue
		}
		sort.Slice(active, func(i, j int) bool { return active[i].GetVersion() > active[j].GetVersion() })
		out = append(out, DuplicateActive{Name: name, Keep: active[0], Archive: active[1:]})
	}
	return out, nil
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
