package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                   = &projectWorkflowSchemeResource{}
	_ resource.ResourceWithImportState    = &projectWorkflowSchemeResource{}
	_ resource.ResourceWithValidateConfig = &projectWorkflowSchemeResource{}
)

// NewProjectWorkflowSchemeResource returns a new project workflow scheme association resource.
func NewProjectWorkflowSchemeResource() resource.Resource {
	return &projectWorkflowSchemeResource{}
}

type projectWorkflowSchemeResource struct {
	client *atlassian.Client
}

type projectWorkflowSchemeResourceModel struct {
	ProjectID        types.String `tfsdk:"project_id"`
	WorkflowSchemeID types.String `tfsdk:"workflow_scheme_id"`
	StatusMappings   types.Set    `tfsdk:"status_mappings"`
}

// projectWorkflowSchemeListEntry represents a single entry in the
// GET /rest/api/3/workflowscheme/project response values array.
type projectWorkflowSchemeListEntry struct {
	WorkflowScheme workflowSchemeAPIResponse `json:"workflowScheme"`
	ProjectIDs     []string                  `json:"projectIds"`
}

func (r *projectWorkflowSchemeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_project_workflow_scheme"
}

func (r *projectWorkflowSchemeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Associates a Jira Cloud project with a workflow scheme. Creating the association " +
			"assigns the scheme directly, which Jira only accepts while the project has no issues; to " +
			"manage the scheme of a project that has issues, import its association. Changing " +
			"`workflow_scheme_id` switches the project to the new scheme in place through Jira's " +
			"workflow scheme switch, which Jira marks experimental. The switch works whether or not the " +
			"project has issues, and moves them as `status_mappings` says.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{
				Description: "The ID of the project. Changing this forces recreation of the resource.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"workflow_scheme_id": schema.StringAttribute{
				Description: "The ID of the workflow scheme to assign. Changing this switches the project to " +
					"the new scheme in place, with its issues, and waits for Jira to move them. When the new " +
					"scheme gives an issue type a workflow without a status its old workflow has, " +
					"`status_mappings` must say where that issue type's issues in the status go.",
				Required: true,
			},
			"status_mappings": issueTypeStatusMappingsAttribute("Where the issues go when a scheme switch " +
				"gives their issue type a workflow without their status. Each entry moves the issues of one " +
				"issue type from a status its old workflow has to one its new workflow has. A switch needs an " +
				"entry for each such status of each of the project's issue types, even one no issue is in, " +
				"and fails before Jira changes anything when one is missing. The provider sends only the " +
				"entries the switch needs, with a warning about the others. Jira does not keep them, so they " +
				"are not read back or imported, and changing only them changes nothing in Jira. Remove them " +
				"once the switch is applied: entries left in the configuration apply to any later switch that " +
				"needs a mapping for the same issue type and status, which then does not stop to ask for one."),
		},
	}
}

// ValidateConfig refuses two status mappings for the same status of the same
// issue type. It skips values not known at plan.
func (r *projectWorkflowSchemeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	resp.Diagnostics.Append(validateIssueTypeStatusMappings(ctx, req.Config)...)
}

func (r *projectWorkflowSchemeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	client, ok := req.ProviderData.(*atlassian.Client)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf("Expected *atlassian.Client, got: %T", req.ProviderData),
		)
		return
	}

	r.client = client
}

func (r *projectWorkflowSchemeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectWorkflowSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.assign(ctx, plan.ProjectID.ValueString(), plan.WorkflowSchemeID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error assigning workflow scheme to project", err.Error())
		return
	}
	if !plan.StatusMappings.IsNull() && !plan.StatusMappings.IsUnknown() && len(plan.StatusMappings.Elements()) > 0 {
		resp.Diagnostics.AddAttributeWarning(path.Root("status_mappings"), "Status mappings not needed",
			"Creating the association assigns the scheme directly and moves no issues, so status_mappings "+
				"was not sent. Only a change of workflow_scheme_id uses it.")
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// assign sets the project's workflow scheme. Jira replaces the current one, so
// the same call serves Create and the revert in Delete. Update uses the
// switch instead, which works while the project has issues.
func (r *projectWorkflowSchemeResource) assign(ctx context.Context, projectID, schemeID string) error {
	body := map[string]string{
		"workflowSchemeId": schemeID,
		"projectId":        projectID,
	}

	return r.client.Put(ctx, "/rest/api/3/workflowscheme/project", body, nil)
}

func (r *projectWorkflowSchemeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectWorkflowSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := state.ProjectID.ValueString()
	apiPath := fmt.Sprintf("/rest/api/3/workflowscheme/project?projectId=%s", atlassian.QueryEscape(projectID))

	// This endpoint returns at most one entry per project — no pagination needed.
	var page atlassian.PageResponse
	if err := r.client.Get(ctx, apiPath, &page); err != nil {
		resp.Diagnostics.AddError("Error reading project workflow scheme", err.Error())
		return
	}

	for _, raw := range page.Values {
		var entry projectWorkflowSchemeListEntry
		if err := json.Unmarshal(raw, &entry); err != nil {
			resp.Diagnostics.AddError("Error parsing project workflow scheme response", err.Error())
			return
		}
		// Record whichever scheme the project uses now, so a scheme changed
		// outside Terraform shows up as an update rather than a new resource.
		for _, pid := range entry.ProjectIDs {
			if pid == projectID {
				state.WorkflowSchemeID = types.StringValue(fmt.Sprintf("%d", entry.WorkflowScheme.ID))
				resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
				return
			}
		}
	}

	// Project not found — remove from state.
	resp.State.RemoveResource(ctx)
}

// Update switches the project to the new scheme through Jira's workflow
// scheme switch, which works while the project has issues. Only project_id
// forces a replace, so changing the scheme never passes through the default
// scheme on the way. It first works out which status mappings the switch
// needs, and fails before changing anything when the configuration lacks one.
// A change to status_mappings alone sends nothing.
func (r *projectWorkflowSchemeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state projectWorkflowSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.WorkflowSchemeID.Equal(state.WorkflowSchemeID) {
		var configured []workflowSchemeStatusMapping
		if !plan.StatusMappings.IsNull() && !plan.StatusMappings.IsUnknown() {
			resp.Diagnostics.Append(plan.StatusMappings.ElementsAs(ctx, &configured, false)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}

		projectID, schemeID := plan.ProjectID.ValueString(), plan.WorkflowSchemeID.ValueString()
		required, err := r.switchRequiredMappings(ctx, projectID, schemeID)
		if err != nil {
			resp.Diagnostics.AddError("Error switching the project's workflow scheme",
				"Nothing was changed in Jira. "+err.Error())
			return
		}
		overrides, missing, unused := statusMappingsFor(required, configured)
		if len(missing) > 0 {
			resp.Diagnostics.AddAttributeError(path.Root("status_mappings"), "Status mappings needed",
				"The new scheme gives these issue types of the project a workflow without these statuses, "+
					"so Jira needs to know where their issues go. Add a status_mappings entry for each, even "+
					"one no issue is in, with the new status's ID:\n  "+strings.Join(missing, "\n  ")+
					"\nNothing was changed in Jira.")
			return
		}
		if err := r.switchWorkflowScheme(ctx, projectID, schemeID, overrides); err != nil {
			resp.Diagnostics.AddError("Error switching the project's workflow scheme", err.Error())
			return
		}
		if len(unused) > 0 {
			resp.Diagnostics.AddAttributeWarning(path.Root("status_mappings"), "Status mappings not needed",
				"The switch did not need these status_mappings entries, so they were not sent:\n  "+
					strings.Join(unused, "\n  ")+"\nRemove status_mappings once a switch is applied, so that a "+
					"later switch that needs a mapping stops and asks for it.")
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectWorkflowSchemeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectWorkflowSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// The Jira API does not support removing a workflow scheme association.
	// On destroy, revert the project to the default workflow scheme so that
	// the custom scheme becomes inactive and can be deleted by Terraform.
	const defaultWorkflowSchemeID = "10000"

	err := r.assign(ctx, state.ProjectID.ValueString(), defaultWorkflowSchemeID)
	if err != nil {
		// Tolerate failure (e.g. project deleted out-of-band); emit a warning
		// so Terraform can still clean up state.
		resp.Diagnostics.AddWarning(
			"Could not revert workflow scheme to default",
			fmt.Sprintf("Error reverting project %q to the default workflow scheme: %s. "+
				"The project may have been deleted or the scheme association was already removed.",
				state.ProjectID.ValueString(), err.Error()),
		)
	}
}

func (r *projectWorkflowSchemeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	projectID := req.ID

	apiPath := fmt.Sprintf("/rest/api/3/workflowscheme/project?projectId=%s", atlassian.QueryEscape(projectID))

	// This endpoint returns at most one entry per project — no pagination needed.
	var page atlassian.PageResponse
	if err := r.client.Get(ctx, apiPath, &page); err != nil {
		resp.Diagnostics.AddError("Error importing project workflow scheme", err.Error())
		return
	}

	if len(page.Values) == 0 {
		resp.Diagnostics.AddError(
			"Project workflow scheme not found",
			fmt.Sprintf("No workflow scheme association found for project ID %q", projectID),
		)
		return
	}

	var entry projectWorkflowSchemeListEntry
	if err := json.Unmarshal(page.Values[0], &entry); err != nil {
		resp.Diagnostics.AddError("Error parsing project workflow scheme response", err.Error())
		return
	}
	schemeIDStr := fmt.Sprintf("%d", entry.WorkflowScheme.ID)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("workflow_scheme_id"), schemeIDStr)...)
}
