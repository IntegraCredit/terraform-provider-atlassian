package jira

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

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
	_ resource.Resource                = &groupMembershipResource{}
	_ resource.ResourceWithImportState = &groupMembershipResource{}
)

// groupMembershipIdentityProviderNote is the warning both membership resources
// carry in their documentation.
const groupMembershipIdentityProviderNote = "Do not manage the members of a group that an identity provider syncs " +
	"to Atlassian (for example through SCIM user provisioning). The identity provider owns that membership: " +
	"Atlassian can refuse a change to it, and the next sync can undo one, so Terraform would keep planning it again. " +
	"Adding and removing members needs site administration, that is membership of the site-admin group."

// NewGroupMembershipResource returns a new group membership resource.
func NewGroupMembershipResource() resource.Resource {
	return &groupMembershipResource{}
}

type groupMembershipResource struct {
	client *atlassian.Client
}

type groupMembershipResourceModel struct {
	ID        types.String `tfsdk:"id"`
	GroupID   types.String `tfsdk:"group_id"`
	AccountID types.String `tfsdk:"account_id"`
}

func (r *groupMembershipResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_group_membership"
}

func (r *groupMembershipResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Adds one user to one Jira Cloud group. Other members of the group are left alone; " +
			"to manage all of a group's members, use `atlassian_jira_group_members` instead, and do not use both for one group. " +
			"A user who is already a member when the resource is created is taken over, and destroying the resource removes them from the group. " +
			"Any change forces recreation. " + groupMembershipIdentityProviderNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Composite ID: {group_id}/{account_id}.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"group_id": schema.StringAttribute{
				Description: "The ID of the group.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"account_id": schema.StringAttribute{
				Description: "The account ID of the user. The `atlassian_jira_user` data source finds it by email address or display name.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 128),
				},
			},
		},
	}
}

func (r *groupMembershipResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *groupMembershipResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupMembershipResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	groupID, accountID := plan.GroupID.ValueString(), plan.AccountID.ValueString()
	if err := addGroupMember(ctx, r.client, groupID, accountID); err != nil {
		resp.Diagnostics.AddError("Error adding user to group", err.Error())
		return
	}

	plan.ID = types.StringValue(groupMembershipID(groupID, accountID))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupMembershipResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupMembershipResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	members, status, err := listGroupMembers(ctx, r.client, state.GroupID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading group membership", err.Error())
		return
	}
	if status == http.StatusNotFound || !slices.Contains(members, state.AccountID.ValueString()) {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(groupMembershipID(state.GroupID.ValueString(), state.AccountID.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update is never called with a change: every attribute forces recreation.
func (r *groupMembershipResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan groupMembershipResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupMembershipResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupMembershipResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if err := removeGroupMember(ctx, r.client, state.GroupID.ValueString(), state.AccountID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error removing user from group", err.Error())
	}
}

func (r *groupMembershipResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	groupID, accountID, ok := strings.Cut(req.ID, "/")
	if !ok || groupID == "" || accountID == "" || strings.Contains(accountID, "/") {
		resp.Diagnostics.AddError(
			"Invalid import ID",
			fmt.Sprintf("Expected {group_id}/{account_id}, got %q.", req.ID),
		)
		return
	}

	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), groupMembershipID(groupID, accountID))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), groupID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("account_id"), accountID)...)
}

// groupMembershipID is the resource ID of a membership. Account IDs can hold a
// colon, as in 557058:f58131cb-b67d-43c7-b30d-6b58d40bd077, so a slash separates
// the parts.
func groupMembershipID(groupID, accountID string) string {
	return groupID + "/" + accountID
}
