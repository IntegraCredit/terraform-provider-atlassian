package jira

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/setdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                = &customFieldContextResource{}
	_ resource.ResourceWithImportState = &customFieldContextResource{}
	_ resource.ResourceWithModifyPlan  = &customFieldContextResource{}
)

// NewCustomFieldContextResource returns a new custom field context resource.
func NewCustomFieldContextResource() resource.Resource {
	return &customFieldContextResource{}
}

type customFieldContextResource struct {
	client *atlassian.Client
}

type customFieldContextResourceModel struct {
	ID           types.String `tfsdk:"id"`
	FieldID      types.String `tfsdk:"field_id"`
	ContextID    types.String `tfsdk:"context_id"`
	Name         types.String `tfsdk:"name"`
	Description  types.String `tfsdk:"description"`
	ProjectIDs   types.Set    `tfsdk:"project_ids"`
	IssueTypeIDs types.Set    `tfsdk:"issue_type_ids"`
}

// customFieldContextCreateRequest is the body of POST /rest/api/3/field/{fieldId}/context.
// Empty lists make a context for all projects or all issue types.
type customFieldContextCreateRequest struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	ProjectIDs   []string `json:"projectIds"`
	IssueTypeIDs []string `json:"issueTypeIds"`
}

// customFieldContextUpdateRequest is the body of PUT /rest/api/3/field/{fieldId}/context/{contextId}.
type customFieldContextUpdateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type customFieldContextProjectsRequest struct {
	ProjectIDs []string `json:"projectIds"`
}

type customFieldContextIssueTypesRequest struct {
	IssueTypeIDs []string `json:"issueTypeIds"`
}

func (r *customFieldContextResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_custom_field_context"
}

func (r *customFieldContextResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	emptySet := types.SetValueMust(types.StringType, []attr.Value{})

	resp.Schema = schema.Schema{
		Description: "Manages a context of a Jira Cloud custom field. A context decides which projects and issue " +
			"types the field applies to, and holds its options and default value. Jira creates a global context, " +
			"which applies to every project and every issue type, with every new custom field. Jira does not let " +
			"the global context be deleted or limited to projects. To give some projects their own options, add " +
			"a context for those projects: the global context then applies only to the other projects. To manage " +
			"the global context's name and description, import it: find its ID with the " +
			"`atlassian_jira_custom_field_context` data source and `global = true`. Destroying this resource " +
			"deletes the context and its options. The global context is only removed from the state, and stays " +
			"in Jira until its field is deleted. To stop managing a context and keep it, use a `removed` block " +
			"with `destroy = false`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The identifier of the resource, in the format `{field_id}/{context_id}`.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"field_id": schema.StringAttribute{
				Description: "The ID of the custom field, for example `customfield_10100`. Changing this forces " +
					"recreation.",
				Required: true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"context_id": schema.StringAttribute{
				Description: "The ID of the context.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the context.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"description": schema.StringAttribute{
				Description: "The description of the context.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
			},
			"project_ids": schema.SetAttribute{
				Description: "The IDs of the projects the context applies to. Empty, the default, means every " +
					"project that no other context of the field names. Jira refuses two contexts for every " +
					"project that share an issue type, and the field's global context already covers every " +
					"issue type, so leave this empty only for the global context or with `issue_type_ids` no " +
					"other such context has. Jira does not let the global context be limited to projects. A plan " +
					"that does either fails.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default:     setdefault.StaticValue(emptySet),
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
			"issue_type_ids": schema.SetAttribute{
				Description: "The IDs of the issue types the context applies to. Empty, the default, means every " +
					"issue type.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Default:     setdefault.StaticValue(emptySet),
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(stringvalidator.LengthAtLeast(1)),
				},
			},
		},
	}
}

func (r *customFieldContextResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *customFieldContextResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan customFieldContextResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	projectIDs := setStrings(ctx, plan.ProjectIDs, &resp.Diagnostics)
	issueTypeIDs := setStrings(ctx, plan.IssueTypeIDs, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	fieldID := plan.FieldID.ValueString()
	body := customFieldContextCreateRequest{
		Name:         plan.Name.ValueString(),
		Description:  plan.Description.ValueString(),
		ProjectIDs:   projectIDs,
		IssueTypeIDs: issueTypeIDs,
	}

	var result customFieldContextAPIResponse
	if err := r.client.Post(ctx, customFieldContextsPath(fieldID), body, &result); err != nil {
		resp.Diagnostics.AddError("Error creating custom field context", err.Error())
		return
	}
	if result.ID == "" {
		resp.Diagnostics.AddError(
			"Error creating custom field context",
			fmt.Sprintf("Jira created a context for field %s but returned no ID.", fieldID),
		)
		return
	}

	// Only the ID comes from the response. The rest is what the plan asked for.
	plan.ContextID = types.StringValue(result.ID)
	plan.ID = types.StringValue(customFieldContextID(fieldID, result.ID))

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *customFieldContextResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state customFieldContextResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	fieldID := state.FieldID.ValueString()
	contextID := state.ContextID.ValueString()

	current, found, err := readCustomFieldContext(ctx, r.client, fieldID, contextID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom field context", err.Error())
		return
	}
	if !found {
		// The field or the context was deleted out-of-band.
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(customFieldContextID(fieldID, contextID))
	state.Name = types.StringValue(current.Name)
	state.Description = types.StringValue(current.Description)
	state.ProjectIDs = stringSet(current.ProjectIDs)
	state.IssueTypeIDs = stringSet(current.IssueTypeIDs)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *customFieldContextResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state customFieldContextResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	fieldID := state.FieldID.ValueString()
	contextID := state.ContextID.ValueString()
	contextPath := customFieldContextPath(fieldID, contextID)

	if !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) {
		body := customFieldContextUpdateRequest{
			Name:        plan.Name.ValueString(),
			Description: plan.Description.ValueString(),
		}
		if err := r.client.Put(ctx, contextPath, body, nil); err != nil {
			resp.Diagnostics.AddError("Error updating custom field context", err.Error())
			return
		}
	}

	// Add before removing. Removing the last project makes the context apply to every
	// project, and Jira refuses that while the field's global context covers the same
	// issue types, so a move from one set of projects to another must never pass through
	// an empty set.
	if !r.updateMembers(ctx, contextPath, "project", plan.ProjectIDs, state.ProjectIDs,
		func(ids []string) any { return customFieldContextProjectsRequest{ProjectIDs: ids} },
		&resp.Diagnostics) {
		return
	}
	if !r.updateMembers(ctx, contextPath, "issuetype", plan.IssueTypeIDs, state.IssueTypeIDs,
		func(ids []string) any { return customFieldContextIssueTypesRequest{IssueTypeIDs: ids} },
		&resp.Diagnostics) {
		return
	}

	plan.ID = state.ID
	plan.ContextID = state.ContextID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// updateMembers makes the context's projects or issue types (kind is "project" or
// "issuetype") match planned. Jira adds with PUT .../{kind} and removes with POST
// .../{kind}/remove. It reports whether every request succeeded.
func (r *customFieldContextResource) updateMembers(
	ctx context.Context,
	contextPath, kind string,
	planned, current types.Set,
	body func(ids []string) any,
	diags *diag.Diagnostics,
) bool {
	want := setStrings(ctx, planned, diags)
	have := setStrings(ctx, current, diags)
	if diags.HasError() {
		return false
	}

	add := missingFrom(want, have)
	remove := missingFrom(have, want)

	if len(add) > 0 {
		if err := r.client.Put(ctx, contextPath+"/"+kind, body(add), nil); err != nil {
			diags.AddError(
				"Error updating custom field context",
				fmt.Sprintf("Adding %s IDs %q to the context: %s", kind, add, err),
			)
			return false
		}
	}
	if len(remove) > 0 {
		if err := r.client.Post(ctx, contextPath+"/"+kind+"/remove", body(remove), nil); err != nil {
			diags.AddError(
				"Error updating custom field context",
				fmt.Sprintf("Removing %s IDs %q from the context: %s", kind, remove, err),
			)
			return false
		}
	}
	return true
}

func (r *customFieldContextResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state customFieldContextResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Jira refuses to delete the field's global context: it goes when its field is
	// deleted. Ask Jira rather than the state. A context whose projects were all deleted
	// in Jira has no projects but is not global, and Jira deletes it.
	fieldID := state.FieldID.ValueString()
	contextID := state.ContextID.ValueString()
	current, found, err := readCustomFieldContext(ctx, r.client, fieldID, contextID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading custom field context", err.Error())
		return
	}
	if !found {
		// The field or the context is already gone.
		return
	}
	if current.isFieldGlobal() {
		resp.Diagnostics.AddWarning(
			"Global custom field context left in Jira",
			fmt.Sprintf("Jira does not delete the global context of a field. Context %s of field %s was removed "+
				"from the Terraform state and stays in Jira until the field is deleted.",
				state.ContextID.ValueString(), state.FieldID.ValueString()),
		)
		return
	}

	// A 404 means the field or the context is already gone.
	if _, err := r.client.DeleteWithStatus(ctx, customFieldContextPath(fieldID, contextID)); err != nil {
		resp.Diagnostics.AddError("Error deleting custom field context", err.Error())
	}
}

// ModifyPlan stops two project changes Jira refuses, so the apply does not fail after
// other resources have changed: projects added to the field's global context, and a
// context losing its last project while another context already applies to every
// project for the same issue types. Both checks read the contexts from Jira, and run
// only for those changes.
func (r *customFieldContextResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	// Creating or destroying the resource, or a provider that is not configured yet.
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || r.client == nil {
		return
	}

	var state, plan customFieldContextResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	// A new field_id replaces the context. The new context goes on the other field, so
	// the old context does not matter.
	if resp.Diagnostics.HasError() || !plan.FieldID.Equal(state.FieldID) ||
		plan.ProjectIDs.IsUnknown() || plan.ProjectIDs.IsNull() {
		return
	}

	fieldID := state.FieldID.ValueString()
	contextID := state.ContextID.ValueString()
	hadProjects := len(state.ProjectIDs.Elements()) > 0
	hasProjects := len(plan.ProjectIDs.Elements()) > 0

	switch {
	case !hadProjects && hasProjects:
		current, found, err := readCustomFieldContext(ctx, r.client, fieldID, contextID)
		if err != nil {
			resp.Diagnostics.AddError("Error reading custom field context", err.Error())
			return
		}
		if found && current.isFieldGlobal() {
			resp.Diagnostics.AddAttributeError(
				path.Root("project_ids"),
				"Global context cannot be limited to projects",
				"This is the global context of the field, and Jira does not let it be limited to projects. To "+
					"give these projects their own options or settings, add a new "+
					"atlassian_jira_custom_field_context for them. The global context then applies only to the "+
					"other projects.",
			)
		}

	case hadProjects && !hasProjects:
		if plan.IssueTypeIDs.IsUnknown() {
			return
		}
		issueTypeIDs := setStrings(ctx, plan.IssueTypeIDs, &resp.Diagnostics)
		if resp.Diagnostics.HasError() {
			return
		}
		clash, err := allProjectsClash(ctx, r.client, fieldID, contextID, issueTypeIDs)
		if err != nil {
			resp.Diagnostics.AddError("Error reading custom field contexts", err.Error())
			return
		}
		if clash != "" {
			resp.Diagnostics.AddAttributeError(
				path.Root("project_ids"),
				"Context cannot apply to every project",
				fmt.Sprintf("Without projects, context %s of field %s would apply to every project. Context %s "+
					"already does that for some of the same issue types, and Jira refuses two such contexts. Keep "+
					"at least one project, or give the two contexts different issue types.",
					contextID, fieldID, clash),
			)
		}
	}
}

func (r *customFieldContextResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	fieldID, contextID, ok := splitCustomFieldContextID(req.ID)
	if !ok {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("Expected import ID in the format {field_id}/{context_id}, got %q", req.ID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("field_id"), fieldID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("context_id"), contextID)...)
}

// splitCustomFieldContextID splits {field_id}/{context_id}.
func splitCustomFieldContextID(id string) (fieldID, contextID string, ok bool) {
	parts := strings.SplitN(id, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || strings.Contains(parts[1], "/") {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// setStrings returns the strings of a set, sorted. A null or unknown set gives none.
func setStrings(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	values := []string{}
	if set.IsNull() || set.IsUnknown() {
		return values
	}
	diags.Append(set.ElementsAs(ctx, &values, false)...)
	slices.Sort(values)
	return values
}

// missingFrom returns the values of a that are not in b, in a's order.
func missingFrom(a, b []string) []string {
	var result []string
	for _, v := range a {
		if !slices.Contains(b, v) {
			result = append(result, v)
		}
	}
	return result
}
