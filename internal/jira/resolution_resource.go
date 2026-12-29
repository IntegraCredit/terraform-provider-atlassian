package jira

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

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
	_ resource.Resource                = &resolutionResource{}
	_ resource.ResourceWithImportState = &resolutionResource{}
)

// NewResolutionResource returns a new resolution resource.
func NewResolutionResource() resource.Resource {
	return &resolutionResource{}
}

type resolutionResource struct {
	client *atlassian.Client
}

type resolutionResourceModel struct {
	ID            types.String `tfsdk:"id"`
	Name          types.String `tfsdk:"name"`
	Description   types.String `tfsdk:"description"`
	ReplaceWithID types.String `tfsdk:"replace_with_id"`
}

// resolutionAPIResponse is the Jira resolution as GET
// /rest/api/3/resolution/{id} and /rest/api/3/resolution/search return it.
type resolutionAPIResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Default     bool   `json:"default"`
}

// resolutionWriteRequest is the body of POST /rest/api/3/resolution and
// PUT /rest/api/3/resolution/{id}.
type resolutionWriteRequest struct {
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
}

func (r *resolutionResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_resolution"
}

func (r *resolutionResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud issue resolution. Jira marks its API for creating, changing and " +
			"deleting resolutions as experimental. Deleting a resolution is a task in Jira, which the " +
			"provider waits for: Jira gives the issues with the resolution another one, `replace_with_id`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the resolution.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the resolution. Must be unique, ignoring case.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 60),
				},
			},
			"description": schema.StringAttribute{
				Description: "The description of the resolution.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.LengthAtMost(255),
				},
			},
			"replace_with_id": schema.StringAttribute{
				Description: "The ID of the resolution that the issues with this one get when it is deleted. " +
					"Jira needs one for every delete, even when no issue has this resolution. When unset, the " +
					"provider uses Jira's default resolution, and fails the delete when this resolution is the " +
					"default or Jira has none. Only the delete uses it: Jira does not keep it, so it is not " +
					"read back or imported, and changing it changes nothing in Jira.",
				Optional: true,
			},
		},
	}
}

func (r *resolutionResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// resolutionPath returns the API path of the resolution with the ID.
func resolutionPath(id string) string {
	return "/rest/api/3/resolution/" + atlassian.PathEscape(id)
}

// writeRequest returns the body that gives the resolution the planned name
// and description. clearDescription sends an empty description, which an
// update needs to remove one.
func (m resolutionResourceModel) writeRequest(clearDescription bool) resolutionWriteRequest {
	body := resolutionWriteRequest{Name: m.Name.ValueString()}
	if description := m.Description.ValueString(); description != "" || clearDescription {
		body.Description = &description
	}
	return body
}

func (r *resolutionResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan resolutionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var created struct {
		ID string `json:"id"`
	}
	if err := r.client.Post(ctx, "/rest/api/3/resolution", plan.writeRequest(false), &created); err != nil {
		resp.Diagnostics.AddError("Error creating resolution", err.Error())
		return
	}
	plan.ID = types.StringValue(created.ID)

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *resolutionResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state resolutionResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var result resolutionAPIResponse
	statusCode, err := r.client.GetWithStatus(ctx, resolutionPath(state.ID.ValueString()), &result)
	if err != nil {
		resp.Diagnostics.AddError("Error reading resolution", err.Error())
		return
	}
	if statusCode == http.StatusNotFound {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(result.ID)
	state.Name = types.StringValue(result.Name)
	state.Description = types.StringValue(result.Description)
	// replace_with_id is not in Jira; it keeps the configured value.

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update changes the name and description. A change to replace_with_id alone
// sends nothing.
func (r *resolutionResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state resolutionResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !plan.Name.Equal(state.Name) || !plan.Description.Equal(state.Description) {
		if err := r.client.Put(ctx, resolutionPath(state.ID.ValueString()), plan.writeRequest(true), nil); err != nil {
			resp.Diagnostics.AddError("Error updating resolution", err.Error())
			return
		}
	}

	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete deletes the resolution and waits for Jira's task, which gives the
// issues with it the replacement.
func (r *resolutionResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state resolutionResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	replacement, err := r.replacementFor(ctx, id, state.ReplaceWithID)
	if err != nil {
		// With no replacement there is no delete to send, but a resolution
		// that is already gone needs none.
		var gone resolutionAPIResponse
		if status, getErr := r.client.GetWithStatus(ctx, resolutionPath(id), &gone); getErr == nil && status == http.StatusNotFound {
			return
		}
		resp.Diagnostics.AddAttributeError(path.Root("replace_with_id"), "Error deleting resolution", err.Error())
		return
	}

	// A 404 means the resolution was deleted out-of-band; treat it as success.
	apiPath := resolutionPath(id) + "?replaceWith=" + atlassian.QueryEscape(replacement)
	if _, err := deleteWithTask(ctx, r.client, apiPath, "the delete"); err != nil {
		resp.Diagnostics.AddError("Error deleting resolution", err.Error())
	}
}

// replacementFor returns the resolution that the issues with resolution id
// get when it is deleted: the configured one, or else Jira's default.
func (r *resolutionResource) replacementFor(ctx context.Context, id string, configured types.String) (string, error) {
	if !configured.IsNull() && !configured.IsUnknown() {
		if configured.ValueString() == id {
			return "", fmt.Errorf("replace_with_id names resolution %s itself; name another resolution", id)
		}
		return configured.ValueString(), nil
	}

	values, err := r.client.GetAllPages(ctx, "/rest/api/3/resolution/search?onlyDefault=true")
	if err != nil {
		return "", fmt.Errorf("finding Jira's default resolution to replace resolution %s: %w", id, err)
	}
	for _, raw := range values {
		var resolution resolutionAPIResponse
		if err := json.Unmarshal(raw, &resolution); err != nil {
			return "", fmt.Errorf("decoding resolution: %w", err)
		}
		if !resolution.Default {
			continue
		}
		if resolution.ID == id {
			return "", fmt.Errorf("resolution %s is Jira's default resolution, so it cannot replace itself; "+
				"set replace_with_id to the resolution its issues get, then delete it", id)
		}
		return resolution.ID, nil
	}
	return "", fmt.Errorf("deleting resolution %s needs a resolution to give its issues, and Jira has no "+
		"default resolution; set replace_with_id to the resolution they get, then delete it", id)
}

func (r *resolutionResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
