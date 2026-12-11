package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// workflowSchemeStatusMapping is one entry of status_mappings: issues of the
// issue type in the old status move to the new status.
type workflowSchemeStatusMapping struct {
	IssueTypeID string `tfsdk:"issue_type_id"`
	OldStatusID string `tfsdk:"old_status_id"`
	NewStatusID string `tfsdk:"new_status_id"`
}

// workflowSchemeVersion is the version Jira's workflow scheme update requires.
type workflowSchemeVersion struct {
	ID            string `json:"id"`
	VersionNumber int64  `json:"versionNumber"`
}

// workflowSchemeWorkflowRef names a workflow in Jira's bulk workflow scheme
// read.
type workflowSchemeWorkflowRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// workflowSchemeReadItem is the part of POST /rest/api/3/workflowscheme/read
// the update reads.
type workflowSchemeReadItem struct {
	ID                     string                     `json:"id"`
	Name                   string                     `json:"name"`
	Description            string                     `json:"description"`
	Version                workflowSchemeVersion      `json:"version"`
	DefaultWorkflow        *workflowSchemeWorkflowRef `json:"defaultWorkflow"`
	TaskID                 string                     `json:"taskId"`
	WorkflowsForIssueTypes []struct {
		IssueTypeIDs []string                  `json:"issueTypeIds"`
		Workflow     workflowSchemeWorkflowRef `json:"workflow"`
	} `json:"workflowsForIssueTypes"`
}

// workflowSchemeAssociation assigns a workflow to issue types.
type workflowSchemeAssociation struct {
	IssueTypeIDs []string `json:"issueTypeIds"`
	WorkflowID   string   `json:"workflowId"`
}

// workflowSchemeStatusMappingAPI moves issues from one status to another.
type workflowSchemeStatusMappingAPI struct {
	OldStatusID string `json:"oldStatusId"`
	NewStatusID string `json:"newStatusId"`
}

// workflowSchemeIssueTypeMappings are the status mappings for one issue type.
type workflowSchemeIssueTypeMappings struct {
	IssueTypeID    string                           `json:"issueTypeId"`
	StatusMappings []workflowSchemeStatusMappingAPI `json:"statusMappings"`
}

// workflowSchemeRequiredMappingsRequest is the body of
// POST /rest/api/3/workflowscheme/update/mappings.
type workflowSchemeRequiredMappingsRequest struct {
	ID                     string                      `json:"id"`
	DefaultWorkflowID      string                      `json:"defaultWorkflowId,omitempty"`
	WorkflowsForIssueTypes []workflowSchemeAssociation `json:"workflowsForIssueTypes"`
}

// workflowSchemeRequiredMappings is the part of Jira's answer to
// POST /rest/api/3/workflowscheme/update/mappings the update reads: per issue
// type, the statuses whose issues need a new status, and the statuses' names.
// Jira lists the same statuses again per pair of old and new workflow, in
// statusMappingsByWorkflows, which the update does not read. The list by
// issue type names every issue type of the projects that use the scheme,
// those on the default workflow included, so mappings by issue type cover
// what a change needs, whether it changes the default workflow or not.
type workflowSchemeRequiredMappings struct {
	StatusMappingsByIssueTypes []struct {
		IssueTypeID string   `json:"issueTypeId"`
		StatusIDs   []string `json:"statusIds"`
	} `json:"statusMappingsByIssueTypes"`
	Statuses []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"statuses"`
}

// workflowSchemeUpdateRequest is the body of
// POST /rest/api/3/workflowscheme/update.
type workflowSchemeUpdateRequest struct {
	ID                                string                            `json:"id"`
	Name                              string                            `json:"name"`
	Description                       string                            `json:"description"`
	Version                           workflowSchemeVersion             `json:"version"`
	DefaultWorkflowID                 string                            `json:"defaultWorkflowId,omitempty"`
	WorkflowsForIssueTypes            []workflowSchemeAssociation       `json:"workflowsForIssueTypes"`
	StatusMappingsByIssueTypeOverride []workflowSchemeIssueTypeMappings `json:"statusMappingsByIssueTypeOverride,omitempty"`
}

// readWorkflowSchemeForUpdate reads the scheme's version and the IDs of its
// workflows through Jira's bulk workflow scheme read.
func (r *workflowSchemeResource) readWorkflowSchemeForUpdate(ctx context.Context, id string) (*workflowSchemeReadItem, error) {
	var result []workflowSchemeReadItem
	status, err := r.client.PostWithStatus(ctx, "/rest/api/3/workflowscheme/read",
		map[string][]string{"workflowSchemeIds": {id}}, &result)
	if err != nil {
		return nil, err
	}
	if status != http.StatusNotFound {
		for i := range result {
			if result[i].ID == id {
				return &result[i], nil
			}
		}
	}
	return nil, fmt.Errorf("workflow scheme %s no longer exists in Jira", id)
}

// workflowIDsByName returns the ID of each named workflow. It takes the IDs
// of the scheme's current workflows from the scheme and looks the others up
// by name. A name Jira does not know is an error.
func (r *workflowSchemeResource) workflowIDsByName(ctx context.Context, current *workflowSchemeReadItem, names []string) (map[string]string, error) {
	ids := map[string]string{}
	if current.DefaultWorkflow != nil {
		ids[current.DefaultWorkflow.Name] = current.DefaultWorkflow.ID
	}
	for _, a := range current.WorkflowsForIssueTypes {
		ids[a.Workflow.Name] = a.Workflow.ID
	}

	var unknown []string
	for _, name := range names {
		if _, ok := ids[name]; !ok && !slices.Contains(unknown, name) {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return ids, nil
	}

	var found struct {
		Workflows []workflowSchemeWorkflowRef `json:"workflows"`
	}
	status, err := r.client.PostWithStatus(ctx, "/rest/api/3/workflows",
		workflowReadRequest{WorkflowNames: unknown}, &found)
	if err != nil {
		return nil, fmt.Errorf("looking up workflows %s: %w", strings.Join(unknown, ", "), err)
	}
	if status != http.StatusNotFound {
		for _, wf := range found.Workflows {
			ids[wf.Name] = wf.ID
		}
	}
	var missing []string
	for _, name := range unknown {
		if _, ok := ids[name]; !ok {
			missing = append(missing, fmt.Sprintf("%q", name))
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("no workflow in Jira is named %s", strings.Join(missing, ", "))
	}
	return ids, nil
}

// workflowSchemeAssociations groups the issue type mappings by workflow, in
// workflow ID order with sorted issue types, so the request is stable.
func workflowSchemeAssociations(mappings map[string]string, ids map[string]string) []workflowSchemeAssociation {
	byWorkflow := map[string][]string{}
	for issueType, name := range mappings {
		byWorkflow[ids[name]] = append(byWorkflow[ids[name]], issueType)
	}
	associations := []workflowSchemeAssociation{}
	for _, workflowID := range slices.Sorted(maps.Keys(byWorkflow)) {
		issueTypes := byWorkflow[workflowID]
		slices.Sort(issueTypes)
		associations = append(associations, workflowSchemeAssociation{IssueTypeIDs: issueTypes, WorkflowID: workflowID})
	}
	return associations
}

// statusMappingsFor returns the configured mappings Jira requires, per issue
// type in Jira's order, and describes each required mapping the configuration
// lacks and each configured mapping Jira did not ask for, which is not sent.
func statusMappingsFor(required workflowSchemeRequiredMappings, configured []workflowSchemeStatusMapping) (
	overrides []workflowSchemeIssueTypeMappings, missing, unused []string) {
	newStatus := map[[2]string]string{}
	for _, m := range configured {
		newStatus[[2]string{m.IssueTypeID, m.OldStatusID}] = m.NewStatusID
	}
	used := map[[2]string]bool{}
	names := map[string]string{}
	for _, s := range required.Statuses {
		names[s.ID] = s.Name
	}

	for _, req := range required.StatusMappingsByIssueTypes {
		var mappings []workflowSchemeStatusMappingAPI
		for _, statusID := range req.StatusIDs {
			to, ok := newStatus[[2]string{req.IssueTypeID, statusID}]
			if !ok {
				label := statusID
				if name := names[statusID]; name != "" {
					label = fmt.Sprintf("%s (%s)", statusID, name)
				}
				missing = append(missing, fmt.Sprintf("issue type %s, status %s", req.IssueTypeID, label))
				continue
			}
			used[[2]string{req.IssueTypeID, statusID}] = true
			mappings = append(mappings, workflowSchemeStatusMappingAPI{OldStatusID: statusID, NewStatusID: to})
		}
		if len(mappings) > 0 {
			overrides = append(overrides, workflowSchemeIssueTypeMappings{IssueTypeID: req.IssueTypeID, StatusMappings: mappings})
		}
	}
	for _, m := range configured {
		if !used[[2]string{m.IssueTypeID, m.OldStatusID}] {
			unused = append(unused, fmt.Sprintf("issue type %s, status %s", m.IssueTypeID, m.OldStatusID))
		}
	}
	slices.Sort(unused)
	return overrides, missing, unused
}

// workflowSchemeTask is the part of a Jira task the update reads. Jira
// answers an update that moves issues with 303 and the task, or the client
// follows the redirect to the task.
type workflowSchemeTask struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// sendWorkflowSchemeUpdate sends the update and waits for the task that moves
// issues, if Jira starts one.
func (r *workflowSchemeResource) sendWorkflowSchemeUpdate(ctx context.Context, body workflowSchemeUpdateRequest) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}
	resp, err := r.client.Do(ctx, http.MethodPost, "/rest/api/3/workflowscheme/update", payload)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading Jira's answer: %w", err)
	}
	if resp.StatusCode != http.StatusSeeOther && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return &workflowSchemeUpdateRefusedError{status: resp.StatusCode, body: string(raw)}
	}

	var task workflowSchemeTask
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &task); err != nil {
			return fmt.Errorf("decoding Jira's answer %q: %w", string(raw), err)
		}
	}
	if task.ID == "" {
		if resp.StatusCode == http.StatusSeeOther {
			return errors.New("the update started a task that Jira did not name")
		}
		return nil
	}
	if err := r.client.WaitForTask(ctx, task.ID); err != nil {
		return fmt.Errorf("moving issues to their new statuses: %w", err)
	}
	return nil
}

// workflowSchemeUpdateRefusedError is an answer to the update that is
// neither a success nor a task.
type workflowSchemeUpdateRefusedError struct {
	status int
	body   string
}

func (e *workflowSchemeUpdateRefusedError) Error() string {
	return fmt.Sprintf("the update was refused (HTTP %d): %s", e.status, e.body)
}

// readSettledWorkflowScheme reads the scheme once any task Jira runs on it
// has ended, so its version and workflows are final.
func (r *workflowSchemeResource) readSettledWorkflowScheme(ctx context.Context, id string) (*workflowSchemeReadItem, error) {
	current, err := r.readWorkflowSchemeForUpdate(ctx, id)
	if err != nil || current.TaskID == "" {
		return current, err
	}
	if err := r.client.WaitForTask(ctx, current.TaskID); err != nil {
		return nil, fmt.Errorf("waiting for the scheme's earlier task: %w", err)
	}
	return r.readWorkflowSchemeForUpdate(ctx, id)
}

// workflowSchemeHas reports whether the scheme already has what the update
// sets: its name, description, default workflow and issue type workflows.
func workflowSchemeHas(live *workflowSchemeReadItem, body workflowSchemeUpdateRequest) bool {
	if live.Name != body.Name || live.Description != body.Description || live.DefaultWorkflow == nil {
		return false
	}
	// An update without a default workflow gives the scheme Jira's classic one.
	if body.DefaultWorkflowID != "" && live.DefaultWorkflow.ID != body.DefaultWorkflowID ||
		body.DefaultWorkflowID == "" && live.DefaultWorkflow.Name != "jira" {
		return false
	}
	want, have := map[string]string{}, map[string]string{}
	for _, a := range body.WorkflowsForIssueTypes {
		for _, issueType := range a.IssueTypeIDs {
			want[issueType] = a.WorkflowID
		}
	}
	for _, a := range live.WorkflowsForIssueTypes {
		for _, issueType := range a.IssueTypeIDs {
			have[issueType] = a.Workflow.ID
		}
	}
	return maps.Equal(want, have)
}

// updateWorkflowScheme gives the scheme the planned name, description and
// workflows through Jira's workflow scheme update, which applies at once even
// when projects use the scheme. defaultWorkflow and issueTypeMappings name
// workflows. It asks Jira which status mappings the change needs and fails,
// before changing anything, when the configuration lacks one. It returns the
// configured mappings Jira did not ask for.
func (r *workflowSchemeResource) updateWorkflowScheme(ctx context.Context, id, name, description, defaultWorkflow string,
	issueTypeMappings map[string]string, configured []workflowSchemeStatusMapping) ([]string, error) {
	current, err := r.readSettledWorkflowScheme(ctx, id)
	if err != nil {
		return nil, err
	}

	names := slices.Collect(maps.Values(issueTypeMappings))
	if defaultWorkflow != "" {
		names = append(names, defaultWorkflow)
	}
	ids, err := r.workflowIDsByName(ctx, current, names)
	if err != nil {
		return nil, err
	}

	associations := workflowSchemeAssociations(issueTypeMappings, ids)
	var required workflowSchemeRequiredMappings
	if err := r.client.Post(ctx, "/rest/api/3/workflowscheme/update/mappings", workflowSchemeRequiredMappingsRequest{
		ID: id, DefaultWorkflowID: ids[defaultWorkflow], WorkflowsForIssueTypes: associations,
	}, &required); err != nil {
		return nil, fmt.Errorf("asking Jira which status mappings the change needs: %w", err)
	}
	overrides, missing, unused := statusMappingsFor(required, configured)
	if len(missing) > 0 {
		return nil, &missingStatusMappingsError{missing: missing}
	}

	body := workflowSchemeUpdateRequest{
		ID:                                id,
		Name:                              name,
		Description:                       description,
		Version:                           current.Version,
		DefaultWorkflowID:                 ids[defaultWorkflow],
		WorkflowsForIssueTypes:            associations,
		StatusMappingsByIssueTypeOverride: overrides,
	}
	err = r.sendWorkflowSchemeUpdate(ctx, body)
	// The client retries an update Jira answers with a server error. When
	// Jira applied it anyway, the retry carries the old version and gets 409,
	// as does an update while another task runs on the scheme. Either way the
	// update stands if the scheme now has what it sets.
	var refused *workflowSchemeUpdateRefusedError
	if errors.As(err, &refused) && refused.status == http.StatusConflict {
		if live, readErr := r.readSettledWorkflowScheme(ctx, id); readErr == nil && workflowSchemeHas(live, body) {
			return unused, nil
		}
	}
	if err != nil {
		return nil, err
	}
	return unused, nil
}

// missingStatusMappingsError lists the status mappings a change needs and
// the configuration lacks.
type missingStatusMappingsError struct {
	missing []string
}

func (e *missingStatusMappingsError) Error() string {
	return "The change takes statuses away from issue types that projects use, so Jira needs to know " +
		"where their issues go. Add a status_mappings entry for each of these, with the new status's ID:\n  " +
		strings.Join(e.missing, "\n  ") + "\nNothing was changed in Jira."
}
