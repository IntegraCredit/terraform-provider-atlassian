package jira

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

// Status mappings for a workflow update that removes statuses from a workflow
// that projects use. Jira then needs to know where the issues in each removed
// status go, for every project and issue type that uses the workflow, even
// when no issue is in the status.

// workflowStatusMigrationAPI moves issues from one status to another.
type workflowStatusMigrationAPI struct {
	OldStatusReference string `json:"oldStatusReference"`
	NewStatusReference string `json:"newStatusReference"`
}

// workflowStatusMappingAPI is the status migrations for one project and issue type.
type workflowStatusMappingAPI struct {
	ProjectID        string                       `json:"projectId"`
	IssueTypeID      string                       `json:"issueTypeId"`
	StatusMigrations []workflowStatusMigrationAPI `json:"statusMigrations"`
}

// workflowStatusMappingValue is one status_mappings entry.
type workflowStatusMappingValue struct {
	OldStatusID string `tfsdk:"old_status_id"`
	NewStatusID string `tfsdk:"new_status_id"`
}

func (m workflowStatusMappingValue) String() string {
	return m.OldStatusID + " → " + m.NewStatusID
}

var workflowStatusMappingAttrTypes = map[string]attr.Type{
	"old_status_id": types.StringType,
	"new_status_id": types.StringType,
}

func workflowStatusMappingObjectType() types.ObjectType {
	return types.ObjectType{AttrTypes: workflowStatusMappingAttrTypes}
}

// workflowUsage is a project and an issue type in it that use a workflow.
type workflowUsage struct {
	ProjectID   string
	IssueTypeID string
}

// workflowStatusMappings is what an update that removes statuses sends for
// them, and what it cannot.
type workflowStatusMappings struct {
	// migrations move the issues out of each removed status, in the order of
	// the removed statuses.
	migrations []workflowStatusMigrationAPI
	// missing are the removed statuses no entry maps.
	missing []string
	// invalid are the entries for removed statuses whose new status the
	// workflow will not have.
	invalid []workflowStatusMappingValue
	// unused are the entries for statuses the update does not remove.
	unused []workflowStatusMappingValue
}

// mapRemovedStatuses matches the configured status mappings to the statuses
// an update removes. planned are the statuses the workflow will have.
func mapRemovedStatuses(removed, planned []string, configured []workflowStatusMappingValue) workflowStatusMappings {
	var result workflowStatusMappings
	byOld := make(map[string]workflowStatusMappingValue, len(configured))
	for _, m := range configured {
		byOld[m.OldStatusID] = m
		if !slices.Contains(removed, m.OldStatusID) {
			result.unused = append(result.unused, m)
		}
	}
	for _, old := range removed {
		m, ok := byOld[old]
		switch {
		case !ok:
			result.missing = append(result.missing, old)
		case !slices.Contains(planned, m.NewStatusID):
			result.invalid = append(result.invalid, m)
		default:
			result.migrations = append(result.migrations, workflowStatusMigrationAPI{
				OldStatusReference: m.OldStatusID,
				NewStatusReference: m.NewStatusID,
			})
		}
	}
	return result
}

// withStatusMappings returns the update with the migrations for every project
// and issue type that uses the workflow, and as the workflow's default
// mappings.
func (u workflowUpdateItem) withStatusMappings(migrations []workflowStatusMigrationAPI, usages []workflowUsage) workflowUpdateItem {
	u.DefaultStatusMappings = migrations
	u.StatusMappings = make([]workflowStatusMappingAPI, len(usages))
	for i, usage := range usages {
		u.StatusMappings[i] = workflowStatusMappingAPI{
			ProjectID:        usage.ProjectID,
			IssueTypeID:      usage.IssueTypeID,
			StatusMigrations: migrations,
		}
	}
	return u
}

// workflowUsagePageSize is the most results the workflow usage endpoints return in one page.
const workflowUsagePageSize = 200

// workflowUsagePage is a page of a workflow usage endpoint.
type workflowUsagePage struct {
	NextPageToken string `json:"nextPageToken"`
	Values        []struct {
		ID string `json:"id"`
	} `json:"values"`
}

// workflowUsages lists the projects that use the workflow, and in each, the
// issue types that use it, through
// GET /rest/api/3/workflow/{workflowId}/projectUsages and
// GET /rest/api/3/workflow/{workflowId}/project/{projectId}/issueTypeUsages.
// They are sorted by project, then issue type.
func (r *workflowResource) workflowUsages(ctx context.Context, workflowID string) ([]workflowUsage, error) {
	base := "/rest/api/3/workflow/" + atlassian.PathEscape(workflowID)
	projects, err := workflowUsagePages(ctx, r.client, base+"/projectUsages", func(v *struct {
		Projects workflowUsagePage `json:"projects"`
	}) workflowUsagePage {
		return v.Projects
	})
	if err != nil {
		return nil, fmt.Errorf("listing the projects that use the workflow: %w", err)
	}

	var usages []workflowUsage
	for _, projectID := range projects {
		issueTypes, err := workflowUsagePages(ctx, r.client, base+"/project/"+atlassian.PathEscape(projectID)+"/issueTypeUsages",
			func(v *struct {
				IssueTypes workflowUsagePage `json:"issueTypes"`
			}) workflowUsagePage {
				return v.IssueTypes
			})
		if err != nil {
			return nil, fmt.Errorf("listing the issue types that use the workflow in project %s: %w", projectID, err)
		}
		for _, issueTypeID := range issueTypes {
			usages = append(usages, workflowUsage{ProjectID: projectID, IssueTypeID: issueTypeID})
		}
	}
	slices.SortFunc(usages, func(a, b workflowUsage) int {
		return cmp.Or(compareTransitionIDs(a.ProjectID, b.ProjectID), compareTransitionIDs(a.IssueTypeID, b.IssueTypeID))
	})
	return usages, nil
}

// workflowUsagePages reads every page of a workflow usage endpoint and returns
// the IDs in it. page picks the page out of the response, which nests it
// under a key of its own.
func workflowUsagePages[T any](ctx context.Context, client *atlassian.Client, apiPath string, page func(*T) workflowUsagePage) ([]string, error) {
	var ids []string
	token := ""
	for {
		query := url.Values{"maxResults": {fmt.Sprint(workflowUsagePageSize)}}
		if token != "" {
			query.Set("nextPageToken", token)
		}
		var response T
		if err := client.Get(ctx, apiPath+"?"+query.Encode(), &response); err != nil {
			return nil, err
		}
		p := page(&response)
		for _, v := range p.Values {
			ids = append(ids, v.ID)
		}
		if p.NextPageToken == "" || p.NextPageToken == token {
			return ids, nil
		}
		token = p.NextPageToken
	}
}

// configuredStatusMappings returns the status_mappings entries of a plan.
func configuredStatusMappings(ctx context.Context, set types.Set) ([]workflowStatusMappingValue, diag.Diagnostics) {
	var mappings []workflowStatusMappingValue
	if set.IsNull() || set.IsUnknown() {
		return mappings, nil
	}
	diags := set.ElementsAs(ctx, &mappings, false)
	return mappings, diags
}

// statusMappingsNotNeeded warns about status_mappings entries the change did
// not send.
func statusMappingsNotNeeded(unused []workflowStatusMappingValue) diag.Diagnostic {
	entries := make([]string, len(unused))
	for i, m := range unused {
		entries[i] = m.String()
	}
	return diag.NewAttributeWarningDiagnostic(path.Root("status_mappings"), "Status mappings not needed",
		"Jira did not need these status_mappings entries for this change, so they were not sent:\n  "+
			strings.Join(entries, "\n  ")+"\nRemove status_mappings once a change is applied, so that a "+
			"later change that removes a status stops and asks for its mapping.")
}

// statusLabels names each status by its name and ID, for a diagnostic. A
// status the lookup cannot find is named by its ID alone.
func (r *workflowResource) statusLabels(ctx context.Context, ids []string) string {
	names := map[string]string{}
	if found, err := r.getStatuses(ctx, ids); err == nil {
		for _, s := range found {
			names[s.ID] = s.Name
		}
	}
	labels := make([]string, len(ids))
	for i, id := range ids {
		labels[i] = id
		if name := names[id]; name != "" {
			labels[i] = fmt.Sprintf("%s (%s)", id, name)
		}
	}
	return strings.Join(labels, "\n  ")
}
