package jira

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                = &projectFieldSchemeResource{}
	_ resource.ResourceWithImportState = &projectFieldSchemeResource{}
)

// NewProjectFieldSchemeResource returns a new project field scheme association resource.
func NewProjectFieldSchemeResource() resource.Resource {
	return &projectFieldSchemeResource{}
}

type projectFieldSchemeResource struct {
	client *atlassian.Client
}

type projectFieldSchemeResourceModel struct {
	ProjectID     types.String `tfsdk:"project_id"`
	FieldSchemeID types.String `tfsdk:"field_scheme_id"`
}

func (r *projectFieldSchemeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_project_field_scheme"
}

func (r *projectFieldSchemeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Associates a Jira Cloud project with a field scheme. Every company-managed project uses " +
			"one field scheme; Jira has no way to leave a project without one, so destroying this resource " +
			"assigns the project Jira's default field scheme.",
		Attributes: map[string]schema.Attribute{
			"project_id": schema.StringAttribute{
				Description: "The ID of the project. Changing this forces recreation of the resource.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.RegexMatches(numericIDPattern, "must be a numeric project ID"),
				},
			},
			"field_scheme_id": schema.StringAttribute{
				Description: "The ID of the field scheme. Changing this assigns the new scheme in place.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(numericIDPattern, "must be a numeric field scheme ID"),
				},
			},
		},
	}
}

func (r *projectFieldSchemeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *projectFieldSchemeResource) api() fieldSchemeAPI {
	return fieldSchemeAPI{client: r.client}
}

func (r *projectFieldSchemeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan projectFieldSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.api().assignProject(ctx, plan.ProjectID.ValueString(), plan.FieldSchemeID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error assigning field scheme to project", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *projectFieldSchemeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state projectFieldSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	schemeID, err := r.api().projectScheme(ctx, state.ProjectID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading project field scheme", err.Error())
		return
	}
	if schemeID == "" {
		// The project is gone.
		resp.State.RemoveResource(ctx)
		return
	}

	// Record whichever scheme the project uses now, so a scheme changed outside
	// Terraform shows up as an update rather than a new resource.
	state.FieldSchemeID = types.StringValue(schemeID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update assigns the new scheme directly. Only project_id forces a replace, so
// changing the scheme never passes through the default scheme on the way.
func (r *projectFieldSchemeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan projectFieldSchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.api().assignProject(ctx, plan.ProjectID.ValueString(), plan.FieldSchemeID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error assigning field scheme to project", err.Error())
		return
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete assigns the project Jira's default field scheme: Jira cannot leave a
// project without one.
func (r *projectFieldSchemeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state projectFieldSchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectID := state.ProjectID.ValueString()
	defaultID, err := r.api().defaultSchemeID(ctx)
	if err == nil {
		err = r.api().assignProject(ctx, projectID, defaultID)
	}
	if err != nil {
		// Tolerate failure (e.g. project deleted out-of-band); emit a warning so
		// Terraform can still clean up state.
		resp.Diagnostics.AddWarning(
			"Could not revert field scheme to default",
			fmt.Sprintf("Error assigning project %q the default field scheme: %s. "+
				"The project may have been deleted.", projectID, err.Error()),
		)
	}
}

func (r *projectFieldSchemeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	// Import ID format: {projectId}
	projectID := req.ID
	if !numericIDPattern.MatchString(projectID) {
		resp.Diagnostics.AddError("Invalid import ID",
			fmt.Sprintf("Expected the numeric ID of a project, got %q.", projectID))
		return
	}

	schemeID, err := r.api().projectScheme(ctx, projectID)
	if err != nil {
		resp.Diagnostics.AddError("Error importing project field scheme", err.Error())
		return
	}
	if schemeID == "" {
		resp.Diagnostics.AddError(
			"Project field scheme not found",
			fmt.Sprintf("No field scheme association found for project ID %q", projectID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("project_id"), projectID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("field_scheme_id"), schemeID)...)
}
