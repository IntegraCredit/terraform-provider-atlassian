package jira

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// Switching a project to another workflow scheme through
// POST /rest/api/3/workflowscheme/project/switch, which Jira accepts while the
// project has issues. When the new scheme gives an issue type a workflow that
// lacks a status its old workflow has, Jira needs to know where that issue
// type's issues in the status go.

// defaultSystemWorkflowName is the name of Jira's own workflow, which an
// issue type has when its scheme maps it to no workflow and names no default.
const defaultSystemWorkflowName = "jira"

// workflowSchemeProjectSwitchRequest is the body of
// POST /rest/api/3/workflowscheme/project/switch.
type workflowSchemeProjectSwitchRequest struct {
	ProjectID                   string                            `json:"projectId"`
	TargetSchemeID              string                            `json:"targetSchemeId"`
	MappingsByIssueTypeOverride []workflowSchemeIssueTypeMappings `json:"mappingsByIssueTypeOverride,omitempty"`
}

// readWorkflowSchemes reads workflow schemes through Jira's bulk workflow
// scheme read, by scheme ID or by the IDs of the projects that use them. The
// read is a POST that changes nothing, so the client may retry it after a
// server error. Jira answers 404 when it finds none.
func readWorkflowSchemes(ctx context.Context, client *atlassian.Client, request map[string][]string) ([]workflowSchemeReadItem, error) {
	var result []workflowSchemeReadItem
	status, err := client.PostWithStatus(ctx, "/rest/api/3/workflowscheme/read", request, &result, atlassian.Idempotent())
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, nil
	}
	return result, nil
}

// workflowFor returns the workflow a scheme gives the issue type: the one it
// maps the issue type to, else its default workflow. A scheme with neither,
// or no scheme, gives Jira's own workflow, which the reference names.
func workflowFor(scheme *workflowSchemeReadItem, issueTypeID string) workflowSchemeWorkflowRef {
	if scheme != nil {
		for _, a := range scheme.WorkflowsForIssueTypes {
			if slices.Contains(a.IssueTypeIDs, issueTypeID) {
				return a.Workflow
			}
		}
		if scheme.DefaultWorkflow != nil {
			return *scheme.DefaultWorkflow
		}
	}
	return workflowSchemeWorkflowRef{Name: defaultSystemWorkflowName}
}

// key identifies the workflow by its ID, or by its name when only that is known.
func (w workflowSchemeWorkflowRef) key() string {
	if w.ID != "" {
		return w.ID
	}
	return "name:" + w.Name
}

// switchRequiredMappings works out the status mappings that switching the
// project to the target scheme needs: for each of the project's issue types
// whose workflow changes, the statuses its old workflow has and its new one
// lacks, in the old workflow's order, with the statuses' names. It reads the
// project's scheme, the target scheme, the project's issue types and the
// workflows' statuses.
func (r *projectWorkflowSchemeResource) switchRequiredMappings(ctx context.Context, projectID, targetID string) (workflowSchemeRequiredMappings, error) {
	var required workflowSchemeRequiredMappings

	// A project on Jira's default scheme may have no scheme to read.
	current, err := readWorkflowSchemes(ctx, r.client, map[string][]string{"projectIds": {projectID}})
	if err != nil {
		return required, fmt.Errorf("reading the project's workflow scheme: %w", err)
	}
	var from *workflowSchemeReadItem
	if len(current) > 0 {
		from = &current[0]
	}
	targets, err := readWorkflowSchemes(ctx, r.client, map[string][]string{"workflowSchemeIds": {targetID}})
	if err != nil {
		return required, fmt.Errorf("reading workflow scheme %s: %w", targetID, err)
	}
	var to *workflowSchemeReadItem
	for i := range targets {
		if targets[i].ID == targetID {
			to = &targets[i]
		}
	}
	if to == nil {
		return required, fmt.Errorf("workflow scheme %s does not exist in Jira", targetID)
	}

	var issueTypes []struct {
		ID string `json:"id"`
	}
	if err := r.client.Get(ctx, "/rest/api/3/issuetype/project?projectId="+atlassian.QueryEscape(projectID), &issueTypes); err != nil {
		return required, fmt.Errorf("listing the project's issue types: %w", err)
	}

	// The workflows each issue type moves between, when they differ.
	type change struct {
		issueTypeID string
		from, to    workflowSchemeWorkflowRef
	}
	var changes []change
	var ids, names []string
	for _, it := range issueTypes {
		old, next := workflowFor(from, it.ID), workflowFor(to, it.ID)
		if old.key() == next.key() {
			continue
		}
		changes = append(changes, change{it.ID, old, next})
		for _, w := range []workflowSchemeWorkflowRef{old, next} {
			switch {
			case w.ID != "" && !slices.Contains(ids, w.ID):
				ids = append(ids, w.ID)
			case w.ID == "" && !slices.Contains(names, w.Name):
				names = append(names, w.Name)
			}
		}
	}
	if len(changes) == 0 {
		return required, nil
	}

	statuses, statusNames, err := r.workflowStatuses(ctx, ids, names)
	if err != nil {
		return required, err
	}
	slices.SortFunc(changes, func(a, b change) int { return compareTransitionIDs(a.issueTypeID, b.issueTypeID) })
	named := map[string]bool{}
	for _, c := range changes {
		oldStatuses, ok := statuses[c.from.key()]
		if !ok {
			return required, fmt.Errorf("reading workflows: Jira returned no workflow %q", c.from.Name)
		}
		newStatuses, ok := statuses[c.to.key()]
		if !ok {
			return required, fmt.Errorf("reading workflows: Jira returned no workflow %q", c.to.Name)
		}
		var lacking []string
		for _, s := range oldStatuses {
			if !slices.Contains(newStatuses, s) {
				lacking = append(lacking, s)
			}
		}
		if len(lacking) == 0 {
			continue
		}
		required.StatusMappingsByIssueTypes = append(required.StatusMappingsByIssueTypes,
			requiredIssueTypeMapping{IssueTypeID: c.issueTypeID, StatusIDs: lacking})
		for _, s := range lacking {
			if !named[s] {
				named[s] = true
				required.Statuses = append(required.Statuses, statusMetadata{ID: s, Name: statusNames[s]})
			}
		}
	}
	return required, nil
}

// workflowStatuses reads the workflows with the given IDs and names through
// Jira's bulk workflow read and returns the IDs of each workflow's statuses,
// keyed as workflowSchemeWorkflowRef.key keys the workflow, and each
// status's name.
func (r *projectWorkflowSchemeResource) workflowStatuses(ctx context.Context, ids, names []string) (map[string][]string, map[string]string, error) {
	var result workflowReadResponse
	status, err := r.client.PostWithStatus(ctx, "/rest/api/3/workflows",
		workflowReadRequest{WorkflowIDs: ids, WorkflowNames: names}, &result, atlassian.Idempotent())
	if err != nil {
		return nil, nil, fmt.Errorf("reading workflows: %w", err)
	}
	if status == http.StatusNotFound {
		return nil, nil, fmt.Errorf("reading workflows: Jira found none of %s", strings.Join(append(ids, names...), ", "))
	}

	statusIDs := workflowStatusIDs(result.Statuses)
	statusNames := map[string]string{}
	for _, s := range result.Statuses {
		statusNames[statusIDFor(statusIDs, s.StatusReference)] = s.Name
	}
	byKey := map[string][]string{}
	for _, wf := range result.Workflows {
		var wfStatuses []string
		for _, s := range wf.Statuses {
			wfStatuses = append(wfStatuses, statusIDFor(statusIDs, s.StatusReference))
		}
		byKey[wf.ID] = wfStatuses
		byKey["name:"+wf.Name] = wfStatuses
	}
	return byKey, statusNames, nil
}

// switchWorkflowScheme switches the project to the target scheme and waits
// for the task that moves its issues.
func (r *projectWorkflowSchemeResource) switchWorkflowScheme(ctx context.Context, projectID, targetID string,
	overrides []workflowSchemeIssueTypeMappings) error {
	return sendTaskRequest(ctx, r.client, "/rest/api/3/workflowscheme/project/switch", workflowSchemeProjectSwitchRequest{
		ProjectID:                   projectID,
		TargetSchemeID:              targetID,
		MappingsByIssueTypeOverride: overrides,
	}, "the switch")
}
