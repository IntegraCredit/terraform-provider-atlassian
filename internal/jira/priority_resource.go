package jira

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/lbajsarowicz/terraform-provider-atlassian/internal/atlassian"
)

var (
	_ resource.Resource                = &priorityResource{}
	_ resource.ResourceWithImportState = &priorityResource{}
)

// statusColorPattern is a color in 3-digit or 6-digit hexadecimal format,
// which is what Jira accepts as a priority's status color.
var statusColorPattern = regexp.MustCompile(`^#([0-9A-Fa-f]{3}|[0-9A-Fa-f]{6})$`)

// NewPriorityResource returns a new priority resource.
func NewPriorityResource() resource.Resource {
	return &priorityResource{}
}

type priorityResource struct {
	client *atlassian.Client
}

type priorityResourceModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Description   types.String `tfsdk:"description"`
	StatusColor   types.String `tfsdk:"status_color"`
	AvatarID      types.Int64  `tfsdk:"avatar_id"`
	IconURL       types.String `tfsdk:"icon_url"`
	ReplaceWithID types.String `tfsdk:"replace_with_id"`
}

// priorityAPIResponse is the Jira priority as GET /rest/api/3/priority/{id}
// and /rest/api/3/priority/search return it.
type priorityAPIResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	StatusColor string `json:"statusColor"`
	IconURL     string `json:"iconUrl"`
	AvatarID    *int64 `json:"avatarId"`
}

// priorityWriteRequest is the body of POST /rest/api/3/priority and
// PUT /rest/api/3/priority/{id}. A nil description is left out, and an empty
// one clears the description.
type priorityWriteRequest struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	StatusColor string  `json:"statusColor"`
	AvatarID    *int64  `json:"avatarId,omitempty"`
}

func (r *priorityResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_priority"
}

func (r *priorityResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud issue priority. Jira adds every new priority to the default " +
			"priority scheme, and refuses to delete a priority that a priority scheme holds. So the delete " +
			"first takes the priority out of the default scheme, and the issues there that have it get " +
			"`replace_with_id`; then it deletes the priority. Both are tasks in Jira, which the provider " +
			"waits for. Another priority scheme must drop the priority first, with `in_mappings` for its " +
			"issues: a scheme that refers to the priority does so before Terraform deletes it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the priority.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the priority. Must be unique.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 60),
				},
			},
			"description": schema.StringAttribute{
				Description: "The description of the priority.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.LengthAtMost(255),
				},
			},
			"status_color": schema.StringAttribute{
				Description: `The color of the priority, in 3-digit or 6-digit hexadecimal format, such as "#d04437".`,
				Required:    true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(statusColorPattern, `must be a color such as "#d04437" or "#f00"`),
				},
			},
			"avatar_id": schema.Int64Attribute{
				Description: "The ID of the priority's icon: one of the avatars of type priority, such as those " +
					"GET /rest/api/3/avatar/priority/system lists. Jira needs one to create a priority.",
				Required: true,
			},
			"icon_url": schema.StringAttribute{
				Description: "The URL of the priority's icon.",
				Computed:    true,
			},
			"replace_with_id": schema.StringAttribute{
				Description: "The ID of the priority that issues with this one get when it is deleted, in the " +
					"projects of the default priority scheme. It must be in that scheme. When unset, they get " +
					"the default scheme's default priority. Only the delete uses it: Jira does not keep it, so " +
					"it is not read back or imported, and changing it changes nothing in Jira.",
				Optional: true,
				Validators: []validator.String{
					stringvalidator.RegexMatches(numericIDPattern, "must be a numeric priority ID"),
				},
			},
		},
	}
}

func (r *priorityResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// priorityPath returns the API path of the priority with the ID.
func priorityPath(id string) string {
	return "/rest/api/3/priority/" + atlassian.PathEscape(id)
}

// writeRequest returns the body that gives the priority the planned values.
// clearDescription sends an empty description, which an update needs to
// remove one.
func (m priorityResourceModel) writeRequest(clearDescription bool) priorityWriteRequest {
	body := priorityWriteRequest{
		Name:        m.Name.ValueString(),
		StatusColor: m.StatusColor.ValueString(),
	}
	if description := m.Description.ValueString(); description != "" || clearDescription {
		body.Description = &description
	}
	if !m.AvatarID.IsNull() && !m.AvatarID.IsUnknown() {
		avatarID := m.AvatarID.ValueInt64()
		body.AvatarID = &avatarID
	}
	return body
}

// readPriority returns the priority, or nil when Jira does not have it.
func (r *priorityResource) readPriority(ctx context.Context, id string) (*priorityAPIResponse, error) {
	var result priorityAPIResponse
	statusCode, err := r.client.GetWithStatus(ctx, priorityPath(id), &result)
	if err != nil {
		return nil, err
	}
	if statusCode == http.StatusNotFound {
		return nil, nil
	}
	return &result, nil
}

func (r *priorityResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan priorityResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var created struct {
		ID string `json:"id"`
	}
	if err := r.client.Post(ctx, "/rest/api/3/priority", plan.writeRequest(false), &created); err != nil {
		resp.Diagnostics.AddError("Error creating priority", err.Error())
		return
	}
	plan.ID = types.StringValue(created.ID)

	// Keep the new priority in state before reading it back. If the read-back
	// fails, Terraform then holds a tainted priority it can replace, instead of
	// losing one whose name the next create would collide with.
	saved := plan
	saved.IconURL = types.StringNull()
	resp.Diagnostics.Append(resp.State.Set(ctx, &saved)...)
	if resp.Diagnostics.HasError() {
		return
	}
	readFailed := fmt.Sprintf("Priority %s was created and is tainted, so the next apply replaces it. ", created.ID)

	// Jira answers the create with the ID alone; read the icon URL it gave.
	result, err := r.readPriority(ctx, created.ID)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the created priority", readFailed+err.Error())
		return
	}
	if result == nil {
		resp.Diagnostics.AddError("Error reading the created priority",
			readFailed+"Jira does not find it yet.")
		return
	}
	plan.IconURL = types.StringValue(result.IconURL)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *priorityResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state priorityResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	result, err := r.readPriority(ctx, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading priority", err.Error())
		return
	}
	if result == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(result.ID)
	state.Name = types.StringValue(result.Name)
	state.Description = types.StringValue(result.Description)
	// Keep the configured spelling of the same color, such as "#D04437"
	// for Jira's "#d04437".
	if !strings.EqualFold(state.StatusColor.ValueString(), result.StatusColor) {
		state.StatusColor = types.StringValue(result.StatusColor)
	}
	state.AvatarID = types.Int64PointerValue(result.AvatarID)
	state.IconURL = types.StringValue(result.IconURL)

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *priorityResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state priorityResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	if err := r.client.Put(ctx, priorityPath(id), plan.writeRequest(true), nil); err != nil {
		resp.Diagnostics.AddError("Error updating priority", err.Error())
		return
	}

	result, err := r.readPriority(ctx, id)
	if err != nil {
		resp.Diagnostics.AddError("Error reading the updated priority", err.Error())
		return
	}
	if result == nil {
		resp.Diagnostics.AddError("Error reading the updated priority",
			fmt.Sprintf("Jira updated priority %s but does not find it.", id))
		return
	}
	plan.ID = state.ID
	plan.IconURL = types.StringValue(result.IconURL)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *priorityResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state priorityResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A priority deleted out-of-band counts as deleted.
	if err := deletePriority(ctx, r.client, state.ID.ValueString(), state.ReplaceWithID.ValueString()); err != nil {
		resp.Diagnostics.AddError("Error deleting priority", err.Error())
	}
}

func (r *priorityResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
