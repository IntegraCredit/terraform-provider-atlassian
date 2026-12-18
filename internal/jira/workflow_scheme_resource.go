package jira

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                   = &workflowSchemeResource{}
	_ resource.ResourceWithImportState    = &workflowSchemeResource{}
	_ resource.ResourceWithValidateConfig = &workflowSchemeResource{}
)

// NewWorkflowSchemeResource returns a new workflow scheme resource.
func NewWorkflowSchemeResource() resource.Resource {
	return &workflowSchemeResource{}
}

type workflowSchemeResource struct {
	client *atlassian.Client
}

type workflowSchemeResourceModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	DefaultWorkflow   types.String `tfsdk:"default_workflow"`
	IssueTypeMappings types.Map    `tfsdk:"issue_type_mappings"`
	StatusMappings    types.Set    `tfsdk:"status_mappings"`
}

// workflowSchemeAPIResponse represents the Jira workflow scheme API response shape.
type workflowSchemeAPIResponse struct {
	ID                int64             `json:"id"`
	Name              string            `json:"name"`
	Description       string            `json:"description"`
	DefaultWorkflow   string            `json:"defaultWorkflow"`
	IssueTypeMappings map[string]string `json:"issueTypeMappings"`
	Draft             bool              `json:"draft"`
}

// workflowSchemeCreateRequest represents the Jira workflow scheme create/update request body.
type workflowSchemeCreateRequest struct {
	Name              string            `json:"name"`
	Description       string            `json:"description,omitempty"`
	DefaultWorkflow   string            `json:"defaultWorkflow,omitempty"`
	IssueTypeMappings map[string]string `json:"issueTypeMappings,omitempty"`
}

func (r *workflowSchemeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_workflow_scheme"
}

func (r *workflowSchemeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud workflow scheme. A change to an existing scheme goes through " +
			"Jira's workflow scheme update API, which applies it at once, even when projects use the " +
			"scheme, with no draft. When a change takes a status away from an issue type, for example by " +
			"giving the issue type a workflow without that status, Jira moves the issues in it as " +
			"`status_mappings` says. The provider asks Jira which mappings the change needs, and fails " +
			"before changing anything when one is missing.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the workflow scheme.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the workflow scheme.",
				Required:    true,
			},
			"description": schema.StringAttribute{
				Description: "The description of the workflow scheme.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"default_workflow": schema.StringAttribute{
				Description: "The name of the default workflow for the scheme.",
				Optional:    true,
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"issue_type_mappings": schema.MapAttribute{
				Description: "A map of issue type IDs to workflow names.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				PlanModifiers: []planmodifier.Map{
					mapplanmodifier.UseStateForUnknown(),
				},
			},
			"status_mappings": issueTypeStatusMappingsAttribute("Where the issues go when a change takes their " +
				"status away from their issue type. Each entry moves the issues of one issue type from a status " +
				"its old workflow has to one its new workflow has. Jira only needs them for a change that " +
				"removes statuses an issue type's workflow had, and the provider sends only the " +
				"mappings Jira asks for, with a warning about the others. Jira does not keep them, so " +
				"they are not read back or imported, and changing only them changes nothing in Jira. " +
				"Remove them once the change is applied: entries left in the configuration apply to any " +
				"later change that needs a mapping for the same issue type and status, which then does " +
				"not stop to ask for one."),
		},
	}
}

// ValidateConfig refuses two status mappings for the same status of the same
// issue type. It skips values not known at plan; Terraform calls it again at
// apply, when they are known, before Update.
func (r *workflowSchemeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	resp.Diagnostics.Append(validateIssueTypeStatusMappings(ctx, req.Config)...)
}

// issueTypeStatusMappingsAttribute is a status_mappings attribute whose
// entries each move the issues of one issue type, for a change that gives
// issue types new workflows.
func issueTypeStatusMappingsAttribute(description string) schema.SetNestedAttribute {
	return schema.SetNestedAttribute{
		Description: description,
		Optional:    true,
		NestedObject: schema.NestedAttributeObject{
			Attributes: map[string]schema.Attribute{
				"issue_type_id": schema.StringAttribute{
					Description: "The ID of the issue type whose issues move.",
					Required:    true,
				},
				"old_status_id": schema.StringAttribute{
					Description: "The ID of the status the issues are in, which the issue type's new workflow does not have.",
					Required:    true,
				},
				"new_status_id": schema.StringAttribute{
					Description: "The ID of the status in the issue type's new workflow that the issues move to.",
					Required:    true,
				},
			},
		},
	}
}

// validateIssueTypeStatusMappings refuses two entries of an
// issueTypeStatusMappingsAttribute for the same status of the same issue
// type. It skips values not known at plan.
func validateIssueTypeStatusMappings(ctx context.Context, config tfsdk.Config) diag.Diagnostics {
	var diags diag.Diagnostics
	var mappings types.Set
	diags.Append(config.GetAttribute(ctx, path.Root("status_mappings"), &mappings)...)
	if diags.HasError() || mappings.IsNull() || mappings.IsUnknown() {
		return diags
	}
	seen := map[[2]string]bool{}
	for _, element := range mappings.Elements() {
		obj, ok := element.(types.Object)
		if !ok || obj.IsNull() || obj.IsUnknown() {
			continue
		}
		attrs := obj.Attributes()
		issueType, issueTypeOK := knownString(attrs["issue_type_id"])
		oldStatus, oldStatusOK := knownString(attrs["old_status_id"])
		if !issueTypeOK || !oldStatusOK {
			continue
		}
		key := [2]string{issueType, oldStatus}
		if seen[key] {
			diags.AddAttributeError(path.Root("status_mappings"), "Duplicate status mapping",
				fmt.Sprintf("status_mappings moves the issues of issue type %s in status %s more than once. "+
					"Keep one entry for them.", issueType, oldStatus))
		}
		seen[key] = true
	}
	return diags
}

// knownString returns the value of a known string attribute.
func knownString(v attr.Value) (string, bool) {
	s, ok := v.(types.String)
	if !ok || s.IsNull() || s.IsUnknown() {
		return "", false
	}
	return s.ValueString(), true
}

func (r *workflowSchemeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *workflowSchemeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workflowSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	body := workflowSchemeCreateRequest{
		Name:        plan.Name.ValueString(),
		Description: plan.Description.ValueString(),
	}

	if !plan.DefaultWorkflow.IsNull() && !plan.DefaultWorkflow.IsUnknown() {
		body.DefaultWorkflow = plan.DefaultWorkflow.ValueString()
	}

	if !plan.IssueTypeMappings.IsNull() && !plan.IssueTypeMappings.IsUnknown() {
		mappings := make(map[string]string)
		resp.Diagnostics.Append(plan.IssueTypeMappings.ElementsAs(ctx, &mappings, false)...)
		if resp.Diagnostics.HasError() {
			return
		}
		body.IssueTypeMappings = mappings
	}

	var result workflowSchemeAPIResponse
	err := r.client.Post(ctx, "/rest/api/3/workflowscheme", body, &result)
	if err != nil {
		resp.Diagnostics.AddError("Error creating workflow scheme", err.Error())
		return
	}

	// Only the ID is definitively from the server; preserve plan values but
	// resolve any Unknown computed fields using the server response.
	plan.ID = types.StringValue(fmt.Sprintf("%d", result.ID))

	// Resolve Unknown computed values from the server response.
	if plan.DefaultWorkflow.IsUnknown() {
		plan.DefaultWorkflow = types.StringValue(result.DefaultWorkflow)
	}

	if plan.IssueTypeMappings.IsUnknown() {
		mappingsValue, diags := types.MapValueFrom(ctx, types.StringType, result.IssueTypeMappings)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		plan.IssueTypeMappings = mappingsValue
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *workflowSchemeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workflowSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var result workflowSchemeAPIResponse
	apiPath := fmt.Sprintf("/rest/api/3/workflowscheme/%s", atlassian.PathEscape(state.ID.ValueString()))
	statusCode, err := r.client.GetWithStatus(ctx, apiPath, &result)
	if err != nil {
		resp.Diagnostics.AddError("Error reading workflow scheme", err.Error())
		return
	}

	if statusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(fmt.Sprintf("%d", result.ID))
	state.Name = types.StringValue(result.Name)
	state.Description = types.StringValue(result.Description)
	state.DefaultWorkflow = types.StringValue(result.DefaultWorkflow)

	mappingsValue, diags := types.MapValueFrom(ctx, types.StringType, result.IssueTypeMappings)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.IssueTypeMappings = mappingsValue

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update gives the scheme the planned name, description and workflows
// through POST /rest/api/3/workflowscheme/update, which applies the change at
// once, even when projects use the scheme. It first asks Jira which status
// mappings the change needs, and fails before changing anything when the
// configuration lacks one. A change to status_mappings alone sends nothing.
func (r *workflowSchemeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workflowSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Values the plan leaves unknown keep what the scheme has.
	if plan.DefaultWorkflow.IsUnknown() {
		plan.DefaultWorkflow = state.DefaultWorkflow
	}
	if plan.IssueTypeMappings.IsUnknown() {
		plan.IssueTypeMappings = state.IssueTypeMappings
	}

	changed := !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) ||
		!plan.DefaultWorkflow.Equal(state.DefaultWorkflow) || !plan.IssueTypeMappings.Equal(state.IssueTypeMappings)
	if changed {
		mappings := map[string]string{}
		if !plan.IssueTypeMappings.IsNull() {
			resp.Diagnostics.Append(plan.IssueTypeMappings.ElementsAs(ctx, &mappings, false)...)
		}
		var statusMappings []workflowSchemeStatusMapping
		if !plan.StatusMappings.IsNull() && !plan.StatusMappings.IsUnknown() {
			resp.Diagnostics.Append(plan.StatusMappings.ElementsAs(ctx, &statusMappings, false)...)
		}
		if resp.Diagnostics.HasError() {
			return
		}

		unused, err := r.updateWorkflowScheme(ctx, state.ID.ValueString(), plan.Name.ValueString(),
			plan.Description.ValueString(), plan.DefaultWorkflow.ValueString(), mappings, statusMappings)
		var missing *missingStatusMappingsError
		switch {
		case errors.As(err, &missing):
			resp.Diagnostics.AddAttributeError(path.Root("status_mappings"), "Status mappings needed", err.Error())
			return
		case err != nil:
			resp.Diagnostics.AddError("Error updating workflow scheme", err.Error())
			return
		}
		if len(unused) > 0 {
			resp.Diagnostics.AddAttributeWarning(path.Root("status_mappings"), "Status mappings not needed",
				"Jira did not need these status_mappings entries for this change, so they were not sent:\n  "+
					strings.Join(unused, "\n  ")+"\nRemove status_mappings once a change is applied, so that a "+
					"later change that needs a mapping stops and asks for it.")
		}
	}

	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *workflowSchemeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workflowSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	apiPath := fmt.Sprintf("/rest/api/3/workflowscheme/%s", atlassian.PathEscape(state.ID.ValueString()))
	statusCode, err := r.client.DeleteWithStatus(ctx, apiPath)
	if err != nil {
		resp.Diagnostics.AddError("Error deleting workflow scheme", err.Error())
		return
	}

	// 404 means the workflow scheme was already deleted out-of-band; treat as success.
	if statusCode == http.StatusNotFound {
		return
	}
}

func (r *workflowSchemeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
