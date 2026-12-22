package jira

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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
	_ resource.Resource                   = &prioritySchemeResource{}
	_ resource.ResourceWithImportState    = &prioritySchemeResource{}
	_ resource.ResourceWithValidateConfig = &prioritySchemeResource{}
)

// NewPrioritySchemeResource returns a new priority scheme resource.
func NewPrioritySchemeResource() resource.Resource {
	return &prioritySchemeResource{}
}

type prioritySchemeResource struct {
	client *atlassian.Client
}

type prioritySchemeResourceModel struct {
	ID                types.String `tfsdk:"id"`
	Name              types.String `tfsdk:"name"`
	Description       types.String `tfsdk:"description"`
	DefaultPriorityID types.String `tfsdk:"default_priority_id"`
	PriorityIDs       types.Set    `tfsdk:"priority_ids"`
	ProjectIDs        types.Set    `tfsdk:"project_ids"`
	InMappings        types.Map    `tfsdk:"in_mappings"`
	OutMappings       types.Map    `tfsdk:"out_mappings"`
}

func (r *prioritySchemeResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_jira_priority_scheme"
}

func (r *prioritySchemeResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	numericIDs := []validator.String{
		stringvalidator.RegexMatches(numericIDPattern, "must be a numeric ID"),
	}
	resp.Schema = schema.Schema{
		Description: "Manages a Jira Cloud priority scheme: the priorities that the issues of its projects can " +
			"have. When a change removes priorities from the scheme or adds projects to it, Jira moves the " +
			"issues with priorities the scheme does not have as `in_mappings` says; the provider asks Jira " +
			"which mappings the change needs, and fails before changing anything when one is missing. Jira " +
			"runs the move as a task, which the provider waits for. Deleting the scheme first removes its " +
			"projects, which go back to the default priority scheme.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "The ID of the priority scheme.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "The name of the priority scheme. Must be unique.",
				Required:    true,
				Validators: []validator.String{
					stringvalidator.LengthBetween(1, 255),
				},
			},
			"description": schema.StringAttribute{
				Description: "The description of the priority scheme.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString(""),
				Validators: []validator.String{
					stringvalidator.LengthAtMost(4000),
				},
			},
			"default_priority_id": schema.StringAttribute{
				Description: "The ID of the scheme's default priority, which must be in `priority_ids`.",
				Required:    true,
				Validators:  numericIDs,
			},
			"priority_ids": schema.SetAttribute{
				Description: "The IDs of the priorities in the scheme. Their order is Jira's order of priorities.",
				Required:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(numericIDs...),
				},
			},
			"project_ids": schema.SetAttribute{
				Description: "The IDs of the projects that use the scheme. A project can use one priority scheme; " +
					"adding it here moves it from its current one. When unset, the scheme has no projects.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.ValueStringsAre(numericIDs...),
				},
			},
			"in_mappings": schema.MapAttribute{
				Description: "Where issues go when a change takes their priority away: a map from the ID of a " +
					"priority the scheme removes, or that an added project's current scheme has and this scheme " +
					"lacks, to the ID of a priority in `priority_ids`. For a removed priority, Jira asks for an " +
					"entry only when issues have it. For an added project, Jira asks for one for every priority " +
					"of the project's current scheme that this scheme lacks, whether issues have it or not: for " +
					"a project on the default priority scheme, a `for` expression over that scheme's " +
					"`priority_ids` from the `atlassian_jira_priority_scheme` data source gives them, as in the " +
					"example. The provider sends only the entries Jira asks for, with a warning " +
					"about the others. Jira does not keep them, so they are not read back or imported, and " +
					"changing only them changes nothing in Jira. Remove them once the change is applied: entries " +
					"left in the configuration apply to any later change that needs a mapping for the same " +
					"priority, which then does not stop to ask for one.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.KeysAre(numericIDs...),
					mapvalidator.ValueStringsAre(numericIDs...),
				},
			},
			"out_mappings": schema.MapAttribute{
				Description: "Where the issues of projects that leave the scheme go: a map from the ID of a " +
					"priority in the scheme that the default priority scheme lacks to the ID of a priority in " +
					"the default priority scheme. The provider sends the entries for priorities the default " +
					"priority scheme lacks when a change, or the delete, removes projects, with a warning about " +
					"the others. Like `in_mappings`, they are not read back or imported.",
				Optional:    true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.KeysAre(numericIDs...),
					mapvalidator.ValueStringsAre(numericIDs...),
				},
			},
		},
	}
}

// ValidateConfig refuses a default priority or an in_mappings target that is
// not in priority_ids. It skips values not known at plan; Terraform calls it
// again at apply, when they are known.
func (r *prioritySchemeResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config prioritySchemeResourceModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() || config.PriorityIDs.IsNull() || config.PriorityIDs.IsUnknown() {
		return
	}
	priorities := map[string]bool{}
	for _, element := range config.PriorityIDs.Elements() {
		id, ok := knownString(element)
		if !ok {
			// An unknown element could be any priority.
			return
		}
		priorities[id] = true
	}

	if id, ok := knownString(config.DefaultPriorityID); ok && !priorities[id] {
		resp.Diagnostics.AddAttributeError(path.Root("default_priority_id"), "Default priority not in the scheme",
			fmt.Sprintf("default_priority_id %s is not in priority_ids. Add it to priority_ids.", id))
	}
	if config.InMappings.IsNull() || config.InMappings.IsUnknown() {
		return
	}
	for from, element := range config.InMappings.Elements() {
		if to, ok := knownString(element); ok && !priorities[to] {
			resp.Diagnostics.AddAttributeError(path.Root("in_mappings").AtMapKey(from), "Mapping target not in the scheme",
				fmt.Sprintf("in_mappings moves the issues with priority %s to priority %s, which is not in "+
					"priority_ids. Map them to a priority of the scheme.", from, to))
		}
	}
}

func (r *prioritySchemeResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

// stringsOf returns the strings of a known set, sorted; nil for a null one.
func stringsOf(ctx context.Context, set types.Set, diags *diag.Diagnostics) []string {
	if set.IsNull() || set.IsUnknown() {
		return nil
	}
	var values []string
	diags.Append(set.ElementsAs(ctx, &values, false)...)
	sort.Strings(values)
	return values
}

// stringMapOf returns the entries of a known map; nil for a null one.
func stringMapOf(ctx context.Context, m types.Map, diags *diag.Diagnostics) map[string]string {
	if m.IsNull() || m.IsUnknown() {
		return nil
	}
	values := map[string]string{}
	diags.Append(m.ElementsAs(ctx, &values, false)...)
	return values
}

// want returns what the plan asks the scheme to be.
func (m prioritySchemeResourceModel) want(ctx context.Context, diags *diag.Diagnostics) prioritySchemeWant {
	return prioritySchemeWant{
		Name:              m.Name.ValueString(),
		Description:       m.Description.ValueString(),
		DefaultPriorityID: m.DefaultPriorityID.ValueString(),
		PriorityIDs:       stringsOf(ctx, m.PriorityIDs, diags),
		ProjectIDs:        stringsOf(ctx, m.ProjectIDs, diags),
	}
}

// applyUpdate gives the scheme the wanted values, and reports missing and
// unused mappings as diagnostics. It returns false when the update failed.
func (r *prioritySchemeResource) applyUpdate(ctx context.Context, current *prioritySchemeDetails, want prioritySchemeWant,
	inMappings, outMappings map[string]string, diags *diag.Diagnostics) bool {
	unused, err := updatePriorityScheme(ctx, r.client, current, want, inMappings, outMappings)
	var missing *missingPriorityMappingsError
	switch {
	case errors.As(err, &missing):
		diags.AddAttributeError(path.Root("in_mappings"), "Priority mappings needed", err.Error())
		return false
	case err != nil:
		diags.AddError("Error updating priority scheme", err.Error())
		return false
	}
	if len(unused) > 0 {
		diags.AddWarning("Priority mappings not needed",
			"Jira did not need these mappings for this change, so they were not sent:\n  "+
				strings.Join(unused, "\n  ")+"\nRemove in_mappings and out_mappings once a change is applied, "+
				"so that a later change that needs a mapping stops and asks for it.")
	}
	return true
}

func (r *prioritySchemeResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan prioritySchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	want := plan.want(ctx, &resp.Diagnostics)
	inMappings := stringMapOf(ctx, plan.InMappings, &resp.Diagnostics)
	outMappings := stringMapOf(ctx, plan.OutMappings, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	// Jira's create does not say which mappings the projects need, so the
	// scheme is created without projects, and an update adds them.
	withoutProjects := want
	withoutProjects.ProjectIDs = nil
	id, err := createPriorityScheme(ctx, r.client, withoutProjects)
	if err != nil {
		resp.Diagnostics.AddError("Error creating priority scheme", err.Error())
		if id != "" {
			r.saveWithoutProjects(ctx, plan, id, resp)
		}
		return
	}
	plan.ID = types.StringValue(id)

	if len(want.ProjectIDs) > 0 {
		current, err := readPriorityScheme(ctx, r.client, id)
		if err == nil && current == nil {
			err = fmt.Errorf("priority scheme %s was created, but Jira does not find it", id)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error reading the created priority scheme", err.Error())
			r.saveWithoutProjects(ctx, plan, id, resp)
			return
		}
		if !r.applyUpdate(ctx, current, want, inMappings, outMappings, &resp.Diagnostics) {
			r.saveWithoutProjects(ctx, plan, id, resp)
			return
		}
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// saveWithoutProjects records a scheme that was created but did not get its
// projects, so Terraform replaces it on the next apply instead of losing it.
func (r *prioritySchemeResource) saveWithoutProjects(ctx context.Context, plan prioritySchemeResourceModel, id string, resp *resource.CreateResponse) {
	plan.ID = types.StringValue(id)
	plan.ProjectIDs = types.SetNull(types.StringType)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *prioritySchemeResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state prioritySchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	details, err := readPriorityScheme(ctx, r.client, state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Error reading priority scheme", err.Error())
		return
	}
	if details == nil {
		resp.State.RemoveResource(ctx)
		return
	}

	state.ID = types.StringValue(details.ID)
	state.Name = types.StringValue(details.Name)
	state.Description = types.StringValue(details.Description)
	state.DefaultPriorityID = types.StringValue(details.DefaultPriorityID)
	state.PriorityIDs = stringSet(details.PriorityIDs)
	// An unset project_ids stays unset while the scheme has no projects.
	if len(details.ProjectIDs) > 0 || (!state.ProjectIDs.IsNull() && len(state.ProjectIDs.Elements()) > 0) {
		state.ProjectIDs = stringSet(details.ProjectIDs)
	}
	// in_mappings and out_mappings are not in Jira; they keep their values.

	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

// Update sends the planned scheme in one update. A change to in_mappings or
// out_mappings alone sends nothing.
func (r *prioritySchemeResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state prioritySchemeResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	want := plan.want(ctx, &resp.Diagnostics)
	had := state.want(ctx, &resp.Diagnostics)
	inMappings := stringMapOf(ctx, plan.InMappings, &resp.Diagnostics)
	outMappings := stringMapOf(ctx, plan.OutMappings, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	changed := want.Name != had.Name || want.Description != had.Description ||
		want.DefaultPriorityID != had.DefaultPriorityID ||
		!slices.Equal(want.PriorityIDs, had.PriorityIDs) || !slices.Equal(want.ProjectIDs, had.ProjectIDs)
	if changed {
		id := state.ID.ValueString()
		current, err := readPriorityScheme(ctx, r.client, id)
		if err == nil && current == nil {
			err = fmt.Errorf("priority scheme %s is no longer in Jira", id)
		}
		if err != nil {
			resp.Diagnostics.AddError("Error reading priority scheme", err.Error())
			return
		}
		if !r.applyUpdate(ctx, current, want, inMappings, outMappings, &resp.Diagnostics) {
			return
		}
	}

	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// Delete removes the scheme's projects, which Jira requires before it
// deletes a scheme, and then deletes it.
func (r *prioritySchemeResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state prioritySchemeResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	outMappings := stringMapOf(ctx, state.OutMappings, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	current, err := readPriorityScheme(ctx, r.client, id)
	if err != nil {
		resp.Diagnostics.AddError("Error reading priority scheme", err.Error())
		return
	}
	// A scheme Jira no longer has was deleted out-of-band; treat it as success.
	if current == nil {
		return
	}

	if len(current.ProjectIDs) > 0 {
		want := prioritySchemeWant{
			Name:              current.Name,
			Description:       current.Description,
			DefaultPriorityID: current.DefaultPriorityID,
			PriorityIDs:       current.PriorityIDs,
		}
		if _, err := updatePriorityScheme(ctx, r.client, current, want, nil, outMappings); err != nil {
			resp.Diagnostics.AddError("Error removing the projects of the priority scheme", err.Error())
			return
		}
	}

	if _, err := r.client.DeleteWithStatus(ctx, prioritySchemePath(id)); err != nil {
		resp.Diagnostics.AddError("Error deleting priority scheme", err.Error())
	}
}

func (r *prioritySchemeResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
