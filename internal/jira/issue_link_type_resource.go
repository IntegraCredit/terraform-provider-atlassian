package jira

import (
	"context"
	"fmt"
	"net/http"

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
	_ resource.Resource                = &issueLinkTypeResource{}
	_ resource.ResourceWithImportState = &issueLinkTypeResource{}
)

// NewIssueLinkTypeResource returns a new issue link type resource.
func NewIssueLinkTypeResource() resource.Resource {
	return &issueLinkTypeResource{}
}

type issueLinkTypeResource struct {
	client *atlassian.Client
}

type issueLinkTypeResourceModel struct {
	ID      types.String `tfsdk:"id"`
	Name    types.String `tfsdk:"name"`
	Inward  types.String `tfsdk:"inward"`
	Outward types.String `tfsdk:"outward"`
}

// issueLinkTypeAPIModel is the Jira issue link type, as the API reads and
// writes it.
type issueLinkTypeAPIModel struct {
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Inward  string `json:"inward"`
	Outward string `json:"outward"`
}

func (r *issueLinkTypeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_issue_link_type"
}

func (r *issueLinkTypeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud issue link type: the reason two issues are linked, with a phrase for " +
			"each direction of the link. The site must have issue linking turned on.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the issue link type.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the issue link type, such as \"Blocks\". Must be unique.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"inward": schema.StringAttribute{
				Description: "The phrase for the inward link, such as \"is blocked by\".",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"outward": schema.StringAttribute{
				Description: "The phrase for the outward link, such as \"blocks\".",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
		},
	}
}

func (r *issueLinkTypeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// issueLinkTypePath returns the API path of the issue link type with the ID.
func issueLinkTypePath(id string) string {
	return "/rest/api/3/issueLinkType/" + atlassian.PathEscape(id)
}

func (m issueLinkTypeResourceModel) apiModel() issueLinkTypeAPIModel {
	return issueLinkTypeAPIModel{
		Name:    m.Name.ValueString(),
		Inward:  m.Inward.ValueString(),
		Outward: m.Outward.ValueString(),
	}
}

func (r *issueLinkTypeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan issueLinkTypeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var result issueLinkTypeAPIModel
	if err := r.client.Post(ctx, "/rest/api/3/issueLinkType", plan.apiModel(), &result); err != nil {
		resp.Diagnostics.AddError("Error creating issue link type", err.Error())
		return
	}
	if result.ID == "" {
		resp.Diagnostics.AddError("Error creating issue link type", "Jira's answer has no issue link type ID.")
		return
	}
	plan.ID = types.StringValue(result.ID)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *issueLinkTypeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state issueLinkTypeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var result issueLinkTypeAPIModel
	statusCode, err := r.client.GetWithStatus(ctx, issueLinkTypePath(state.ID.ValueString()), &result)
	if err != nil {
		resp.Diagnostics.AddError("Error reading issue link type", err.Error())
		return
	}
	if statusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(result.ID)
	state.Name = types.StringValue(result.Name)
	state.Inward = types.StringValue(result.Inward)
	state.Outward = types.StringValue(result.Outward)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *issueLinkTypeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state issueLinkTypeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := r.client.Put(ctx, issueLinkTypePath(state.ID.ValueString()), plan.apiModel(), nil); err != nil {
		resp.Diagnostics.AddError("Error updating issue link type", err.Error())
		return
	}

	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *issueLinkTypeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state issueLinkTypeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A 404 means the issue link type was deleted out-of-band; treat it as success.
	if _, err := r.client.DeleteWithStatus(ctx, issueLinkTypePath(state.ID.ValueString())); err != nil {
		resp.Diagnostics.AddError("Error deleting issue link type", err.Error())
	}
}

func (r *issueLinkTypeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
