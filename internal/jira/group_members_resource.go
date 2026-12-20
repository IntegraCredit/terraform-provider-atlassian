package jira

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	_ resource.Resource                = &groupMembersResource{}
	_ resource.ResourceWithImportState = &groupMembersResource{}
)

// NewGroupMembersResource returns a new resource that manages all of a group's members.
func NewGroupMembersResource() resource.Resource {
	return &groupMembersResource{}
}

type groupMembersResource struct {
	client *atlassian.Client
}

type groupMembersResourceModel struct {
	ID         types.String `tfsdk:"id"`
	GroupID    types.String `tfsdk:"group_id"`
	AccountIDs types.Set    `tfsdk:"account_ids"`
}

func (r *groupMembersResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_group_members"
}

func (r *groupMembersResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages all the members of a Jira Cloud group: users in `account_ids` are added, " +
			"and every other member is removed, deactivated users and app accounts included. " +
			"To add single users and leave the other members alone, use `atlassian_jira_group_membership` instead, " +
			"and do not use both for one group. " +
			"Destroying the resource removes the users in `account_ids` from the group. " +
			"Take care with a group that gives the provider's own account its permissions, such as site-admin or jira-admins: " +
			"leaving that account out of `account_ids` removes it. " + groupMembershipIdentityProviderNote,
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the group, as in `group_id`.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"group_id": schema.StringAttribute{
				Description: "The ID of the group. Changing this forces recreation of the resource.",
				Required:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"account_ids": schema.SetAttribute{
				Description: "The account IDs of every member of the group. An empty set removes all members. " +
					"The `atlassian_jira_user` data source finds an account ID by email address or display name.",
				Required:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(stringvalidator.LengthBetween(1, 128)),
				},
			},
		},
	}
}

func (r *groupMembersResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *groupMembersResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan groupMembersResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(r.apply(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupMembersResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state groupMembersResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	members, status, err := listGroupMembers(ctx, r.client, state.GroupID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading group members", err.Error())
		return
	}
	if status == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	accountIDs, diags := types.SetValueFrom(ctx, types.StringType, members)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	state.ID = state.GroupID
	state.AccountIDs = accountIDs
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *groupMembersResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan groupMembersResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	resp.Diagnostics.Append(r.apply(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *groupMembersResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state groupMembersResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var accountIDs []string
	resp.Diagnostics.Append(state.AccountIDs.ElementsAs(ctx, &accountIDs, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	groupID := state.GroupID.ValueString()
	for _, accountID := range accountIDs {
		if err := removeGroupMember(ctx, r.client, groupID, accountID); err != nil {
			resp.Diagnostics.AddError("Error removing user from group", err.Error())
			return
		}
	}
}

func (r *groupMembersResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("group_id"), req.ID)...)
}

// apply makes the group's members those of the plan: it reads the members the
// group has now, adds the missing ones and removes the others. It works from
// the group as it is rather than from the state, so an apply that stopped half
// way finishes on the next one.
func (r *groupMembersResource) apply(ctx context.Context, plan *groupMembersResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	var want []string
	diags.Append(plan.AccountIDs.ElementsAs(ctx, &want, false)...)
	if diags.HasError() {
		return diags
	}

	groupID := plan.GroupID.ValueString()
	have, status, err := listGroupMembersOnceVisible(ctx, r.client, groupID)
	if err != nil {
		diags.AddError("Error reading group members", err.Error())
		return diags
	}
	if status == http.StatusNotFound {
		diags.AddError("Group not found", fmt.Sprintf("No group with the ID %q exists.", groupID))
		return diags
	}

	for _, accountID := range want {
		if slices.Contains(have, accountID) {
			continue
		}
		if err := postGroupMember(ctx, r.client, groupID, accountID); err != nil {
			diags.AddError("Error adding user to group", err.Error())
			return diags
		}
	}
	for _, accountID := range have {
		if slices.Contains(want, accountID) {
			continue
		}
		if err := removeGroupMember(ctx, r.client, groupID, accountID); err != nil {
			diags.AddError("Error removing user from group", err.Error())
			return diags
		}
	}

	plan.ID = plan.GroupID
	return diags
}
