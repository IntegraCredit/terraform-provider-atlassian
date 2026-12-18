package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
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
	StatusMappingsByIssueTypes []requiredIssueTypeMapping `json:"statusMappingsByIssueTypes"`
	Statuses                   []statusMetadata           `json:"statuses"`
}

// requiredIssueTypeMapping lists the statuses of an issue type whose issues
// need a new status.
type requiredIssueTypeMapping struct {
	IssueTypeID string   `json:"issueTypeId"`
	StatusIDs   []string `json:"statusIds"`
}

// statusMetadata names a status.
type statusMetadata struct {
	ID   string `json:"id"`
	Name string `json:"name"`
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
// workflows through Jira's bulk workflow scheme read. The read is a POST that
// changes nothing, so the client may retry it after a server error.
func (r *workflowSchemeResource) readWorkflowSchemeForUpdate(ctx context.Context, id string) (*workflowSchemeReadItem, error) {
	var result []workflowSchemeReadItem
	status, err := r.client.PostWithStatus(ctx, "/rest/api/3/workflowscheme/read",
		map[string][]string{"workflowSchemeIds": {id}}, &result, atlassian.Idempotent())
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
		workflowReadRequest{WorkflowNames: unknown}, &found, atlassian.Idempotent())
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

// workflowSchemeTask is the part of a Jira task sendTaskRequest reads. Jira
// answers a request that moves issues with 303: the task in the body and the
// task's URL in the Location header.
type workflowSchemeTask struct {
	ID      string `json:"id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// taskIDFromLocation returns the task ID at the end of a task URL, such as
// https://example.atlassian.net/rest/api/3/task/10010. It returns "" when the
// URL names no task.
func taskIDFromLocation(location string) string {
	u, err := url.Parse(location)
	if err != nil {
		return ""
	}
	dir, id := path.Split(u.Path)
	if !strings.HasSuffix(dir, "/task/") {
		return ""
	}
	return id
}

// sendWorkflowSchemeUpdate sends the update and waits for the task that moves
// issues, if Jira starts one.
func (r *workflowSchemeResource) sendWorkflowSchemeUpdate(ctx context.Context, body workflowSchemeUpdateRequest) error {
	return sendTaskRequest(ctx, r.client, "/rest/api/3/workflowscheme/update", body, "the update")
}

// sendTaskRequest posts body to apiPath and waits for the task that moves
// issues, if Jira starts one. Jira answers with 303 then: the task in the
// body and the task's URL in the Location header. what names the request in
// errors, such as "the update".
func sendTaskRequest(ctx context.Context, client *atlassian.Client, apiPath string, body interface{}, what string) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("marshaling request body: %w", err)
	}
	// The client does not follow Jira's redirect to the task. If it did, and
	// the task read were rate limited, it would send the request again.
	// WaitForTask reads the task instead.
	resp, err := client.Do(ctx, http.MethodPost, apiPath, payload, atlassian.NoRedirect())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading Jira's answer: %w", err)
	}
	// The client does not retry this POST after a server error, because Jira
	// may have applied the request before it failed.
	if resp.StatusCode >= 500 {
		return fmt.Errorf("%s got a server error (HTTP %d) and may have applied in Jira; "+
			"plan again to see what Jira holds: %s", what, resp.StatusCode, raw)
	}
	if resp.StatusCode != http.StatusSeeOther && (resp.StatusCode < 200 || resp.StatusCode >= 300) {
		return fmt.Errorf("%s was refused (HTTP %d): %s", what, resp.StatusCode, raw)
	}

	var task workflowSchemeTask
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &task); err != nil {
			return fmt.Errorf("decoding Jira's answer %q: %w", string(raw), err)
		}
	}
	if task.ID == "" && resp.StatusCode == http.StatusSeeOther {
		task.ID = taskIDFromLocation(resp.Header.Get("Location"))
	}
	if task.ID == "" {
		if resp.StatusCode == http.StatusSeeOther {
			return fmt.Errorf("%s started a task that Jira did not name", what)
		}
		return nil
	}
	if err := client.WaitForTask(ctx, task.ID); err != nil {
		return fmt.Errorf("moving issues to their new statuses: %w", err)
	}
	return nil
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
	}, &required, atlassian.Idempotent()); err != nil {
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
	if err := r.sendWorkflowSchemeUpdate(ctx, body); err != nil {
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
